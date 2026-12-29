package main

import (
	"encoding/base64"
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

const (
	siteAt       = "https://acme.atlassian.net"
	cloudID      = "c10d-1d"
	hooksAddress = "https://crewlet.example.com/webhooks/atlassian"
	jiraName     = "atlassian_jira"
	wikiName     = "atlassian_confluence"
)

type row = map[string]any

// serviceAccount is one at the stand-in, with what it was given.
type serviceAccount struct {
	ID, Name, Email string
	Has             []string // the products it was granted
	Tokens          []row
}

// atlassian is a stand-in for one organization with the site acme. It refuses what Atlassian
// refuses, and keeps what is written.
type atlassian struct {
	t  *testing.T
	mu sync.Mutex

	accounts []*serviceAccount
	unlisted int  // how many of the newest accounts the listing leaves out
	scoped   bool // the organization's key has scopes
	young    bool // new accounts are not in the directory yet
	noValue  bool // a new token comes without its value
	noEmail  bool // a new account comes without its address
	pageOf   int  // how many accounts a page has, and 0 for all

	products []string                                  // on the site
	roles    []row                                     // Jira's
	actors   map[string]map[string][]string            // project, role, accounts
	spaces   map[string]string                         // the id of each, by its key
	mode     string                                    // how Confluence gives access, and empty for a site that doesn't say
	assigned map[string]map[string]string              // space's id, account, role
	granted  map[string]map[string]map[string]struct{} // space's id, account, permission
	hooks    map[string][]row                          // of Jira and of Confluence
	pages    map[string]row
	comments map[string][]row // of a kind
	versions map[string]row   // of pages and comments, such as pages/7@2
	watchers map[string][]string
	labels   map[string][]string // of pages, by their ids
	lots     int                 // how many pages more the space TEAM has
	search   []string            // each search, as "who: CQL"
	found    []row               // what a search finds, in place of the one page
	refuses  string              // a label that is not taken
	admin    bool

	desk issuesAt         // what Jira has of issues
	kept map[string]*file // on issues and on pages, by the id

	deny   map[string]int // a status, by the beginning of "METHOD path"
	made   int
	wrote  []string // those that change something
	bodies map[string]string
}

func newAtlassian(t *testing.T) *atlassian {
	return &atlassian{
		t: t, admin: true, products: []string{"jira-software", "confluence"},
		accounts: []*serviceAccount{{ID: "sa-other", Name: "Backups", Email: "backups@serviceaccount.example.com"}},
		roles: []row{
			{"id": 10002, "name": "Administrators"}, {"id": 10101, "name": "Developers", "description": "Works on issues"},
			{"id": 10102, "name": "Member", "scope": row{"type": "PROJECT"}},
		},
		actors: map[string]map[string][]string{"ENG": {"10002": {"ana"}, "10101": {}}, "OPS": {"10002": {}, "10101": {}}},
		spaces: map[string]string{"DOCS": "1", "TEAM": "2"}, mode: "ROLES",
		assigned: map[string]map[string]string{"1": {}, "2": {}}, granted: map[string]map[string]map[string]struct{}{"1": {}, "2": {}},
		hooks: map[string][]row{}, pages: map[string]row{}, comments: map[string][]row{}, versions: map[string]row{}, watchers: map[string][]string{}, labels: map[string][]string{}, desk: aDesk(), kept: map[string]*file{}, deny: map[string]int{}, bodies: map[string]string{}, made: 100,
	}
}

func (a *atlassian) next() string { a.made++; return strconv.Itoa(a.made) }

func say(w io.Writer, v any) { _ = json.NewEncoder(w).Encode(v) }

func basic(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}

func (a *atlassian) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	what := r.Method + " " + r.URL.EscapedPath()
	reads := r.Method == http.MethodGet || strings.HasSuffix(what, "/workspaces")
	if !reads {
		a.wrote = append(a.wrote, what)
		a.bodies[what] = string(body)
	}
	w.Header().Set("Content-Type", "application/json")
	no := func(status int, said string) {
		w.WriteHeader(status)
		say(w, row{"message": said})
	}
	for begins, status := range a.deny {
		if strings.HasPrefix(what, begins) {
			no(status, "it was denied")
			return
		}
	}
	signed := r.Header.Get("Authorization")
	path := r.URL.EscapedPath()
	at := r.URL.Scheme + "://" + r.URL.Host
	gateway, isGateway := strings.CutPrefix(path, "/ex/")
	switch {
	case at == admin && isGateway:
		product, rest, _ := strings.Cut(gateway, "/"+cloudID)
		one := a.whose(signed, product)
		if one == nil || !slices.ContainsFunc(one.Has, func(has string) bool { return strings.HasPrefix(has, product) }) {
			no(http.StatusUnauthorized, "Unauthorized; scope does not match")
			return
		}
		a.site(w, r, product, rest, body, no)
	case at == admin:
		if signed != "Bearer org-key" {
			no(http.StatusUnauthorized, "Unauthorized")
			return
		}
		a.organization(w, r, path, body, no)
	case at == siteAt:
		if signed != basic("ana@acme.example", "ana-token") {
			no(http.StatusUnauthorized, "Client must be authenticated to access this resource.")
			return
		}
		product := "jira"
		if strings.HasPrefix(path, "/wiki") {
			product = "confluence"
		}
		a.site(w, r, product, path, body, no)
	default:
		a.t.Errorf("it asked %s", r.URL)
	}
}

