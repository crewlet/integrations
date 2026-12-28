package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

// accounts looks at the key that each agent was given: whether Apple takes it, whether its
// team has the agent's apps, and which role it has.
func accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	vendor := q.Company.Text("vendor_number")
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, m module.Member) (module.Account, error) {
		return keyOf(ctx, apiOf(run, m.Settings.Text("key_id"), q.Now), m, vendor)
	}), nil
}

func keyOf(ctx context.Context, a *api, m module.Member, vendor string) (module.Account, error) {
	// Every role may read the categories, so a key that can't is no good at all.
	if err := a.get(ctx, "/v1/appCategories", url.Values{"limit": {"1"}}, &struct{}{}); err != nil {
		return module.Account{}, judged(err)
	}
	all, err := a.apps(ctx)
	if err != nil {
		return module.Account{}, judged(err)
	}
	var missing []string
	for _, id := range m.Scope {
		if !slices.ContainsFunc(all, func(a app) bool { return a.ID == id }) {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return module.Account{}, &module.Refused{
			Said:   "The team of this key does not have the app " + listed(missing, " or ") + ".",
			Remedy: "Make the key in the team that has it, or give the agent an app of this team", URL: teamKeys,
		}
	}
	tells, err := a.tells(ctx, append(slices.Clone(m.Scope), ids(all)...), vendor)
	if err != nil {
		return module.Account{}, judged(err)
	}
	can := rolesThat(tells)
	a.remember(ctx, "roles/"+a.key, can)
	if no := fits(m.Level, can, vendor); no != nil {
		return module.Account{}, no
	}
	return module.Account{
		There: true, On: true, ID: a.key, Name: "crewlet-" + m.Handle + ", " + names(can, " or "),
		Access: module.Access{Level: m.Level, Scope: m.Scope}, Credential: module.Good,
	}, nil
}

// judged is an answer of Apple's to a look at a key: what a person has to do about it, or a
// fault where Apple is only down.
func judged(err error) error {
	if f, ok := errors.AsType[*fault](err); ok {
		if r := f.person(); r != nil {
			return r
		}
	}
	return err
}

func ids(all []app) []string {
	out := make([]string, len(all))
	for i, a := range all {
		out[i] = a.ID
	}
	return out
}

// probes are the reads that tell the roles of a key apart. APPLE HAS NO CALL THAT NAMES A
// KEY'S ROLE. It publishes the roles of each of these, and none is one that a team has to
// turn on first. All but the finance reports are read on an app.
var probes = []struct{ op, what string }{
	{"apps_webhooks_getToManyRelated", "webhooks"},
	{"apps_backgroundAssets_getToManyRelated", "background assets"},
	{"apps_accessibilityDeclarations_getToManyRelated", "accessibility support"},
	{"apps_analyticsReportRequests_getToManyRelated", "app analytics"},
	{"financeReports_getCollection", "finance reports"},
	{"apps_perfPowerMetrics_getToManyRelated", "performance metrics"},
}

// tells is what each probe says: whether the key may make it. One that says nothing about
// the role is not there.
func (a *api) tells(ctx context.Context, apps []string, vendor string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, probe := range probes {
		op, _ := apple.Find(probe.op)
		shape := apple.Shapes()[op.ID]
		path, query := op.Path, url.Values{}
		if shape.Limit {
			query.Set("limit", "1")
		}
		switch {
		case !strings.Contains(path, "{id}"):
			if vendor == "" {
				continue
			}
			// The month before the last one, whose report Apple has made by now.
			first := time.Date(a.now.Year(), a.now.Month()-2, 1, 0, 0, 0, 0, time.UTC)
			query = url.Values{"filter[reportType]": {"FINANCIAL"}, "filter[regionCode]": {"ZZ"}, "filter[vendorNumber]": {vendor},
				"filter[reportDate]": {first.Format("2006-01")}}
		case len(apps) == 0:
			continue
		default:
			path = fill(path, apps[0])
		}
		resp, err := a.open(ctx, path, query, shape.Accept)
		f, ok := errors.AsType[*fault](err)
		switch {
		case err == nil:
			_ = resp.Body.Close() // that it came is all there is to know
			out[op.ID] = true
		case !ok, f.down(), f.status == http.StatusUnauthorized:
			return nil, err
		case f.noRole():
			out[op.ID] = false
		}
		// Any other no is about an agreement, a feature or the request, and not about the role.
	}
	return out, nil
}

// rolesThat are the roles that agree with every answer.
func rolesThat(tells map[string]bool) []string {
	return slices.DeleteFunc(slices.Clone(apple.KeyRoles), func(role string) bool {
		for id, may := range tells {
			if op, _ := apple.Find(id); op.Permits(role) != may {
				return true
			}
		}
		return false
	})
}

// good are the roles that a key can have at each level. Marketing and App Manager are what
// the levels ask for. A key for sales or for reviews can do nothing else, and App Manager
// and Developer reach further than reading takes, where the engine holds the agent to its
// level all the same. NONE IS ADMIN: that reaches users, keys and agreements.
var good = map[string][]string{
	"read":       {apple.RoleMarketing, apple.RoleSales, apple.RoleAppManager, apple.RoleDeveloper},
	"operate":    {apple.RoleAppManager, apple.RoleCustomerSupport},
	"administer": {apple.RoleAppManager},
}

// fits is why a key with one of these roles is not for that level, and nil where it is.
func fits(level string, can []string, vendor string) *module.Refused {
	needs := apple.RoleName(good[level][0])
	no := &module.Refused{Remedy: "Make a key with the role " + needs + ". Apple can't change the role of a key", URL: teamKeys}
	wrong := slices.ContainsFunc(can, func(r string) bool { return !slices.Contains(good[level], r) })
	switch {
	case len(can) == 0:
		no.Said = "What Apple lets this key read is that of no role, so nobody can say which it has. This agent needs " + needs + "."
		no.Remedy = "Look at the key's Access under Team Keys, and make one with " + needs + " where it is another"
	case len(can) == 1 && can[0] == apple.RoleAdmin:
		no.Said = "This key has the role Admin, which no agent may have: it reaches the team's users, keys and agreements."
	case len(can) == 1 && wrong:
		no.Said = "This key has the role " + names(can, "") + ", and this agent's level needs " + needs + "."
	case vendor == "" && slices.Contains(can, apple.RoleSales) && slices.Contains(good[level], apple.RoleSales):
		no.Said = "This key has the role " + names(can, " or ") + ", and only the team's vendor number tells which."
		no.Remedy = "Where it is Sales, add the vendor number in the connection's settings. Else make a key with the role " + needs
	case wrong:
		no.Said = "This key has the role " + names(can, " or ") + ". Apple's answers don't tell which, and not each of them is for this agent's level."
	default:
		return nil
	}
	return no
}

// mostApps is how many of the team's apps a person can choose from. Any other is named by
// its ID.
const mostApps = 500

// options lists the team's apps with the key of an agent that has one, since the company
// itself has none.
func options(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	scope := &module.ScopeOffer{}
	answer := module.OptionsAnswer{Scope: scope, Where: teamKeys}
	var why error
	for _, agent := range q.Agents {
		a := apiOf(run.For(agent.Handle), agent.Settings.Text("key_id"), q.Now)
		all, err := a.apps(ctx)
		if err != nil {
			why = err
			continue
		}
		for _, one := range all[:min(len(all), mostApps)] {
			scope.Entries = append(scope.Entries, module.ScopeEntry{Value: one.ID, Label: one.Name, Detail: one.Bundle})
		}
		scope.Open = len(all) > mostApps
		return answer, nil
	}
	scope.Open = true
	if r, ok := errors.AsType[*module.Refused](judged(why)); ok {
		scope.WhyNot = r.Said
	} else if why != nil {
		scope.WhyNot = "Apple did not list the team's apps. Name one by its Apple ID, or try again in a few minutes."
	}
	return answer, nil
}
