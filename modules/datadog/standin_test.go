package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	reader   = "role-read"
	standard = "role-standard"
	admin    = "role-admin"

	hooksAddress = "https://crewlet.example.com/webhooks/datadog"
)

// accountThere is a user at the stand-in.
type accountThere struct {
	ID, Email, Name   string
	Disabled, Service bool
	Roles             []string
	Keys              []keyThere
}

type keyThere struct{ ID, Name string }

// datadog is a stand-in for the API of one organization, Acme in the region EU1. It
// refuses what Datadog refuses, and keeps what is written.
type datadog struct {
	t  *testing.T
	mu sync.Mutex

	apiKey, appKey string // the two that are good
	users          []*accountThere
	roles          []string          // ids, in the order they are listed
	roleNames      map[string]string // by id
	hooks          map[string]map[string]string
	deny           map[string]int   // a status, by the beginning of "METHOD path"
	lists          map[string][]any // the rows of a listing, by its path
	monitor        row              // the one monitor that can be read by its id
	noValue        bool             // a new key comes without its value
	made           int
	asked          []string          // every request, as "METHOD path"
	wrote          []string          // those that are no GET
	bodies         map[string]string // the last body written to each
}

func newDatadog(t *testing.T) *datadog {
	return &datadog{
		t: t, apiKey: "api-key", appKey: "app-key",
		roles: []string{"role-ops", admin, reader, "role-audit", standard},
		roleNames: map[string]string{
			"role-ops": "Ops", "role-audit": "Audit",
			admin: "Datadog Admin Role", reader: "Datadog Read Only Role", standard: "Datadog Standard Role",
		},
		hooks: map[string]map[string]string{}, deny: map[string]int{}, lists: map[string][]any{}, bodies: map[string]string{},
	}
}

func (d *datadog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	what := r.Method + " " + r.URL.Path
	d.asked = append(d.asked, what)
	if r.Method != http.MethodGet {
		d.wrote = append(d.wrote, what)
		d.bodies[what] = string(body)
	}
	w.Header().Set("Content-Type", "application/json")
	no := func(status int, said string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"errors": []string{said}})
	}
	if r.URL.Scheme+"://"+r.URL.Host != "https://api.datadoghq.eu" {
		d.t.Errorf("it asked %s", r.URL)
	}
	if r.Header.Get("DD-API-KEY") != d.apiKey {
		no(http.StatusForbidden, "Forbidden")
		return
	}
	if what == "GET /api/v1/validate" {
		if r.Header.Get("DD-APPLICATION-KEY") != "" {
			d.t.Error("the API key is to be judged alone, and the application key came with it")
		}
		say(w, map[string]any{"valid": true})
		return
	}
	if r.Header.Get("DD-APPLICATION-KEY") != d.appKey {
		no(http.StatusForbidden, "Forbidden")
		return
	}
	for begins, status := range d.deny {
		if strings.HasPrefix(what, begins) {
			no(status, "Failed permission authorization checks")
			return
		}
	}
	d.answers(w, r, strings.Split(strings.Trim(r.URL.Path, "/"), "/")[2:], body, no)
}

// answers has path without its "api/v1".
func (d *datadog) answers(w http.ResponseWriter, r *http.Request, path []string, body []byte, no func(int, string)) {
	if rows, ok := d.lists[r.URL.Path]; ok {
		d.page(w, r, rows)
		return
	}
	switch path[0] {
	case "monitor":
		if len(path) != 2 || d.monitor == nil || path[1] != fmt.Sprint(d.monitor["id"]) {
			no(http.StatusNotFound, "Monitor not found")
			return
		}
		say(w, d.monitor)
	case "org":
		say(w, map[string]any{"orgs": []any{map[string]any{"name": "Acme", "public_id": "acme-1", "billing": map[string]string{"type": "secret"}}}})
	case "roles":
		d.role(w, r, path[1:], body, no)
	case "users":
		d.user(w, r, path[1:], body, no)
	case "service_accounts":
		d.serviceAccount(w, r, path[1:], body, no)
	case "integration":
		d.hook(w, r, path[len(path)-1], body, no)
	default:
		no(http.StatusNotFound, "no such route")
	}
}