// whose is the account that a request at the gateway is signed as: with its address, and a
// token that has a scope for the product.
func (a *atlassian) whose(signed, product string) *serviceAccount {
	for _, one := range a.accounts {
		for _, t := range one.Tokens {
			if signed == basic(one.Email, "value-of-"+t["id"].(string)) && strings.Contains(fmt.Sprint(t["scopes"]), product) {
				return one
			}
		}
	}
	return nil
}

func (a *atlassian) byID(id string) *serviceAccount {
	for _, one := range a.accounts {
		if one.ID == id {
			return one
		}
	}
	return nil
}

func (a *atlassian) organization(w http.ResponseWriter, r *http.Request, path string, body []byte, no func(int, string)) {
	const accounts = "/admin/account-management/v1/orgs/org-1/service-accounts"
	if strings.HasPrefix(path, accounts) && a.scoped {
		no(http.StatusForbidden, "a key with scopes is not taken")
		return
	}
	switch {
	case path == "/admin/v2/orgs/org-1/workspaces":
		// Two pages, so that the second is asked for as well.
		var sent struct{ Cursor string }
		_ = json.Unmarshal(body, &sent)
		if sent.Cursor == "" {
			say(w, row{"data": []row{{"id": "ari:cloud:jira-software::site/other-id", "attributes": row{"typeKey": "jira-software", "hostUrl": "https://old.atlassian.net"}}}, "links": row{"next": "second"}})
			return
		}
		var rows []row
		for _, p := range a.products {
			host := siteAt
			if p == "confluence" {
				host += "/wiki"
			}
			rows = append(rows, row{"id": "ari:cloud:" + p + "::site/" + cloudID, "attributes": row{"typeKey": p, "hostUrl": host}})
		}
		say(w, row{"data": rows, "links": row{}})
	case path == accounts && r.Method == http.MethodGet:
		all := a.accounts[:len(a.accounts)-a.unlisted]
		size := len(all)
		if a.pageOf > 0 {
			size = a.pageOf
		}
		from, _ := strconv.Atoi(r.URL.Query().Get("from"))
		items := []row{}
		for _, one := range all[min(from, len(all)):min(from+size, len(all))] {
			items = append(items, row{"id": one.ID, "displayName": one.Name, "email": one.Email})
		}
		links := row{}
		if from+size < len(all) {
			links["next"] = fmt.Sprintf("%s%s?limit=80&from=%d", admin, accounts, from+size)
		}
		say(w, row{"items": items, "links": links})
	case path == accounts:
		var sent struct{ DisplayName string }
		_ = json.Unmarshal(body, &sent)
		id := "sa-" + a.next()
		one := &serviceAccount{ID: id, Name: sent.DisplayName, Email: id + "@serviceaccount.example.com"}
		a.accounts = append(a.accounts, one)
		answer := row{"id": id, "displayName": one.Name}
		if !a.noEmail {
			answer["email"] = one.Email
		}
		say(w, answer)
	case path == accounts+"/invite":
		var sent struct {
			UserIDs         []string
			PermissionRules []struct{ Resource, Role string }
		}
		_ = json.Unmarshal(body, &sent)
		one := a.byID(sent.UserIDs[0])
		if one == nil || a.young {
			no(http.StatusNotFound, "User not found in the directory")
			return
		}
		product, _, _ := strings.Cut(strings.TrimPrefix(sent.PermissionRules[0].Resource, "ari:cloud:"), ":")
		// `jira` is taken, and gives nothing.
		if product != "jira" && !slices.Contains(one.Has, product) {
			one.Has = append(one.Has, product)
		}
		w.WriteHeader(http.StatusNoContent)
	case strings.HasPrefix(path, "/users/"):
		parts := strings.Split(strings.TrimPrefix(path, "/users/"), "/")
		one := a.byID(parts[0])
		if one == nil {
			no(http.StatusNotFound, "no such user")
			return
		}
		a.user(w, r, one, parts[1:], body, no)
	default:
		no(http.StatusNotFound, "Request failed to match any route")
	}
}

