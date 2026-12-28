package cloud

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	identity = "crewlet-acme-4821"
	shop     = "acme-prod"
	lab      = "acme-lab"
	pubsub   = "roles/pubsub.editor"
	reader   = "roles/pubsub.viewer"

	prov  = "serviceAccount:crewlet-provisioner@" + identity + ".iam.gserviceaccount.com"
	atlas = "serviceAccount:crewlet-atlas@" + identity + ".iam.gserviceaccount.com"
)

// theirs is a stand-in for Google Cloud. IT IS SET UP BY THE SCRIPT, whose gcloud it plays, and
// then lets the provisioner do what the script gave it and nothing else. So what the script makes
// has to be enough for what the program does.
type theirs struct {
	t  *testing.T
	mu sync.Mutex

	projects map[string]*theirProject
	accounts map[string]*theirAccount // by their addresses
	roles    map[string]role          // those that Google writes, and each project's own
	found    map[string][]resource    // what a search has, by the project
	jwks     string
	trusts   string // the provider's issuer and condition

	owner  func(project string) bool // whether who runs the script may change one
	unsure map[string]int            // how often a policy with this account is refused as unknown
	clash  int                       // how often somebody else writes a policy in between
	closed map[string]answer         // answered instead, by who and what
	asked  []string                  // who, and what
	made   int
}

type theirProject struct {
	name, state string
	policy      policy
	apis        []string
	wrote       int
}

type theirAccount struct {
	id, about string
	disabled  bool
	policy    policy
}

type answer struct {
	status int
	body   string
}

func newGoogle(t *testing.T) *theirs {
	g := &theirs{t: t, projects: map[string]*theirProject{}, accounts: map[string]*theirAccount{}, roles: map[string]role{}, found: map[string][]resource{},
		owner: func(string) bool { return true }, unsure: map[string]int{}, closed: map[string]answer{}}
	for id, name := range map[string]string{shop: "Acme Shop", lab: "Acme Lab"} {
		g.projects[id] = &theirProject{name: name, state: "ACTIVE", apis: []string{"storage.googleapis.com", "bigquery.googleapis.com"}, policy: policy{Version: 1, Etag: "e0",
			Audits: json.RawMessage(`[{"service":"allServices"}]`), Bindings: []binding{{Role: "roles/owner", Members: []string{"user:ada@example.com"}}, {Role: "roles/logging.viewer", Members: []string{"user:bob@example.com"}}}}}
	}
	for _, l := range levels {
		for _, name := range l.roles {
			g.roles[name] = role{Name: name, Title: "Their " + name, Permissions: []string{"some.things.get"}}
		}
	}
	g.roles["roles/editor"] = role{Name: "roles/editor", Permissions: []string{"some.things.update"}}
	g.roles["roles/storage.admin"] = role{Name: "roles/storage.admin", Permissions: []string{"storage.buckets.setIamPolicy"}}
	g.roles[pubsub] = role{Name: pubsub, Title: "Pub/Sub Editor", Permissions: []string{"pubsub.topics.create", "pubsub.topics.get"}}
	g.roles[reader] = role{Name: reader, Title: "Pub/Sub Viewer", Permissions: []string{"pubsub.topics.get", "pubsub.topics.list"}}
	return g
}

// The names that the provisioner has a right by, in the identity project and on any other.
var rights = map[string][]string{
	"roles/iam.serviceAccountAdmin": {"iam.serviceAccounts.create", "iam.serviceAccounts.delete", "iam.serviceAccounts.disable", "iam.serviceAccounts.enable",
		"iam.serviceAccounts.get", "iam.serviceAccounts.getIamPolicy", "iam.serviceAccounts.list", "iam.serviceAccounts.setIamPolicy"},
	"roles/serviceusage.serviceUsageViewer": {servicesGet, "serviceusage.services.list"},
	"roles/iam.roleViewer":                  {"iam.roles.get"},
	projectAdmin:                            {"resourcemanager.projects.get", "resourcemanager.projects.getIamPolicy", "resourcemanager.projects.setIamPolicy"},
}

