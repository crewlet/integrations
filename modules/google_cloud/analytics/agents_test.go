package analytics

import (
	"net/http"
	"slices"
	"strings"
	"testing"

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

// GOOGLE SHOWS AN ACCOUNT ITS PROPERTIES AND NOT ITS ROLE. So a person is told the role when the
// account is made and again when the level changes, and nothing waits for what nobody can see.
func TestAPersonIsToldTheRole(t *testing.T) {
	e, g := company(t)
	ada := &moduletest.Agent{Given: growthtest.Tokens("ada", asReader, asEditor, asLister, asManager, asAsker),
		Access: module.Access{Level: "read", Scope: []string{shop, blog}}}
	e.Agents["ada"] = ada
	did, err := e.Change("ada", "create")
	if err != nil || len(did) != 3 || did[2].Waits == nil {
		t.Fatalf("a create does %+v, %v", did, err)
	}
	email := did[0].Name
	if w := did[2].Waits; w.For != "Give "+email+" the role Viewer at the properties 101, 102" || w.URL != home+"#/p101/admin/suiteusermanagement/property" {
		t.Errorf("a person reads %+v", w)
	}
	g.Gives(email, shop, viewer)
	if has := look(t, e); !slices.Equal(has.Scope, []string{shop}) || has.Level != "read" {
		t.Errorf("with one property it has %+v", has)
	}
	if did, err = e.Change("ada", "scope"); err != nil || did[0].Waits == nil || did[0].Waits.For != "Give "+email+" the role Viewer at property 102" {
		t.Errorf("a person reads %+v, %v", did, err)
	}
	g.Gives(email, blog, viewer)
	if did, err = e.Change("ada", "scope"); err != nil || did[0].Waits != nil {
		t.Fatalf("there is still %+v to do, %v", did, err)
	}

	ada.Applied = &module.Access{Level: "read", Scope: []string{shop, blog}}
	ada.Level = "market"
	if has := look(t, e); has.Level != "read" || len(has.Scope) != 2 {
		t.Fatalf("nobody would hear of the new level: it has %+v", has)
	}
	did, err = e.Change("ada", "level")
	if err != nil || did[0].Waits != nil || !strings.HasPrefix(did[0].Did, "Give "+email+" the role Marketer at the properties 101, 102, if nobody has yet.") {
		t.Fatalf("a person reads %+v, %v", did, err)
	}
	if has := look(t, e); has.Level != "market" {
		t.Errorf("once somebody was told it has %+v", has)
	}
}

func TestWhatAnAgentCanBeGiven(t *testing.T) {
	e, g := company(t)
	scope := func() *module.ScopeOffer {
		t.Helper()
		offer, err := e.Options()
		if err != nil {
			t.Fatal(err)
		}
		return offer.Scope
	}
	if s := scope(); !s.Open || len(s.Entries) != 0 || !strings.Contains(s.WhyNot, growthtest.Reader) {
		t.Errorf("before there is a reader: %+v", s)
	}
	e.Given["reader_id"] = "1"
	g.Gives(growthtest.Reader, theirs, viewer)
	g.Gives(growthtest.Reader, shop, viewer)
	want := []module.ScopeEntry{{Value: shop, Label: "Property 101", Detail: shop, Group: "Account 7"}, {Value: theirs, Label: "Property 201", Detail: theirs, Group: "Account 8"}}
	if s := scope(); !s.Open || s.WhyNot != "" || !slices.Equal(s.Entries, want) {
		t.Errorf("the reader sees %+v", s)
	}
	e.Given["properties"] = []any{shop, blog}
	want = []module.ScopeEntry{{Value: blog, Label: blog}, want[0]}
	if s := scope(); s.Open || !slices.Equal(s.Entries, want) {
		t.Errorf("with those that the company names: %+v", s)
	}
}

// GOOGLE GIVES THE PROPERTIES IN PIECES, and an agent whose property stands in a later one has it
// all the same.
func TestEveryPieceOfTheListIsRead(t *testing.T) {
	e, g := working(t, "read", shop, theirs)
	whole := g.Product
	g.Product = func(email, at string, r *http.Request, body obj) (int, any) {
		status, answer := whole(email, at, r, body)
		if at != "GET "+admin+"accountSummaries" {
			return status, answer
		}
		all := answer.(obj)["accountSummaries"].([]any)
		if r.URL.Query().Get("pageToken") == "" {
			return 200, obj{"accountSummaries": all[:1], "nextPageToken": "next"}
		}
		return 200, obj{"accountSummaries": all[1:]}
	}
	if has := look(t, e); !slices.Equal(has.Scope, []string{shop, theirs}) {
		t.Errorf("she has %v", has.Scope)
	}
}

// A new property is made in an account, which the call has to name as Google does.
func TestWhereANewPropertyIsMade(t *testing.T) {
	e, _ := working(t, "administer", shop)
	for _, parent := range []string{"", "7", "accounts/7/properties/1", "accounts/.."} {
		_, err := e.Plan("ada", "administer", map[string]any{"operation": "analyticsadmin.properties.create", "body": `{"parent": "` + parent + `", "displayName": "New"}`})
		growthtest.Refused(t, err, "says in parent of its body what it is made in")
	}
}