func (a *atlassian) user(w http.ResponseWriter, r *http.Request, one *serviceAccount, path []string, body []byte, no func(int, string)) {
	if strings.Join(path, "/") == "manage/lifecycle/delete" {
		a.accounts = slices.DeleteFunc(a.accounts, func(o *serviceAccount) bool { return o == one })
		w.WriteHeader(http.StatusNoContent)
		return
	}
	switch r.Method {
	case http.MethodGet:
		// One that a person made there, which is never touched, comes first.
		rows := []row{{"id": "t-person", "label": "by hand", "expiry": "2027-01-01T00:00:00Z"}}
		for _, t := range one.Tokens {
			rows = append(rows, row{"id": t["id"], "label": t["label"], "createdAt": "2026-12-28T09:00:00Z", "expiry": t["expiry"]})
		}
		say(w, rows)
	case http.MethodPost:
		t := row{}
		_ = json.Unmarshal(body, &t)
		if t["expiry"] == nil || t["scopes"] == nil {
			no(http.StatusBadRequest, "MISSING_SCOPES or INVALID_EXPIRY")
			return
		}
		if slices.ContainsFunc(one.Tokens, func(o row) bool { return o["label"] == t["label"] }) {
			no(http.StatusConflict, "an account has no two tokens of one label")
			return
		}
		t["id"] = "t-" + a.next()
		one.Tokens = append(one.Tokens, t)
		answer := row{"id": t["id"], "label": t["label"], "token": "value-of-" + t["id"].(string)}
		if a.noValue {
			delete(answer, "token")
		}
		say(w, answer)
	default:
		id := path[len(path)-1]
		if id == "t-person" {
			a.t.Error("it revokes a token that a person made")
		}
		one.Tokens = slices.DeleteFunc(one.Tokens, func(t row) bool { return t["id"] == id })
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *atlassian) site(w http.ResponseWriter, r *http.Request, product, path string, body []byte, no func(int, string)) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i := range parts {
		parts[i], _ = url.PathUnescape(parts[i])
	}
	if i := slices.Index(parts, "webhooks"); i >= 0 {
		a.hook(w, r, product, parts[i+3:], body, no)
		return
	}
	if product == "jira" {
		a.jira(w, r, parts[3:], body, no)
		return
	}
	a.confluence(w, r, parts, body, no)
}

