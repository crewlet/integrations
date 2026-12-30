package ads

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// home is where a person gives somebody a role in an ad account.
const home = "https://ads.google.com/aw/accountaccess/users"

// gives is what a person makes an agent's account in an ad account, by the level that the agent
// has. An account of the level administer may be an Admin too, which some of its methods take.
var gives = map[string]string{"read": reads, "operate": standard, "administer": standard}

var identity = growth.Identity{At: catalog.At, Reaches: reaches, Asks: asks}

// levelOf is the level that a role comes to for an agent at level, and empty for a role that Google
// does not show.
func levelOf(role, level string) string {
	switch {
	case role == "ADMIN" || role == "STANDARD" && level == "administer":
		return "administer"
	case role == "STANDARD":
		return "operate"
	case role == "READ_ONLY":
		return "read"
	}
	return ""
}

// reaches is which ad accounts the agent's own account gets in to, and as what.
func reaches(ctx context.Context, run *module.Run, q module.Question, m module.Member) (map[string]string, error) {
	d := &desk{client: run.HTTP(signed)}
	if _, err := run.Recall(ctx, remembered(m.Agent), &d.ways); err != nil {
		return nil, err
	}
	right := func(id string) bool { return levelOf(d.ways.To[id].Role, m.Level) == m.Level }
	if q.Now.Sub(d.ways.At) >= believed || !d.ways.has(m.Scope) || slices.ContainsFunc(m.Scope, func(id string) bool { return !right(id) }) {
		if _, err := d.walk(ctx, run, q, m.Agent, m.Scope); err != nil {
			return nil, err
		}
	}
	out := map[string]string{}
	for id, w := range d.ways.To {
		if slices.Contains(m.Scope, id) {
			out[id] = levelOf(w.Role, m.Level)
		}
	}
	return out, nil
}

// asks is what a person does in these ad accounts.
func asks(email string, m module.Member, entries []string) module.Waits {
	at := "the ad account " + entries[0]
	if n := len(entries); n > 1 {
		at = "the ad accounts " + strings.Join(entries[:min(n, 10)], ", ")
		if n > 10 {
			at += " and the others"
		}
	}
	return module.Waits{For: "Give " + email + " the access level " + gives[m.Level] + " in " + at + ", or once in the manager account above", URL: home}
}

// companys are the ad accounts that the company's reader gets in to.
func companys(ctx context.Context, run *module.Run) (map[string]adAccount, error) {
	return reachable(ctx, run.HTTP(reader), "")
}

// offered are the ad accounts that an agent can be given and that the company limits what is spent
// in: those that it names, or those that its reader sees. Of the ones named, those that the reader
// sees have their names. A manager account has no campaigns of its own, so nothing is spent in one.
func offered(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	named := q.Company.List("accounts")
	all := map[string]adAccount{}
	if q.Company.Has(growth.ReaderID) {
		var err error
		all, err = companys(ctx, run)
		if err != nil && !growth.Came(err, module.OutcomeRefused) && !growth.Came(err, module.OutcomeForbidden) {
			return module.OptionsAnswer{}, growth.ToldAnyone(err, catalog.At)
		}
	}
	scope := &module.ScopeOffer{Open: len(named) == 0}
	answer := module.OptionsAnswer{Where: home, Scope: scope}
	from := named
	if len(named) == 0 {
		from = slices.Collect(maps.Keys(all))
	}
	for _, id := range from {
		a := all[id]
		label, detail := growth.Line(cmp.Or(a.Name, id), 100), id
		if a.Manager {
			detail += ", a manager account"
		}
		one := module.ScopeEntry{Value: id, Label: label, Detail: detail}
		if a.In != "" && a.Through != id {
			one.Group = growth.Line(a.In, 120)
		}
		if label == id {
			one.Detail = strings.TrimPrefix(strings.TrimPrefix(detail, id), ", ")
		}
		scope.Entries = append(scope.Entries, one)
		if !a.Manager {
			answer.Spend = append(answer.Spend, module.SpendAccount{ID: id, Name: growth.Line(a.Name, 120), Currency: a.Currency})
		}
	}
	slices.SortFunc(scope.Entries, func(a, b module.ScopeEntry) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Label, b.Label), cmp.Compare(a.Value, b.Value))
	})
	slices.SortFunc(answer.Spend, func(a, b module.SpendAccount) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	if len(scope.Entries) == 0 {
		scope.WhyNot = "Type an ad account's ten digits, or give " + growth.Reader(q.Question) + " the access level " + reads + " in your manager account to find them here"
	}
	return answer, nil
}

// onAtlas are the company's ad accounts, for the atlas.
func onAtlas(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	var out module.AtlasAnswer
	if !q.Company.Has(growth.ReaderID) {
		return out, nil
	}
	all, err := companys(ctx, run)
	if err != nil {
		return out, growth.ToldReader(err, catalog.At, q.Question, module.Waits{For: "Give it the access level " + reads + " in your manager account", URL: home})
	}
	for _, id := range slices.Sorted(maps.Keys(all)) {
		says := map[string]string{"account_ref": id}
		if name := growth.Line(all[id].Name, 120); name != "" {
			says["account_name"] = name
		}
		out.Entries = append(out.Entries, module.Entry{At: "customers/" + id, Kind: "vendor_account", Key: "google_ads/" + module.KeySegment(id), Says: says})
	}
	return out, nil
}
