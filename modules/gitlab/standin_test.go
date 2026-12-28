package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const hooksAddress = "https://crewlet.example.com/webhooks/gitlab"

type row = map[string]any

// accountThere is a user at the stand-in.
type accountThere struct {
	ID       int64
	Username string
	State    string
	Service  bool
	Tokens   []tokenThere
}

type tokenThere struct {
	ID     int64
	Name   string
	Scopes []string
}

// gitlab is a stand-in for the API of one GitLab, with the group acme in it. It refuses
// what GitLab refuses, and keeps what is written.
type gitlab struct {
	t  *testing.T
	mu sync.Mutex

	token    row // what the company's token says of itself, and nil for a GitLab that says nothing
	admin    bool
	plan     string // of the namespace
	users    []*accountThere
	members  map[string]map[int64]row // by the place: "" is the group, or a project's path
	projects []row
	roles    []row // those that the group made
	hooks    map[string][]row
	logs     map[string][]row // what a webhook could not deliver, by its id, the newest first
	engine   int              // what the engine answers to an event that is sent again, and 0 for nothing
	resent   []string         // the events sent again
	unsigned bool             // a GitLab before 19.1, which takes a key and signs nothing
	dead     bool             // new tokens don't work
	noValue  bool             // a new token comes without its value
	deny     map[string]int   // a status, by the beginning of "METHOD path"
	lists    map[string][]row // the rows of a listing, by its path
	made     int64
	asked    []string
	wrote    []string          // those that are no GET
	bodies   map[string]string // the last body written to each
}

func newGitLab(t *testing.T) *gitlab {
	return &gitlab{
		t: t, token: row{"scopes": []string{"api"}, "expires_at": "2027-06-01"},
		users:   []*accountThere{{ID: 1, Username: "ana", State: "active"}},
		members: map[string]map[int64]row{"": {1: {"id": 1, "access_level": 50}}, "acme/shop": {}, "acme/web/site": {}},
		projects: []row{
			{"id": 11, "name": "Shop", "path_with_namespace": "acme/shop", "default_branch": "main", "visibility": "private"},
			{"id": 12, "name": "Site", "path_with_namespace": "acme/web/site", "default_branch": "main", "visibility": "public"},
		},
		hooks: map[string][]row{}, logs: map[string][]row{}, engine: http.StatusOK, deny: map[string]int{}, lists: map[string][]row{}, bodies: map[string]string{}, made: 100,
	}
}

func (g *gitlab) next() int64 { g.made++; return g.made }

func say(w io.Writer, v any) { _ = json.NewEncoder(w).Encode(v) }

func (g *gitlab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	path, isAPI := strings.CutPrefix(r.URL.EscapedPath(), "/api/v4")
	what := r.Method + " " + path
	g.asked = append(g.asked, what)
	if r.Method != http.MethodGet {
		g.wrote = append(g.wrote, what)
		g.bodies[what] = string(body)
	}
	w.Header().Set("Content-Type", "application/json")
	no := func(status int, said any) {
		w.WriteHeader(status)
		say(w, row{"message": said})
	}
	if !isAPI || r.URL.Scheme+"://"+r.URL.Host != "https://gitlab.example.com" || r.Header.Get("Authorization") != "" {
		g.t.Errorf("it asked %s with %v", r.URL, r.Header)
	}
	who := g.whose(r.Header.Get("PRIVATE-TOKEN"))
	if who == nil {
		no(http.StatusUnauthorized, "401 Unauthorized")
		return
	}
	for begins, status := range g.deny {
		if strings.HasPrefix(what, begins) {
			no(status, fmt.Sprintf("%d %s", status, http.StatusText(status)))
			return
		}
	}
	if path == "/user" {
		say(w, g.row(who, who.ID == 1 && g.admin))
		return
	}
	if who.ID != 1 {
		g.t.Errorf("as an agent it asked %s", what)
	}
	if rows, ok := g.lists[path]; ok {
		g.page(w, r, rows)
		return
	}
	var parts []string
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		plain, _ := url.PathUnescape(part)
		parts = append(parts, plain)
	}
	sent := row{}
	_ = json.Unmarshal(body, &sent)
	g.answers(w, r, parts, sent, no)
}