func say(w io.Writer, v any) { _ = json.NewEncoder(w).Encode(v) }

// page is the page of rows that r asks for, in whichever of Datadog's ways, wrapped as
// its listing is.
func (d *datadog) page(w io.Writer, r *http.Request, rows []any) {
	q := r.URL.Query()
	number := func(names ...string) int {
		for _, name := range names {
			if n, err := strconv.Atoi(q.Get(name)); err == nil {
				return n
			}
		}
		return 0
	}
	size := number("page[size]", "page_size", "count")
	if size < 1 || size > 100 {
		d.t.Errorf("%s asks for %d rows", r.URL, size)
	}
	from := number("start") + size*number("page[number]", "page_number", "page")
	rows = rows[min(from, len(rows)):min(from+size, len(rows))]
	rows = append([]any{}, rows...)
	wrapped := map[string]string{"/api/v1/hosts": "host_list", "/api/v1/synthetics/tests": "tests"}
	switch {
	case r.URL.Path == "/api/v1/monitor":
		say(w, rows)
	case wrapped[r.URL.Path] != "":
		say(w, map[string]any{wrapped[r.URL.Path]: rows})
	default:
		say(w, map[string]any{"data": rows})
	}
}

func (d *datadog) role(w http.ResponseWriter, r *http.Request, path []string, body []byte, no func(int, string)) {
	row := func(id string) any {
		return map[string]any{"type": "roles", "id": id, "attributes": map[string]string{"name": d.roleNames[id]}}
	}
	if len(path) == 0 {
		var rows []any
		for _, id := range d.roles {
			rows = append(rows, row(id))
		}
		d.page(w, r, rows)
		return
	}
	if !slices.Contains(d.roles, path[0]) {
		no(http.StatusNotFound, "Role not found")
		return
	}
	if len(path) == 1 {
		say(w, map[string]any{"data": row(path[0])})
		return
	}
	var asked struct{ Data struct{ ID, Type string } }
	_ = json.Unmarshal(body, &asked)
	u := d.byID(asked.Data.ID)
	if u == nil || asked.Data.Type != "users" {
		no(http.StatusNotFound, "User not found")
		return
	}
	u.Roles = slices.DeleteFunc(u.Roles, func(id string) bool { return id == path[0] })
	if r.Method == http.MethodPost {
		u.Roles = append(u.Roles, path[0])
	}
	if len(u.Roles) == 0 {
		d.t.Errorf("%s has no role any more", u.Email)
	}
	say(w, map[string]any{"data": []any{}})
}

func (d *datadog) byID(id string) *accountThere {
	for _, u := range d.users {
		if u.ID == id {
			return u
		}
	}
	return nil
}

func (u *accountThere) row() any {
	roles := []any{}
	for _, id := range u.Roles {
		roles = append(roles, map[string]string{"type": "roles", "id": id})
	}
	return map[string]any{
		"type": "users", "id": u.ID,
		"attributes":    map[string]any{"email": u.Email, "name": u.Name, "disabled": u.Disabled, "service_account": u.Service},
		"relationships": map[string]any{"roles": map[string]any{"data": roles}},
	}
}

func (d *datadog) user(w http.ResponseWriter, r *http.Request, path []string, body []byte, no func(int, string)) {
	if len(path) == 0 {
		var rows []any
		for _, u := range d.users {
			if strings.Contains(strings.ToLower(u.Email+" "+u.Name), strings.ToLower(r.URL.Query().Get("filter"))) {
				rows = append(rows, u.row())
			}
		}
		d.page(w, r, rows)
		return
	}
	u := d.byID(path[0])
	if u == nil {
		no(http.StatusNotFound, "User not found")
		return
	}
	switch r.Method {
	case http.MethodDelete:
		u.Disabled = true
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPatch:
		var asked struct {
			Data struct{ Attributes struct{ Disabled *bool } }
		}
		if json.Unmarshal(body, &asked) == nil && asked.Data.Attributes.Disabled != nil {
			u.Disabled = *asked.Data.Attributes.Disabled
		}
		fallthrough
	default:
		say(w, map[string]any{"data": u.row()})
	}
}