func (g *theirs) may(who, project, permission string) bool {
	p := g.projects[project]
	return p != nil && slices.ContainsFunc(p.policy.all(who), func(r string) bool {
		return slices.Contains(rights[r], permission) || slices.Contains(g.roles[r].Permissions, permission)
	})
}

// allowed is whether who may make a policy of this one: where a condition holds them, only if it
// lists every role whose members change.
func allowed(who string, is, to policy) bool {
	members := func(p policy, r string) []string {
		var all []string
		for _, b := range p.Bindings {
			if b.Role == r {
				at := ""
				if b.Condition != nil {
					at = b.Condition.Expression
				}
				for _, m := range b.Members {
					all = append(all, m+" "+at)
				}
			}
		}
		return tidy(all)
	}
	var changed []string
	for _, b := range slices.Concat(is.Bindings, to.Bindings) {
		if !slices.Equal(members(is, b.Role), members(to, b.Role)) {
			changed = append(changed, b.Role)
		}
	}
	return slices.ContainsFunc(is.Bindings, func(b binding) bool {
		if b.Role != projectAdmin || !slices.Contains(b.Members, who) {
			return false
		}
		if b.Condition == nil {
			return true
		}
		roles, ok := rolesOf(b.Condition.Expression)
		return ok && len(without(changed, roles)) == 0
	})
}

