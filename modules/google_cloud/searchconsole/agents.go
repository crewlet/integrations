package searchconsole

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// users is the page where a person adds one to a property.
const users = "https://search.google.com/search-console/users"

// gives is what a person makes an agent's account at a property, by the level that the agent has.
var gives = map[string]string{"read": "a " + restricted, "operate": "a " + full, "administer": "an " + owner}

var identity = growth.Identity{At: "Search Console", Reaches: reaches, Asks: asks}

// reaches is the agent's right at each property that it is a user of, as a level.
//
// AN OWNER CAN HAVE THE LEVEL operate TOO: the Indexing API takes nobody else, and what an owner
// may do beyond the level the program does not offer.
func reaches(ctx context.Context, run *module.Run, _ module.Question, m module.Member) (map[string]string, error) {
	has, err := listed(ctx, run.HTTP(asReader))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for site, right := range has {
		switch right {
		case "siteRestrictedUser":
			out[site] = "read"
		case "siteFullUser":
			out[site] = "operate"
		case "siteOwner":
			if out[site] = "administer"; m.Level == "operate" {
				out[site] = "operate"
			}
		}
	}
	return out, nil
}

// asks is what a person does at the first of these properties, and at which others.
func asks(email string, m module.Member, entries []string) module.Waits {
	at := entries[0]
	if n := len(entries); n > 1 {
		at = strings.Join(entries[:min(n, 5)], ", ")
		if n > 5 {
			at += " and the others"
		}
	}
	return module.Waits{For: "Make " + email + " " + gives[m.Level] + " of " + growth.Line(at, 400), URL: usersOf(entries[0])}
}

func usersOf(site string) string { return users + "?resource_id=" + url.QueryEscape(site) }

// offered are the properties that an agent can be given: those that the company names, or those
// that its reader sees.
func offered(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	named := q.Company.List("sites")
	if len(named) > 0 {
		return module.OptionsAnswer{Where: users, Scope: &module.ScopeOffer{Entries: entries(named)}}, nil
	}
	reader := growth.Reader(q.Question)
	open := &module.ScopeOffer{Open: true, WhyNot: "Type a property, or add " + reader + " to yours as a " + restricted + " to find them here"}
	if !q.Company.Has(growth.ReaderID) {
		return module.OptionsAnswer{Where: users, Scope: open}, nil
	}
	has, err := listed(ctx, run.HTTP("reader"))
	if err != nil {
		if growth.Came(err, module.OutcomeRefused) || growth.Came(err, module.OutcomeForbidden) {
			return module.OptionsAnswer{Where: users, Scope: open}, nil
		}
		return module.OptionsAnswer{}, growth.ToldAnyone(err, catalog.At)
	}
	var all []string
	for site, right := range has {
		if right != "siteUnverifiedUser" {
			all = append(all, site)
		}
	}
	if slices.Sort(all); len(all) > 0 {
		open.Entries, open.WhyNot = entries(all), ""
	}
	return module.OptionsAnswer{Where: users, Scope: open}, nil
}

func entries(all []string) []module.ScopeEntry {
	var out []module.ScopeEntry
	for _, site := range all {
		one := module.ScopeEntry{Value: site, Label: site}
		if domain, is := strings.CutPrefix(site, domainPrefix); is {
			one.Label, one.Detail = domain, "Domain property"
		}
		out = append(out, one)
	}
	return out
}
