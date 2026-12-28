package play

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// users is the page of Play Console where a person invites one.
const users = "https://play.google.com/console/developers/users-and-permissions"

// gives are the permissions that a person ticks for an agent's account, by the level that it has.
var gives = map[string]string{
	"read":       viewing,
	"operate":    strings.Join([]string{viewing, replying, presence, onTests, testers, onProduction}, ", "),
	"administer": strings.Join([]string{viewing, replying, presence, onTests, testers, onProduction, financial, orders}, ", "),
}

var identity = growth.Identity{At: catalog.At, Reaches: reaches, Asks: asks}

// reaches is which of its apps the agent's account sees. Google does not show an account what else
// it may do, so the level is empty.
func reaches(ctx context.Context, run *module.Run, _ module.Question, m module.Member) (map[string]string, error) {
	c := run.HTTP(asAgent)
	out := map[string]string{}
	for _, name := range m.Scope {
		switch is, err := lets(ctx, c, name); {
		case err != nil:
			return nil, err
		case is == answers:
			out[name] = ""
		}
	}
	return out, nil
}

// What Google Play says to somebody who asks about an app.
const (
	answers  = "ok"
	notFound = "not_found"
	denied   = "permission_denied"
)

// lets is what Google Play says of an app to whoever signs with c. It asks for the app's device
// tiers, which anybody who sees the app may read, and which open no edit.
func lets(ctx context.Context, c *http.Client, name string) (string, error) {
	err := growth.Do(ctx, c, http.MethodGet, publisher+"/androidpublisher/v3/applications/"+url.PathEscape(name)+"/deviceTierConfigs?pageSize=1", nil, nil)
	switch {
	case growth.Came(err, module.OutcomeGone):
		return notFound, nil
	case growth.Came(err, module.OutcomeForbidden):
		return denied, nil
	}
	return answers, err
}

// asks is what a person does so that an account has its level at these apps.
func asks(email string, m module.Member, entries []string) module.Waits {
	at := strings.Join(entries[:min(len(entries), 5)], ", ")
	if len(entries) > 5 {
		at += " and the others"
	}
	return module.Waits{For: "Invite " + email + " as a user with these permissions for " + growth.Line(at, 400) + ": " + gives[m.Level], URL: users}
}

// offered are the apps that an agent can be given: those that the company names, or those that its
// reader sees.
func offered(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	named := q.Company.List("apps")
	all := map[string]string{}
	if q.Company.Has(growth.ReaderID) {
		found, err := search(ctx, run.HTTP(asLister))
		if err != nil && !growth.Came(err, module.OutcomeRefused) && !growth.Came(err, module.OutcomeForbidden) {
			return module.OptionsAnswer{}, growth.Told(err, catalog.At)
		}
		for _, one := range found {
			all[one.Package] = growth.Line(one.Title, 100)
		}
	}
	scope := &module.ScopeOffer{Open: len(named) == 0}
	if len(named) == 0 {
		for name := range all {
			named = append(named, name)
		}
	}
	for _, name := range named {
		one := module.ScopeEntry{Value: name, Label: cmp.Or(all[name], name)}
		if one.Label != name {
			one.Detail = name
		}
		scope.Entries = append(scope.Entries, one)
	}
	slices.SortFunc(scope.Entries, func(a, b module.ScopeEntry) int {
		return cmp.Or(cmp.Compare(a.Label, b.Label), cmp.Compare(a.Value, b.Value))
	})
	if len(scope.Entries) == 0 {
		scope.WhyNot = "Type an app's package name, or invite " + growth.Reader(q.Question) + " with " + viewing + " to find them here"
	}
	return module.OptionsAnswer{Where: users, Scope: scope}, nil
}

// key is an app on the atlas.
func key(name string) string { return "google_play/" + name }

// onAtlas are the company's apps, for the atlas.
func onAtlas(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	var out module.AtlasAnswer
	if !q.Company.Has(growth.ReaderID) {
		return out, nil
	}
	all, err := search(ctx, run.HTTP(asLister))
	if err != nil {
		return out, growth.Told(err, catalog.At)
	}
	named := q.Company.List("apps")
	for _, one := range all {
		if !isPackage(one.Package) || len(named) > 0 && !slices.Contains(named, one.Package) {
			continue
		}
		says := map[string]string{"account_ref": one.Package}
		if title := growth.Line(one.Title, 120); title != "" {
			says["account_name"] = title
		}
		out.Entries = append(out.Entries, module.Entry{At: "apps/" + one.Package, Kind: "vendor_account", Key: key(one.Package), Says: says})
	}
	return out, nil
}
