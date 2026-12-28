package moduletest_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// club is a module that somebody of the company signs in for.
const club = "testdata/club.yaml"

// joins is a program that says which sign-in it was told of, what the vendor read of its
// request, and how often it was asked since that was another.
func joins(said *string) module.Program {
	return module.Program{Company: func(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
		asked := 0
		if _, err := run.Recall(ctx, "asked", &asked); err != nil {
			return module.CompanyAnswer{}, err
		}
		*said = fmt.Sprintf("%v, %d: %s", q.Company["token"], asked, says(run.HTTP("company").Get("https://club.example.com/api/club")))
		return module.CompanyAnswer{}, run.Remember(ctx, "asked", asked+1)
	}}
}

// signs says who signed a request, and has the token in a sentence that no program may read.
func signs(w http.ResponseWriter, r *http.Request) {
	fmt.Fprint(w, "signed with "+r.Header.Get("Authorization"))
}

// A PROGRAM HEARS THAT SOMEBODY SIGNED IN and never reads the token, which its requests go
// out with. What it learnt as one person is forgotten once another one signed in.
func TestAProgramIsToldThatSomebodySignedIn(t *testing.T) {
	said := ""
	engine := moduletest.New(t, club, joins(&said), http.HandlerFunc(signs))
	engine.Given = module.Values{"client_id": "crewlet", "client_secret": "the-apps-secret", "token": "adas-token"}
	for _, step := range []struct{ token, want string }{
		{"adas-token", "true, 0: signed with Bearer [withheld]"},
		{"adas-token", "true, 1: signed with Bearer [withheld]"},
		{"bobs-token", "true, 0: signed with Bearer [withheld]"},
	} {
		engine.Given["token"] = step.token
		if _, err := engine.Company(false); err != nil || said != step.want {
			t.Errorf("with %s it says %q (%v), want %q", step.token, said, err, step.want)
		}
	}
}

// NOTHING IS ASKED BEFORE SOMEBODY SIGNED IN, unless some of the module works without: then
// the program is told of nobody, and a request that needs the sign-in is not sent.
func TestNobodyHasSignedIn(t *testing.T) {
	said := ""
	given := func() module.Values { return module.Values{"client_id": "crewlet", "client_secret": "the-apps-secret"} }
	engine := moduletest.New(t, club, joins(&said), http.HandlerFunc(nobody))
	engine.Given = given()
	const first = "the engine asks nothing yet: nobody has signed in for token"
	for _, test := range []bool{false, true} {
		if _, err := engine.Company(test); err == nil || err.Error() != first || said != "" {
			t.Errorf("it says %v, want %s, and the program heard %q", err, first, said)
		}
	}
	engine.Given["token"] = ""
	if _, err := engine.Company(false); err == nil || !strings.Contains(err.Error(), "token is no token: give the one that a sign-in brought") {
		t.Errorf("an empty token says %v", err)
	}

	engine = moduletest.New(t, definedFrom(t, club, "scopes: [members.read]\n", "scopes: [members.read]\n        optional: true\n"), joins(&said), http.HandlerFunc(nobody))
	engine.Given = given()
	const without = `{company.token} has no value yet, and "company" can't sign without it`
	if _, err := engine.Company(false); err != nil || !strings.HasPrefix(said, "<nil>, 0: ") || !strings.Contains(said, without) {
		t.Errorf("without one that is optional it says %q (%v), want %s", said, err, without)
	}
}

// A PRODUCT SIGNS WITH ITS MODULE'S SIGN-IN, and waits for it as the module does.
func TestAProductSignsWithItsModulesSignIn(t *testing.T) {
	at := t.TempDir()
	if err := os.CopyFS(at, os.DirFS(office)); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(at, "module.yaml")
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	signed := strings.NewReplacer("    key: {kind: secret, label: Key}\n", "", "  keeps:\n    owner:", `  keeps:
    key:
      label: Sign in to the office
      secret: true
      sign_in:
        authorize: https://eu.office.example.com/oauth/authorize
        token: https://eu.office.example.com/oauth/token
        client: {id: "{company.tenant}"}
    owner:`).Replace(string(text))
	if signed == string(text) {
		t.Fatal("the office has neither its key nor what it keeps where this test looks for them")
	}
	if err := os.WriteFile(file, []byte(signed), 0o600); err != nil {
		t.Fatal(err)
	}

	p := wholeOffice(new([]module.Beside))
	p.Products["office_mail"].Tools["find_mail"] = func(_ context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
		return fmt.Sprintf("%v: %s", q.Base["key"], says(run.HTTP("company").Get(officeAt+"mails"))), nil
	}
	engine := moduletest.New(t, file, p, http.HandlerFunc(signs))
	mail := engine.Product("office_mail")
	engine.Given = module.Values{"tenant": "acme", "region": "europe"}
	mail.Given["domain"], mail.Agents["ada"] = "acme.example", &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
	words := map[string]any{"words": "invoice"}
	const first = "the engine asks nothing yet, as the connection to office is not set up: nobody has signed in for key"
	if _, err := mail.Tool("ada", "find_mail", words); err == nil || err.Error() != first {
		t.Errorf("before anybody signed in it says %v, want %s", err, first)
	}
	engine.Given["key"] = "adas-sign-in"
	if got, err := mail.Tool("ada", "find_mail", words); err != nil || got != "true: signed with Bearer [withheld]" {
		t.Errorf("the product's request says %q (%v)", got, err)
	}
}
