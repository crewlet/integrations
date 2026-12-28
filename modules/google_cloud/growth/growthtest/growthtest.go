// Package growthtest is a Google for the tests of its products: the service accounts of the
// identity project, its APIs, and whose token signs a request. What a product answers its own
// test says.
package growthtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/crewlet/integrations/modules/google_cloud/cloud"
	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// Project is the identity project, and Reader the account that reads for the company.
const (
	Project = "acme-identity"
	Reader  = "crewlet-reader@" + Project + ".iam.gserviceaccount.com"

	// Person is who signs in for the company at a product without an account for each agent,
	// and SignedIn the token that comes of it: e.Given["token"] = growthtest.SignedIn.
	Person   = "ada@example.com"
	SignedIn = "person-token"
)

// Obj is a JSON object.
type Obj = map[string]any

// Account is a service account of the identity project.
type Account struct {
	ID, Email, Mark string
	Off             bool
	Policy          Obj
}

// Lets reports whether Google issues Crewlet tokens of the account.
func (a *Account) Lets() bool {
	if a == nil || a.Off {
		return false
	}
	bindings, _ := a.Policy["bindings"].([]any)
	return slices.ContainsFunc(bindings, func(v any) bool {
		binding, _ := v.(Obj)
		members, _ := binding["members"].([]any)
		return binding["role"] == "roles/iam.serviceAccountTokenCreator" && binding["condition"] == nil &&
			slices.Contains(members, any("serviceAccount:crewlet-provisioner@"+Project+".iam.gserviceaccount.com"))
	})
}

func (a *Account) shown() Obj {
	return Obj{"uniqueId": a.ID, "email": a.Email, "description": a.Mark, "disabled": a.Off}
}

// Google is the fake. A test reads and writes it between the calls of the engine.
type Google struct {
	T testing.TB

	Accounts []*Account
	APIs     map[string]bool

	// Rights are what each account is at each thing of the product, by its email.
	Rights map[string]map[string]string

	// Answers are fixed ones of the product, and Refuse a status and Google's words, each by
	// method and address, without the query.
	Answers map[string]any
	Refuse  map[string]string

	// Reads and Writes are the requests so far, Bodies the last body of each, and Signed whose
	// token signed them, in order.
	Reads, Writes, Signed []string
	Bodies                map[string]Obj

	// Files are the last files sent, each by method and address as in Bodies. A file is the whole
	// body of a call to an address under /upload/.
	Files map[string][]byte

	// Product answers whatever is not fixed, for the account with this email. A nil answer is an
	// empty object, and a string goes out as it is, for a method that answers no JSON.
	Product func(email, at string, r *http.Request, body Obj) (status int, answer any)

	mu   sync.Mutex
	made int
}

// products is the line of the module's file that names them.
var products = regexp.MustCompile(`(?m)^products: .*$`)

// New is a company with one product of the module in dir connected, which this Google answers. The
// module has no other product then, so each one's tests need its own program alone.
func New(t testing.TB, dir, product string, program module.Program) (*moduletest.Engine, *Google) {
	t.Helper()
	e, g := Several(t, dir, map[string]module.Program{product: program})
	return e.Product(product), g
}

