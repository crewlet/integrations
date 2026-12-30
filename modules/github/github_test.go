package main

import (
	"cmp"
	"crypto/rand"
	"crypto/rsa"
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

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// The API of a made-up server that the company runs itself: nothing in the program may take
// it for github.com's.
const base = "https://github.acme.example/api/v3"

const (
	web = "acme/web"
	bot = "acme-ada[bot]" // the account of ada's app
)

// Commits of the repository.
var (
	newest = strings.Repeat("a1", 20)
	older  = strings.Repeat("b2", 20)
)

// github is a stand-in for GitHub's API. It is held to what theirs does: a listing comes in
// pages, whose last one may be empty, and nothing says how many there are.
type github struct {
	t *testing.T

	mu sync.Mutex

	// answers are what GitHub has at a path, or at a method and a path where it is no GET.
	// Rows are given out in pages, and a function says what comes of being asked.
	answers map[string]any

	// asked are the requests that came, but for the paging of each.
	asked []string
	sent  []string // the bodies of those that had one
}

// no is an answer that is not a yes.
type no struct {
	status int
	said   string
	header map[string]string
}

// raw is one with these very bytes in it.
type raw string

// rows is a listing that some of GitHub's answers have within a member of theirs.
type rows struct {
	in  string
	all []any
}

// logged is one page of a log, which GitHub gives out by a cursor and not by a number: next is
// where the page after it begins, and empty on the last.
type logged struct {
	all  []any
	next string
}

// perApp is what GitHub has for each who asks: ada or bo as itself, or as its app.
type perApp map[string]any

func newGitHub(t *testing.T) *github { return &github{t: t, answers: map[string]any{}} }

func (g *github) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	at, ok := strings.CutPrefix(r.URL.String(), base)
	if !ok {
		g.t.Errorf("a request to %s", r.URL)
	}
	if r.Header.Get("X-GitHub-Api-Version") != apiVersion || !strings.HasPrefix(r.Header.Get("Accept"), "application/vnd.github") {
		g.t.Errorf("%s %s says neither GitHub's version nor how it wants the answer: %v", r.Method, at, r.Header)
	}
	at, _, _ = strings.Cut(at, "?")
	q := r.URL.Query()
	number, size := q.Get("page"), q.Get("per_page")
	q.Del("page")
	q.Del("per_page")
	if rest := q.Encode(); rest != "" {
		at += "?" + rest
	}
	if r.Method != http.MethodGet {
		at = r.Method + " " + at
	}
	who := g.who(r)
	g.asked = append(g.asked, who+" "+at+strings.TrimSuffix(" "+number, " "))
	if body, _ := io.ReadAll(r.Body); len(body) > 0 {
		g.sent = append(g.sent, string(body))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-RateLimit-Remaining", "4999")
	has := g.answers[at]
	if of, ok := has.(perApp); ok {
		has = of[who]
	}
	if event, ok := has.(func() any); ok {
		has = event()
	}
	switch answer := has.(type) {
	case nil:
		g.says(w, no{status: http.StatusNotFound, said: "Not Found"})
	case no:
		g.says(w, answer)
	case raw:
		if strings.Contains(at, "/git/blobs/") && r.Header.Get("Accept") != "application/vnd.github.raw+json" {
			g.has(w, obj{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(answer))})
			return
		}
		_, _ = io.WriteString(w, string(answer))
	case logged:
		if number != "" || size != "100" {
			g.t.Errorf("a page %q of %q of a log", number, size)
		}
		if answer.next != "" {
			path, _, _ := strings.Cut(at, "?")
			w.Header().Set("Link", `<`+base+path+`?per_page=100&cursor=`+answer.next+`>; rel="next", <`+base+path+`?cursor=first>; rel="first"`)
		}
		g.has(w, append([]any{}, answer.all...))
	case rows:
		g.page(w, answer, number, size)
	case []any:
		g.page(w, rows{all: answer}, number, size)
	default:
		g.has(w, answer)
	}
}

