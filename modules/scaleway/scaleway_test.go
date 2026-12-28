package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	org     = "11111111-2222-4333-8444-555555555555"
	shop    = "aaaaaaaa-0000-4000-8000-000000000001"
	backend = "bbbbbbbb-0000-4000-8000-000000000002"
	day     = 24 * time.Hour

	companyAccess = "SCWCOMPANY0000000000"
	companySecret = "cccccccc-0000-4000-8000-000000000003"
)

// theirs is a policy as Scaleway holds it.
type theirs struct {
	policy
	rules []rule
}

type answer struct {
	status int
	body   string
	after  bool // it is done all the same, and only the answer is this
	cut    bool // the line breaks, and there is no answer
}

// scaleway is a stand-in for Scaleway's API with one Organization. It is held to what theirs
// does: a listing comes in pages, a secret key is shown once, and nobody moves a key's end.
type scaleway struct {
	t  *testing.T
	mu sync.Mutex

	sets     []set
	apps     map[string]*application
	policies map[string]*theirs
	keys     map[string]*apiKey
	secrets  map[string]string // the access key of each secret
	rows     map[string][]map[string]any
	buckets  map[string][]string // the names by the project and the region
	answers  map[string]answer   // by the method and the path, in place of its own
	endless  bool

	made  int
	asked []string
}

func newScaleway(t *testing.T) *scaleway {
	s := &scaleway{t: t, apps: map[string]*application{}, policies: map[string]*theirs{}, keys: map[string]*apiKey{}, secrets: map[string]string{},
		rows: map[string][]map[string]any{}, buckets: map[string][]string{}, answers: map[string]answer{}}
	for _, l := range levels {
		for _, name := range l.adds {
			s.sets = append(s.sets, set{Name: name, Scope: inProjects, Categories: []string{"Compute"}})
		}
	}
	for _, name := range append(slices.Clone(everyLevel), "IAMManager", "AuditTrailFullAccess") {
		s.sets = append(s.sets, set{Name: name, Scope: inOrganization, Categories: []string{"Security"}})
	}
	for _, name := range []string{bucketsWrite, "ObjectStorageObjectsRead", "FunctionsFullAccess", "ContainersReadOnly"} {
		s.sets = append(s.sets, set{Name: name, Scope: inProjects})
	}
	s.sets = append(s.sets, set{Name: "ElsewhereReadOnly", Scope: "unknown_scope_type"})
	s.apps["app-company"] = &application{ID: "app-company", Name: "crewlet-provisioner", Organization: org}
	s.keys[companyAccess], s.secrets[companySecret] = &apiKey{Access: companyAccess, Application: "app-company"}, companyAccess
	s.holds(rule{Sets: needed, Organization: org})
	s.rows["/account/v3/projects"] = []map[string]any{{"id": org, "name": "default"}, {"id": shop, "name": "Shop"}, {"id": backend, "name": "Backend"}}
	return s
}

// holds is what the company's key may do.
func (s *scaleway) holds(rules ...rule) {
	s.policies["pol-company"] = &theirs{policy{ID: "pol-company", Name: "provisioner", Application: "app-company"}, rules}
}

func (s *scaleway) say(w http.ResponseWriter, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		s.t.Error(err)
	}
	_, _ = w.Write(b)
}

