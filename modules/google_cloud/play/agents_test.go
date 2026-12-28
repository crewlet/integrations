package play

import (
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// AN AGENT HAS AN ACCOUNT OF ITS OWN, signed in as only by Crewlet, and a person is told which one
// to invite, for which apps and with which permissions.
func TestAnAgentsAccountIsMadeAndAPersonInvitesIt(t *testing.T) {
	e, g := company(t)
	ada := &moduletest.Agent{Given: growthtest.Tokens("ada", asAgent, asQuality), Access: module.Access{Level: "operate", Scope: []string{shop, games}}}
	e.Agents["ada"] = ada
	did, err := e.Change("ada", "create")
	if err != nil || len(did) == 0 {
		t.Fatalf("a create does %+v, %v", did, err)
	}
	a := g.Find(did[0].ID)
	if a == nil || !a.Lets() || ada.Given.Text("account_id") != a.ID {
		t.Fatalf("Ada's account is %+v", a)
	}
	waits := did[len(did)-1].Waits
	want := "Invite " + a.Email + " as a user with these permissions for " + shop + ", " + games + ": View app information, Reply to reviews, Manage store presence, Release to testing tracks, Manage testing tracks, Release to production"
	if waits == nil || waits.For != want || waits.URL != users {
		t.Fatalf("a person reads %+v, want %s", waits, want)
	}

	look := func() module.Account {
		t.Helper()
		all, err := e.Accounts()
		if err != nil || all["ada"].Refused != nil || all["ada"].Failed != "" {
			t.Fatalf("Ada's account can't be read: %+v, %v", all["ada"], err)
		}
		return all["ada"]
	}
	if has := look(); len(has.Scope) != 0 || !has.On {
		t.Errorf("before anybody invites it, it has %+v", has)
	}
	g.Gives(a.Email, games, "sees")
	if has := look(); !slices.Equal(has.Scope, []string{games}) {
		t.Errorf("with one app it has %+v", has)
	}
	if did, err = e.Change("ada", "scope"); err != nil || did[0].Waits == nil || !strings.Contains(did[0].Waits.For, "for "+shop+": ") {
		t.Errorf("for the other a person reads %+v, %v", did, err)
	}
	g.Gives(a.Email, shop, "sees")
	if has := look(); len(has.Scope) != 2 {
		t.Errorf("with both it has %+v", has)
	}
}

// What an agent may be given is what the company names, and else what its reader sees.
func TestTheAppsThatCanBeGiven(t *testing.T) {
	e, g := company(t)
	offer := func() *module.ScopeOffer {
		t.Helper()
		all, err := e.Options()
		if err != nil {
			t.Fatal(err)
		}
		return all.Scope
	}
	want := []module.ScopeEntry{{Value: games, Label: "Example games", Detail: games}, {Value: shop, Label: "Example shop", Detail: shop}}
	if s := offer(); !s.Open || !slices.Equal(s.Entries, want) {
		t.Errorf("the reader sees %+v", s)
	}
	e.Given["apps"] = []any{shop, theirs}
	want = []module.ScopeEntry{{Value: shop, Label: "Example shop", Detail: shop}, {Value: theirs, Label: theirs}}
	if s := offer(); s.Open || !slices.Equal(s.Entries, want) {
		t.Errorf("of those that the company names it offers %+v", s)
	}
	delete(e.Given, "apps")
	g.Rights = map[string]map[string]string{}
	if s := offer(); !s.Open || len(s.Entries) != 0 || !strings.Contains(s.WhyNot, "invite "+growthtest.Reader) {
		t.Errorf("where the reader sees none: %+v", s)
	}
	delete(e.Given, "reader_id")
	g.Forget()
	if s := offer(); !s.Open || len(g.Reads) != 0 {
		t.Errorf("without a reader it asks Google for %q, and offers %+v", g.Reads, s)
	}
}

// An agent reads which of its apps Google shows it, and no other.
func TestAnAgentsApps(t *testing.T) {
	e, g := working(t, "read", shop, games)
	email := g.Accounts[0].Email
	delete(g.Rights[email], games)
	g.Gives(email, theirs, "sees")
	said, err := e.Tool("ada", "apps", map[string]any{})
	if err != nil || !strings.Contains(said, shop+" | Example shop") || !strings.Contains(said, games+" | Google does not show it") || strings.Contains(said, theirs) {
		t.Errorf("an agent reads %q, %v", said, err)
	}
	said, err = e.Tool("ada", "read", map[string]any{"operation": "playdeveloperreporting.apps.search"})
	if err != nil || !strings.Contains(said, shop) || strings.Contains(said, theirs) {
		t.Errorf("by the method itself an agent reads %q, %v", said, err)
	}
}

func TestTheAppsAreOnTheAtlas(t *testing.T) {
	e, _ := company(t)
	all, err := e.Atlas("apps")
	if err != nil || len(all.Entries) != 2 {
		t.Fatalf("on the atlas stand %+v, %v", all, err)
	}
	if one := all.Entries[1]; one.At != "apps/"+shop || one.Kind != "vendor_account" || one.Key != "google_play/"+shop || one.Says["account_ref"] != shop || one.Says["account_name"] != "Example shop" {
		t.Errorf("an app stands there as %+v", one)
	}
	e.Given["apps"] = []any{games}
	if all, err = e.Atlas("apps"); err != nil || len(all.Entries) != 1 || all.Entries[0].Key != "google_play/"+games {
		t.Errorf("of those that the company names stand %+v, %v", all, err)
	}
}

// WHAT A STEP OF WORK WAITS FOR IS THE NEWEST RELEASE, which is not settled while it rolls out.
func TestAStepWaitsForARelease(t *testing.T) {
	e, g := company(t)
	if holds, err := e.Holds("track"); err != nil || !holds {
		t.Errorf("the check holds: %v, %v", holds, err)
	}
	g.apps[shop]["tracks/production"] = track("production", built("completed", "99"), obj{"versionCodes": []any{"100", "101"}, "status": "inProgress", "userFraction": 0.1})
	for _, app := range []string{shop, "google_play/" + shop} {
		is, err := e.Check("track", map[string]string{"app": app, "track": "production"})
		if err != nil || is.Values["status"] != "inProgress" || is.Values["version_codes"] != "100+101" || !is.Pending {
			t.Errorf("of %s it reads %+v, %v", app, is, err)
		}
	}
	g.apps[shop]["tracks/production"] = track("production", built("completed", "99"))
	if is, err := e.Check("track", map[string]string{"app": shop, "track": "production"}); err != nil || is.Values["status"] != "completed" || is.Pending {
		t.Errorf("once everybody has it: %+v, %v", is, err)
	}
	if is, err := e.Check("track", map[string]string{"app": shop, "track": "beta"}); err != nil || len(is.Values) != 0 || is.Pending {
		t.Errorf("of a track that is not there: %+v, %v", is, err)
	}
	if g.open() != 0 {
		t.Errorf("the checks leave %d edits open", g.open())
	}

	e.Given["apps"] = []any{games}
	_, err := e.Check("track", map[string]string{"app": shop, "track": "production"})
	growthtest.Refused(t, err, "is not one of the company's apps")
	delete(e.Given, "reader_id")
	if holds, err := e.Holds("track"); err != nil || holds {
		t.Errorf("without a reader the check holds: %v, %v", holds, err)
	}
}

func TestAStepWaitsForAnApp(t *testing.T) {
	e, _ := company(t)
	for app, want := range map[string]string{shop: "true ok", theirs: "false permission_denied", "com.example.none": "false not_found"} {
		is, err := e.Check("app_reachable", map[string]string{"app": app})
		if got := is.Values["reachable"] + " " + is.Values["reason"]; err != nil || got != want {
			t.Errorf("%s is %q, %v, want %q", app, got, err, want)
		}
	}
}

// AN OUTAGE IS NO ANSWER: Google's failure to say is not that the app is not there.
func TestAnOutageIsNoAnswer(t *testing.T) {
	e, g := company(t)
	g.Refuse["GET "+applications+shop+"/deviceTierConfigs"] = "503 Try later."
	if is, err := e.Check("app_reachable", map[string]string{"app": shop}); err == nil {
		t.Errorf("while Google is down it reads %+v", is)
	}
}