func (a *atlassian) jira(w http.ResponseWriter, r *http.Request, path []string, body []byte, no func(int, string)) {
	switch path[0] {
	case "myself":
		if one := a.whose(r.Header.Get("Authorization"), "jira"); one != nil {
			say(w, row{"accountId": one.ID, "displayName": one.Name})
			return
		}
		say(w, row{"displayName": "Ana"})
	case "mypermissions":
		say(w, row{"permissions": row{"ADMINISTER": row{"havePermission": a.admin}}})
	case "role":
		say(w, a.roles)
	case "issue", "issueLink", "issueLinkType", "attachment":
		a.issue(w, r, path, body, no)
	case "project":
		if path[1] == "search" {
			a.search = append(a.search, r.URL.RawQuery)
			say(w, row{"startAt": 0, "total": 51, "values": []row{{"key": "ENG", "name": "Engineering", "avatarUrls": row{"48x48": "x"}}}})
			return
		}
		roles, there := a.actors[path[1]]
		if !there {
			w.WriteHeader(http.StatusNotFound)
			say(w, row{"errorMessages": []string{"No project could be found with key '" + path[1] + "'."}, "errors": row{}})
			return
		}
		if len(path) == 2 {
			say(w, row{"key": path[1], "name": "Project " + path[1]})
			return
		}
		if len(path) == 3 {
			all := map[string]string{}
			for _, r := range a.roles {
				if id := fmt.Sprint(r["id"]); roles[id] != nil {
					all[r["name"].(string)] = siteAt + "/rest/api/3/project/10000/role/" + id
				}
			}
			say(w, all)
			return
		}
		role := path[3]
		if _, there := roles[role]; !there {
			no(http.StatusNotFound, "no such role")
			return
		}
		switch r.Method {
		case http.MethodPost:
			var sent struct{ User []string }
			_ = json.Unmarshal(body, &sent)
			if one := a.byID(sent.User[0]); one == nil || !slices.Contains(one.Has, "jira-software") || slices.Contains(roles[role], one.ID) {
				no(http.StatusBadRequest, "We can't find the user, or they are a member already")
				return
			}
			roles[role] = append(roles[role], sent.User[0])
			say(w, row{})
		case http.MethodDelete:
			roles[role] = slices.DeleteFunc(roles[role], func(id string) bool { return id == r.URL.Query().Get("user") })
			w.WriteHeader(http.StatusNoContent)
		default:
			actors := []row{{"type": "atlassian-group-role-actor", "actorGroup": row{"name": "everybody"}}}
			for _, id := range roles[role] {
				actors = append(actors, row{"type": "atlassian-user-role-actor", "actorUser": row{"accountId": id}})
			}
			say(w, row{"id": 1, "actors": actors})
		}
	default:
		no(http.StatusNotFound, "no such page")
	}
}

