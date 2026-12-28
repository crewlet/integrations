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

// analytics is a Google with Google Analytics. It says of no account which role it has, but to the
// person who is an Administrator there. A right is one role or several, with commas between them, at
// a property or at an account (accounts/7).
type analytics struct {
	*growthtest.Google
	things map[string]obj // by address
}

func (g *analytics) answer(email, at string, _ *http.Request, body obj) (int, any) {
	if method, rest, _ := strings.Cut(at, " "); email == growthtest.Person && strings.HasPrefix(rest, admins) {
		return g.users(method, strings.TrimPrefix(rest, admins), body)
	}
	if at == "GET "+admin+"accountSummaries" {
		all := map[string][]any{}
		for _, id := range slices.Sorted(maps.Keys(accountOf)) {
			if g.Rights[email][id] != "" || g.Rights[email]["accounts/"+accountOf[id]] != "" {
				all[accountOf[id]] = append(all[accountOf[id]], obj{"property": "properties/" + id, "displayName": "Property " + id})
			}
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

// users answers for who is what at a property or an account: properties/101/accessBindings, and one
// of them behind that, whose ID is the email of whom it is about.
func (g *analytics) users(method, rest string, body obj) (int, any) {
	at, who, _ := strings.Cut(strings.TrimPrefix(rest, "properties/"), "/accessBindings")
	who = strings.TrimPrefix(who, "/")
	if g.Rights[growthtest.Person][at] != "admin" {
		return growthtest.Fault(403, "User does not have sufficient permissions for this property.")
	}
	roles := func() string {
		var all []string
		for _, role := range body["roles"].([]any) {
			all = append(all, strings.TrimPrefix(role.(string), "predefinedRoles/"))
		}
		return strings.Join(all, ",")
	}
	switch {
	case method == "GET" && who == "":
		list := []any{obj{"name": "x", "user": "somebody@example.com", "roles": []any{"predefinedRoles/admin"}}}
		for _, email := range slices.Sorted(maps.Keys(g.Rights)) {
			right := g.Rights[email][at]
			if right == "" || email == growthtest.Person {
				continue
			}
			var all []any
			for _, role := range strings.Split(strings.ToLower(right), ",") {
				all = append(all, "predefinedRoles/"+role)
			}
			list = append(list, obj{"name": rest + "/" + email, "user": strings.ToUpper(email[:1]) + email[1:], "roles": all})
		}
		return 200, obj{"accessBindings": list}
	case method == "POST" && who == "" && g.Rights[body["user"].(string)][at] == "":
		g.Gives(body["user"].(string), at, roles())
		return 200, body
	case method == "PATCH" && g.Rights[who][at] != "":
		g.Gives(who, at, roles())
		return 200, body
	case method == "DELETE" && g.Rights[who][at] != "":
		delete(g.Rights[who], at)
		return 200, nil
	}
	g.T.Errorf("Google has no %s %s with %v", method, rest, body)
	return growthtest.Fault(404, "Not found.")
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
