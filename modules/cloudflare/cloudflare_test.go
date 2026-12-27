package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const companyToken = "company-token"

// cloudflare is a stand-in for Cloudflare's API with one account. It is held to what
// theirs does: a listing comes in pages, a token's value is shown once, and an update
// replaces the whole token.
type cloudflare struct {
	t   *testing.T
	now func() time.Time

	mu      sync.Mutex
	groups  []group
	zones   []zone
	tokens  map[string]*token // by id
	values  map[string]string // the token that a value signs in as
	records map[string][]map[string]any
	packs   map[string][]map[string]any
	things  map[string][]map[string]any // Workers, Pages, Tunnels and buckets, by their path

	// answers are what a request is answered with in place of the above, by its method
	// and path under the account, and the token it is signed with if one is named.
	answers map[string]answer

	endless bool // a listing has no end, and says none

	hides bool // Cloudflare doesn't show the company's token what it holds
	made  int
	asked []string // each request but the reads of the account's permissions and zones
}

type answer struct {
	status int
	body   string
	after  bool // it is done all the same, and only the answer is this
	cut    bool // the line breaks, and there is no answer
}

func refusal(status int, code int, said string) answer {
	return answer{status: status, body: fmt.Sprintf(`{"success":false,"errors":[{"code":10000,"message":"Authentication error","error_chain":[{"code":%d,"message":%q}]}],"result":null}`, code, said)}
}

func newCloudflare(t *testing.T, now func() time.Time) *cloudflare {
	c := &cloudflare{t: t, now: now, groups: offered(), zones: slices.Clone(twoZones), tokens: map[string]*token{}, values: map[string]string{companyToken: "t-company"},
		records: map[string][]map[string]any{}, packs: map[string][]map[string]any{}, things: map[string][]map[string]any{}, answers: map[string]answer{}}
	c.tokens["t-company"] = &token{ID: "t-company", Name: "Crewlet", Status: active, Policies: c.whole()}
	return c
}

// whole is all of the account's permissions but the ones the atlas could do with.
func (c *cloudflare) whole(but ...string) []policy {
	for _, p := range atlasPermissions {
		but = append(but, p.name)
	}
	var of []groupRef
	for _, g := range c.groups {
		if !slices.Contains(but, g.Name) {
			of = append(of, groupRef{ID: g.ID})
		}
	}
	return []policy{{Effect: "allow", Groups: of, Resources: map[string]any{onAccount + "." + account: "*"}}}
}

// lacks takes permissions off the company's token.
func (c *cloudflare) lacks(names ...string) { c.tokens["t-company"].Policies = c.whole(names...) }

func (c *cloudflare) say(w http.ResponseWriter, result any, info string) {
	b, err := json.Marshal(result)
	if err != nil {
		c.t.Error(err)
	}
	fmt.Fprintf(w, `{"success":true,"errors":[],"messages":[],"result":%s%s}`, b, info)
}

// page is one page of a listing.
func page[T any](c *cloudflare, w http.ResponseWriter, q url.Values, most int, rows []T) {
	n, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("per_page"))
	if n < 1 || size < 1 || size > most {
		c.t.Errorf("a page %q of %q, and this list has at most %d", q.Get("page"), q.Get("per_page"), most)
		size, n = most, 1
	}
	if c.endless {
		c.say(w, slices.Repeat(rows[:1], size), "")
		return
	}
	from := min((n-1)*size, len(rows))
	to := min(from+size, len(rows))
	c.say(w, append([]T{}, rows[from:to]...), fmt.Sprintf(`,"result_info":{"page":%d,"per_page":%d,"count":%d,"total_count":%d}`, n, size, to-from, len(rows)))
}

func (c *cloudflare) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	path, ok := strings.CutPrefix(r.URL.String(), base)
	if !ok {
		c.t.Errorf("a request to %s", r.URL)
	}
	path, _, _ = strings.Cut(path, "?")
	path = strings.TrimPrefix(path, "/accounts/"+account)
	what, q := r.Method+" "+path, r.URL.Query()
	if path != "/zones" && path != "/tokens/permission_groups" && path != "/tokens/verify" {
		c.asked = append(c.asked, what)
	}
	signed := c.tokens[c.values[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]]
	if signed == nil || signed.ended(c.now()) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, refusal(0, 1000, "Invalid API Token").body)
		return
	}
	given, instead := c.answers[what]
	if instead && !given.after {
		w.WriteHeader(given.status)
		fmt.Fprint(w, given.body)
		return
	}
	if instead {
		c.serve(discard{http.Header{}}, r, path, q, signed)
		if given.cut {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(given.status)
		fmt.Fprint(w, given.body)
		return
	}
	c.serve(w, r, path, q, signed)
}

type discard struct{ h http.Header }

func (d discard) Header() http.Header         { return d.h }
func (d discard) Write(b []byte) (int, error) { return len(b), nil }
func (d discard) WriteHeader(int)             {}

