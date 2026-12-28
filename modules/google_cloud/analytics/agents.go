package analytics

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// home is Google Analytics, where a person adds an account to a property.
const home = "https://analytics.google.com/analytics/web/"

// gives is what a person makes an agent's account at a property, by the level that the agent
// has. ONLY A PERSON CAN GIVE Marketer: Google's API has no name for it.
var gives = map[string]string{"read": viewer, "market": marketer, "operate": editor, "administer": editor}

var identity = growth.Identity{At: "Google Analytics", Reaches: reaches, Asks: asks}

// reaches is which properties the agent's account is a user of. It can't read its own role
// there, since only an administrator of a property reads who has which.
func reaches(ctx context.Context, run *module.Run, _ module.Question, _ module.Member) (map[string]string, error) {
	all, err := known(ctx, run.HTTP(asReader))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for id := range all {
		out[id] = ""
	}
	return out, nil
}

// asks is what a person does at the first of these properties, and at which others.
func asks(email string, m module.Member, entries []string) module.Waits {
	at := "property " + entries[0]
	if n := len(entries); n > 1 {
		at = "the properties " + strings.Join(entries[:min(n, 10)], ", ")
		if n > 10 {
			at += " and the others"
		}
	}
	return module.Waits{For: "Give " + email + " the role " + gives[m.Level] + " at " + at, URL: usersOf(entries[0])}
}

// usersOf is the page of a property's users. Google adds which account it is in.
func usersOf(id string) string { return home + "#/p" + id + "/admin/suiteusermanagement/property" }

// offered are the properties that an agent can be given: those that the company names, or those
// that its reader sees. Of the ones named, those that the reader sees have their names.
func offered(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	named := q.Company.List("properties")
	reader := growth.Reader(q.Question)
	scope := &module.ScopeOffer{Open: len(named) == 0}
	answer := module.OptionsAnswer{Where: home, Scope: scope}
	all := map[string]property{}
	if q.Company.Has(growth.ReaderID) {
		var err error
		all, err = known(ctx, run.HTTP("reader"))
		if err != nil && !growth.Came(err, module.OutcomeRefused) && !growth.Came(err, module.OutcomeForbidden) {
			return module.OptionsAnswer{}, growth.Told(err, catalog.At)
		}
	}
	for id, p := range all {
		if len(named) == 0 || slices.Contains(named, id) {
			scope.Entries = append(scope.Entries, module.ScopeEntry{Value: id, Label: growth.Line(cmp.Or(p.Name, id), 120), Detail: id, Group: growth.Line(p.AccountName, 120)})
		}
	}
	for _, id := range named {
		if _, seen := all[id]; !seen {
			scope.Entries = append(scope.Entries, module.ScopeEntry{Value: id, Label: id})
		}
	}
	slices.SortFunc(scope.Entries, func(a, b module.ScopeEntry) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Label, b.Label), cmp.Compare(a.Value, b.Value))
	})
	if len(scope.Entries) == 0 {
		scope.WhyNot = "Type a property's number, or add " + reader + " to your account as a " + viewer + " to find them here"
	}
	return answer, nil
}
