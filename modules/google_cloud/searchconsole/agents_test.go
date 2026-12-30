package searchconsole

import (
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// AN AGENT HAS AN ACCOUNT OF ITS OWN, signed in as only by Crewlet, and a person is told which
// one to add to which property, and as what.
func TestAnAgentsAccountIsMadeAndAPersonAddsIt(t *testing.T) {
	e, g := company(t)
	ada := &moduletest.Agent{Given: signs("ada"), Access: module.Access{Level: "operate", Scope: []string{shop, domain}}}
	e.Agents["ada"] = ada
	did, err := e.Change("ada", "create")
	if err != nil || len(did) != 3 {
		t.Fatalf("a create does %+v, %v", did, err)
	}
	a := g.Find(did[0].ID)
	if a == nil || a.Mark != growth.Mark("ada") || did[0].Name != a.Email || ada.Given.Text("account_id") != a.ID || !a.Lets() {
		t.Fatalf("Ada's account is %+v, and kept is %q", a, ada.Given.Text("account_id"))
	}
	waits := did[2].Waits
	if waits == nil || waits.For != "Make "+a.Email+" a Full user of "+shop+", "+domain || waits.URL != users+"?resource_id=https%3A%2F%2Fwww.example.com%2F" {
		t.Fatalf("a person reads %+v", waits)
	}

	// Only one is done, and the other as less than the agent is to have.
	g.Gives(a.Email, shop, "siteFullUser")
	has := look(t, e)
	if !slices.Equal(has.Scope, []string{shop}) || has.Level != "operate" || !has.On {
		t.Errorf("with one property it has %+v", has)
	}
	g.Gives(a.Email, domain, "siteRestrictedUser")
	if has = look(t, e); len(has.Scope) != 2 || has.Level != "read" {
		t.Errorf("with a right that is less it has %+v", has)
	}
	if did, err = e.Change("ada", "level"); err != nil || did[0].Waits == nil || did[0].Waits.For != "Make "+a.Email+" a Full user of "+domain {
		t.Errorf("a person reads %+v, %v", did, err)
	}
	g.Gives(a.Email, domain, "siteOwner")
	if did, err = e.Change("ada", "scope"); err != nil || did[0].Waits != nil {
		t.Errorf("with all of it there is still %+v to do, %v", did, err)
	}
	if has = look(t, e); has.Level != "operate" {
		t.Errorf("an owner has %+v, and the Indexing API takes no other", has)
	}
	ada.Level = "read"
	if has = look(t, e); has.Level == "read" {
		t.Errorf("an owner counts as somebody who only reads: %+v", has)
	}
}

func look(t *testing.T, e *moduletest.Engine) module.Account {
	t.Helper()
	all, err := e.Accounts()
	if err != nil || all["ada"].Refused != nil || all["ada"].Failed != "" {
		t.Fatalf("Ada's account can't be read: %+v, %v", all["ada"], err)
	}
	return all["ada"]
}

// NO ACCOUNT IS TAKEN BY ITS NAME ALONE: anybody who may make accounts could have made it, and
// would sign in as the agent.
func TestAnAccountOfThatNameIsNotTaken(t *testing.T) {
	for name, mark := range map[string]string{"somebody's": "For the website", "another agent's": growth.Mark("bob"), "one that says it is": growth.Mark("ada")} {
		e, g := company(t)
		e.Agents["ada"] = &moduletest.Agent{Given: signs("ada"), Access: module.Access{Level: "read", Scope: []string{shop}}}
		if _, err := e.Change("ada", "create"); err != nil {
			t.Fatal(err)
		}
		a := g.Accounts[0]
		a.Mark, a.Policy = mark, nil
		e.Agents["ada"] = &moduletest.Agent{Given: signs("ada"), Access: module.Access{Level: "read", Scope: []string{shop}}}
		_, err := e.Change("ada", "create")
		growthtest.Refused(t, err, "already has an account "+a.Email)
		if a.Policy != nil {
			t.Errorf("%s: Crewlet signs in as it", name)
		}
	}
}

// GOOGLE SAYS NO TO A TOKEN where somebody took Crewlet's right to it away. The next sync gives
// it back, since nothing else would.
func TestALostRightToSignInIsGivenBack(t *testing.T) {
	e, g := working(t, "operate", shop)
	a := g.Accounts[0]
	a.Policy = obj{"etag": "e-1", "version": 3.0, "bindings": []any{obj{"role": "roles/viewer", "members": []any{"user:jane@example.com"}}}}
	if has := look(t, e); len(has.Scope) != 0 || has.Level != "operate" {
		t.Fatalf("without the right it has %+v", has)
	}
	did, err := e.Change("ada", "scope")
	if err != nil || did[0].Waits != nil || did[0].Settles == 0 || !a.Lets() {
		t.Fatalf("the change did %+v, %v, and the policy is %v", did, err, a.Policy)
	}
	if a.Policy["etag"] != "e-1" || len(a.Policy["bindings"].([]any)) != 2 {
		t.Errorf("the policy is written back as %v", a.Policy)
	}
	if has := look(t, e); !slices.Equal(has.Scope, []string{shop}) {
		t.Errorf("with it back it has %+v", has)
	}
}

func TestAnAccountIsTurnedOffAndDeleted(t *testing.T) {
	e, g := working(t, "read", shop)
	e.Agents["ada"].Off = true
	did, err := e.Change("ada", "disable")
	if err != nil || !did[0].Off || !g.Accounts[0].Off {
		t.Fatalf("it is turned off with %+v, %v", did, err)
	}
	if did, err = e.Change("ada", "remove"); err != nil || !did[0].Gone || len(g.Accounts) != 0 {
		t.Fatalf("it is deleted with %+v, %v", did, err)
	}
}

// An agent can be given what the company names, or else what its reader sees.
func TestWhatAnAgentCanBeGiven(t *testing.T) {
	e, g := company(t)
	reader := growthtest.Reader
	scope := func() *module.ScopeOffer {
		t.Helper()
		offer, err := e.Options()
		if err != nil {
			t.Fatal(err)
		}
		return offer.Scope
	}
	if s := scope(); !s.Open || len(s.Entries) != 0 || !strings.Contains(s.WhyNot, reader) {
		t.Errorf("before there is a reader: %+v", s)
	}
	e.Given["reader_id"] = "1"
	g.Gives(reader, shop, "siteRestrictedUser")
	g.Gives(reader, domain, "siteFullUser")
	g.Gives(reader, theirs, "siteUnverifiedUser")
	if s := scope(); !s.Open || s.WhyNot != "" || len(s.Entries) != 2 || s.Entries[1].Value != domain || s.Entries[1].Label != "example.org" {
		t.Errorf("the reader sees %+v", s)
	}
	e.Given["sites"] = []any{shop}
	if s := scope(); s.Open || len(s.Entries) != 1 || s.Entries[0].Value != shop {
		t.Errorf("with one that the company names: %+v", s)
	}
}

// The company's check turns the APIs on and makes the reader. A test only looks.
func TestTheCompanysCheck(t *testing.T) {
	e, g := company(t)
	answer, err := e.Company(true)
	if err != nil || len(answer.Found) != 1 || len(g.Writes) != 0 || len(answer.Keep) != 0 {
		t.Fatalf("a test finds %+v, %v, and writes %v", answer, err, g.Writes)
	}
	// Crewlet turns them on itself, so nobody is sent to a page of Google's for it.
	if f := answer.Found[0]; f.Title != "APIs that are off" || !strings.Contains(f.Said, "searchconsole.googleapis.com") || f.Remedy != "Save the form, and Crewlet turns on what is off" || f.URL != "" {
		t.Errorf("a test finds %+v", f)
	}
	if answer, err = e.Company(false); err != nil {
		t.Fatal(err)
	}
	if len(answer.Found) != 1 || answer.Found[0].Title != "APIs that were just turned on" || !strings.HasPrefix(answer.Found[0].Remedy, "Wait a few minutes") || answer.Found[0].URL != "" {
		t.Errorf("a save finds %+v", answer.Found)
	}
	if len(g.Accounts) != 1 || answer.Keep["reader_id"] != g.Accounts[0].ID || !g.Accounts[0].Lets() || !g.APIs["indexing.googleapis.com"] {
		t.Fatalf("it keeps %v of %+v, with the APIs %v", answer.Keep, g.Accounts, g.APIs)
	}
	e.Given["reader_id"] = g.Accounts[0].ID
	g.Writes = nil
	if answer, err = e.Company(false); err != nil || len(answer.Found) != 0 || len(answer.Keep) != 0 {
		t.Errorf("the next one finds %+v, %v", answer, err)
	}
	if slices.ContainsFunc(g.Writes, func(at string) bool { return !strings.HasSuffix(at, ":getIamPolicy") }) {
		t.Errorf("the next one writes %v", g.Writes)
	}
	// Somebody deletes it, and another product makes it anew.
	g.Accounts[0].ID = "2000"
	if answer, err = e.Company(false); err != nil || answer.Keep["reader_id"] != "2000" || len(g.Accounts) != 1 {
		t.Errorf("after another one took its place it keeps %v, %v", answer.Keep, err)
	}
	g.Accounts[0].Mark = "Ours"
	_, err = e.Company(false)
	growthtest.Refused(t, err, "Crewlet did not make")
}