func (c *cloudflare) serve(w http.ResponseWriter, r *http.Request, path string, q url.Values, signed *token) {
	part := strings.Split(strings.Trim(path, "/"), "/")
	switch what := r.Method + " " + path; {
	case what == "GET ":
		c.say(w, map[string]any{"id": account, "name": "Acme"}, "")
	case what == "GET /tokens/verify":
		c.say(w, map[string]any{"id": signed.ID, "status": signed.Status}, "")
	case what == "GET /tokens/permission_groups":
		page(c, w, q, aPage, c.groups)
	case what == "GET /zones":
		if q.Get("account.id") != account {
			c.t.Errorf("the zones of the account %q are asked for", q.Get("account.id"))
		}
		if name := q.Get("name"); name != "" {
			// It answers more than it was asked for, which the program has to notice.
			c.say(w, c.zones, "")
			return
		}
		page(c, w, q, aPage, c.zones)
	case part[0] == "zones" && part[len(part)-1] == "dns_records":
		var of []map[string]any
		for _, rec := range c.records[part[1]] {
			if (q.Get("type") == "" || rec["type"] == q.Get("type")) && (q.Get("name") == "" || rec["name"] == q.Get("name")) {
				of = append(of, rec)
			}
		}
		page(c, w, q, recordsAPage, of)
	case part[0] == "zones" && part[len(part)-1] == "certificate_packs":
		page(c, w, q, aPage, c.packs[part[1]])
	case path == "/pages/projects":
		page(c, w, q, pagesAPage, c.things[path])
	case path == "/cfd_tunnel":
		page(c, w, q, aPage, c.things[path])
	case path == "/workers/scripts":
		c.say(w, c.things[path], "")
	case path == "/r2/buckets":
		at, _ := strconv.Atoi(q.Get("cursor"))
		next := ""
		if at+1 < len(c.things[path]) {
			next = strconv.Itoa(at + 1)
		}
		c.say(w, map[string]any{"buckets": c.things[path][min(at, len(c.things[path])):min(at+1, len(c.things[path]))]}, `,"result_info":{"cursor":"`+next+`"}`)
	case part[0] == "tokens":
		c.token(w, r, part[1:], signed)
	default:
		c.t.Errorf("Cloudflare has no %s", what)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (c *cloudflare) token(w http.ResponseWriter, r *http.Request, part []string, signed *token) {
	no := func(a answer) {
		w.WriteHeader(a.status)
		fmt.Fprint(w, a.body)
	}
	if len(part) == 0 {
		if r.Method == http.MethodGet {
			var all []*token
			for _, t := range c.tokens {
				all = append(all, t)
			}
			slices.SortFunc(all, func(a, b *token) int { return strings.Compare(a.ID, b.ID) })
			page(c, w, r.URL.Query(), aPage, all)
			return
		}
		t := c.body(r)
		c.made++
		t.ID, t.Made = fmt.Sprintf("t-%d", c.made), c.now().UTC().Truncate(time.Second)
		if t.Status == "" {
			t.Status = active
		}
		c.tokens[t.ID] = &t
		value := t.ID + "-value-1"
		c.values[value] = t.ID
		c.say(w, struct {
			token
			Value string `json:"value"`
		}{t, value}, "")
		return
	}
	t := c.tokens[part[0]]
	switch {
	case t == nil:
		no(refusal(http.StatusNotFound, 1001, "Token not found"))
	case t == signed && c.hides:
		no(refusal(http.StatusForbidden, 9109, "Unauthorized to access requested resource"))
	case len(part) == 2 && part[1] == "value" && r.Method == http.MethodPut:
		n := 1
		for v, of := range c.values {
			if of == t.ID {
				n++
				delete(c.values, v)
			}
		}
		value := fmt.Sprintf("%s-value-%d", t.ID, n+c.made)
		c.values[value] = t.ID
		c.say(w, value, "")
	case r.Method == http.MethodGet:
		c.say(w, t, "")
	case r.Method == http.MethodPut:
		now := c.body(r)
		now.ID, now.Made = t.ID, t.Made
		*t = now
		c.say(w, t, "")
	case r.Method == http.MethodDelete:
		delete(c.tokens, t.ID)
		c.say(w, map[string]string{"id": t.ID}, "")
	default:
		c.t.Errorf("Cloudflare has no %s of a token", r.Method)
	}
}

// body is the token that a request writes, held to what theirs takes.
func (c *cloudflare) body(r *http.Request) token {
	var sent map[string]json.RawMessage
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&sent); err != nil {
		c.t.Errorf("a token is written with no JSON: %v", err)
	}
	for k := range sent {
		if !slices.Contains([]string{"name", "policies", "expires_on", "status"}, k) {
			c.t.Errorf("a token is written with %q", k)
		}
	}
	whole, _ := json.Marshal(sent)
	var t token
	if err := json.Unmarshal(whole, &t); err != nil || t.Name == "" || len(t.Policies) == 0 {
		c.t.Errorf("a token is written as %s: %v", whole, err)
	}
	for _, p := range t.Policies {
		if len(p.Groups) == 0 || len(p.Resources) == 0 {
			c.t.Errorf("a statement of nothing is written: %+v", p)
		}
	}
	return t
}

// did are the requests that were not a read.
func (c *cloudflare) did() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var of []string
	for _, a := range c.asked {
		if !strings.HasPrefix(a, "GET ") {
			of = append(of, a)
		}
	}
	return of
}
