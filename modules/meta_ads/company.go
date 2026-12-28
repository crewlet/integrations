package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// errorOf is Meta's answer in an error, where it is one.
func errorOf(err error) (*fault, bool) { return errors.AsType[*fault](err) }

// company looks at the tokens: whether Meta takes them, what each may do, that they are one system
// user's, and which ad accounts that reaches.
func company(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	var none, out module.CompanyAnswer
	a := apiOf(run, q.Question)
	user := ""
	for _, name := range tokenNames {
		if !q.Company.Has(name + "_token") {
			continue
		}
		t, err := a.token(ctx, name, true)
		if err != nil {
			return none, looked(err)
		}
		no := t.wrong(name, q.Company.Text("app_id"))
		if no == "" && user != "" && t.User != user {
			no = "The " + name + " token is of another user than the read token. All of them are one system user's."
		}
		if no != "" {
			remedy := "Generate one for the system user, for your app and with the permissions that the form names"
			if name == readToken || q.Test {
				return none, &module.Refused{Said: no, Remedy: remedy, URL: home}
			}
			out.Found = append(out.Found, module.Found{Kind: module.LevelUnavailable, Title: "The " + name + " token can't be used", Said: no,
				Remedy: remedy, URL: home, About: name + "_token"})
			continue
		}
		user = cmp.Or(user, t.User)
		if !t.Ends.IsZero() && (out.Ends.IsZero() || t.Ends.Before(out.Ends)) {
			out.Ends = t.Ends
		}
	}
	if a.has.Has("maker_token") || a.has.Has("business_id") {
		ends, err := a.makes(ctx, q.Test, &out)
		if err != nil {
			return none, err
		}
		if !ends.IsZero() && (out.Ends.IsZero() || ends.Before(out.Ends)) {
			out.Ends = ends
		}
	}
	if found, err := a.unproven(ctx); err != nil {
		return none, looked(err)
	} else if found != nil {
		out.Found = append(out.Found, *found)
	}
	all, err := a.reach(ctx, true)
	if err != nil {
		return none, looked(err)
	}
	if len(all) == 0 {
		return none, &module.Refused{Said: "Meta takes the token, and the system user is assigned to no ad account.",
			Remedy: "Assign it the ad accounts that agents work on, in Business Settings, under System users", URL: home}
	}
	var reach, stopped []string
	for _, one := range all {
		reach = append(reach, one.String())
		if !slices.Contains(serving, one.Status) {
			stopped = append(stopped, one.String()+" is "+one.state())
		}
	}
	out.Facts = []module.Fact{{Label: "System user", Value: user}, {Label: "Ad accounts", Value: inLine(strings.Join(reach, ", "), 400)}}
	var tier string
	if there, err := run.Recall(ctx, "tier", &tier); err == nil && there {
		out.Facts = append(out.Facts, module.Fact{Label: "Access to the Marketing API", Value: tierOf(tier)})
	}
	if len(stopped) > 0 {
		out.Facts = append(out.Facts, module.Fact{Label: "Shows no ads", Value: inLine(strings.Join(stopped, ", "), 400)})
	}
	return out, nil
}

// makes looks at what makes the agents' own system users, and is when that ends. While a person
// tries it a wrong one is refused, and later it is found: the agents that share the company's
// system user go on.
func (a *api) makes(ctx context.Context, test bool, out *module.CompanyAnswer) (time.Time, error) {
	var t token
	var no *module.Refused
	if closed := a.cantMake(); closed != nil {
		no = &module.Refused{Said: "The admin system user's token and the business portfolio's ID go together, and one of them is missing.",
			Remedy: "Give both, or neither where all agents work with the company's system user"}
	} else {
		var err error
		if t, no, err = a.maker(ctx); err != nil {
			return time.Time{}, looked(err)
		}
	}
	if no != nil && test {
		return time.Time{}, no
	}
	if no != nil {
		out.Found = append(out.Found, module.Found{Kind: module.LevelUnavailable, Title: "No agent can get a system user of its own", Said: no.Said,
			Remedy: no.Remedy, URL: no.URL, About: "maker_token"})
	}
	return t.Ends, nil
}

