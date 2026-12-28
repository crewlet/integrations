package analytics

import (
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// signedIn is Acme with an Administrator of these signed in, and Ada who is to be on it.
func signedIn(t *testing.T, access module.Access, administers ...string) (*moduletest.Engine, *analytics, *moduletest.Agent) {
	t.Helper()
	e, g := company(t)
	e.Given[asAdministrator] = growthtest.SignedIn
	for _, at := range administers {
		g.Gives(growthtest.Person, at, "admin")
	}
	ada := &moduletest.Agent{Given: growthtest.Tokens("ada", asReader, asEditor, asLister, asManager, asAsker), Access: access}
	e.Agents["ada"] = ada
	return e, g, ada
}

func step(t *testing.T, e *moduletest.Engine, what string) module.ChangeAnswer {
	t.Helper()
	did, err := e.Change("ada", what)
	if err != nil || len(did) == 0 {
		t.Fatalf("%s: %+v, %v", what, did, err)
	}
	return did[len(did)-1]
}

// WITH AN ADMINISTRATOR SIGNED IN NOBODY DOES ANYTHING FOR AN AGENT: its account is added, its role
// follows its level both ways, and what hides something from it stays.
func TestCrewletAddsAnAgentItself(t *testing.T) {
	e, g, ada := signedIn(t, module.Access{Level: "read", Scope: []string{shop, blog}}, shop, blog, "accounts/7")
	if did := step(t, e, "create"); did.Waits != nil || did.Did != "" || did.Settles == 0 {
		t.Fatalf("a person reads %+v", did)
	}
	email := g.Accounts[0].Email
	is := func(want string) {
		t.Helper()
		if g.Rights[email][shop] != want || g.Rights[email][blog] != want {
			t.Errorf("she is %v, want %s at both", g.Rights[email], want)
		}
	}
	is("viewer")
	if has := look(t, e); has.Level != "read" || !slices.Equal(has.Scope, []string{shop, blog}) {
		t.Errorf("she has %+v", has.Access)
	}
	for _, level := range []string{"operate", "administer", "read"} {
		g.Gives(email, shop, strings.ToLower(g.Rights[email][shop])+",no-cost-data")
		g.Gives(email, blog, g.Rights[email][shop])
		ada.Applied, ada.Level = &module.Access{Level: ada.Level, Scope: ada.Scope}, level
		if did := step(t, e, "level"); did.Waits != nil || did.Did != "" {
			t.Errorf("for %s a person reads %+v", level, did)
		}
		is(map[string]string{"operate": "editor", "administer": "editor", "read": "viewer"}[level] + ",no-cost-data")
		if has := look(t, e); has.Level != level {
			t.Errorf("with %s she has %+v", level, has.Access)
		}
		g.Gives(email, shop, strings.TrimSuffix(g.Rights[email][shop], ",no-cost-data"))
	}

	// None of what she does herself goes out with that sign-in.
	g.Forget()
	if _, err := e.Tool("ada", "properties", nil); err != nil || slices.Contains(g.Signed, growthtest.SignedIn) || len(g.Signed) == 0 {
		t.Errorf("her call was signed by %v, %v", g.Signed, err)
	}
}

// GOOGLE'S API CAN'T MAKE ANYBODY A Marketer, so a person does, and Crewlet sees once they have.
func TestAPersonGivesMarketer(t *testing.T) {
	e, g, _ := signedIn(t, module.Access{Level: "market", Scope: []string{shop}}, shop, "accounts/7")
	did := step(t, e, "create")
	email := g.Accounts[0].Email
	if did.Waits == nil || did.Waits.For != "Give "+email+" the role Marketer at property 101" {
		t.Fatalf("a person reads %+v", did)
	}
	g.Gives(email, shop, "editor")
	if has := look(t, e); has.Level != "operate" {
		t.Errorf("as an Editor she has %+v", has.Access)
	}
	if did = step(t, e, "level"); did.Waits == nil {
		t.Errorf("a person reads %+v", did)
	}
	g.Gives(email, shop, marketer)
	if has := look(t, e); has.Level != "market" {
		t.Errorf("as a Marketer she has %+v", has.Access)
	}
	if did = step(t, e, "level"); did.Waits != nil || did.Did != "" {
		t.Errorf("a person reads %+v", did)
	}
}

// A PROPERTY THAT IS TAKEN FROM AN AGENT IS TAKEN FROM ITS ACCOUNT AT GOOGLE TOO, and all of them
// are once it is off.
func TestAnAgentLosesWhatItNoLongerHas(t *testing.T) {
	e, g, ada := signedIn(t, module.Access{Level: "read", Scope: []string{shop, blog}}, shop, blog, "accounts/7")
	step(t, e, "create")
	rights := g.Rights[g.Accounts[0].Email]
	ada.Applied, ada.Scope = &module.Access{Level: "read", Scope: []string{shop, blog}}, []string{shop}
	if has := look(t, e); !slices.Equal(has.Scope, []string{shop, blog}) {
		t.Fatalf("nobody would take the blog from her: she has %v", has.Scope)
	}
	if did := step(t, e, "scope"); did.Waits != nil || rights[blog] != "" || rights[shop] != "viewer" {
		t.Errorf("she is %v, and a person reads %+v", rights, did)
	}
	if has := look(t, e); !slices.Equal(has.Scope, []string{shop}) {
		t.Errorf("she has %v", has.Scope)
	}
	ada.Off = true
	if did := step(t, e, "disable"); !did.Off || did.Did != "Turned its Google account off, and took it out of its properties" || len(rights) != 0 || !g.Accounts[0].Off {
		t.Errorf("turned off it did %+v, and she is %v", did, rights)
	}
}

// WHAT GOOGLE DOES NOT LET WHO SIGNED IN DO IS A PERSON'S, in Google's words, and the rest is done.
func TestAnAdministratorOfSomeProperties(t *testing.T) {
	e, g, ada := signedIn(t, module.Access{Level: "read", Scope: []string{shop, blog}}, shop)
	const no = ". Google did not let Crewlet do it: User does not have sufficient permissions for this property"
	did := step(t, e, "create")
	email := g.Accounts[0].Email
	if did.Waits == nil || did.Waits.For != "Give "+email+" the role Viewer at property 102"+no || g.Rights[email][shop] != "viewer" {
		t.Fatalf("she is %v, and a person reads %+v", g.Rights[email], did.Waits)
	}
	g.Gives(email, blog, viewer)
	if has := look(t, e); has.Level != "read" || len(has.Scope) != 2 {
		t.Errorf("she has %+v", has.Access)
	}

	// The role at the blog can't be read, so a new level doesn't wait for it.
	ada.Applied, ada.Level = &module.Access{Level: "read", Scope: ada.Scope}, "operate"
	if did = step(t, e, "level"); did.Waits != nil || g.Rights[email][shop] != "editor" ||
		!strings.HasPrefix(did.Did, "Give "+email+" the role Editor at property 102, if nobody has yet.") {
		t.Errorf("she is %v, and it did %+v", g.Rights[email], did)
	}

	// She is off, whatever Google says of the rest.
	ada.Off = true
	if did = step(t, e, "disable"); !did.Off || !g.Accounts[0].Off || did.Did != "Turned its Google account off. Take "+email+" out of property 102"+no {
		t.Errorf("turned off it did %+v", did)
	}
}

// One property whose users the Administrator can't change keeps none of the others back, and one
// that Google is too busy for is tried again by itself.
func TestOnePropertyKeepsNoOtherBack(t *testing.T) {
	e, g, _ := signedIn(t, module.Access{Level: "read", Scope: []string{shop, blog}}, blog)
	did := step(t, e, "create")
	email := g.Accounts[0].Email
	if did.Waits == nil || !strings.Contains(did.Waits.For, " at property 101. ") || g.Rights[email][blog] != "viewer" {
		t.Errorf("she is %v, and a person reads %+v", g.Rights[email], did.Waits)
	}
	g.Gives(growthtest.Person, shop, "admin")
	at := "POST " + admins + "properties/101/accessBindings"
	g.Refuse[at] = "503 The service is currently unavailable."
	if did, err := e.Change("ada", "scope"); err == nil {
		t.Errorf("a person reads %+v", did)
	}
}

// WHAT AN ACCOUNT IS BY SOMETHING ELSE COUNTS: by the whole Analytics account, or by the best of
// several roles. Crewlet gives it nothing more then, and takes nothing of it away.
func TestARoleThatCrewletDidNotGive(t *testing.T) {
	e, g, ada := signedIn(t, module.Access{Level: "read", Scope: []string{shop}}, shop, blog, "accounts/7")
	step(t, e, "create")
	email := g.Accounts[0].Email
	delete(g.Rights[email], shop)
	g.Gives(email, "accounts/7", "editor")
	ada.Applied, ada.Level = &module.Access{Level: "read", Scope: []string{shop, blog, theirs}}, "operate"
	if has := look(t, e); has.Level != "operate" || !slices.Equal(has.Scope, []string{shop}) {
		t.Errorf("as an Editor of the account she has %+v", has.Access)
	}
	delete(g.Rights[email], "accounts/7")
	g.Gives(email, shop, "editor,viewer")
	if has := look(t, e); has.Level != "operate" {
		t.Errorf("as an Editor and a Viewer she has %+v", has.Access)
	}
}

// Off, she is out of what she had last too, and a property that is gone is nobody's work.
func TestAnAgentThatIsOffIsNoUserAnywhere(t *testing.T) {
	e, g, ada := signedIn(t, module.Access{Level: "read", Scope: []string{shop, blog}}, shop, blog, "accounts/7")
	step(t, e, "create")
	email := g.Accounts[0].Email
	ada.Applied, ada.Scope = &module.Access{Level: "read", Scope: []string{shop, blog}}, []string{shop}
	at := "DELETE " + admins + "properties/102/accessBindings/" + email
	g.Refuse[at] = "404 Requested entity was not found."
	if did := step(t, e, "scope"); did.Waits != nil {
		t.Errorf("a person reads %+v", did)
	}
	delete(g.Refuse, at)
	ada.Applied, ada.Off = &module.Access{Level: "read", Scope: []string{shop, blog}}, true
	if step(t, e, "disable"); len(g.Rights[email]) != 0 {
		t.Errorf("she is still %v", g.Rights[email])
	}
}

// One that Google does not know yet, since it was made a moment ago, is no work for a person.
func TestAnAccountThatWasJustMade(t *testing.T) {
	e, g, _ := signedIn(t, module.Access{Level: "read", Scope: []string{shop}}, shop, "accounts/7")
	at := "POST " + admins + "properties/101/accessBindings"
	g.Refuse[at] = "400 The user does not exist."
	if did := step(t, e, "create"); did.Waits != nil || !strings.HasPrefix(did.Did, "Waited for Google to know the new account") {
		t.Errorf("it did %+v", did)
	}
	if has := look(t, e); len(has.Scope) != 0 {
		t.Fatalf("she has %v", has.Scope)
	}
	if did := step(t, e, "scope"); did.Waits == nil || !strings.HasSuffix(did.Waits.For, "do it: The user does not exist") {
		t.Errorf("later a person reads %+v", did)
	}
	delete(g.Refuse, at)
	if did := step(t, e, "scope"); did.Waits != nil || g.Rights[g.Accounts[0].Email][shop] != "viewer" {
		t.Errorf("once Google knows it, it did %+v", did)
	}
}

// A role of the account's own is lowered to what the level needs. One that it has by the whole
// Analytics account is not, and is enough.
func TestWhatARoleComesTo(t *testing.T) {
	const none = -1
	for _, c := range []struct {
		level          string
		own, inherited int
		want           string
	}{
		{"read", none, none, ""},
		{"read", 0, none, "read"},
		{"read", none, 3, "read"},
		{"read", 2, none, "operate"},
		{"read", 2, 3, "operate"},
		{"market", 0, none, "read"},
		{"market", 1, none, "market"},
		{"market", 2, none, "operate"},
		{"operate", 1, none, "market"},
		{"operate", 1, 2, "operate"},
		{"operate", 3, none, "administer"},
		{"administer", 2, none, "administer"},
		{"administer", 3, none, "administer"},
		{"administer", none, 1, "market"},
	} {
		if got := comesTo(c.level, c.own, c.inherited); got != c.want {
			t.Errorf("%s with %d of its own and %d by the account comes to %q, want %q", c.level, c.own, c.inherited, got, c.want)
		}
	}
}