// whose is the account that a token is of, and nil for one that is not good.
func (g *gitlab) whose(token string) *accountThere {
	if token == "company-token" {
		return g.users[0]
	}
	for _, u := range g.users {
		for _, t := range u.Tokens {
			if token == "value-of-"+number(t.ID) && u.State == "active" && !g.dead {
				return u
			}
		}
	}
	return nil
}

func (g *gitlab) row(u *accountThere, admin bool) row {
	r := row{"id": u.ID, "username": u.Username, "state": u.State, "bot": u.Service}
	if admin {
		r["is_admin"] = true
	}
	return r
}

func (g *gitlab) page(w io.Writer, r *http.Request, rows []row) {
	size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = max(page, 1)
	if size < 1 || size > 100 {
		g.t.Errorf("%s asks for %d rows", r.URL, size)
	}
	from := min((page-1)*size, len(rows))
	say(w, append([]row{}, rows[from:min(from+size, len(rows))]...))
}

func (g *gitlab) answers(w http.ResponseWriter, r *http.Request, path []string, sent row, no func(int, any)) {
	missing := func() { no(http.StatusNotFound, "404 Not Found") }
	switch path[0] {
	case "personal_access_tokens":
		switch {
		case len(path) == 2 && path[1] == "self":
			if g.token == nil {
				missing()
				return
			}
			say(w, g.token)
		case !g.admin:
			no(http.StatusForbidden, "403 Forbidden")
		case len(path) == 1:
			g.tokensOf(w, r, r.URL.Query().Get("user_id"), nil, sent, no)
		default:
			for _, u := range g.users {
				u.Tokens = slices.DeleteFunc(u.Tokens, func(t tokenThere) bool { return number(t.ID) == path[1] })
			}
			w.WriteHeader(http.StatusNoContent)
		}
	case "namespaces":
		say(w, row{"id": 1, "plan": g.plan})
	case "member_roles":
		missing()
	case "users":
		g.user(w, r, path[1:], sent, no)
	case "service_accounts":
		if !g.admin {
			no(http.StatusForbidden, "403 Forbidden")
			return
		}
		g.serviceAccounts(w, r, path[1:], sent, no)
	case "groups":
		switch {
		case path[1] != "1" && path[1] != "acme":
			missing()
		case len(path) == 2:
			say(w, row{"id": 1, "name": "Acme", "full_path": "acme"})
		case path[2] == "service_accounts":
			g.serviceAccounts(w, r, path[3:], sent, no)
		case path[2] == "member_roles":
			if g.roles == nil {
				missing()
				return
			}
			g.page(w, r, g.roles)
		case path[2] == "projects":
			g.page(w, r, g.projects)
		default:
			g.within(w, r, "", path[2:], sent, no)
		}
	case "projects":
		i := slices.IndexFunc(g.projects, func(p row) bool {
			return strings.EqualFold(p["path_with_namespace"].(string), path[1]) || fmt.Sprint(p["id"]) == path[1]
		})
		switch {
		case i < 0:
			missing()
		case len(path) == 2:
			say(w, g.projects[i])
		default:
			g.within(w, r, g.projects[i]["path_with_namespace"].(string), path[2:], sent, no)
		}
	default:
		missing()
	}
}

// within is what the group and a project both have: members and webhooks.
func (g *gitlab) within(w http.ResponseWriter, r *http.Request, place string, path []string, sent row, no func(int, any)) {
	switch path[0] {
	case "members":
		all := g.members[place]
		if len(path) == 1 && r.Method == http.MethodGet {
			var rows []row
			for _, id := range slices.Sorted(maps.Keys(all)) {
				rows = append(rows, all[id])
			}
			g.page(w, r, rows)
			return
		}
		id, _ := strconv.ParseInt(path[len(path)-1], 10, 64)
		if r.Method == http.MethodPost {
			id = int64(sent["user_id"].(float64))
			if all[id] != nil {
				no(http.StatusConflict, "Member already exists")
				return
			}
		} else if all[id] == nil {
			no(http.StatusNotFound, "404 Not found")
			return
		}
		switch r.Method {
		case http.MethodPost, http.MethodPut:
			m := row{"id": id, "access_level": sent["access_level"]}
			role, said := sent["member_role_id"]
			if role != nil {
				m["member_role"] = row{"id": role}
			} else if !said && all[id] != nil {
				m["member_role"] = all[id]["member_role"]
			}
			all[id] = m
			say(w, m)
		case http.MethodDelete:
			if place == "" && r.URL.Query().Get("skip_subresources") != "true" {
				g.t.Error("it takes the memberships of the group's projects as well")
			}
			delete(all, id)
			w.WriteHeader(http.StatusNoContent)
		default:
			say(w, all[id])
		}
	case "hooks":
		g.hook(w, r, place, path[1:], sent, no)
	default:
		no(http.StatusNotFound, "404 Not Found")
	}
}