func (g *theirs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	who := map[string]string{"Bearer provisioner-token": prov, "Bearer searcher-token": atlas}[r.Header.Get("Authorization")]
	at := strings.TrimPrefix(r.URL.Path, "/v1/")
	short, _, _ := strings.Cut(strings.TrimPrefix(who, "serviceAccount:crewlet-"), "@")
	said := strings.TrimSpace(short + " " + r.Method + " " + at)
	g.asked = append(g.asked, said)
	w.Header().Set("Content-Type", "application/json")
	if with, is := g.closed[said]; is {
		w.WriteHeader(with.status)
		fmt.Fprint(w, with.body)
		return
	}
	status, out := g.serve(who, r, at, body)
	if text, is := out.(string); is {
		out = map[string]any{"error": map[string]any{"code": status, "message": text, "status": map[int]string{400: "INVALID_ARGUMENT", 403: "PERMISSION_DENIED", 404: "NOT_FOUND", 409: "ABORTED", 429: "RESOURCE_EXHAUSTED"}[status]}}
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(out)
}

// paged is two of them to a page, so that every listing has more than one.
func paged[T any](r *http.Request, name string, all []T) map[string]any {
	from, _ := strconv.Atoi(r.URL.Query().Get("pageToken"))
	to := min(from+2, len(all))
	out := map[string]any{name: all[from:to]}
	if to < len(all) {
		out["nextPageToken"] = strconv.Itoa(to)
	}
	return out
}

func (g *theirs) serve(who string, r *http.Request, at string, body []byte) (int, any) {
	const no = "The caller does not have permission."
	at, verb, _ := strings.Cut(at, ":")
	parts := strings.Split(at, "/")
	var asks struct {
		Policy         policy            `json:"policy"`
		Permissions    []string          `json:"permissions"`
		AccountID      string            `json:"accountId"`
		ServiceAccount map[string]string `json:"serviceAccount"`
		Options        struct {
			Version int `json:"requestedPolicyVersion"`
		} `json:"options"`
	}
	if len(body) > 0 && json.Unmarshal(body, &asks) != nil {
		return 400, "This is no JSON."
	}
	switch host, _, _ := strings.Cut(r.URL.Host, "."); {
	case host == "cloudresourcemanager" && strings.HasSuffix(r.URL.Path, "/projects:search"):
		var all []project
		for _, id := range slices.Sorted(maps.Keys(g.projects)) {
			if g.may(who, id, "resourcemanager.projects.get") || id == identity {
				all = append(all, project{ID: id, Name: g.projects[id].name, State: g.projects[id].state})
			}
		}
		return 200, paged(r, "projects", all)
	case host == "cloudresourcemanager":
		p := g.projects[parts[1]]
		switch {
		case p == nil:
			return 403, no
		case verb == "testIamPermissions":
			return 200, map[string]any{"permissions": slices.DeleteFunc(asks.Permissions, func(one string) bool { return !g.may(who, parts[1], one) })}
		case !g.may(who, parts[1], "resourcemanager.projects.getIamPolicy"):
			return 403, no
		case verb == "getIamPolicy":
			if asks.Options.Version != 3 {
				g.t.Errorf("a policy is read as version %d, which has no conditions", asks.Options.Version)
			}
			return 200, p.policy
		}
		return g.write(who, &p.policy, asks.Policy, func() bool { return allowed(who, p.policy, asks.Policy) }, func() { p.wrote++ })
	case host == "iam" && len(parts) >= 3 && parts[2] == "serviceAccounts":
		if parts[1] != identity || !g.may(who, identity, "iam.serviceAccounts.get") {
			return 403, no
		}
		return g.account(r, parts[3:], verb, asks.AccountID, asks.ServiceAccount, who, asks.Policy)
	case host == "iam":
		is, there := g.roles[at]
		if !there {
			return 404, "The role named " + at + " was not found."
		}
		if parts[0] == "projects" && !g.may(who, parts[1], "iam.roles.get") {
			return 403, no
		}
		return 200, is
	case host == "serviceusage":
		p := g.projects[parts[1]]
		if p == nil || !g.may(who, parts[1], servicesGet) {
			return 403, no
		}
		if len(parts) == 4 {
			return 200, map[string]string{"state": map[bool]string{true: "ENABLED", false: "DISABLED"}[slices.Contains(p.apis, parts[3])]}
		}
		var all []any
		for _, api := range p.apis {
			all = append(all, map[string]any{"config": map[string]string{"name": api}})
		}
		return 200, paged(r, "services", all)
	case host == "cloudasset":
		types := r.URL.Query()["assetTypes"]
		if r.URL.Query().Get("readMask") != mask || len(types) == 0 || slices.ContainsFunc(types, func(one string) bool { return kinds[one].kind == "" }) {
			g.t.Errorf("a search asks for %v", r.URL.Query())
		}
		if !g.may(who, parts[1], "cloudasset.assets.searchAllResources") {
			return 403, no
		}
		return 200, paged(r, "results", slices.DeleteFunc(slices.Clone(g.found[parts[1]]), func(one resource) bool { return !slices.Contains(types, one.Type) }))
	}
	g.t.Errorf("a request to %s", r.URL)
	return 404, "Not found."
}

func (g *theirs) write(who string, is *policy, to policy, allowed func() bool, then func()) (int, any) {
	if g.clash > 0 {
		g.clash--
		is.Etag += "x"
	}
	switch {
	case to.Etag != is.Etag:
		return 409, "There were concurrent policy changes."
	case !allowed():
		return 403, "The caller does not have permission: a condition holds " + who + "."
	}
	for _, b := range to.Bindings {
		if b.Condition != nil && to.Version != 3 {
			return 400, "A policy with conditions takes version 3."
		}
		if len(b.Members) == 0 {
			g.t.Errorf("a policy gives %s to nobody", b.Role)
		}
		for _, m := range b.Members {
			email, account := strings.CutPrefix(m, "serviceAccount:")
			if left := g.unsure[email]; account && (left > 0 || g.accounts[email] == nil) {
				g.unsure[email]--
				return 400, "Service account " + email + " does not exist."
			}
		}
	}
	*is = to
	is.Etag += "+"
	then()
	return 200, *is
}

func shown(email string, a *theirAccount) serviceAccount {
	return serviceAccount{ID: a.id, Email: email, About: a.about, Disabled: a.disabled}
}

func (g *theirs) account(r *http.Request, rest []string, verb, id string, about map[string]string, who string, to policy) (int, any) {
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			var all []serviceAccount
			for _, email := range slices.Sorted(maps.Keys(g.accounts)) {
				all = append(all, shown(email, g.accounts[email]))
			}
			return 200, paged(r, "accounts", all)
		}
		email := id + "@" + identity + ".iam.gserviceaccount.com"
		if g.accounts[email] != nil {
			return 409, "Service account " + id + " already exists within project projects/" + identity + "."
		}
		if len(id) > 30 {
			return 400, "The account ID is too long."
		}
		if len(about["displayName"]) > 100 {
			return 400, "The display name is too long."
		}
		return 200, shown(email, g.make(email, about["description"]))
	}
	of, _ := url.PathUnescape(rest[0])
	for email, a := range g.accounts {
		if email != of && a.id != of {
			continue
		}
		switch {
		case verb == "getIamPolicy":
			return 200, a.policy
		case verb == "setIamPolicy":
			return g.write(who, &a.policy, to, func() bool { return true }, func() {})
		case verb == "enable" || verb == "disable":
			a.disabled = verb == "disable"
			return 200, map[string]any{}
		case r.Method == http.MethodDelete:
			delete(g.accounts, email)
			return 200, map[string]any{}
		}
		return 200, shown(email, a)
	}
	return 404, "Unknown service account."
}