func (a *atlassian) confluence(w http.ResponseWriter, r *http.Request, path []string, body []byte, no func(int, string)) {
	if path[1] == "rest" { // version 1
		switch {
		case path[3] == "user":
			answer := row{"displayName": "Ana"}
			if a.admin {
				answer["operations"] = []row{{"operation": "administer", "targetType": "application"}}
			} else {
				answer["operations"] = []row{{"operation": "use", "targetType": "application"}}
			}
			say(w, answer)
		case path[3] == "search" && len(path) == 4:
			who := "the company"
			if one := a.whose(r.Header.Get("Authorization"), "confluence"); one != nil {
				who = one.Name
			}
			a.search = append(a.search, who+": "+r.URL.Query().Get("cql"))
			if a.found != nil {
				say(w, row{"results": a.found})
				return
			}
			say(w, row{"results": []row{{"content": row{"id": "7", "type": "page", "title": "@@@hl@@@Release@@@endhl@@@ &amp; more"}, "excerpt": "how we @@@hl@@@release@@@endhl@@@", "url": "/spaces/DOCS/pages/7"}}, "_links": row{"next": "/rest/api/search?cursor=more&cql=x"}})
		case path[3] == "search":
			say(w, row{"results": []row{{"user": row{"accountId": "ana", "displayName": "Ana"}}}})
		case path[3] == "content" && len(path) > 5 && path[5] != "label":
			a.below(w, r, path[4:], body, no)
		case path[3] == "content" && r.Method == http.MethodDelete:
			name, before := r.URL.Query().Get("name"), len(a.labels[path[4]])
			a.labels[path[4]] = slices.DeleteFunc(a.labels[path[4]], func(l string) bool { return l == name })
			if len(a.labels[path[4]]) == before {
				no(http.StatusNotFound, "no such label")
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case path[3] == "content":
			var sent []struct{ Prefix, Name string }
			_ = json.Unmarshal(body, &sent)
			for _, l := range sent {
				if l.Name == a.refuses {
					no(http.StatusBadRequest, "it is no label")
					return
				}
			}
			for _, l := range sent {
				a.labels[path[4]] = append(a.labels[path[4]], l.Name)
			}
			say(w, row{"results": sent})
		case path[3] == "space":
			a.permission(w, r, a.spaces[path[4]], path[6:], body, no)
		}
		return
	}
	switch path = path[3:]; path[0] {
	case "space-role-mode":
		if a.mode == "" {
			no(http.StatusNotFound, "not here")
			return
		}
		say(w, row{"mode": a.mode})
	case "space-roles":
		say(w, row{"results": []row{
			{"id": "r-admin", "name": "Admin", "spacePermissions": []string{"read/space", "administer/space"}},
			{"id": "r-writes", "name": "Collaborator", "spacePermissions": []string{"read/space", "create/page"}},
		}})
	case "spaces":
		if len(path) == 1 {
			rows := []row{}
			for key, id := range a.spaces {
				if key == r.URL.Query().Get("keys") || slices.Contains(strings.Split(r.URL.Query().Get("ids"), ","), id) {
					rows = append(rows, row{"id": id, "key": key, "name": "Space " + key})
				}
			}
			say(w, row{"results": rows})
			return
		}
		if path[2] == "pages" || path[2] == "content" {
			a.listing(w, r, path[1], path[2])
			return
		}
		a.space(w, r, path[1], path[2], body, no)
	case "attachments":
		if f := a.kept[path[1]]; f != nil {
			say(w, f.asPageFile(path[1]))
			return
		}
		no(http.StatusNotFound, "no such file")
	case "labels":
		a.listing(w, r, r.URL.Query().Get("space-id"), path[1])
	default:
		a.content(w, r, path, body, no)
	}
}

// listing is the pages of a space, two at a time, or its labels, or the pages with a label. One
// in the trash is there for whoever does not say which pages they want.
func (a *atlassian) listing(w http.ResponseWriter, r *http.Request, space, what string) {
	q := r.URL.Query()
	rows, labels := []row{}, map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(a.pages)) {
		p := a.pages[key]
		id := p["id"].(string)
		has := a.labels[id]
		label, byLabel := strings.CutPrefix(what, "l-")
		if !strings.HasPrefix(key, "pages/") || p["spaceId"] != space || byLabel && !slices.Contains(has, label) {
			continue
		}
		for _, l := range has {
			labels[l] = true
		}
		// It finds more than was asked for, and nothing says that it doesn't.
		if q.Get("status") != "" && p["status"] != q.Get("status") || !strings.Contains(strings.ToLower(p["title"].(string)), strings.ToLower(q.Get("title"))) {
			continue
		}
		rows = append(rows, row{"id": id, "title": p["title"], "status": p["status"], "version": p["version"]})
	}
	if what == "content" {
		rows = nil
		for l := range labels {
			rows = append(rows, row{"id": "l-" + l, "name": l, "prefix": "global"})
		}
		say(w, row{"results": rows})
		return
	}
	size := 2
	if space == "2" {
		size = 250
		for i := range a.lots {
			rows = append(rows, row{"id": fmt.Sprint(9000 + i), "title": fmt.Sprint("Page ", i), "status": "current", "version": row{"number": 1}})
		}
	}
	from, _ := strconv.Atoi(q.Get("cursor"))
	links := row{}
	if from+size < len(rows) {
		links["next"] = fmt.Sprintf("/wiki/api/v2/spaces/%s/pages?cursor=%d", space, from+size)
	}
	say(w, row{"results": rows[min(from, len(rows)):min(from+size, len(rows))], "_links": links})
}

