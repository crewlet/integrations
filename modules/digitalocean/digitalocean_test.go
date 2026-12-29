package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const teamID = "11111111-2222-4333-8444-555555555555"

// token is one that a person made: who, in which team, and with which scopes.
type token struct {
	who, status, team string
	scopes            []string
}

// ocean is a stand-in for DigitalOcean's API. It knows of each request the scope behind it,
// and does nothing that it is asked to do.
type ocean struct {
	t       *testing.T
	mu      sync.Mutex
	tokens  map[string]*token
	rows    map[string][]any // each listing's, by its path
	answers map[string]int   // a request answered with this status in place of its own
	endless bool
	asked   []string // each request, and who signed it
	most    int      // side by side for one token
	now     map[string]int
}

func having(sets ...[]proof) []string {
	scopes := []string{"account:read"}
	for _, set := range sets {
		for _, p := range set {
			scopes = append(scopes, p.scope)
		}
	}
	return scopes
}

// The tokens have the shape of real ones, and are put together here so that nothing takes them
// for such.
var (
	adaToken   = "dop_v1_" + strings.Repeat("a", 64)
	bobToken   = "dop_v1_" + strings.Repeat("b", 64)
	atlasToken = "dop_v1_" + strings.Repeat("c", 64)
)

func newOcean(t *testing.T) *ocean {
	return &ocean{t: t, rows: map[string][]any{}, answers: map[string]int{}, now: map[string]int{}, tokens: map[string]*token{
		adaToken: {who: "Ana Torres", team: "Example Team", scopes: having(readProofs)},
		bobToken: {who: "Ana Torres", team: "Example Team", scopes: having(readProofs, writeProofs)},
		atlasToken: {who: "Ana Torres", team: "Example Team", scopes: []string{"account:read", "droplet:read", "kubernetes:read", "database:read",
			"load_balancer:read", "domain:read", "app:read", "project:read"}},
	}}
}

// behind is the scope a request needs.
func behind(method, path string) string {
	for _, p := range slices.Concat(readProofs, writeProofs, administerProofs, neverProofs) {
		if at, _, _ := strings.Cut(p.path, "?"); (p.method == method || p.method == "" && method == http.MethodGet) && at == path {
			return p.scope
		}
	}
	switch {
	case path == "/v2/account":
		return "account:read"
	case strings.HasPrefix(path, "/v2/domains/"):
		return "domain:read"
	case strings.HasPrefix(path, "/v2/projects/"):
		return "project:read"
	}
	return ""
}

func (o *ocean) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	signed := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	body, _ := io.ReadAll(r.Body)
	o.mu.Lock()
	o.now[signed]++
	o.most = max(o.most, o.now[signed])
	path := strings.TrimPrefix(r.URL.Path, "/")
	path = "/" + path
	what := r.Method + " " + path
	o.asked = append(o.asked, what+" "+signed)
	of, status := o.tokens[signed], o.answers[what]
	o.mu.Unlock()
	defer func() { o.mu.Lock(); o.now[signed]--; o.mu.Unlock() }()
	w.Header().Set("Content-Type", "application/json")
	say := func(status int, format string, args ...any) { w.WriteHeader(status); fmt.Fprintf(w, format, args...) }
	scope := behind(r.Method, path)
	switch {
	case r.URL.Host != "api.digitalocean.com" || scope == "":
		o.t.Errorf("a request to %s %s", r.Method, r.URL)
		say(http.StatusTeapot, `{}`)
	case status != 0:
		say(status, `{"id":"instead","message":"Instead."}`)
	case of == nil:
		say(http.StatusUnauthorized, `{"id":"Unauthorized","message":"Unable to authenticate you"}`)
	case !slices.Contains(of.scopes, scope):
		say(http.StatusForbidden, `{"id":"Forbidden","message":"You are not authorized to perform this operation"}`)
	case path == "/v2/account":
		b, _ := json.Marshal(map[string]any{"account": map[string]any{"name": of.who, "email": "ana@example.com", "uuid": "user-1", "status": of.status,
			"team": map[string]string{"name": of.team, "uuid": teamID}}})
		say(200, "%s", b)
	case r.Method != http.MethodGet && json.Valid(body) && len(body) > 0:
		say(http.StatusUnprocessableEntity, `{"id":"unprocessable_entity","message":"Name can't be blank"}`)
	case r.Method != http.MethodGet && len(body) > 0:
		say(http.StatusBadRequest, `{"id":"bad_request","message":"error parsing request body"}`)
	case r.Method != http.MethodGet, strings.Contains(path, nobodys):
		say(http.StatusNotFound, `{"id":"not_found","message":"The resource you were accessing could not be found."}`)
	default:
		o.list(w, r, path)
	}
}