// tierOf is Meta's word for how many calls an app is allowed, for people.
func tierOf(tier string) string {
	if slices.Contains([]string{"development_access", "standard_access", "limited_access"}, tier) {
		return "Limited, about 300 changes an hour for each ad account. Meta gives Full access on the app's page after 500 calls in 15 days"
	}
	return inLine(strings.ReplaceAll(tier, "_", " "), 60)
}

// unproven makes one read without the proof that its sender has the app's secret. Meta refuses it
// where the app requires that, and else a token that leaks works by itself.
func (a *api) unproven(ctx context.Context) (*module.Found, error) {
	var me struct {
		ID text `json:"id"`
	}
	err := a.into(ctx, "unproven", http.MethodGet, at("me"), params{"fields": "id"}, &me)
	if f, ok := errorOf(err); ok && !f.down() {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &module.Found{Kind: module.GrantExcess, Title: "Require App Secret is off", Said: "Meta answers a token of this app without the app's secret, so one that leaks works by itself.",
		Remedy: "Turn it on in your app, under App settings > Advanced", URL: apps, About: "app_secret"}, nil
}

// looked is an answer of Meta's to a look: what a person has to do about it, or a fault where Meta
// is only down.
func looked(err error) error {
	if f, ok := errorOf(err); ok {
		if f.outcome == module.OutcomeRefused || strings.Contains(f.op, "debug_token") && f.person() != nil {
			return &module.Refused{Said: "Meta does not take the app's ID and secret, or the token is none of its" + colon(f.said),
				Remedy: "Compare the app ID and the app secret with those under App settings > Basic, and paste the token anew", URL: apps}
		}
		if r := f.person(); r != nil {
			return r
		}
	}
	return err
}

// mostOffered is how many ad accounts a person can choose from. Any other is named by its ID.
const mostOffered = 500

// options lists the ad accounts, for what an agent works on and for what the company limits.
func options(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	a := apiOf(run, q.Question)
	scope := &module.ScopeOffer{}
	answer := module.OptionsAnswer{Scope: scope, Where: home, Own: a.cantMake()}
	all, err := a.reach(ctx, true)
	if err != nil {
		scope.Open, scope.WhyNot = true, "Meta did not list the ad accounts. Name one by its ID, or try again in a few minutes."
		if r, ok := errors.AsType[*module.Refused](looked(err)); ok {
			scope.WhyNot = r.Said
		}
		return answer, nil
	}
	if scope.Open = len(all) > mostOffered; scope.Open {
		all = all[:mostOffered]
	}
	for _, one := range all {
		name := inLine(one.Name, 100)
		scope.Entries = append(scope.Entries, module.ScopeEntry{Value: one.ID, Label: name, Detail: one.Currency + ", " + one.state()})
		answer.Spend = append(answer.Spend, module.SpendAccount{ID: one.ID, Name: name, Currency: one.Currency})
	}
	return answer, nil
}

// parts are what the atlas is told of.
var parts = map[string]module.AtlasPart{"accounts": adAccounts}

func adAccounts(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	all, err := apiOf(run, q.Question).reach(ctx, true)
	if err != nil {
		return module.AtlasAnswer{}, looked(err)
	}
	var out module.AtlasAnswer
	for i, one := range all {
		says := map[string]string{"account_ref": one.ID}
		if one.Name != "" {
			says["account_name"] = inLine(one.Name, 100)
		}
		out.Entries = append(out.Entries, module.Entry{At: fmt.Sprintf("data[%d]", i), Kind: "vendor_account", Key: "meta_ads/" + module.KeySegment(one.ID), Says: says})
	}
	return out, nil
}
