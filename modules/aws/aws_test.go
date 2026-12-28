package main

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	accountID = "123456789012"
	home      = "eu-central-1"
	stackName = "crewlet-acme"
)

// theirRole is a role as IAM holds it.
type theirRole struct {
	id, path, trust, boundary, about string
	made                             time.Time
	tags                             map[string]string
	attached                         []string          // by their ARNs
	inline                           map[string]string // by their names
}

// amazon is a stand-in for AWS with one account. IT IS SET UP BY THE SCRIPT, and lets a session
// do what the policies of its role say, so what the script makes has to be enough for what the
// program does, and no more than what it says.
type amazon struct {
	t  *testing.T
	mu sync.Mutex

	roles    map[string]*theirRole
	policies map[string]string // each document, by its ARN
	profiles map[string]string // each profile's role, by its ARN
	anchor   string

	regions []string
	listed  map[string]string // the inside of an answer, by the Region and the action
	closed  map[string]bool   // refused, by the same
	answers map[string]answer // in place of its own, by the action
	opens   map[string]string // the names that a role lets in, whatever its trust says
	quota   int
	young   int // how many times a role that was just made is not there yet
	now     func() time.Time
	before  func(action string) // is told of each request before it is answered

	made  int
	asked []string // who, and what
	taken []string // the policies that were detached, in that order
}

type answer struct {
	status     int
	code, said string
	after      bool // it is done all the same, and only the answer is this
}

func newAmazon(t *testing.T) *amazon {
	return &amazon{t: t, roles: map[string]*theirRole{}, policies: map[string]string{}, profiles: map[string]string{}, regions: []string{home, "us-east-1"},
		listed: map[string]string{}, closed: map[string]bool{}, answers: map[string]answer{}, quota: 1000, now: time.Now}
}