// who signed a request: an agent by its token, or its app, by what the app signs itself.
func (g *github) who(r *http.Request) string {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, signed := strings.CutPrefix(token, "ey")
	if !signed {
		return token
	}
	_, claims, _ = strings.Cut(claims, ".")
	claims, _, _ = strings.Cut(claims, ".")
	var of struct {
		Issuer string `json:"iss"`
	}
	text, err := base64.RawURLEncoding.DecodeString(claims)
	if err == nil {
		err = json.Unmarshal(text, &of)
	}
	if err != nil {
		g.t.Errorf("a request is signed with %q: %v", token, err)
	}
	return "app " + of.Issuer
}

func (g *github) says(w http.ResponseWriter, n no) {
	for name, value := range n.header {
		w.Header().Set(name, value)
	}
	w.WriteHeader(n.status)
	g.has(w, map[string]string{"message": n.said, "documentation_url": "https://docs.github.com/rest"})
}

func (g *github) has(w http.ResponseWriter, answer any) {
	if err := json.NewEncoder(w).Encode(answer); err != nil {
		g.t.Error(err)
	}
}

// page is one page of a listing.
func (g *github) page(w http.ResponseWriter, of rows, number, size string) {
	n, _ := strconv.Atoi(cmp.Or(number, "1"))
	most, _ := strconv.Atoi(size)
	if n < 1 || most < 1 || most > 100 {
		g.t.Errorf("a page %q of %q, and GitHub gives 100 rows at the most", number, size)
		n, most = 1, 100
	}
	from := min((n-1)*most, len(of.all))
	got := append([]any{}, of.all[from:min(from+most, len(of.all))]...)
	if of.in == "" {
		g.has(w, got)
		return
	}
	g.has(w, map[string]any{"total_count": len(of.all), of.in: got})
}

// at is where the repository has something.
func (g *github) at(path string, answer any) { g.answers["/repos/"+web+path] = answer }

// were are the requests that came since the last look.
func (g *github) were() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	asked := g.asked
	g.asked = nil
	slices.Sort(asked)
	return asked
}

// aKey is what an app signs with.
var aKey = sync.OnceValue(func() string {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	text, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: text}))
})

// company plays the engine for a company with two agents.
func company(t *testing.T, vendor http.Handler) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, "module.yaml", program, vendor)
	engine.Given = module.Values{"org": "acme", "url": "https://github.acme.example", "api": base}
	for i, handle := range []string{"ada", "bo"} {
		engine.Agents[handle] = &moduletest.Agent{Given: module.Values{
			"app_id": strconv.Itoa(101 + i), "slug": "acme-" + handle, "installation_id": strconv.Itoa(9001 + i), "bot_id": strconv.Itoa(501 + i),
			"private_key": aKey(), "token": handle + "s-token", "webhook_secret": "what-" + handle + "s-app-signs-with",
		}}
	}
	return engine
}

// many are n rows, each of row.
func many(n int, row func(i int) any) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = row(i)
	}
	return out
}

type obj = map[string]any

func by(login string) any {
	if login == "" {
		return nil // what GitHub has where the account is gone
	}
	return obj{"login": login, "id": 7}
}

// refused holds err to be a refusal in these words, with this remedy.
func refused(t *testing.T, err error, said, remedy string) {
	t.Helper()
	var r *module.Refused
	if e, ok := err.(*module.Refused); ok { //nolint:errorlint // the kit hands over what the program told
		r = e
	}
	if r == nil || r.Said != said || r.Remedy != remedy {
		t.Errorf("refused as %+v (%v)\nwant %q\n     %q", r, err, said, remedy)
	}
}

// opens holds the refusal err to lead a person to this page.
func opens(t *testing.T, err error, page string) {
	t.Helper()
	if r, ok := err.(*module.Refused); ok && r.URL != page { //nolint:errorlint // see refused
		t.Errorf("%q leads to %q, want %q", r.Said, r.URL, page)
	}
}

// failed holds err to be a fault, which ends the asking, and to say this.
func failed(t *testing.T, err error, says string) {
	t.Helper()
	if _, no := err.(*module.Refused); err == nil || no || !strings.Contains(err.Error(), says) { //nolint:errorlint // see above
		t.Errorf("it came to %v, want a fault that says %q", err, says)
	}
}

func query(pairs ...string) string {
	q := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		q.Set(pairs[i], pairs[i+1])
	}
	return "?" + q.Encode()
}