// list is one page of what is at path.
func (o *ocean) list(w http.ResponseWriter, r *http.Request, path string) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("per_page"))
	if most := map[string]int{"/v2/apps": 20}[path]; size > 100 || most > 0 && size > most {
		o.t.Errorf("a page of %d rows of %s", size, path)
	}
	page, size = max(page, 1), max(size, 1)
	at := path
	if kind := q.Get("type"); kind != "" {
		at += " " + kind
	}
	rows := o.rows[at]
	from := min((page-1)*size, len(rows))
	to := min(from+size, len(rows))
	key := path[strings.LastIndex(path, "/")+1:]
	switch {
	case key == "clusters":
		key = "kubernetes_clusters"
	case key == "records":
		key = "domain_records"
	}
	links := map[string]any{}
	if to < len(rows) || o.endless {
		links["pages"] = map[string]string{"next": "https://api.digitalocean.com" + path + "?page=" + strconv.Itoa(page+1)}
	}
	b, err := json.Marshal(map[string]any{key: append([]any{}, rows[from:to]...), "links": links, "meta": map[string]int{"total": len(rows)}})
	if err != nil {
		o.t.Error(err)
	}
	w.Write(b)
}

// connected is the engine with a connection to o: Ada who may read, Bob who may operate, and
// a token for the atlas.
func connected(t *testing.T, o *ocean) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, "module.yaml", program, o)
	engine.Given["team"] = "Example Team"
	engine.Given["atlas_token"] = atlasToken
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": adaToken}, Access: module.Access{Level: "read"}}
	engine.Agents["bob"] = &moduletest.Agent{Given: module.Values{"token": bobToken}, Access: module.Access{Level: "operate"}}
	return engine
}

// TestEachAgentIsReadWithItsOwnToken: who made it, and the level its scopes are.
func TestEachAgentIsReadWithItsOwnToken(t *testing.T) {
	for level, scopes := range map[string][]string{
		"read":       having(readProofs),
		"operate":    having(readProofs, writeProofs),
		"administer": having(readProofs, writeProofs, administerProofs),
	} {
		o := newOcean(t)
		o.tokens[adaToken].scopes = scopes
		seen, err := connected(t, o).Accounts()
		if err != nil {
			t.Fatal(err)
		}
		if a := seen["ada"]; !a.There || !a.On || a.ID != "user-1" || a.Name != "Ana Torres in Example Team" || a.Level != level || a.Credential != module.Good {
			t.Errorf("a token with the scopes of %s is read as %+v (%+v)", level, a, a.Refused)
		}
		if b := seen["bob"]; b.Level != "operate" || b.ID != "user-1" {
			t.Errorf("beside it, Bob's is read as %+v", b)
		}
		if o.most > abreast {
			t.Errorf("%d requests of one token went out at once", o.most)
		}
	}
}