func (g *theirs) make(email, about string) *theirAccount {
	g.made++
	a := &theirAccount{id: fmt.Sprintf("1%020d", g.made), about: about, policy: policy{Etag: "a0"}}
	g.accounts[email] = a
	return a
}

// itsGcloud stands for gcloud where the script runs: it hands what it was asked to this test,
// which has the number of its words first, and then says what it is told. THE TEST'S OWN PROGRAM
// WOULD BE SIMPLER and takes a second to start, and a script calls gcloud a hundred times.
const itsGcloud = `#!/usr/bin/env bash
exec 3<>"/dev/tcp/127.0.0.1/$THEIR_GOOGLE"
printf '%s\n' "$#" >&3
printf '%s\0' "$@" >&3
read -r failed <&3
if [ "$failed" = 1 ]; then cat <&3 >&2; exit 1; fi
cat <&3
`

// heard is one command as that sends it, with the files that it names.
func heard(from *bufio.Reader) (command, error) {
	c := command{Files: map[string]string{}}
	first, err := from.ReadString('\n')
	if err != nil {
		return c, err
	}
	words, err := strconv.Atoi(strings.TrimSpace(first))
	if err != nil {
		return c, err
	}
	for range words {
		word, err := from.ReadString(0)
		if err != nil {
			return c, err
		}
		word = strings.TrimSuffix(word, "\x00")
		c.Args = append(c.Args, word)
		if name, file, is := strings.Cut(word, "="); is && (name == "--condition-from-file" || name == "--jwk-json-path") {
			text, err := os.ReadFile(file)
			if err != nil {
				return c, err
			}
			c.Files[strings.TrimPrefix(name, "--")] = string(text)
		}
	}
	return c, nil
}

type command struct {
	Args  []string
	Files map[string]string
}

// flag is a command's, and rest its words.
func (c command) flag(name string) string {
	for _, a := range c.Args {
		if value, is := strings.CutPrefix(a, "--"+name+"="); is {
			return value
		}
	}
	return ""
}

func (c command) words() (all []string) {
	for _, a := range c.Args {
		if !strings.HasPrefix(a, "--") {
			all = append(all, a)
		}
	}
	return all
}