// Several is a company with these products connected, for what one does because of another. The
// engine is the module's own, and [moduletest.Engine.Product] is each of theirs.
func Several(t testing.TB, dir string, programs map[string]module.Program) (*moduletest.Engine, *Google) {
	t.Helper()
	named := slices.Sorted(maps.Keys(programs))
	file := filepath.Join(t.TempDir(), "module.yaml")
	if err := os.Mkdir(filepath.Join(filepath.Dir(file), "products"), 0o700); err != nil {
		t.Fatal(err)
	}
	files := []string{"module.yaml"}
	for _, product := range named {
		files = append(files, "products/"+product+".yaml")
	}
	for _, name := range files {
		text, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(filepath.Dir(file), name), products.ReplaceAll(text, []byte("products: ["+strings.Join(named, ", ")+"]")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	g := &Google{T: t, APIs: map[string]bool{}, Rights: map[string]map[string]string{}, Answers: map[string]any{}, Refuse: map[string]string{}, Bodies: map[string]Obj{}, Files: map[string][]byte{}}
	program := cloud.Program()
	program.Products = programs
	e := moduletest.New(t, file, program, g)
	e.Given = module.Values{"identity_project": Project, "provider": "projects/1/locations/global/workloadIdentityPools/crewlet/providers/crewlet",
		"key": aKey(t), "provisioner": "provisioner-token", "federated": "federated-token"}
	for _, product := range named {
		e.Product(product).Given = module.Values{"reader_token": "reader-token"}
	}
	return e, g
}

// aKey is one that the engine makes for the identity project.
func aKey(t testing.TB) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// Tokens are what the engine asks Google for in an agent's name, one for each of these auths,
// whether Google would issue it or not. The one for read is "ada-read".
func Tokens(handle string, auths ...string) module.Values {
	out := module.Values{}
	for _, as := range auths {
		out[as+"_token"] = handle + "-" + as
	}
	return out
}

// Gives makes an account something at a thing of the product.
func (g *Google) Gives(email, at, right string) {
	if g.Rights[email] == nil {
		g.Rights[email] = map[string]string{}
	}
	g.Rights[email][at] = right
}

// Forget drops what was asked so far.
func (g *Google) Forget() { g.Reads, g.Writes, g.Signed = nil, nil, nil }

// Find is the account with that ID or email.
func (g *Google) Find(by string) *Account {
	i := slices.IndexFunc(g.Accounts, func(a *Account) bool { return a.ID == by || a.Email == by })
	if i < 0 {
		return nil
	}
	return g.Accounts[i]
}

func (g *Google) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	status, answer := g.answer(r)
	if status != 0 && status != http.StatusOK {
		w.WriteHeader(status)
	}
	if answer == nil {
		answer = Obj{}
	}
	if text, is := answer.(string); is {
		if _, err := io.WriteString(w, text); err != nil {
			g.T.Errorf("the answer to %s %s: %v", r.Method, r.URL, err)
		}
		return
	}
	if err := json.NewEncoder(w).Encode(answer); err != nil {
		g.T.Errorf("the answer to %s %s: %v", r.Method, r.URL, err)
	}
}

// Fault is an error as Google writes one.
func Fault(status int, words string) (int, any) {
	return status, Obj{"error": Obj{"code": status, "message": words}}
}

func (g *Google) answer(r *http.Request) (int, any) {
	who := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	at := r.Method + " " + r.URL.Host + r.URL.EscapedPath()
	g.Signed = append(g.Signed, who)
	text, err := io.ReadAll(r.Body)
	if err != nil {
		g.T.Errorf("%s: %v", at, err)
	}
	var body Obj
	if strings.HasPrefix(r.URL.Path, "/upload/") {
		g.Files[at] = text
	} else if len(text) > 0 {
		if err = json.Unmarshal(text, &body); err != nil {
			g.T.Errorf("%s sends no JSON: %s", at, text)
		}
		g.Bodies[at] = body
	}
	if r.Method == http.MethodGet {
		g.Reads = append(g.Reads, at)
	} else {
		g.Writes = append(g.Writes, at)
	}
	if no := g.Refuse[at]; no != "" {
		var status int
		if _, err = fmt.Sscan(no, &status); err != nil {
			g.T.Errorf("%s is refused with %q", at, no)
		}
		return Fault(status, no[4:])
	}
	if r.URL.Host == "iam.googleapis.com" || r.URL.Host == "serviceusage.googleapis.com" {
		if who != "provisioner-token" {
			return Fault(401, "Request had invalid authentication credentials.")
		}
		return g.cloud(r, body)
	}
	email := g.signer(who)
	if email == "" {
		return Fault(401, "Request had invalid authentication credentials.")
	}
	if fixed, is := g.Answers[at]; is {
		return 200, fixed
	}
	return g.Product(email, at, r, body)
}

// signer is whose token that is, and nobody's where Google would not have issued it.
func (g *Google) signer(token string) string {
	switch token {
	case "reader-token":
		return Reader
	case SignedIn:
		return Person
	}
	handle, _, _ := strings.Cut(token, "-")
	for _, a := range g.Accounts {
		if strings.HasPrefix(a.Email, "cg-"+handle+"-") && a.Lets() {
			return a.Email
		}
	}
	return ""
}

// cloud answers for the services of the identity project and its accounts.
func (g *Google) cloud(r *http.Request, body Obj) (int, any) {
	rest, is := strings.CutPrefix(r.URL.Path, "/v1/projects/"+Project+"/")
	switch {
	case !is:
	case rest == "services:batchGet":
		all := []Obj{}
		for _, name := range r.URL.Query()["names"] {
			state := "DISABLED"
			if g.APIs[name[strings.LastIndexByte(name, '/')+1:]] {
				state = "ENABLED"
			}
			all = append(all, Obj{"name": name, "state": state})
		}
		return 200, Obj{"services": all}
	case rest == "services:batchEnable":
		ids, _ := body["serviceIds"].([]any)
		for _, v := range ids {
			g.APIs[fmt.Sprint(v)] = true
		}
		return 200, Obj{"name": "operations/1"}
	case rest == "serviceAccounts":
		name, _ := body["accountId"].(string)
		of, _ := body["serviceAccount"].(Obj)
		email := name + "@" + Project + ".iam.gserviceaccount.com"
		if g.Find(email) != nil {
			return Fault(409, "Service account "+name+" already exists within project.")
		}
		g.made++
		a := &Account{ID: fmt.Sprintf("10000000000000000000%d", g.made), Email: email, Mark: fmt.Sprint(of["description"])}
		g.Accounts = append(g.Accounts, a)
		return 200, a.shown()
	case strings.HasPrefix(rest, "serviceAccounts/"):
		by, verb, _ := strings.Cut(strings.TrimPrefix(rest, "serviceAccounts/"), ":")
		return g.account(r.Method, g.Find(by), verb, body)
	}
	g.T.Errorf("Google has no %s %s", r.Method, r.URL)
	return Fault(404, "Not found.")
}

func (g *Google) account(method string, a *Account, verb string, body Obj) (int, any) {
	switch {
	case a == nil:
		return Fault(404, "Unknown service account")
	case verb == "enable" || verb == "disable":
		a.Off = verb == "disable"
		return 200, nil
	case verb == "getIamPolicy":
		return 200, a.Policy
	case verb == "setIamPolicy":
		a.Policy, _ = body["policy"].(Obj)
		return 200, a.Policy
	case method == http.MethodDelete:
		g.Accounts = slices.DeleteFunc(g.Accounts, func(one *Account) bool { return one == a })
		return 200, nil
	}
	return 200, a.shown()
}

// Refused is a check that err is there and says these words.
func Refused(t testing.TB, err error, words string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), words) {
		t.Errorf("it says %v, want %q", err, words)
	}
}