// TestATokenNoAgentMayWorkWithIsRefused, saying which scope is wrong. The other agent is read
// all the same.
func TestATokenNoAgentMayWorkWithIsRefused(t *testing.T) {
	without := func(scope string, sets ...[]proof) []string {
		return slices.DeleteFunc(having(sets...), func(s string) bool { return s == scope })
	}
	for name, c := range map[string]struct {
		change func(*token)
		wants  string
		said   string
	}{
		"another team's":       {func(k *token) { k.team = "Side Project" }, "read", "This token was made in Side Project, and Crewlet is connected to Example Team."},
		"no team's":            {func(k *token) { k.team = "" }, "read", "This token was made in no team, and Crewlet is connected to Example Team."},
		"of a locked account":  {func(k *token) { k.status = "locked" }, "read", "DigitalOcean has locked the account of Ana Torres in Example Team."},
		"says not whose":       {func(k *token) { k.scopes = without("account:read", readProofs) }, "read", "This token lacks account:read, which says whose it is."},
		"lacks a read":         {func(k *token) { k.scopes = without("vpc:read", readProofs) }, "read", "This token lacks vpc:read, which Read needs."},
		"lacks a write":        {func(k *token) { k.scopes = without("app:update", readProofs, writeProofs) }, "operate", "This token lacks app:update, which Operate needs."},
		"has one write":        {func(k *token) { k.scopes = append(having(readProofs), "droplet:delete") }, "read", "This token can delete Droplets (droplet:delete), which Read can't."},
		"opens, and no write":  {func(k *token) { k.scopes = append(having(readProofs), "app:access_console") }, "read", "This token can open consoles on apps (app:access_console), which Read can't."},
		"opens some":           {func(k *token) { k.scopes = append(having(readProofs, writeProofs), "app:access_console") }, "operate", "This token can open consoles on apps (app:access_console), which only Administer can."},
		"opens too little":     {func(k *token) { k.scopes = without("app:access_console", readProofs, writeProofs, administerProofs) }, "administer", "This token lacks app:access_console, which Administer needs."},
		"has full access":      {func(k *token) { k.scopes = having(readProofs, writeProofs, administerProofs, neverProofs) }, "administer", "This token can read billing"},
		"may add an SSH key":   {func(k *token) { k.scopes = append(having(readProofs, writeProofs), "ssh_key:create") }, "operate", "This token can add SSH keys that open Droplets made later (ssh_key:create). No agent may."},
		"reads stored secrets": {func(k *token) { k.scopes = append(having(readProofs), "security:read") }, "read", "This token can read the team's stored secrets (security:read). No agent may."},
	} {
		o := newOcean(t)
		c.change(o.tokens[adaToken])
		engine := connected(t, o)
		engine.Agents["ada"].Level = c.wants
		seen, err := engine.Accounts()
		if err != nil {
			t.Fatal(err)
		}
		a := seen["ada"]
		if a.Refused == nil || !strings.HasPrefix(a.Refused.Said, c.said) || a.Refused.Remedy == "" || a.Refused.URL != newToken || a.Level != "" {
			t.Errorf("one that is or %s: %+v, %+v, want %q", name, a, a.Refused, c.said)
		}
		if !seen["bob"].There {
			t.Errorf("one that is or %s: Bob is not read: %+v", name, seen["bob"])
		}
	}
}

// TestTheTeamIsNamedByItsNameOrItsID, since two teams can have one name.
func TestTheTeamIsNamedByItsNameOrItsID(t *testing.T) {
	for named, is := range map[string]bool{"Example Team": true, " Example Team ": true, teamID: true, strings.ToUpper(teamID): true, "example team": false, "Example": false} {
		engine := connected(t, newOcean(t))
		engine.Given["team"] = named
		seen, err := engine.Accounts()
		if err != nil || seen["ada"].There != is {
			t.Errorf("a team called %q: %+v, %v", named, seen["ada"], err)
		}
	}
	if (team{}).is(" ") {
		t.Error("a token of no team is one of a team that nobody named")
	}
}