// gcloud does one command, and has what it prints or why it could not.
func (g *theirs) gcloud(c command) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	words := c.words()
	does := strings.Join(words, " ")
	last := words[len(words)-1]
	at := c.flag("project")
	is := func(verb string) bool { return strings.HasPrefix(does, verb) }
	var bind string // the project whose policy it changes
	switch {
	case is("projects add-iam-policy-binding"), is("projects remove-iam-policy-binding"):
		bind = last
	}
	for _, id := range []string{at, bind} {
		if id != "" && !is("services list") && (g.projects[id] == nil || !g.owner(id)) {
			return "", fmt.Errorf("ERROR: you may not change %s", id)
		}
	}
	p := g.projects[at]
	switch {
	case is("config get-value account"):
		return "ada@example.com", nil
	case is("projects describe"):
		of := g.projects[last]
		if of == nil {
			return "", errors.New("ERROR: no such project")
		}
		if strings.Contains(c.flag("format"), "projectNumber") {
			return "4821", nil
		}
		return of.state, nil
	case is("projects create"):
		g.projects[last] = &theirProject{name: "Crewlet", state: "ACTIVE", policy: policy{Etag: "i0"}}
		return "", nil
	case is("projects list"):
		return strings.Join(slices.Sorted(maps.Keys(g.projects)), "\n"), nil
	case is("services list"):
		return strings.Join(p.apis, "\n"), nil
	case is("services enable"):
		p.apis = tidy(append(p.apis, words[2:]...))
		return "", nil
	case is("iam service-accounts list"):
		var all []string
		for email, a := range g.accounts {
			all = append(all, email+"|"+a.about)
		}
		return strings.Join(tidy(all), "\n"), nil
	case is("iam service-accounts describe"):
		if g.accounts[last] == nil {
			return "", errors.New("ERROR: NOT_FOUND")
		}
		return last, nil
	case is("iam service-accounts create"):
		email := last + "@" + at + ".iam.gserviceaccount.com"
		g.make(email, c.flag("description"))
		g.unsure[email] = 0
		return "", nil
	case is("iam service-accounts add-iam-policy-binding"):
		g.accounts[last].policy.give(c.flag("member"), []string{c.flag("role")})
		return "", nil
	case is("iam roles describe"):
		if _, there := g.roles["projects/"+at+"/roles/"+last]; !there {
			return "", errors.New("ERROR: NOT_FOUND")
		}
		return "", nil
	case is("iam roles create"), is("iam roles update"):
		name := "projects/" + at + "/roles/" + last
		g.roles[name] = role{Name: name, Title: c.flag("title"), Permissions: strings.Split(c.flag("permissions"), ",")}
		return "", nil
	case is("iam workload-identity-pools providers describe"):
		if g.trusts == "" {
			return "", errors.New("ERROR: NOT_FOUND")
		}
		return "projects/4821/locations/global/workloadIdentityPools/crewlet/providers/" + last, nil
	case is("iam workload-identity-pools providers "):
		g.trusts, g.jwks = c.flag("issuer-uri")+" "+c.flag("attribute-condition"), strings.TrimSpace(c.Files["jwk-json-path"])
		return "", nil
	case is("iam workload-identity-pools "):
		return "", nil
	case is("projects get-iam-policy"):
		of := g.projects[last].policy
		var all []string
		for _, b := range of.Bindings {
			if title, is := strings.CutPrefix(c.flag("filter"), "bindings.condition.title="); is {
				if b.Condition != nil && strconv.Quote(b.Condition.Title) == title {
					all = append(all, b.Condition.Expression)
				}
			} else if slices.Contains(b.Members, strings.TrimPrefix(c.flag("filter"), "bindings.members:")) {
				all = append(all, b.Role)
			}
		}
		return strings.Join(all, "\n"), nil
	case bind != "":
		var on *condition
		if file, is := c.Files["condition-from-file"]; is {
			on = &condition{}
			for line := range strings.Lines(file) {
				name, value, _ := strings.Cut(strings.TrimSpace(line), ": ")
				switch name {
				case "title":
					on.Title = value
				case "description":
					on.About = value
				case "expression":
					on.Expression, _ = strconv.Unquote(value)
				}
			}
			if on.Title == "" || on.About == "" || on.Expression == "" {
				return "", fmt.Errorf("ERROR: this is no condition: %s", file)
			}
		} else if c.flag("condition") != "None" {
			return "", errors.New("ERROR: adding a binding without a condition to a policy that has some asks which")
		}
		one := binding{Role: c.flag("role"), Members: []string{c.flag("member")}, Condition: on}
		to := &g.projects[bind].policy
		i := slices.IndexFunc(to.Bindings, func(b binding) bool {
			return b.Role == one.Role && slices.Equal(b.Members, one.Members) && (b.Condition == nil) == (on == nil) && (on == nil || *b.Condition == *on)
		})
		switch {
		case is("projects remove") && i < 0:
			return "", errors.New("ERROR: no such binding")
		case is("projects remove"):
			to.Bindings = slices.Delete(to.Bindings, i, i+1)
		case i < 0:
			to.Bindings = append(to.Bindings, one)
		}
		return "", nil
	}
	g.t.Errorf("the script runs gcloud %q", c.Args)
	return "", errors.New("ERROR: unknown")
}