func (a *atlassian) space(w http.ResponseWriter, r *http.Request, id, what string, body []byte, no func(int, string)) {
	if what == "permissions" {
		// Each on a page of its own, so that all pages are read.
		rows := []row{{"id": "g", "principal": row{"type": "group", "id": "everybody"}, "operation": row{"key": "read", "targetType": "space"}}}
		for _, account := range slices.Sorted(maps.Keys(a.granted[id])) {
			for _, p := range slices.Sorted(maps.Keys(a.granted[id][account])) {
				key, target, _ := strings.Cut(p, ":")
				rows = append(rows, row{"id": account + "|" + p, "principal": row{"type": "user", "id": account}, "operation": row{"key": key, "targetType": target}})
			}
		}
		from, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
		links := row{}
		if from+1 < len(rows) {
			links["next"] = fmt.Sprintf("/wiki/api/v2/spaces/%s/permissions?cursor=%d", id, from+1)
		}
		say(w, row{"results": rows[from : from+1], "_links": links})
		return
	}
	if r.Method == http.MethodPost {
		var sent []assignment
		_ = json.Unmarshal(body, &sent)
		one := a.byID(sent[0].Principal.ID)
		if one == nil || !slices.Contains(one.Has, "confluence") || a.mode == "" || a.mode == "PRE_ROLES" {
			no(http.StatusBadRequest, "it can't have a role")
			return
		}
		if delete(a.assigned[id], one.ID); sent[0].Role != "" {
			a.assigned[id][one.ID] = sent[0].Role
		}
		say(w, sent)
		return
	}
	rows := []row{}
	for account, role := range a.assigned[id] {
		rows = append(rows, row{"principal": row{"principalType": "USER", "principalId": account}, "roleId": role})
	}
	say(w, row{"results": rows})
}