// TestADeadTokenIsNoAccount: the engine asks for another. One that DigitalOcean does not
// answer for is no dead one, and a change it made is no proof.
func TestADeadTokenIsNoAccount(t *testing.T) {
	o := newOcean(t)
	delete(o.tokens, adaToken)
	seen, err := connected(t, o).Accounts()
	if a := seen["ada"]; err != nil || a.There || a.Refused != nil || a.Failed != "" {
		t.Errorf("one that ended: %+v, %v", a, err)
	}
	for what, c := range map[string]struct {
		status int
		failed string
	}{
		"GET /v2/tags":  {http.StatusUnauthorized, ""}, // it ended meanwhile
		"GET /v2/vpcs":  {http.StatusBadGateway, "answered 502 to the request that shows whether the token has vpc:read"},
		"POST /v2/tags": {http.StatusCreated, "DigitalOcean did POST /v2/tags"},
		"GET /v2/sizes": {http.StatusFound, "answered 302 to the request that shows whether the token has sizes:read"},
	} {
		o := newOcean(t)
		o.answers[what] = c.status
		seen, err := connected(t, o).Accounts()
		if a := seen["ada"]; err != nil || a.There || a.Refused != nil || (c.failed == "") != (a.Failed == "") || !strings.Contains(a.Failed, c.failed) {
			t.Errorf("%s answered with %d: %+v, %v", what, c.status, a, err)
		}
	}
}

// TestTheAtlassTokenChangesNothing, and is proven once for a read of the whole team.
func TestTheAtlassTokenChangesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := newOcean(t)
		engine := connected(t, o)
		got, err := engine.Company(false)
		if err != nil || len(got.Found) > 0 || len(got.Facts) != 2 || got.Facts[0].Value != "Example Team" || got.Facts[1].Value != teamID {
			t.Fatalf("the look says %+v, %v", got, err)
		}
		before := len(o.asked)
		if _, err := engine.Atlas("droplets"); err != nil || len(o.asked) != before+1 {
			t.Errorf("a part asked %q, %v", o.asked[before:], err)
		}
		time.Sleep(time.Hour)
		if _, err := engine.Atlas("droplets"); err != nil || len(o.asked) < before+20 {
			t.Errorf("an hour later it isn't proven again: %q, %v", o.asked[before:], err)
		}
	})

	for name, c := range map[string]struct {
		change func(*ocean)
		said   string
	}{
		"one that writes": {func(o *ocean) {
			o.tokens[atlasToken].scopes = append(o.tokens[atlasToken].scopes, "domain:update")
		}, "The atlas's token can change DNS records (domain:update)."},
		"one that opens": {func(o *ocean) {
			o.tokens[atlasToken].scopes = append(o.tokens[atlasToken].scopes, "database:view_credentials")
		}, "The atlas's token can read database passwords (database:view_credentials)."},
		"one with billing": {func(o *ocean) {
			o.tokens[atlasToken].scopes = append(o.tokens[atlasToken].scopes, "billing:read")
		}, "The atlas's token can read billing"},
		"another team's":     {func(o *ocean) { o.tokens[atlasToken].team = "Side Project" }, "This token was made in Side Project"},
		"one that ended":     {func(o *ocean) { delete(o.tokens, atlasToken) }, "DigitalOcean did not accept the atlas's token."},
		"one that ended now": {func(o *ocean) { o.answers["GET /v2/registry"] = http.StatusUnauthorized }, "DigitalOcean did not accept the atlas's token."},
	} {
		o := newOcean(t)
		c.change(o)
		engine := connected(t, o)
		got, err := engine.Company(false)
		if err != nil || len(got.Found) != 1 || got.Found[0].Kind != module.GrantShort || !strings.HasPrefix(got.Found[0].Said, c.said) || got.Found[0].About != "atlas_token" || got.Found[0].Remedy == "" || strings.Contains(got.Found[0].Remedy, "README") {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
		if entries, err := engine.Atlas("droplets"); err == nil || !strings.Contains(err.Error(), strings.TrimSuffix(c.said, ".")) {
			t.Errorf("%s: the atlas reads with it: %+v, %v", name, entries, err)
		}
	}

	engine := connected(t, newOcean(t))
	delete(engine.Given, "atlas_token")
	if got, err := engine.Company(false); err != nil || len(got.Found)+len(got.Facts) > 0 {
		t.Errorf("without one there is something to say: %+v, %v", got, err)
	}
	if _, err := engine.Atlas("team"); err == nil {
		t.Error("without one the atlas reads the team")
	}
}

