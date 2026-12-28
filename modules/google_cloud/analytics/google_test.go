package analytics

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// Acme has two properties in its account 7, and another account has the third.
const (
	shop   = "101"
	blog   = "102"
	theirs = "201"

	admins = "analyticsadmin.googleapis.com/v1alpha/"
	admin  = "analyticsadmin.googleapis.com/v1beta/"
	data   = "analyticsdata.googleapis.com/v1beta/"
)

type obj = growthtest.Obj

var accountOf = map[string]string{shop: "7", blog: "7", theirs: "8"}

// analytics is a Google with Google Analytics. It says of no account which role it has.
type analytics struct {
	*growthtest.Google
	things map[string]obj // by address
}

func (g *analytics) answer(email, at string, _ *http.Request, _ obj) (int, any) {
	if at == "GET "+admin+"accountSummaries" {
		all := map[string][]any{}
		for _, id := range slices.Sorted(maps.Keys(g.Rights[email])) {
			all[accountOf[id]] = append(all[accountOf[id]], obj{"property": "properties/" + id, "displayName": "Property " + id})
		}
		list := []any{}
		for _, account := range slices.Sorted(maps.Keys(all)) {
			list = append(list, obj{"account": "accounts/" + account, "displayName": "Account " + account, "propertySummaries": all[account]})
		}
		return 200, obj{"accountSummaries": list}
	}
	if address, reads := strings.CutPrefix(at, "GET "); reads {
		if thing := g.things[address]; thing != nil {
			return 200, thing
		}
		return growthtest.Fault(404, "Requested entity was not found.")
	}
	return 200, nil
}

func company(t *testing.T) (*moduletest.Engine, *analytics) {
	t.Helper()
	e, g := growthtest.New(t, "..", "google_analytics", Program())
	a := &analytics{Google: g, things: map[string]obj{}}
	g.Product = a.answer
	return e, a
}

// working is Acme with Ada on it, whose account a person has added to these properties.
func working(t *testing.T, level string, properties ...string) (*moduletest.Engine, *analytics) {
	t.Helper()
	e, g := company(t)
	e.Agents["ada"] = &moduletest.Agent{Given: growthtest.Tokens("ada", asReader, asEditor, asLister, asManager, asAsker),
		Access: module.Access{Level: level, Scope: properties}}
	did, err := e.Change("ada", "create")
	if err != nil || len(did) != 3 || did[2].Waits == nil {
		t.Fatalf("Ada is set up with %+v, %v", did, err)
	}
	for _, id := range properties {
		g.Gives(did[0].Name, id, gives[level])
	}
	g.Forget()
	return e, g
}