func (g *gitlab) user(w http.ResponseWriter, r *http.Request, path []string, sent row, no func(int, any)) {
	if len(path) == 0 {
		rows := []row{}
		for _, u := range g.users {
			if strings.EqualFold(u.Username, r.URL.Query().Get("username")) {
				rows = append(rows, g.row(u, false))
			}
		}
		say(w, rows)
		return
	}
	u := g.byID(path[0])
	switch {
	case u == nil:
		no(http.StatusNotFound, "404 User Not Found")
	case len(path) == 1:
		say(w, g.row(u, false))
	case !g.admin:
		no(http.StatusForbidden, "403 Forbidden")
	case path[1] == "personal_access_tokens":
		g.tokensOf(w, r, path[0], nil, sent, no)
	default:
		u.State = map[string]string{"block": "blocked", "unblock": "active", "activate": "active", "unban": "active"}[path[1]]
		w.WriteHeader(http.StatusCreated)
		say(w, true)
	}
}

func (g *gitlab) byID(id string) *accountThere {
	for _, u := range g.users {
		if number(u.ID) == id {
			return u
		}
	}
	return nil
}

func (g *gitlab) serviceAccounts(w http.ResponseWriter, r *http.Request, path []string, sent row, no func(int, any)) {
	if len(path) == 0 {
		if r.Method == http.MethodGet {
			var rows []row
			for _, u := range g.users {
				if u.Service {
					rows = append(rows, row{"id": u.ID, "username": u.Username})
				}
			}
			g.page(w, r, rows)
			return
		}
		u := &accountThere{ID: g.next(), Username: sent["username"].(string), State: "active", Service: true}
		g.users = append(g.users, u)
		w.WriteHeader(http.StatusCreated)
		say(w, row{"id": u.ID, "username": u.Username})
		return
	}
	u := g.byID(path[0])
	switch {
	case u == nil || !u.Service:
		no(http.StatusNotFound, "404 User Not Found")
	case len(path) == 1: // a DELETE
		g.users = slices.DeleteFunc(g.users, func(o *accountThere) bool { return o == u })
		for _, all := range g.members {
			delete(all, u.ID)
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		g.tokensOf(w, r, path[0], path[2:], sent, no)
	}
}

func (g *gitlab) tokensOf(w http.ResponseWriter, r *http.Request, id string, path []string, sent row, no func(int, any)) {
	u := g.byID(id)
	switch r.Method {
	case http.MethodGet:
		// One that a person made there, which is never touched, comes first.
		rows := []row{{"id": 7, "name": "ana's", "active": true, "scopes": []string{"api"}}, {"id": 8, "name": "crewlet", "active": false, "revoked": true}}
		for _, t := range u.Tokens {
			rows = append(rows, row{"id": t.ID, "name": t.Name, "active": true, "scopes": t.Scopes, "expires_at": "2027-12-01"})
		}
		g.page(w, r, rows)
	case http.MethodPost:
		t := tokenThere{ID: g.next(), Name: sent["name"].(string)}
		for _, s := range sent["scopes"].([]any) {
			t.Scopes = append(t.Scopes, s.(string))
		}
		u.Tokens = append(u.Tokens, t)
		answer := row{"id": t.ID, "name": t.Name, "active": true, "scopes": t.Scopes, "expires_at": "2027-12-01", "token": "value-of-" + number(t.ID)}
		if g.noValue {
			delete(answer, "token")
		}
		w.WriteHeader(http.StatusCreated)
		say(w, answer)
	default:
		if path[0] == "7" {
			g.t.Error("it revokes a token that a person made")
		}
		if !slices.ContainsFunc(u.Tokens, func(t tokenThere) bool { return number(t.ID) == path[0] }) {
			no(http.StatusNotFound, "404 Not Found")
			return
		}
		u.Tokens = slices.DeleteFunc(u.Tokens, func(t tokenThere) bool { return number(t.ID) == path[0] })
		w.WriteHeader(http.StatusNoContent)
	}
}

func (g *gitlab) hook(w http.ResponseWriter, r *http.Request, place string, path []string, sent row, no func(int, any)) {
	if len(path) == 0 && r.Method == http.MethodGet {
		g.page(w, r, g.hooks[place])
		return
	}
	write := func(h row) {
		if _, plain := sent["token"]; plain {
			g.t.Error("the key goes as the token, which GitLab sends along as it is")
		}
		for name, value := range sent {
			h[name] = value
		}
		if key, _ := h["signing_token"].(string); key != "" && !g.unsigned {
			h["signing_token_present"] = true
		}
	}
	if len(path) == 0 {
		h := row{"id": g.next(), "alert_status": "executable"}
		for _, p := range g.projects {
			if p["path_with_namespace"] == place {
				h["project_id"] = p["id"]
			}
		}
		write(h)
		g.hooks[place] = append(g.hooks[place], h)
		w.WriteHeader(http.StatusCreated)
		say(w, h)
		return
	}
	i := slices.IndexFunc(g.hooks[place], func(h row) bool { return fmt.Sprint(h["id"]) == path[0] })
	switch {
	case i < 0:
		no(http.StatusNotFound, "404 Not Found")
	case len(path) == 1 && r.Method == http.MethodPut:
		write(g.hooks[place][i])
		say(w, g.hooks[place][i])
	case len(path) == 1 && r.Method == http.MethodDelete:
		g.hooks[place] = slices.Delete(g.hooks[place], i, i+1)
		w.WriteHeader(http.StatusNoContent)
	case len(path) == 1:
		say(w, g.hooks[place][i])
	case len(path) == 2: // the log
		if q := r.URL.Query(); q.Get("status") != "server_failure" || q.Get("per_page") != "20" {
			g.t.Errorf("it reads the log with %s, and GitLab gives 20 rows at the most", r.URL.RawQuery)
		}
		g.page(w, r, g.logs[path[0]])
	case path[1] == "events": // POST events/<id>/resend
		if g.hooks[place][i]["alert_status"] != "executable" || !slices.ContainsFunc(g.logs[path[0]], func(e row) bool { return fmt.Sprint(e["id"]) == path[2] }) {
			no(http.StatusUnprocessableEntity, "Unable to resend webhook event")
			return
		}
		g.resent = append(g.resent, path[2])
		w.WriteHeader(http.StatusCreated)
		say(w, row{"response_status": g.engine})
	default: // a test
		g.hooks[place][i]["alert_status"] = "executable"
		w.WriteHeader(http.StatusCreated)
		say(w, row{"message": "201 Created"})
	}
}

// connected is the engine with a connection to g and its agent ada, a reporter in the
// whole group.
func connected(t *testing.T, g http.Handler) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, "module.yaml", program, g)
	maps.Copy(engine.Given, module.Values{
		"url": "https://gitlab.example.com", "group": "acme", "token": "company-token",
		"accounts": "group", "username_prefix": "crewlet", "webhook_on": "auto",
	})
	engine.Agents["ada"] = &moduletest.Agent{Access: module.Access{Level: "reporter"}}
	return engine
}

// refusal is err as what a person reads, and a failure where it is none.
func refusal(t *testing.T, err error) *module.Refused {
	t.Helper()
	refused, is := errors.AsType[*module.Refused](err)
	if !is {
		t.Fatalf("came to %v, and not to a refusal", err)
	}
	return refused
}

// told is v as JSON, to be held to what it has to be.
func told(t *testing.T, v any) string {
	t.Helper()
	text, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func same(t *testing.T, what string, got any, want string) {
	t.Helper()
	if text := told(t, got); text != want {
		t.Errorf("%s:\n got %s\nwant %s", what, text, want)
	}
}
