package growth_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/analytics"
	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
	"github.com/crewlet/integrations/modules/google_cloud/searchconsole"
)

const site, property = "https://www.example.com/", "101"

// both is Acme with two of the products connected and Ada on at Search Console, which made her
// account.
func both(t *testing.T) (console, visits *moduletest.Engine, g *growthtest.Google) {
	t.Helper()
	e, g := growthtest.Several(t, "..", map[string]module.Program{"search_console": searchconsole.Program(), "google_analytics": analytics.Program()})
	g.Product = func(string, string, *http.Request, growthtest.Obj) (int, any) { return 200, nil }
	console, visits = e.Product("search_console"), e.Product("google_analytics")
	// She is on at Google Cloud too, where she has another account.
	e.Agents["ada"] = &moduletest.Agent{}
	console.Agents["ada"] = &moduletest.Agent{Given: growthtest.Tokens("ada", "read", "manage", "prove", "own", "index"),
		Access: module.Access{Level: "read", Scope: []string{site}}}
	change(t, console, "create")
	if len(g.Accounts) != 1 {
		t.Fatalf("Ada has the accounts %v", g.Accounts)
	}
	return console, visits, g
}

func on(level string) *moduletest.Agent {
	return &moduletest.Agent{Given: growthtest.Tokens("ada", "read", "edit", "users", "members", "chat"),
		Access: module.Access{Level: level, Scope: []string{property}}}
}

func change(t *testing.T, e *moduletest.Engine, what string) []module.ChangeAnswer {
	t.Helper()
	did, err := e.Change("ada", what)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	return did
}

// AN AGENT IS ONE ACCOUNT AT ALL OF THE PRODUCTS. The first makes it, the others take it up, and
// it is turned off and deleted with the last of them.
func TestTheProductsShareAnAgentsAccount(t *testing.T) {
	console, visits, g := both(t)
	account := g.Accounts[0]
	ada := on("read")
	visits.Agents["ada"] = ada
	if did := change(t, visits, "create"); len(g.Accounts) != 1 || did[0].ID != account.ID || ada.Given.Text("account_id") != account.ID {
		t.Fatalf("Analytics took %+v, and there are %d accounts", did[0], len(g.Accounts))
	}

	// She is off at one of them, and it stays on for the other.
	console.Agents["ada"].Off = true
	if did := change(t, console, "disable"); !did[0].Off || account.Off || !strings.Contains(did[0].Did, "still needs for google analytics") {
		t.Errorf("turned off at Search Console it did %+v, and the account is %+v", did, account)
	}
	all, err := console.Accounts()
	if err != nil || !all["ada"].There || all["ada"].On {
		t.Errorf("Search Console says of her %+v, %v", all["ada"], err)
	}
	if did := change(t, console, "remove"); !did[0].Gone || len(g.Accounts) != 1 || !strings.Contains(did[0].Did, "still has for google analytics") {
		t.Errorf("removed at Search Console it did %+v, with %d accounts left", did, len(g.Accounts))
	}

	// What she has at Google Cloud is another account, and keeps this one from nothing.
	delete(console.Agents, "ada")
	ada.Off = true
	if did := change(t, visits, "disable"); !did[0].Off || !account.Off {
		t.Errorf("turned off at the last of them it did %+v, and the account is %+v", did, account)
	}
	if did := change(t, visits, "remove"); !did[0].Gone || len(g.Accounts) != 0 {
		t.Errorf("removed at the last of them it did %+v, with %d accounts left", did, len(g.Accounts))
	}
}

// One that is off is turned on as it is taken up, or the agent could sign in to neither.
func TestAnAccountThatIsOffIsTurnedOnAsItIsTakenUp(t *testing.T) {
	console, visits, g := both(t)
	console.Agents["ada"].Off = true
	change(t, console, "disable")
	if !g.Accounts[0].Off {
		t.Fatal("it is still on")
	}
	visits.Agents["ada"] = on("read")
	if change(t, visits, "create"); g.Accounts[0].Off {
		t.Error("it was taken up and is off")
	}
}

// AN ACCOUNT IS TAKEN UP ONLY WHERE IT SAYS WHOSE IT IS, and not because another product knows
// the agent: somebody could have deleted hers and made one of that name.
func TestAnotherAccountOfHerNameIsNotTakenUp(t *testing.T) {
	_, visits, g := both(t)
	g.Accounts[0].Mark = "For the website"
	visits.Agents["ada"] = on("read")
	_, err := visits.Change("ada", "create")
	growthtest.Refused(t, err, "which Crewlet did not make for this agent")
}

// A RIGHT THAT HOLDS ON A CONDITION MAY END, so Crewlet gives itself one that does not, and leaves
// the other where it is.
func TestARightOnAConditionIsNone(t *testing.T) {
	console, _, g := both(t)
	account := g.Accounts[0]
	bindings, _ := account.Policy["bindings"].([]any)
	bindings[0].(growthtest.Obj)["condition"] = growthtest.Obj{"expression": `request.time < timestamp("2027-01-01T00:00:00Z")`}
	if account.Lets() {
		t.Fatal("this Google takes a right on a condition for one")
	}
	if change(t, console, "scope"); !account.Lets() {
		t.Error("it was left at that")
	}
	if bindings, _ = account.Policy["bindings"].([]any); len(bindings) != 2 || !slices.ContainsFunc(bindings, func(v any) bool { return v.(growthtest.Obj)["condition"] != nil }) {
		t.Errorf("the policy is %v", account.Policy)
	}
}

// Every agent's account says that Crewlet made it, in the words that the setup script looks for.
func TestAnAccountSaysWhoMadeIt(t *testing.T) {
	_, _, g := both(t)
	if a := g.Accounts[0]; a.Mark != growth.Mark("ada") || a.Mark != "Made by Crewlet for its agent ada." || !strings.HasPrefix(a.Email, "cg-ada") {
		t.Errorf("it is %+v", a)
	}
}