func (d *datadog) serviceAccount(w http.ResponseWriter, r *http.Request, path []string, body []byte, no func(int, string)) {
	if len(path) == 0 {
		var asked struct {
			Data struct {
				Attributes struct {
					Email, Name string
					Service     bool `json:"service_account"`
				}
				Relationships struct {
					Roles struct{ Data []struct{ ID string } }
				}
			}
		}
		_ = json.Unmarshal(body, &asked)
		of := asked.Data.Attributes
		if slices.ContainsFunc(d.users, func(u *accountThere) bool { return u.Email == of.Email }) {
			no(http.StatusConflict, "User with that email already exists")
			return
		}
		d.made++
		u := &accountThere{ID: fmt.Sprintf("user-%d", d.made), Email: of.Email, Name: of.Name, Service: of.Service}
		for _, r := range asked.Data.Relationships.Roles.Data {
			u.Roles = append(u.Roles, r.ID)
		}
		if len(u.Roles) == 0 {
			d.t.Errorf("%s was made without a role, so it has the organization's default", u.Email)
		}
		d.users = append(d.users, u)
		w.WriteHeader(http.StatusCreated)
		say(w, map[string]any{"data": u.row()})
		return
	}
	u := d.byID(path[0])
	if u == nil || !u.Service {
		no(http.StatusNotFound, "Service account not found")
		return
	}
	switch {
	case r.Method == http.MethodPost:
		var asked struct {
			Data struct{ Attributes struct{ Name string } }
		}
		_ = json.Unmarshal(body, &asked)
		d.made++
		k := keyThere{ID: fmt.Sprintf("key-%d", d.made), Name: asked.Data.Attributes.Name}
		u.Keys = append(u.Keys, k)
		attributes := map[string]string{"name": k.Name, "key": "value-of-" + k.ID}
		if d.noValue {
			delete(attributes, "key")
		}
		w.WriteHeader(http.StatusCreated)
		say(w, map[string]any{"data": map[string]any{"type": "application_keys", "id": k.ID, "attributes": attributes}})
	case r.Method == http.MethodDelete:
		before := len(u.Keys)
		if u.Keys = slices.DeleteFunc(u.Keys, func(k keyThere) bool { return k.ID == path[2] }); len(u.Keys) == before {
			no(http.StatusNotFound, "Application key not found")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		var rows []any
		for _, k := range u.Keys {
			rows = append(rows, map[string]any{"type": "application_keys", "id": k.ID, "attributes": map[string]string{"name": k.Name, "last4": "ab12"}})
		}
		d.page(w, r, rows)
	}
}

// hook keeps the webhooks. As at Datadog, there is no list of them.
func (d *datadog) hook(w http.ResponseWriter, r *http.Request, name string, body []byte, no func(int, string)) {
	if r.Method == http.MethodPost {
		if name != "webhooks" {
			no(http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		var asked map[string]string
		if err := json.Unmarshal(body, &asked); err != nil {
			no(http.StatusBadRequest, err.Error())
			return
		}
		d.hooks[asked["name"]] = asked
		w.WriteHeader(http.StatusCreated)
		say(w, asked)
		return
	}
	there := d.hooks[name]
	if there == nil {
		no(http.StatusNotFound, "Webhook does not exist")
		return
	}
	switch r.Method {
	case http.MethodPut:
		clear(there)
		_ = json.Unmarshal(body, &there)
		say(w, there)
	case http.MethodDelete:
		delete(d.hooks, name)
	default:
		say(w, there)
	}
}

// connected is the engine with a connection to d and its agent ada, who is to have the
// role of a reader.
func connected(t *testing.T, d *datadog) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, "module.yaml", program, d)
	engine.Given["site"], engine.Given["api_key"], engine.Given["app_key"] = "datadoghq.eu", "api-key", "app-key"
	engine.Given["route_to"] = "none"
	engine.Agents["ada"] = &moduletest.Agent{Access: module.Access{Level: reader}}
	return engine
}

// refusal is err as what a person reads, and a failure where it is none.
func refusal(t *testing.T, err error) *module.Refused {
	t.Helper()
	var refused *module.Refused
	if !errors.As(err, &refused) {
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
