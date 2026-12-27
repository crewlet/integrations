package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/crewlet/integrations/sdk/go/module"
)

// company looks at the token that makes the agents' own: that it works, that it holds
// what it needs itself and at least the first level, and what else it could show.
func company(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	a := apiOf(run, q.Question)
	own, shows, err := a.own(ctx)
	switch {
	case came(err, module.OutcomeRefused):
		return module.CompanyAnswer{}, &module.Refused{Said: "This is no valid Cloudflare API token of this account.",
			Remedy: "Paste only the token's value, from **Copy** on the token's page, and look whether the account ID is its account's", URL: a.tokensPage()}
	case err != nil:
		return module.CompanyAnswer{}, a.reading(err, "itself", tokensWrite)
	case own.Status != active:
		return module.CompanyAnswer{}, &module.Refused{Said: "Cloudflare says that this token is " + own.Status + ", so nothing can be done with it.",
			Remedy: "Turn it on again at Cloudflare, or create a new one", URL: a.tokensPage()}
	}
	has, err := a.look(ctx, q.Question)
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	out := module.CompanyAnswer{Ends: own.Ends, Facts: []module.Fact{{Label: "Zones", Value: strconv.Itoa(len(has.reach()))}}}
	if len(has.unknown) > 0 {
		out.Found = append(out.Found, module.Found{Kind: module.GrantShort, Title: "Zones not found",
			Said:   "The token sees no zone " + some(has.unknown) + " in this account, so no agent reaches it.",
			Remedy: "Correct the zones, or give the token access to them at Cloudflare", URL: a.tokensPage(), About: "zones"})
	}
	if shows {
		if unheld := shownOf(has.unheld(own.Policies, ownPermissions)); len(unheld) > 0 {
			return module.CompanyAnswer{}, &module.Refused{Said: "The token does not hold " + and(unheld) + ", which it needs to manage the agents' tokens.",
				Remedy: "Add " + them(len(unheld)) + " to the token at Cloudflare", URL: a.tokensPage()}
		}
	}
	closed := a.closed(has, own, shows)
	for i, l := range levels {
		why := closed[l.value]
		switch {
		case why == nil:
			continue
		case i == 0:
			return module.CompanyAnswer{}, &module.Refused{Said: "No agent can be given a level yet. " + why.Why, Remedy: why.Fix, URL: why.URL}
		}
		out.Found = append(out.Found, module.Found{Kind: module.LevelUnavailable, Title: "The level " + l.label + " can't be given",
			Said: why.Why, Remedy: why.Fix, URL: why.URL})
		break // each level after it lacks the same
	}
	if shows {
		if more, shown := seeMore(has, own); len(more) > 0 {
			out.Found = append(out.Found, module.Found{Kind: module.CoveragePartial, Title: "See more in the atlas",
				Said:   "The token can show " + and(shown) + " as well. Everything else works without that.",
				Remedy: "Add " + and(more) + " to the token at Cloudflare, or leave it as it is", URL: a.tokensPage()})
		}
	}
	return out, nil
}

// seeMore is what the token could be given for the atlas, and what that would show.
func seeMore(has catalogue, own token) (names, shows []string) {
	for _, p := range atlasPermissions {
		if len(has.unheld(own.Policies, []permission{p.permission})) > 0 {
			names, shows = append(names, p.permission.shown), append(shows, p.shows)
		}
	}
	return names, shows
}

// some is the first three of many names.
func some(names []string) string {
	if len(names) <= 3 {
		return and(names)
	}
	return and(append(slices.Clone(names[:3]), fmt.Sprintf("%d more", len(names)-3)))
}
