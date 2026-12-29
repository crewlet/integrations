package main

import (
	"bytes"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	notes = "6763222842" // Ada's app
	atlas = "1234567890" // one of the same team, and not Ada's
	team  = "57246542-96fe-1a63-e053-0824d011072a"
	adas  = "ADAS000001"
)

// thing is a resource of the fake Apple.
type thing struct {
	attributes map[string]any
	relations  map[string]any // a ref, a []ref or nil
}

// store is App Store Connect as far as the tests need it. It holds each key to the roles
// that Apple publishes, and says what stands where from its things alone.
type store struct {
	t *testing.T

	mu     sync.Mutex
	roles  map[string]string // by key ID
	things map[ref]thing
	files  map[string][]byte // an answer that is no JSON:API, by its path
	refuse map[string]string // Apple's code and status by path, such as "403 FORBIDDEN.X"
	header http.Header
	reads  []string
	writes []string
}

func newStore(t *testing.T) *store {
	s := &store{t: t, roles: map[string]string{adas: apple.RoleAppManager}, things: map[ref]thing{}, files: map[string][]byte{}, refuse: map[string]string{}, header: http.Header{}}
	s.things[ref{"apps", notes}] = thing{attributes: map[string]any{"name": "Field Notes", "bundleId": "com.example.notes", "sku": "NOTES"}}
	s.things[ref{"apps", atlas}] = thing{attributes: map[string]any{"name": "Field Maps", "bundleId": "com.example.maps", "sku": "MAPS"}}
	s.things[ref{"appCategories", "GAMES"}] = thing{}
	return s
}

// put adds a thing with what it belongs to.
func (s *store) put(typ, id string, attributes, relations map[string]any) {
	s.things[ref{typ, id}] = thing{attributes, relations}
}

func (s *store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fail := func(status int, code, detail string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{"code": code, "title": "No", "detail": detail}}})
	}
	for name, values := range s.header {
		w.Header()[name] = values
	}
	steps := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	template := slices.Clone(steps)
	if len(template) > 2 {
		template[2] = "{id}"
	}
	var op apple.Operation
	for _, one := range apple.Operations {
		if one.Method == r.Method && one.Path == "/"+strings.Join(template, "/") {
			op = one
		}
	}
	role := s.roles[s.keyOf(r)]
	switch code, set := s.refuse[r.URL.Path]; {
	case r.URL.Host != "" && r.URL.Host != "api.appstoreconnect.apple.com":
		s.t.Errorf("a request goes to %s", r.URL.Host)
	case role == "":
		fail(401, "NOT_AUTHORIZED", "Provide a properly configured and signed bearer token.")
		return
	case set:
		status, _ := strconv.Atoi(code[:3])
		fail(status, code[4:], "Something else.")
		return
	case op.ID == "":
		s.t.Errorf("Apple has no %s %s", r.Method, r.URL.Path)
		fail(404, "PATH_ERROR", "The path does not match a defined resource type.")
		return
	case !op.Permits(role):
		fail(403, "FORBIDDEN_ERROR", "The API key in use does not allow this request")
		return
	}
	if r.Method != http.MethodGet {
		body, _ := io.ReadAll(r.Body)
		s.writes = append(s.writes, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		if r.Method == http.MethodDelete || len(steps) > 3 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"type": steps[1], "id": "new-1", "attributes": map[string]any{"state": "PENDING_PUBLISH"}}})
		return
	}
	s.reads = append(s.reads, r.URL.Path)
	if file, there := s.files[r.URL.Path]; there {
		if want := apple.Shapes()[op.ID].Accept; want != "" && r.Header.Get("Accept") != want {
			fail(406, "NOT_ACCEPTABLE", "Not that type.")
			return
		}
		_, _ = w.Write(file)
		return
	}
	s.shows(w, r.URL, steps, fail)
}

// keyOf is the key that signed a request, whose token has to be for that request alone.
func (s *store) keyOf(r *http.Request) string {
	parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
	if len(parts) != 3 {
		return ""
	}
	var head struct{ Kid string }
	var claims struct {
		Iss, Aud string
		Scope    []string
	}
	for i, to := range []any{&head, &claims} {
		text, err := base64.RawURLEncoding.DecodeString(parts[i])
		if err != nil || json.Unmarshal(text, to) != nil {
			return ""
		}
	}
	if claims.Iss != team || claims.Aud != "appstoreconnect-v1" || len(claims.Scope) != 1 || !strings.HasPrefix(claims.Scope[0], r.Method+" "+r.URL.EscapedPath()) {
		s.t.Errorf("a token is for %+v, and the request is %s %s", claims, r.Method, r.URL)
	}
	return head.Kid
}