// permission gives and takes one, as version 1 does: nothing without reading, and all gone
// with it.
func (a *atlassian) permission(w http.ResponseWriter, r *http.Request, space string, path []string, body []byte, no func(int, string)) {
	if r.Method == http.MethodDelete {
		account, p, _ := strings.Cut(path[0], "|")
		has := a.granted[space][account]
		if _, there := has[p]; !there {
			no(http.StatusNotFound, "no such permission")
			return
		}
		if delete(has, p); p == "read:space" || len(has) == 0 {
			delete(a.granted[space], account)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var sent struct {
		Subject   struct{ Type, Identifier string }
		Operation permission
	}
	_ = json.Unmarshal(body, &sent)
	account, p := sent.Subject.Identifier, sent.Operation.Key+":"+sent.Operation.Target
	if a.granted[space][account] == nil {
		if p != "read:space" {
			no(http.StatusBadRequest, "it can't read the space")
			return
		}
		a.granted[space][account] = map[string]struct{}{}
	}
	a.granted[space][account][p] = struct{}{}
	say(w, row{})
}

// content is pages, blog posts and comments.
func (a *atlassian) content(w http.ResponseWriter, r *http.Request, path []string, body []byte, no func(int, string)) {
	sent := row{}
	_ = json.Unmarshal(body, &sent)
	kind := path[0]
	if number := r.URL.Query().Get("version"); number != "" {
		if was, there := a.versions[kind+"/"+path[1]+"@"+number]; there {
			say(w, was)
			return
		}
		no(http.StatusNotFound, "no such version")
		return
	}
	switch {
	case strings.HasSuffix(kind, "-comments") && len(path) == 1:
		id := "c-" + a.next()
		a.comments[kind] = append(a.comments[kind], row{"id": id, "parent": sent["parentCommentId"], "on": sent["pageId"], "body": row{"storage": sent["body"]}})
		say(w, row{"id": id})
	case strings.HasSuffix(kind, "-comments"):
		rows := []row{}
		for _, c := range a.comments[kind] {
			if len(path) == 2 && c["id"] == path[1] {
				say(w, c)
				return
			}
			if len(path) == 3 && c["parent"] == path[1] {
				rows = append(rows, c)
			}
		}
		if len(path) == 2 {
			no(http.StatusNotFound, "no such comment")
			return
		}
		say(w, row{"results": rows})
	case len(path) == 1 && r.Method == http.MethodGet:
		rows := []row{}
		for _, id := range strings.Split(r.URL.Query().Get("id"), ",") {
			if p := a.pages[kind+"/"+id]; p != nil && p["status"] == r.URL.Query().Get("status") {
				rows = append(rows, p)
			}
		}
		say(w, row{"results": rows})
	case len(path) == 1:
		id := a.next()
		a.pages[kind+"/"+id] = row{"id": id, "title": sent["title"], "spaceId": sent["spaceId"], "parentId": sent["parentId"], "status": "current", "version": row{"number": 1}, "body": row{"storage": sent["body"]}, "_links": row{"webui": "/spaces/DOCS/pages/" + id}}
		say(w, a.pages[kind+"/"+id])
	case a.pages[kind+"/"+path[1]] == nil:
		no(http.StatusNotFound, "no such page")
	case len(path) == 3 && path[2] == "labels":
		rows := []row{}
		for _, l := range a.labels[path[1]] {
			rows = append(rows, row{"name": l, "prefix": "global"})
		}
		say(w, row{"results": rows})
	case len(path) == 3 && path[2] == "attachments":
		rows := []row{}
		for id, f := range a.kept {
			if f.on == path[1] {
				rows = append(rows, f.asPageFile(id))
			}
		}
		say(w, row{"results": rows})
	case len(path) == 3:
		rows := []row{}
		for _, c := range a.comments[path[2]] {
			if c["on"] == path[1] {
				rows = append(rows, c)
			}
		}
		say(w, row{"results": rows})
	case r.Method == http.MethodDelete:
		a.pages[kind+"/"+path[1]]["status"] = "trashed"
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut:
		p := a.pages[kind+"/"+path[1]]
		if fmt.Sprint(sent["version"].(row)["number"]) != fmt.Sprint(numberOf(p)+1) {
			no(http.StatusConflict, "Version must be incremented")
			return
		}
		p["title"], p["version"], p["body"] = sent["title"], sent["version"], row{"storage": sent["body"]}
		say(w, p)
	default:
		say(w, a.pages[kind+"/"+path[1]])
	}
}

// numberOf is the version of a page, which a test wrote as a number and a request as JSON.
func numberOf(p row) int {
	n, _ := strconv.Atoi(fmt.Sprint(p["version"].(row)["number"]))
	return n
}

func (a *atlassian) hook(w http.ResponseWriter, r *http.Request, product string, path []string, body []byte, no func(int, string)) {
	all := a.hooks[product]
	sent := row{}
	_ = json.Unmarshal(body, &sent)
	if len(path) == 0 && r.Method == http.MethodGet {
		rows := []row{}
		for _, h := range all {
			h = maps.Clone(h)
			delete(h, "secret") // never shown
			rows = append(rows, h)
		}
		say(w, rows)
		return
	}
	if len(path) == 0 {
		sent["self"] = siteAt + "/rest/webhooks/1.0/webhook/" + a.next()
		a.hooks[product] = append(all, sent)
		w.WriteHeader(http.StatusCreated)
		say(w, sent)
		return
	}
	i := slices.IndexFunc(all, func(h row) bool { return strings.HasSuffix(h["self"].(string), "/"+path[0]) })
	switch {
	case i < 0:
		no(http.StatusNotFound, "no such webhook")
	case r.Method == http.MethodDelete:
		a.hooks[product] = slices.Delete(all, i, i+1)
		w.WriteHeader(http.StatusNoContent)
	default:
		maps.Copy(all[i], sent)
		say(w, all[i])
	}
}

// connected is the engine with a connection to a, one of Jira's and one of Confluence's that
// rest on it, and ada at both.
func connected(t *testing.T, a http.Handler) (site, jira, wiki *moduletest.Engine) {
	t.Helper()
	site = moduletest.New(t, "module.yaml", program, a)
	maps.Copy(site.Given, module.Values{
		"site": siteAt, "org_id": "org-1", "org_key": "org-key", "email": "ana@acme.example", "token": "ana-token", "cloud_id": cloudID,
	})
	jira, wiki = site.Product(jiraName), site.Product(wikiName)
	jira.Given["projects"], wiki.Given["spaces"] = []string{"ENG", "OPS"}, []string{"DOCS", "TEAM"}
	return site, jira, wiki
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

func same(t *testing.T, what string, got any, want string) {
	t.Helper()
	text, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(text) != want {
		t.Errorf("%s:\n got %s\nwant %s", what, text, want)
	}
}
