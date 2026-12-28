package ads

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

func look(t *testing.T, e *moduletest.Engine) module.Account {
	t.Helper()
	all, err := e.Accounts()
	if err != nil || all["ada"].Refused != nil || all["ada"].Failed != "" {
		t.Fatalf("Ada's account can't be read: %+v, %v", all["ada"], err)
	}
	return all["ada"]
}

// ONLY A PERSON GIVES AN ACCOUNT ITS ACCESS LEVEL. They are told which, and where, until it has it,
// whether it was given in the ad account or in the manager account above.
func TestAPersonIsToldWhereToGiveIt(t *testing.T) {
	e, g := company(t)
	ada := &moduletest.Agent{Given: growthtest.Tokens("ada", signed), Access: module.Access{Level: "operate", Scope: []string{shop, blog}}}
	e.Agents["ada"] = ada
	did, err := e.Change("ada", "create")
	if err != nil || len(did) != 3 || did[2].Waits == nil {
		t.Fatalf("a create does %+v, %v", did, err)
	}
	email := did[0].Name
	if w := did[2].Waits; w.For != "Give "+email+" the access level Standard in the ad accounts "+shop+", "+blog+", or once in the manager account above" || w.URL != home {
		t.Errorf("a person reads %+v", w)
	}
	// Google refuses a user of no ad account as if it had not signed in, and here it is no fault.
	if has := look(t, e); len(has.Scope) != 0 {
		t.Errorf("before anybody gave it a thing it has %+v", has)
	}
	if text, err := e.Tool("ada", "accounts", nil); err != nil || strings.Count(text, "your account is not in it yet") != 2 {
		t.Errorf("Ada reads %q, %v", text, err)
	}
	g.Gives(email, shop, "STANDARD")
	if did, err = e.Change("ada", "scope"); err != nil || did[0].Waits == nil || did[0].Waits.For != "Give "+email+" the access level Standard in the ad account "+blog+", or once in the manager account above" {
		t.Errorf("a person reads %+v, %v", did, err)
	}
	g.Gives(email, manager, "STANDARD")
	if did, err = e.Change("ada", "scope"); err != nil || did[0].Waits != nil {
		t.Errorf("there is still %+v to do, %v", did, err)
	}
	if has := look(t, e); has.Level != "operate" || !slices.Equal(has.Scope, []string{shop, blog}) {
		t.Errorf("it has %+v", has)
	}
}

// WHAT GOOGLE CALLS THE ACCESS LEVEL IS HELD AGAINST THE AGENT'S, and one that Google does not
// show is the one that a person was last asked for.
func TestTheAccessLevelThatGoogleShows(t *testing.T) {
	for _, one := range []struct {
		role, level string
		hides       bool
		has         string
		in          int
	}{
		{"READ_ONLY", "operate", false, "read", 1}, {"STANDARD", "operate", false, "operate", 1}, {"STANDARD", "administer", false, "administer", 1},
		{"ADMIN", "operate", false, "administer", 1}, {"ADMIN", "read", false, "administer", 1}, {"STANDARD", "read", false, "operate", 1},
		{"READ_ONLY", "operate", true, "operate", 1}, {"EMAIL_ONLY", "read", false, "read", 0}, {"BILLING", "operate", false, "operate", 0},
	} {
		e, g := working(t, one.level)
		g.Rights[e.Agents["ada"].Account.Name][manager], g.hides = one.role, one.hides
		if has := look(t, e); has.Level != one.has || len(has.Scope) != one.in {
			t.Errorf("a %s that is to %s has %+v", one.role, one.level, has)
		}
	}
}

// AN AD ACCOUNT IS CALLED THE WAY THAT GIVES MOST: an agent may be a user of it itself, and of a
// manager account above it.
func TestTheBestWayToAnAccount(t *testing.T) {
	for name, one := range map[string]struct{ itself, above, through string }{
		"the manager gives more": {"READ_ONLY", "STANDARD", manager}, "it gives more itself": {"STANDARD", "READ_ONLY", shop}, "it alone": {"STANDARD", "", shop},
	} {
		e, g := working(t, "operate")
		email := e.Agents["ada"].Account.Name
		g.Rights[email] = map[string]string{shop: one.itself}
		if one.above != "" {
			g.Rights[email][manager] = one.above
		}
		if _, err := e.Plan("ada", "pause", map[string]any{"resources": []any{running}}); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if last := g.through[len(g.through)-1]; last != one.through {
			t.Errorf("%s: it goes through %s", name, last)
		}
	}
}

// GOOGLE COUNTS EVERY LOOK, so what an agent reaches is believed for an hour, and looked up again
// as soon as Google refuses it or it is not what the agent is to have.
func TestWhatAnAgentReachesIsBelieved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, g := working(t, "operate")
		looks := func(times int) {
			t.Helper()
			g.forget()
			if has := look(t, e); has.Level != "operate" || len(has.Scope) != 1 {
				t.Errorf("it has %+v", has)
			}
			if n := len(slices.DeleteFunc(slices.Clone(g.Reads), func(to string) bool { return !strings.HasSuffix(to, ":listAccessibleCustomers") })); n != times {
				t.Errorf("Google is asked %d times, want %d", n, times)
			}
		}
		looks(1)
		time.Sleep(believed - time.Second)
		looks(0)
		time.Sleep(time.Second)
		looks(1)

		lists := map[string]any{"operation": prefix + "customers.invoices.list", "path": []any{"customersId=" + shop}}
		to := "GET " + at + "/" + shop + "/invoices"
		g.Refuse[to] = "403 The caller does not have permission."
		_, err := e.Tool("ada", "read", lists)
		growthtest.Refused(t, err, "does not let this agent do that")
		delete(g.Refuse, to)
		looks(1)

		// Another ad account is one that nobody has looked for yet.
		e.Agents["ada"].Scope = []string{blog}
		looks(1)

		// A person who gives it more is not made to wait.
		email := e.Agents["ada"].Account.Name
		g.Rights[email][manager] = "READ_ONLY"
		time.Sleep(believed)
		if has := look(t, e); has.Level != "read" {
			t.Errorf("with less it has %+v", has)
		}
		g.Rights[email][manager] = "STANDARD"
		looks(1)
	})
}