// resolved is a value of the template as CloudFormation makes it.
func (a *amazon) resolved(v any) any {
	switch v := v.(type) {
	case map[string]any:
		if text, is := v["Fn::Sub"].(string); is {
			return strings.NewReplacer("${AWS::Partition}", "aws", "${AWS::AccountId}", accountID, "${TrustAnchor.TrustAnchorArn}", a.anchor).Replace(text)
		}
		if of, is := v["Fn::GetAtt"].([]any); is {
			return a.attribute(of[0].(string))
		}
		out := map[string]any{}
		for key, one := range v {
			out[key] = a.resolved(one)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, one := range v {
			out[i] = a.resolved(one)
		}
		return out
	}
	return v
}

func (a *amazon) attribute(of string) string {
	arn := "arn:aws:rolesanywhere:" + home + ":" + accountID + ":"
	switch {
	case of == "TrustAnchor":
		return arn + "trust-anchor/anchor-1"
	case strings.HasSuffix(of, "Profile"):
		return arn + "profile/" + strings.ToLower(of)
	}
	return "arn:aws:iam::" + accountID + ":role/crewlet/acme/" + stackName + "-" + strings.ToLower(strings.TrimSuffix(of, "Role"))
}

func text(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// deploy is what the script does in the account, and its last line.
func (a *amazon) deploy(script string) string {
	a.t.Helper()
	a.anchor = a.attribute("TrustAnchor")
	_, rest, _ := strings.Cut(script, "<<'CREWLET_TEMPLATE_EOF'\n")
	template, after, found := strings.Cut(rest, "\nCREWLET_TEMPLATE_EOF\n")
	if !found || !strings.Contains(after, "--region "+home+" --stack-name "+stackName+" ") {
		a.t.Fatalf("this is no script for the stack:\n%s", script)
	}
	var stack struct {
		Resources map[string]struct {
			Type       string
			Properties map[string]any
		}
		Outputs map[string]struct{ Value map[string][]any }
	}
	if err := json.Unmarshal([]byte(template), &stack); err != nil {
		a.t.Fatalf("the template is no JSON: %v", err)
	}
	// As CloudFormation does, what the template no longer has goes.
	for name := range a.roles {
		if !strings.HasPrefix(name, stackName+"-ada") && !strings.HasPrefix(name, stackName+"-bob") {
			delete(a.roles, name)
		}
	}
	clear(a.policies)
	clear(a.profiles)
	for name, r := range stack.Resources {
		p := a.resolved(r.Properties).(map[string]any)
		switch r.Type {
		case "AWS::IAM::Role":
			role := &theirRole{id: "AROA" + strings.ToUpper(name), path: p["Path"].(string), trust: text(p["AssumeRolePolicyDocument"]), tags: map[string]string{}, inline: map[string]string{}, made: a.now()}
			for _, one := range p["Policies"].([]any) {
				role.inline[one.(map[string]any)["PolicyName"].(string)] = text(one.(map[string]any)["PolicyDocument"])
			}
			for _, one := range p["Tags"].([]any) {
				role.tags[one.(map[string]any)["Key"].(string)] = one.(map[string]any)["Value"].(string)
			}
			a.roles[p["RoleName"].(string)] = role
		case "AWS::IAM::ManagedPolicy":
			document := text(p["PolicyDocument"])
			if len(document) > aPolicy {
				a.t.Errorf("%s has %d characters", name, len(document))
			}
			a.policies["arn:aws:iam::"+accountID+":policy"+p["Path"].(string)+p["ManagedPolicyName"].(string)] = document
		case "AWS::RolesAnywhere::Profile":
			a.profiles[a.attribute(name)] = p["RoleArns"].([]any)[0].(string)
		case "AWS::RolesAnywhere::TrustAnchor":
		default:
			a.t.Errorf("the stack makes a %s", r.Type)
		}
	}
	var out []string
	for _, one := range stack.Outputs["CrewletConnection"].Value["Fn::Join"][1].([]any) {
		out = append(out, a.resolved(one).(string))
	}
	return strings.Join(out, ",")
}

// statements are a document's.
func statements(document string) []map[string]any {
	var d struct{ Statement []map[string]any }
	if json.Unmarshal([]byte(document), &d) != nil {
		return nil
	}
	return d.Statement
}

func texts(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		var all []string
		for _, one := range v {
			all = append(all, fmt.Sprint(one))
		}
		return all
	}
	return nil
}

func like(patterns any, s string) bool {
	return slices.ContainsFunc(texts(patterns), func(p string) bool {
		is, _ := path.Match(strings.ReplaceAll(p, "/", "\x00"), strings.ReplaceAll(s, "/", "\x00"))
		return is
	})
}

// says is whether the statements of one effect name an action on something, under what is so.
func says(document, effect, action, on string, so map[string]string) bool {
	return slices.ContainsFunc(statements(document), func(s map[string]any) bool {
		switch {
		case s["Effect"] != effect,
			s["Action"] != nil && !like(s["Action"], action), s["NotAction"] != nil && like(s["NotAction"], action),
			s["Resource"] != nil && !like(s["Resource"], on), s["NotResource"] != nil && like(s["NotResource"], on):
			return false
		}
		conditions, _ := s["Condition"].(map[string]any)
		for _, of := range conditions {
			for key, values := range of.(map[string]any) {
				if !like(values, so[key]) {
					return false
				}
			}
		}
		return true
	})
}

// may is whether one of the stack's roles may do this.
func (a *amazon) may(role, action, on string, so map[string]string) bool {
	r := a.roles[role]
	if r == nil {
		return false
	}
	allowed := false
	for _, document := range r.inline {
		if says(document, "Deny", action, on, so) {
			return false
		}
		allowed = allowed || says(document, "Allow", action, on, so)
	}
	return allowed
}

func (a *amazon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	service, _, _ := strings.Cut(r.URL.Host, ".")
	_, scope, _ := strings.Cut(r.Header.Get("Authorization"), "Credential=")
	signed := strings.Split(strings.SplitN(scope, ",", 2)[0], "/") // the key, the day, the Region, the service
	if len(signed) != 5 {
		a.t.Errorf("a request to %s that nobody signed", r.URL)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if service == "rolesanywhere" {
		a.session(w, r, body)
		return
	}
	who := map[string]string{"ASIAPROVISIONER": stackName + "-provisioner", "ASIALISTER": stackName + "-atlas"}[signed[0]]
	q := r.URL.Query()
	if r.Method == http.MethodPost {
		q, _ = url.ParseQuery(string(body))
		if service != "iam" {
			a.t.Errorf("a change at %s: %s", r.URL.Host, body)
		}
	}
	action := q.Get("Action")
	switch {
	case service == "s3":
		action = "ListAllMyBuckets"
	case service == "route53" && strings.HasSuffix(r.URL.Path, "/rrset"):
		action = "ListResourceRecordSets"
	case service == "route53":
		action = "ListHostedZones"
	}
	region := signed[2]
	if at := strings.Split(r.URL.Host, "."); len(at) == 4 && at[1] != region || signed[3] != service || len(at) == 3 && region != "us-east-1" {
		a.t.Errorf("a request to %s is signed for %s in %s", r.URL.Host, signed[3], region)
	}
	a.asked = append(a.asked, strings.TrimPrefix(who, stackName+"-")+" "+action)
	if a.before != nil {
		a.before(action)
	}
	given, instead := a.answers[action]
	if instead && !given.after {
		no(w, service, given.status, given.code, given.said)
		return
	}
	on, so := "*", map[string]string{"iam:PermissionsBoundary": q.Get("PermissionsBoundary"), "iam:PolicyARN": q.Get("PolicyArn")}
	if name := q.Get("RoleName"); name != "" {
		on = "arn:aws:iam::" + accountID + ":role" + q.Get("Path") + name
		if role := a.roles[name]; role != nil {
			on, so["iam:PermissionsBoundary"] = "arn:aws:iam::"+accountID+":role"+role.path+name, role.boundary
		}
	} else if arn := q.Get("PolicyArn"); arn != "" {
		on = arn
	}
	switch {
	case who == "":
		no(w, service, http.StatusForbidden, "InvalidClientTokenId", "The security token included in the request is invalid.")
		return
	case !a.may(who, service+":"+action, on, so), a.closed[region+" "+action]:
		no(w, service, http.StatusForbidden, map[bool]string{true: "UnauthorizedOperation", false: "AccessDenied"}[service == "ec2"], who+" is not authorized to perform: "+service+":"+action)
		return
	}
	var out bytes.Buffer
	status, code, said := a.serve(&out, region, action, q)
	switch {
	case instead:
		no(w, service, given.status, given.code, given.said)
	case status != 0:
		no(w, service, status, code, said)
	default:
		w.Header().Set("Content-Type", "text/xml")
		fmt.Fprintf(w, "<%sResponse xmlns=\"https://%s/doc/\">%s</%sResponse>", action, r.URL.Host, out.Bytes(), action)
	}
}

// no refuses in the form of the service.
func no(w http.ResponseWriter, service string, status int, code, said string) {
	form := "<ErrorResponse><Error><Code>%s</Code><Message>%s</Message></Error></ErrorResponse>"
	switch service {
	case "ec2":
		form = "<Response><Errors><Error><Code>%s</Code><Message>%s</Message></Error></Errors></Response>"
	case "s3":
		form = "<Error><Code>%s</Code><Message>%s</Message></Error>"
	}
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, form, code, said)
}

// session opens a role for a certificate, where the role's trust has its name.
func (a *amazon) session(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	der, _ := base64.StdEncoding.DecodeString(r.Header.Get("X-Amz-X509"))
	leaf, err := x509.ParseCertificate(der)
	var asks struct{ TrustAnchorArn, ProfileArn, RoleArn string }
	if err != nil || json.Unmarshal(body, &asks) != nil {
		a.t.Errorf("a session is asked for with %s: %v", body, err)
		return
	}
	a.asked = append(a.asked, strings.TrimPrefix(leaf.Subject.CommonName, stackName+"-")+" "+path.Base(asks.RoleArn))
	role := a.roles[path.Base(asks.RoleArn)]
	so := map[string]string{"aws:SourceArn": asks.TrustAnchorArn, "aws:PrincipalTag/x509Issuer/CN": leaf.Issuer.CommonName, "aws:PrincipalTag/x509Subject/CN": leaf.Subject.CommonName}
	wide := a.opens[path.Base(asks.RoleArn)]
	if role == nil || a.profiles[asks.ProfileArn] != asks.RoleArn || !says(role.trust, "Allow", "sts:AssumeRole", "", so) && !like(wide, leaf.Subject.CommonName) {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"message":"Unable to assume role for `+asks.RoleArn+`"}`)
		return
	}
	w.WriteHeader(http.StatusCreated)
	fmt.Fprint(w, `{"credentialSet":[]}`)
}

func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// serve does an action, and is why it can't.
func (a *amazon) serve(w io.Writer, region, action string, q url.Values) (status int, code, said string) {
	name := q.Get("RoleName")
	role := a.roles[name]
	missing := func() (int, string, string) {
		return http.StatusNotFound, "NoSuchEntity", "The role with name " + name + " cannot be found."
	}
	describe := func(name string, r *theirRole, whole bool) string {
		var tags, more strings.Builder
		if whole { // which the listing leaves out
			if r.boundary != "" {
				fmt.Fprintf(&more, "<PermissionsBoundary><PermissionsBoundaryType>Policy</PermissionsBoundaryType><PermissionsBoundaryArn>%s</PermissionsBoundaryArn></PermissionsBoundary>", r.boundary)
			}
			for key, value := range r.tags {
				fmt.Fprintf(&tags, "<member><Key>%s</Key><Value>%s</Value></member>", key, value)
			}
		}
		return fmt.Sprintf("<RoleId>%s</RoleId><RoleName>%s</RoleName><Path>%s</Path><CreateDate>%s</CreateDate><Description>%s</Description><AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument><Tags>%s</Tags>%s",
			r.id, name, r.path, r.made.UTC().Format(time.RFC3339), esc(r.about), url.QueryEscape(r.trust), tags.String(), more.String())
	}
	list := func(of string, rows []string) {
		// Two to a page, so that every listing has more than one.
		from := 0
		fmt.Sscanf(q.Get("Marker"), "at-%d", &from)
		to := min(from+2, len(rows))
		fmt.Fprintf(w, "<%sResult><%s>", action, of)
		for _, row := range rows[min(from, to):to] {
			fmt.Fprintf(w, "<member>%s</member>", row)
		}
		fmt.Fprintf(w, "</%s>", of)
		if to < len(rows) {
			fmt.Fprintf(w, "<IsTruncated>true</IsTruncated><Marker>at-%d</Marker>", to)
		}
		fmt.Fprintf(w, "</%sResult>", action)
	}
	switch action {
	case "GetPolicy", "GetPolicyVersion":
		document, there := a.policies[q.Get("PolicyArn")]
		if !there {
			return http.StatusNotFound, "NoSuchEntity", "Policy " + q.Get("PolicyArn") + " does not exist."
		}
		fmt.Fprintf(w, "<GetPolicyResult><Policy><DefaultVersionId>v2</DefaultVersionId></Policy></GetPolicyResult><GetPolicyVersionResult><PolicyVersion><Document>%s</Document></PolicyVersion></GetPolicyVersionResult>", url.QueryEscape(document))
	case "GetRole":
		if role == nil {
			return missing()
		}
		fmt.Fprintf(w, "<GetRoleResult><Role>%s</Role></GetRoleResult>", describe(name, role, true))
	case "GetRolePolicy":
		if role == nil {
			return missing()
		}
		fmt.Fprintf(w, "<GetRolePolicyResult><PolicyDocument>%s</PolicyDocument></GetRolePolicyResult>", url.QueryEscape(role.inline[q.Get("PolicyName")]))
	case "ListRoles":
		var rows []string
		for _, name := range slices.Sorted(keys(a.roles)) {
			if strings.HasPrefix(a.roles[name].path, q.Get("PathPrefix")) {
				rows = append(rows, describe(name, a.roles[name], false))
			}
		}
		list("Roles", rows)
	case "ListAttachedRolePolicies":
		if role == nil {
			return missing()
		}
		var rows []string
		for _, arn := range role.attached {
			rows = append(rows, "<PolicyName>"+path.Base(arn)+"</PolicyName><PolicyArn>"+arn+"</PolicyArn>")
		}
		list("AttachedPolicies", rows)
	case "ListRolePolicies":
		if role == nil {
			return missing()
		}
		list("PolicyNames", slices.Sorted(keys(role.inline)))
	case "ListPolicies":
		if q.Get("Scope") != "AWS" || q.Get("PolicyUsageFilter") != "PermissionsPolicy" {
			a.t.Errorf("the policies are asked for with %v", q)
		}
		var rows []string
		for _, p := range []string{"AmazonSQSFullAccess", "CloudWatchReadOnlyAccess", "job-function/ViewOnlyAccess", "AdministratorAccess", "IAMReadOnlyAccess", "SecretsManagerReadWrite",
			"AWSDenyAll", "service-role/AWSBatchServiceRole", "aws-service-role/AWSSupportServiceRolePolicy"} {
			rows = append(rows, "<Arn>arn:aws:iam::aws:policy/"+p+"</Arn>")
		}
		list("Policies", rows)
	case "GetAccountSummary":
		fmt.Fprintf(w, "<GetAccountSummaryResult><SummaryMap><entry><key>Users</key><value>3</value></entry><entry><key>Roles</key><value>%d</value></entry><entry><key>RolesQuota</key><value>%d</value></entry></SummaryMap></GetAccountSummaryResult>",
			len(a.roles), a.quota)
	case "CreateRole":
		if role != nil {
			return http.StatusConflict, "EntityAlreadyExists", "Role with name " + name + " already exists."
		}
		a.made++
		role = &theirRole{id: fmt.Sprintf("AROAAGENT%d", a.made), path: q.Get("Path"), trust: q.Get("AssumeRolePolicyDocument"), boundary: q.Get("PermissionsBoundary"), about: q.Get("Description"),
			made: a.now().Truncate(time.Second), tags: map[string]string{}, inline: map[string]string{}}
		for i := 1; q.Get(fmt.Sprintf("Tags.member.%d.Key", i)) != ""; i++ {
			role.tags[q.Get(fmt.Sprintf("Tags.member.%d.Key", i))] = q.Get(fmt.Sprintf("Tags.member.%d.Value", i))
		}
		a.roles[name] = role
		fmt.Fprintf(w, "<CreateRoleResult><Role>%s</Role></CreateRoleResult>", describe(name, role, true))
	case "AttachRolePolicy":
		switch arn := q.Get("PolicyArn"); {
		case role == nil:
			return missing()
		case a.young > 0:
			a.young--
			return missing()
		case len(role.attached) >= 10:
			return http.StatusConflict, "LimitExceeded", "Cannot exceed quota for PoliciesPerRole: 10"
		case !slices.Contains(role.attached, arn):
			role.attached = append(role.attached, arn)
		}
	case "DetachRolePolicy":
		arn := q.Get("PolicyArn")
		if role == nil || !slices.Contains(role.attached, arn) {
			return missing()
		}
		role.attached = slices.DeleteFunc(role.attached, func(s string) bool { return s == arn })
		a.taken = append(a.taken, arn)
	case "DeleteRole":
		switch {
		case role == nil:
			return missing()
		case len(role.attached)+len(role.inline) > 0:
			return http.StatusConflict, "DeleteConflict", "Cannot delete entity, must detach all policies first."
		}
		delete(a.roles, name)
	case "DescribeRegions":
		fmt.Fprint(w, "<regionInfo>")
		for _, r := range a.regions {
			fmt.Fprintf(w, "<item><regionName>%s</regionName></item>", r)
		}
		fmt.Fprint(w, "</regionInfo>")
	default:
		what := region + " " + action
		if action == "ListResourceRecordSets" {
			what = action
		}
		fmt.Fprint(w, a.listed[what+" "+page(q)])
	}
	return 0, "", ""
}

// page is where a page of a listing begins, as the service has it.
func page(q url.Values) string {
	for _, name := range []string{"NextToken", "Marker", "marker", "continuation-token", "name"} {
		if q.Get(name) != "" {
			return q.Get(name)
		}
	}
	return ""
}

func keys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for key := range m {
			if !yield(key) {
				return
			}
		}
	}
}

// connected is the engine with a company whose account was set up by the script, with these
// answers in the form as well. Ada is to have Read, and Bob Administer.
func connected(t *testing.T, a *amazon, with module.Values) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, "module.yaml", program(), a)
	engine.Given["slug"], engine.Given["home_region"] = "acme", home
	for name, value := range with {
		engine.Given[name] = value
	}
	script, err := engine.Draw("stack")
	if err != nil {
		t.Fatal(err)
	}
	engine.Given["stack"] = a.deploy(script.Text)
	engine.Given["provisioner.id"], engine.Given["provisioner.key"], engine.Given["provisioner.token"] = "ASIAPROVISIONER", "key", "token"
	engine.Given["lister.id"], engine.Given["lister.key"], engine.Given["lister.token"] = "ASIALISTER", "key", "token"
	engine.Agents["ada"] = &moduletest.Agent{Access: module.Access{Level: "read"}}
	engine.Agents["bob"] = &moduletest.Agent{Access: module.Access{Level: "administer"}}
	return engine
}

func refusal(err error) *module.Refused {
	r, _ := errors.AsType[*module.Refused](err)
	return r
}

// did is what was asked since from, without the reads.
func (a *amazon) did(from int) []string {
	return slices.DeleteFunc(slices.Clone(a.asked[from:]), func(s string) bool {
		_, action, _ := strings.Cut(s, " ")
		return strings.HasPrefix(action, "Get") || strings.HasPrefix(action, "List") || strings.HasPrefix(action, "Describe")
	})
}