// file is what of module.yaml the program has a list of its own of.
type file struct {
	Program struct {
		Reads []map[string]string
	}
	Company struct {
		Settings map[string]struct{ Hint, More string }
	}
	Agent struct {
		Access struct {
			Levels []struct {
				Value, Label string
				Permissions  []string
			}
			Never []string
		}
	}
	Atlas struct {
		Parts map[string]struct{ Needs string }
	}
}

// TestTheFileAndTheProgramAskForTheSame: a request that is not in the file to the letter is
// not sent, and a scope that the program looks for and the form doesn't name would refuse a
// token made just as it says.
func TestTheFileAndTheProgramAskForTheSame(t *testing.T) {
	text, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var f file
	if err := yaml.Unmarshal(text, &f); err != nil {
		t.Fatal(err)
	}
	var listed, sent []string
	for _, r := range f.Program.Reads {
		for method, at := range r {
			if method != "body" {
				listed = append(listed, strings.ToUpper(method)+" "+at+" "+r["body"])
			}
		}
	}
	for _, p := range slices.Concat(readProofs, writeProofs, administerProofs, neverProofs) {
		if p.method != "" {
			sent = append(sent, p.method+" "+base+p.path+" "+p.body)
		}
	}
	slices.Sort(listed)
	slices.Sort(sent)
	if !slices.Equal(listed, sent) {
		t.Errorf("the file lists\n%s\nand the program sends\n%s", strings.Join(listed, "\n"), strings.Join(sent, "\n"))
	}

	of := map[string]string{} // whose each scope is
	for _, l := range f.Agent.Access.Levels {
		if shown[l.Value] != l.Label {
			t.Errorf("the level %s is %q in the file, and %q in the program", l.Value, l.Label, shown[l.Value])
		}
		for _, s := range l.Permissions {
			of[s] = l.Value
		}
	}
	for _, s := range f.Agent.Access.Never {
		if of[s] != "" {
			t.Errorf("%s is what a level gives, and what no agent may have", s)
		}
		of[s] = "never"
	}
	for whose, set := range map[string][]proof{read: readProofs, operate: writeProofs, administer: administerProofs, "never": neverProofs} {
		for _, p := range set {
			if of[p.scope] != whose {
				t.Errorf("the program looks for %s as %s, and the file has it as %q", p.scope, whose, of[p.scope])
			}
		}
	}
	if of["account:read"] != read {
		t.Error("the file does not name account:read")
	}

	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	var needs []string
	for name, p := range f.Atlas.Parts {
		scope, _, _ := strings.Cut(p.Needs, ",")
		needs = append(needs, scope)
		if !strings.Contains(string(readme), "| `"+scope+"` |") {
			t.Errorf("the README's scopes for the atlas lack %s, which the part %s needs", scope, name)
		}
	}
	// WHOEVER MAKES THE TOKEN HAS THE FORM BEFORE THEM, and no README.
	var ticks []string
	form := f.Company.Settings["atlas_token"]
	for _, bold := range regexp.MustCompile(`\*\*([a-z_]+:[a-z_]+)\*\*`).FindAllStringSubmatch(form.More, -1) {
		ticks = append(ticks, bold[1])
	}
	slices.Sort(needs)
	slices.Sort(ticks)
	if !slices.Equal(ticks, needs) || !strings.Contains(form.Hint, "**More**") {
		t.Errorf("the form has %q and %q, want the scopes %q", form.Hint, form.More, needs)
	}
}