// run has bash run a script with this gcloud, and is what it printed and what it said beside.
func (g *theirs) run(script string) (out, said string, err error) {
	g.t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		g.t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return // the script is done
			}
			failed, says := 0, ""
			c, err := heard(bufio.NewReader(conn))
			if err == nil {
				says, err = g.gcloud(c)
			}
			if err != nil {
				failed, says = 1, err.Error()
			}
			if says != "" {
				says += "\n"
			}
			fmt.Fprintf(conn, "%d\n%s", failed, says)
			conn.Close()
		}
	}()
	bin := g.t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gcloud"), []byte(itsGcloud), 0o700); err != nil {
		g.t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	cmd := exec.CommandContext(g.t.Context(), "bash")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "THEIR_GOOGLE="+port)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	return stdout.String(), stderr.String(), err
}

// connected is the engine with a company whose projects the script set up, with these answers in
// the form as well. Ada is to have Viewer on both projects, and Bob Operator on one, with a role
// beside it.
func connected(t *testing.T, g *theirs, with module.Values) *moduletest.Engine {
	t.Helper()
	engine := unset(t, g, with)
	script, err := engine.Draw("provider")
	if err != nil {
		t.Fatal(err)
	}
	out, said, err := g.run(script.Text)
	if err != nil {
		t.Fatalf("the script fails: %v\n%s%s", err, out, said)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	engine.Given["provider"] = lines[len(lines)-1]
	return engine
}

func unset(t *testing.T, g *theirs, with module.Values) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, withoutProducts(t), Program(), g)
	maps.Copy(engine.Given, module.Values{"identity_project": identity, "projects": []string{shop, lab}, "grant_roles": []string{pubsub, reader},
		"federated": "federated-token", "provisioner": "provisioner-token", "searcher": "searcher-token"})
	maps.Copy(engine.Given, with)
	engine.Agents["ada"] = &moduletest.Agent{Access: module.Access{Level: viewer, Scope: []string{shop, lab}}}
	engine.Agents["bob"] = &moduletest.Agent{Access: module.Access{Level: operator, Scope: []string{shop}, Grants: []module.Grant{{Permission: pubsub}}}}
	return engine
}

// withoutProducts is the module's file without its other products, whose programs have tests of their own.
func withoutProducts(t *testing.T) string {
	t.Helper()
	text, err := os.ReadFile("../module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "module.yaml")
	if err := os.WriteFile(file, regexp.MustCompile(`(?m)^products: .*
`).ReplaceAll(text, nil), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func refusal(t *testing.T, err error, says ...string) {
	t.Helper()
	r, is := errors.AsType[*module.Refused](err)
	if !is {
		t.Errorf("the answer is %v, want a refusal that says %q", err, says)
		return
	}
	for _, one := range says {
		if !strings.Contains(r.Said+" "+r.Remedy+" "+r.URL, one) {
			t.Errorf("the refusal is %+v, want it to say %q", *r, one)
		}
	}
}