// shows answers a read: a thing, what a relation of it leads to, or all of a type.
func (s *store) shows(w http.ResponseWriter, u *url.URL, steps []string, fail func(int, string, string)) {
	include := strings.Split(u.Query().Get("include"), ",")
	as := func(r ref) map[string]any {
		of := s.things[r]
		relations := map[string]any{}
		for name, to := range of.relations {
			relation := map[string]any{"links": map[string]any{"related": origin + "/" + steps[0] + "/" + r.Type + "/" + r.ID + "/" + name}}
			if slices.Contains(include, name) {
				relation["data"] = to
			}
			relations[name] = relation
		}
		return map[string]any{"type": r.Type, "id": r.ID, "attributes": of.attributes, "relationships": relations, "links": map[string]any{"self": origin + u.Path}}
	}
	var all []ref
	switch {
	case len(steps) == 2:
		for r := range s.things {
			if r.Type == steps[1] {
				all = append(all, r)
			}
		}
		slices.SortFunc(all, func(a, b ref) int { return strings.Compare(a.ID, b.ID) })
	default:
		it, there := s.things[ref{steps[1], steps[2]}]
		if !there {
			fail(404, "NOT_FOUND", "There is no resource of type '"+steps[1]+"' with id '"+steps[2]+"'")
			return
		}
		if len(steps) == 3 {
			var included []any
			for _, name := range include {
				if to, ok := it.relations[name].(ref); ok {
					included = append(included, as(to))
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": as(ref{steps[1], steps[2]}), "included": included, "links": map[string]any{"self": u.Path}})
			return
		}
		where := u.Query().Get("filter[territory]")
		below := steps[len(steps)-1]
		if steps[1] == "subscriptions" && below == "pricePoints" && where == "" {
			// Apple's page says that it will be refused, and not with which words.
			fail(400, "PARAMETER_ERROR.REQUIRED", "The parameter 'filter[territory]' is required.")
			return
		}
		switch to := it.relations[below].(type) {
		case ref:
			_ = json.NewEncoder(w).Encode(map[string]any{"data": as(to)})
			return
		case []ref:
			all = slices.Clone(to)
		}
		if where != "" {
			all = slices.DeleteFunc(all, func(r ref) bool {
				in, _ := s.things[r].relations["territory"].(ref)
				return !slices.Contains(strings.Split(where, ","), in.ID)
			})
		}
	}
	limit, first := 20, 0
	if n, err := strconv.Atoi(u.Query().Get("limit")); err == nil {
		limit = n
	}
	if n, err := strconv.Atoi(u.Query().Get("cursor")); err == nil {
		first = n
	}
	links := map[string]any{"self": u.Path}
	last := min(first+limit, len(all))
	if last < len(all) {
		links["next"] = origin + u.Path + "?cursor=" + strconv.Itoa(last)
	}
	data, included := []any{}, []any{}
	for _, r := range all[first:last] {
		data = append(data, as(r))
		for _, name := range include {
			if to, ok := s.things[r].relations[name].(ref); ok {
				included = append(included, as(to))
			}
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "included": included, "links": links, "meta": map[string]any{"paging": map[string]any{"total": len(all)}}})
}

var pemKey = sync.OnceValue(func() string {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	text, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: text}))
})

// company is a company with Ada, at that level and with the app Field Notes.
func company(t *testing.T, s *store, level string) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, "module.yaml", program, s)
	engine.Given["issuer_id"] = team
	engine.Agents["ada"] = &moduletest.Agent{
		Given:  module.Values{"key": pemKey(), "key_id": adas},
		Access: module.Access{Level: level, Scope: []string{notes}},
	}
	return engine
}

func zipped(t *testing.T, lines ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	if _, err := io.WriteString(z, strings.Join(lines, "\n")+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// refusal is what err says, or a failure where there is none.
func refusal(t *testing.T, err error, says string) {
	t.Helper()
	if err == nil {
		t.Fatalf("it is not refused, and should be with %q", says)
	}
	if !strings.Contains(err.Error(), says) {
		t.Fatalf("it is refused with %q, which does not say %q", err, says)
	}
}