func no(w http.ResponseWriter, status int, kind, said string) {
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"type":%q,"message":%q}`, kind, said)
}

// page is one page of a listing.
func page[T any](s *scaleway, w http.ResponseWriter, q url.Values, key, size string, rows []T) {
	n, _ := strconv.Atoi(q.Get("page"))
	most, _ := strconv.Atoi(q.Get(size))
	if n < 1 || most < 1 || most > 100 {
		s.t.Errorf("a page %q of %q rows", q.Get("page"), q.Get(size))
		n, most = 1, 100
	}
	if s.endless && len(rows) > 0 {
		s.say(w, map[string]any{key: slices.Repeat(rows[:1], most), "total_count": 1 << 30})
		return
	}
	from := min((n-1)*most, len(rows))
	answer := map[string]any{key: append([]T{}, rows[from:min(from+most, len(rows))]...)}
	if size == "page_size" {
		answer["total_count"] = len(rows)
	}
	s.say(w, answer)
}

// may is whether the key that signed holds one of these sets anywhere.
func (s *scaleway) may(signed string, sets ...string) bool {
	for _, p := range s.policies {
		if p.Application != s.keys[signed].Application {
			continue
		}
		for _, r := range p.rules {
			if slices.ContainsFunc(sets, func(n string) bool {
				return slices.Contains(r.Sets, n) || slices.Contains(r.Sets, "IAMManager") && slices.Contains(needed, n)
			}) {
				return true
			}
		}
	}
	return false
}

type discard struct{ h http.Header }

func (d discard) Header() http.Header         { return d.h }
func (d discard) Write(b []byte) (int, error) { return len(b), nil }
func (d discard) WriteHeader(int)             {}

func (s *scaleway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if region, there := strings.CutPrefix(r.URL.Host, "s3."); there {
		s.stored(w, r, strings.TrimSuffix(region, ".scw.cloud"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Host != "api.scaleway.com" {
		s.t.Errorf("a request to %s", r.URL)
	}
	signed := s.secrets[r.Header.Get("X-Auth-Token")]
	what := r.Method + " " + r.URL.Path
	s.asked = append(s.asked, what)
	if key := s.keys[signed]; key == nil || !key.Ends.IsZero() && !key.Ends.After(time.Now()) {
		no(w, http.StatusUnauthorized, "denied_authentication", "authentication is denied")
		return
	}
	given, instead := s.answers[what]
	switch {
	case !instead:
		s.serve(w, r, signed)
		return
	case given.after:
		s.serve(discard{http.Header{}}, r, signed)
	}
	if given.cut {
		panic(http.ErrAbortHandler)
	}
	w.WriteHeader(given.status)
	fmt.Fprint(w, given.body)
}

// stored answers as Object Storage does: in XML, and for the one project that the signing key
// names after its @. The signature itself is the engine's, and held to AWS's own by its tests.
func (s *scaleway) stored(w http.ResponseWriter, r *http.Request, region string) {
	w.Header().Set("Content-Type", "application/xml")
	signed, _, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential="), ",")
	of := strings.Split(signed, "/")
	access, project, _ := strings.Cut(of[0], "@")
	if len(of) != 5 || of[2] != region || of[3] != "s3" || access != companyAccess || r.Method != http.MethodGet || r.URL.Path != "/" || r.URL.RawQuery != "" {
		s.t.Errorf("%s %s is signed with %s", r.Method, r.URL, signed)
	}
	if given, instead := s.answers["GET s3 "+project+" "+region]; instead {
		w.WriteHeader(given.status)
		fmt.Fprint(w, given.body)
		return
	}
	if !s.may(access, "ObjectStorageBucketsRead") {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
		return
	}
	fmt.Fprintf(w, `<?xml version="1.0"?><ListAllMyBucketsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Owner><ID>%s:%s</ID></Owner><Buckets>`, project, project)
	for _, name := range s.buckets[project+" "+region] {
		fmt.Fprintf(w, `<Bucket><Name>%s</Name><CreationDate>2026-10-01T09:00:00.000Z</CreationDate></Bucket>`, name)
	}
	fmt.Fprint(w, `</Buckets></ListAllMyBucketsResult>`)
}

// behind is the set that each product's listing needs.
var behind = map[string]string{"instance": "InstancesReadOnly", "k8s": "KubernetesReadOnly", "lb": "LoadBalancersReadOnly", "rdb": "RelationalDatabasesReadOnly",
	"redis": "RedisReadOnly", "domain": "DomainsDNSReadOnly", "containers": "ContainersReadOnly", "functions": "FunctionsReadOnly", "account": "ProjectReadOnly"}

func (s *scaleway) serve(w http.ResponseWriter, r *http.Request, signed string) {
	q := r.URL.Query()
	path, ours := strings.CutPrefix(r.URL.Path, iam)
	part := strings.Split(strings.Trim(path, "/"), "/")
	if !ours {
		set := behind[part[0]]
		in := q.Get("organization_id") + q.Get("organization")
		switch {
		case r.Method != http.MethodGet || set == "":
			s.t.Errorf("Scaleway has no %s %s", r.Method, r.URL.Path)
		case in != org && part[len(part)-1] != "records":
			s.t.Errorf("%s is asked for of the Organization %q", r.URL.Path, in)
		case !s.may(signed, set):
			no(w, http.StatusForbidden, "permissions_denied", "insufficient permissions")
			return
		}
		s.product(w, q, path, part)
		return
	}
	need := map[string]string{"applications": "IAMApplicationManager", "api-keys": "IAMApplicationManager", "policies": "IAMPolicyManager", "rules": "IAMPolicyManager", "permission-sets": "IAMPolicyManager"}[part[0]]
	if !s.may(signed, need) {
		no(w, http.StatusForbidden, "permissions_denied", "insufficient permissions")
		return
	}
	id := ""
	if len(part) == 2 {
		id = part[1]
	}
	var sent map[string]any
	if r.Method != http.MethodGet && r.Method != http.MethodDelete {
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			s.t.Errorf("%s %s is no JSON: %v", r.Method, path, err)
		}
	}
	text := func(name string) string { v, _ := sent[name].(string); return v }
	s.made++
	now := time.Now().UTC().Truncate(time.Second)
	switch what := r.Method + " " + part[0]; {
	case what == "GET permission-sets":
		page(s, w, q, "permission_sets", "page_size", s.sets)
	case what == "GET applications" && id == "":
		page(s, w, q, "applications", "page_size", sorted(s.apps))
	case what == "GET applications" && s.apps[id] != nil:
		s.say(w, s.apps[id])
	case what == "POST applications":
		if text("organization_id") != org || len(text("name")) > 64 {
			s.t.Errorf("an application is made as %v", sent)
		}
		app := &application{ID: "app-" + strconv.Itoa(s.made), Name: text("name"), Description: text("description"), Organization: org, Made: now}
		s.apps[app.ID] = app
		s.say(w, app)
	case what == "DELETE applications" && s.apps[id] != nil:
		delete(s.apps, id)
		for access, k := range s.keys {
			if k.Application == id {
				delete(s.keys, access)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	case what == "GET policies":
		var of []policy
		for _, p := range sorted(s.policies) {
			if in := q.Get("application_ids"); in == "" || in == p.Application {
				of = append(of, p.policy)
			}
		}
		page(s, w, q, "policies", "page_size", of)
	case what == "POST policies":
		if text("organization_id") != org || s.apps[text("application_id")] == nil {
			s.t.Errorf("a policy is made as %v", sent)
		}
		p := &theirs{policy{ID: "pol-" + strconv.Itoa(s.made), Name: text("name"), Application: text("application_id"), Made: now}, s.written(sent["rules"])}
		s.policies[p.ID] = p
		s.say(w, p.policy)
	case what == "DELETE policies" && s.policies[id] != nil:
		delete(s.policies, id)
		w.WriteHeader(http.StatusNoContent)
	case what == "GET rules" && s.policies[q.Get("policy_id")] != nil:
		page(s, w, q, "rules", "page_size", s.policies[q.Get("policy_id")].rules)
	case what == "PUT rules" && s.policies[text("policy_id")] != nil:
		s.policies[text("policy_id")].rules = s.written(sent["rules"])
		s.say(w, map[string]any{"rules": s.policies[text("policy_id")].rules})
	case what == "GET api-keys" && id == "":
		var of []apiKey
		for _, k := range sorted(s.keys) {
			if in := q.Get("bearer_id"); in == "" || in == k.Application && q.Get("bearer_type") == "application" {
				of = append(of, *k)
			}
		}
		page(s, w, q, "api_keys", "page_size", of)
	case what == "GET api-keys" && s.keys[id] != nil:
		s.say(w, s.keys[id])
	case what == "POST api-keys":
		ends, err := time.Parse(time.RFC3339, text("expires_at"))
		if err != nil || s.apps[text("application_id")] == nil {
			s.t.Errorf("a key is made as %v", sent)
		}
		k := &apiKey{Access: fmt.Sprintf("SCWAGENT%012d", s.made), Application: text("application_id"), Description: text("description"),
			Project: text("default_project_id"), Made: now, Ends: ends}
		secret := fmt.Sprintf("dddddddd-0000-4000-8000-%012d", s.made)
		s.keys[k.Access], s.secrets[secret] = k, k.Access
		s.say(w, struct {
			apiKey
			Secret string `json:"secret_key"`
		}{*k, secret})
	case what == "PATCH api-keys" && s.keys[id] != nil:
		if len(sent) != 1 {
			s.t.Errorf("a key is changed as %v", sent)
		}
		s.keys[id].Project = text("default_project_id")
		s.say(w, s.keys[id])
	case what == "DELETE api-keys" && s.keys[id] != nil:
		delete(s.keys, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		no(w, http.StatusNotFound, "not_found", "resource is not found")
	}
}

// product is a page of what the Organization has of one.
func (s *scaleway) product(w http.ResponseWriter, q url.Values, path string, part []string) {
	rows, there := s.rows[path]
	if !there && !slices.Contains([]string{"account", "domain"}, part[0]) {
		no(w, http.StatusNotFound, "not_found", "resource is not found") // not served there
		return
	}
	if kind := q.Get("type"); kind != "" {
		rows = slices.DeleteFunc(slices.Clone(rows), func(r map[string]any) bool { return r["type"] != kind })
	}
	size, key := "page_size", strings.ReplaceAll(part[len(part)-1], "-", "_")
	if part[0] == "instance" {
		size = "per_page"
	}
	page(s, w, q, key, size, rows)
}

// written is the rules that a request writes, held to what theirs takes.
func (s *scaleway) written(sent any) []rule {
	b, _ := json.Marshal(sent)
	var rules []rule
	if err := json.Unmarshal(b, &rules); err != nil || len(rules) == 0 {
		s.t.Errorf("rules are written as %s: %v", b, err)
	}
	for _, r := range rules {
		where := inProjects
		if r.Organization != "" {
			where = inOrganization
		}
		if len(r.Sets) == 0 || (r.Organization == "") == (len(r.Projects) == 0) || r.Condition != "" {
			s.t.Errorf("a rule is written as %+v", r)
		}
		for _, name := range r.Sets {
			if !slices.ContainsFunc(s.sets, func(o set) bool { return o.Name == name && o.Scope == where }) {
				s.t.Errorf("%s is given in the %s", name, where)
			}
		}
	}
	return rules
}

func sorted[T any](of map[string]T) []T {
	var keys []string
	for k := range of {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []T
	for _, k := range keys {
		out = append(out, of[k])
	}
	return out
}

// did are the requests since the last call of it that changed something, without the ids.
func (s *scaleway) did() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var of []string
	for _, a := range s.asked {
		if method, path, _ := strings.Cut(a, " "); method != http.MethodGet {
			of = append(of, method+" "+strings.Split(strings.TrimPrefix(path, iam+"/"), "/")[0])
		}
	}
	s.asked = nil
	return of
}

// desk is a company with a connection to s and two agents.
type desk struct {
	*moduletest.Engine
	t *testing.T
	s *scaleway
}

func newDesk(t *testing.T) *desk {
	t.Helper()
	s := newScaleway(t)
	d := &desk{Engine: moduletest.New(t, "module.yaml", program, s), t: t, s: s}
	d.Given["organization_id"], d.Given["access_key"], d.Given["secret_key"] = org, companyAccess, companySecret
	d.Agents["ada"], d.Agents["bob"] = &moduletest.Agent{Given: module.Values{}}, &moduletest.Agent{Given: module.Values{}}
	return d
}

func at(level string, projects ...string) module.Access {
	return module.Access{Level: level, Scope: projects}
}

func (d *desk) wants(agent string, on bool, access module.Access) {
	d.Agents[agent].Off, d.Agents[agent].Access = !on, access
}

func (d *desk) has(agent string) module.Account {
	d.t.Helper()
	all, err := d.Accounts()
	if err != nil {
		d.t.Fatal(err)
	}
	return all[agent]
}

func (d *desk) does(agent, change string) {
	d.t.Helper()
	if _, err := d.Change(agent, change); err != nil {
		d.t.Fatalf("%s: %v", change, err)
	}
}

func (d *desk) created(agent string, access module.Access) module.Account {
	d.t.Helper()
	d.wants(agent, true, access)
	d.does(agent, "create")
	return d.has(agent)
}

// signs is the key that an agent's kept secret is the other half of.
func (d *desk) signs(agent string) *apiKey {
	return d.s.keys[d.s.secrets[d.Agents[agent].Given.Text("secret_key")]]
}

func refusedWith(t *testing.T, err error, want string) {
	t.Helper()
	var r *module.Refused
	if !errors.As(err, &r) || !strings.Contains(r.Said+" "+r.Remedy, want) {
		t.Errorf("it comes to %v, want a refusal with %q", err, want)
	}
}

// TestTheFileNamesWhatTheProgramNeeds: a set that the program looks for and the steps don't
// name would leave a key short that was made just as they say.
func TestTheFileNamesWhatTheProgramNeeds(t *testing.T) {
	text, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	names := slices.Clone(needed)
	for _, p := range forAtlas {
		names = append(names, p.set)
		if !strings.Contains(string(text), "needs: "+p.set) && !strings.Contains(string(text), `needs: "`+p.set) {
			t.Errorf("no part of the atlas needs %s", p.set)
		}
	}
	for _, name := range names {
		if !strings.Contains(string(text), "**"+name+"**") {
			t.Errorf("no step names %s", name)
		}
	}
	last := 0
	for _, l := range levels {
		at := strings.Index(string(text), "- value: "+l.value+"\n        label: "+l.label+"\n")
		if at <= last {
			t.Errorf("the level %s is not where the program has it", l.value)
		}
		last = at
	}
	if n := strings.Count(string(text), "      - value: "); n != len(levels) {
		t.Errorf("the file has %d levels, and the program %d", n, len(levels))
	}
}