func TestWhatAnAgentCanBeGiven(t *testing.T) {
	e, g := company(t)
	offer := func() module.OptionsAnswer {
		t.Helper()
		o, err := e.Options()
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	if s := offer().Scope; !s.Open || len(s.Entries) != 0 || !strings.Contains(s.WhyNot, growthtest.Reader) {
		t.Errorf("before there is a reader: %+v", s)
	}
	e.Given["reader_id"] = "1"
	g.Gives(growthtest.Reader, manager, "READ_ONLY")
	inAcme := []module.ScopeEntry{{Value: blog, Label: "Blog", Detail: blog, Group: "Acme"}, {Value: shop, Label: "Shop", Detail: shop, Group: "Acme"}}
	o := offer()
	if s := o.Scope; !s.Open || s.WhyNot != "" || !slices.Equal(s.Entries, append([]module.ScopeEntry{{Value: manager, Label: "Acme", Detail: manager + ", a manager account"}}, inAcme...)) {
		t.Errorf("the reader sees %+v", s)
	}
	if want := []module.SpendAccount{{ID: blog, Name: "Blog", Currency: "EUR"}, {ID: shop, Name: "Shop", Currency: "EUR"}}; !slices.Equal(o.Spend, want) {
		t.Errorf("money is spent in %+v", o.Spend)
	}
	e.Given["accounts"] = []any{shop, theirs}
	o = offer()
	if s := o.Scope; s.Open || !slices.Equal(s.Entries, []module.ScopeEntry{{Value: theirs, Label: theirs}, inAcme[1]}) {
		t.Errorf("with those that the company names: %+v", s)
	}
	if want := []module.SpendAccount{{ID: theirs}, {ID: shop, Name: "Shop", Currency: "EUR"}}; !slices.Equal(o.Spend, want) {
		t.Errorf("money is spent in %+v", o.Spend)
	}

	delete(e.Given, "accounts")
	found, err := e.Atlas("accounts")
	if err != nil || len(found.Entries) != 3 || found.Entries[1].Key != "google_ads/"+shop || found.Entries[1].Says["account_name"] != "Shop" || found.Entries[1].At != "customers/"+shop {
		t.Errorf("the atlas has %+v, %v", found, err)
	}
}

// GOOGLE ANSWERS A LONG LIST IN PIECES, and an ad account of a later one is reached as any other.
func TestEveryPieceOfAListIsRead(t *testing.T) {
	e, g := working(t, "read", shop, blog)
	whole := g.Product
	g.Product = func(email, to string, r *http.Request, body obj) (int, any) {
		status, answer := whole(email, to, r, body)
		if query, _ := body["query"].(string); !strings.Contains(query, "FROM customer_client") {
			return status, answer
		}
		all := answer.(obj)["results"].([]any)
		if body["pageToken"] == nil {
			return 200, obj{"results": all[:2], "nextPageToken": "next"}
		}
		return 200, obj{"results": all[2:]}
	}
	if has := look(t, e); !slices.Equal(has.Scope, []string{shop, blog}) {
		t.Errorf("she has %v", has.Scope)
	}
}

// An ad account that Google lists and shows nothing of, as one that was cancelled, takes nothing
// away from the others.
func TestAnAccountThatWasCancelled(t *testing.T) {
	e, g := working(t, "read")
	g.Gives(e.Agents["ada"].Account.Name, theirs, "READ_ONLY")
	g.Refuse["POST "+at+"/"+theirs+"/googleAds:search"] = "403 The customer account can't be accessed because it is not yet enabled or has been deactivated."
	text, err := e.Tool("ada", "accounts", nil)
	if err != nil || text != shop+" | Shop | EUR | Europe/Berlin | ENABLED | in the manager account Acme ("+manager+")\n" {
		t.Errorf("Ada reads %q, %v", text, err)
	}
	e.Agents["ada"].Scope = []string{shop, "5555555555", manager}
	text, err = e.Tool("ada", "accounts", nil)
	lines := strings.Split(text, "\n")
	if err != nil || len(lines) != 4 || !strings.HasPrefix(lines[1], "5555555555 | your account is not in it yet") || !strings.HasSuffix(lines[2], "| a manager account, which holds others and has no campaigns") {
		t.Errorf("Ada reads %q, %v", text, err)
	}
	e.Agents["ada"].Scope = nil
	for tool, args := range map[string]map[string]any{"accounts": nil, "query": {"account": shop, "query": "SELECT campaign.name FROM campaign"}} {
		_, err = e.Tool("ada", tool, args)
		growthtest.Refused(t, err, "You have no ad account")
	}
}
