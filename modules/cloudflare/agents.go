package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// lifetime is how long a value of an agent's token is good for. The engine asks for the
// next one two weeks before that.
const lifetime = 90 * 24 * time.Hour

// answered is how long after a request to make a token Cloudflare may have made it.
const answered = 2 * time.Minute

// tokenName is what a person sees in the account's list. It says whose the token is and
// proves nothing: a second company of the same account may have an agent of that name.
func tokenName(handle string) string { return "crewlet-" + handle }

func ends(now time.Time) time.Time { return now.Add(lifetime).UTC().Truncate(time.Second) }

// look reads what the account has to give.
func (a api) look(ctx context.Context, q module.Question) (catalogue, error) {
	groups, err := a.groups(ctx)
	if err != nil {
		return catalogue{}, a.reading(err, "the account's permissions", tokensWrite)
	}
	zones, err := a.zones(ctx)
	if err != nil {
		return catalogue{}, a.reading(err, "the account's zones", zoneRead)
	}
	return newCatalogue(a.account, groups, zones, q.Company.List("zones")), nil
}

// reading is err as a person is told it, where the company's token is what is wrong.
func (a api) reading(err error, what string, needs permission) error {
	switch {
	case came(err, module.OutcomeRefused):
		return &module.Refused{Said: "Cloudflare did not accept the company's token.",
			Remedy: "Create a new token with the permissions the steps name, and paste its value", URL: a.tokensPage()}
	case came(err, module.OutcomeForbidden):
		return &module.Refused{Said: "Cloudflare does not let the company's token read " + what + ".",
			Remedy: "Add the permission " + needs.shown + " to the token at Cloudflare", URL: a.tokensPage()}
	}
	return fmt.Errorf("reading %s: %w", what, err)
}

// unseen is err where the company's token was to read what it may do itself. It is asked of the
// account that was typed, so the wrong one may be why.
func (a api) unseen(err error) error {
	if came(err, module.OutcomeForbidden) {
		return &module.Refused{Said: "Crewlet can't see what the company's token may do: Cloudflare does not let it read its own details in this account.",
			Remedy: "Look whether the account ID is its account's, and add the permission " + tokensWrite.shown + " to the token at Cloudflare", URL: a.tokensPage()}
	}
	return a.reading(err, "its own details", tokensWrite)
}

// accounts reads each agent's token, by the id the engine recorded. None is taken for an
// agent's by its name.
func accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	a := apiOf(run, q.Question)
	has, err := a.look(ctx, q.Question)
	if err != nil {
		return module.AccountsAnswer{}, err
	}
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, _ *module.Run, m module.Member) (module.Account, error) {
		if m.Account == nil {
			return a.lost(ctx, m)
		}
		t, there, err := a.token(ctx, m.Account.ID)
		if err != nil {
			return module.Account{}, a.reading(err, "this agent's token", tokensWrite)
		}
		if !there || t.ended(q.Now) {
			return module.Account{}, nil
		}
		out := module.Account{There: true, On: t.Status == active, ID: t.ID, Name: t.Name, Ends: t.Ends,
			Access: has.access(t.Policies, m.Applied), Credential: module.Good}
		if t.Ends.IsZero() {
			out.Credential = module.Gone // somebody took its end off, and the next value has one
		}
		return out, nil
	}), nil
}

// lost is the token of an agent whose create went out and was never answered. Its value
// is nobody's, so the engine asks for a new one.
//
// ONLY ONE MADE AT THAT MOMENT, and only where it is the one: any other of that name is
// not known to be ours.
func (a api) lost(ctx context.Context, m module.Member) (module.Account, error) {
	if m.Tried.IsZero() {
		return module.Account{}, nil
	}
	all, err := list[token](ctx, a, a.of("/tokens"), nil, aPage)
	if err != nil {
		return module.Account{}, a.reading(err, "the account's tokens", tokensWrite)
	}
	all = slices.DeleteFunc(all, func(t token) bool {
		return t.Name != tokenName(m.Handle) || t.Status != active ||
			t.Made.Before(m.Tried.Truncate(time.Second)) || t.Made.After(m.Tried.Add(answered))
	})
	if len(all) != 1 {
		return module.Account{}, nil
	}
	return module.Account{There: true, On: true, ID: all[0].ID, Name: all[0].Name, Ends: all[0].Ends, Credential: module.Gone}, nil
}

// closed says of each level that can't be given why, and what opens it. The company's
// token gives nothing that it doesn't hold itself.
func (a api) closed(has catalogue, own token, shows bool) map[string]*module.Closed {
	out := map[string]*module.Closed{}
	for _, l := range levels {
		may := at(l.value)
		if lacking := has.lacking(may); len(lacking) > 0 {
			out[l.value] = &module.Closed{Why: "Cloudflare offers this account no permission " + and(lacking) + ".",
				Fix: "Look whether the account has the product that belongs to it"}
			continue
		}
		if !shows {
			continue // it may hold all of them, and Cloudflare will say if it doesn't
		}
		if unheld := shownOf(has.unheld(own.Policies, may)); len(unheld) > 0 {
			out[l.value] = &module.Closed{Why: "The company's token does not hold " + and(unheld) + ".",
				Fix: "Add " + them(len(unheld)) + " to the token at Cloudflare", URL: a.tokensPage()}
		}
	}
	return out
}

func shownOf(of []permission) []string {
	var names []string
	for _, p := range of {
		names = append(names, p.shown)
	}
	return names
}

// options is what an agent can be given now: which levels can't be, and every permission
// that can stand beside one.
func options(ctx context.Context, run *module.Run, q module.Question) (module.OptionsAnswer, error) {
	a := apiOf(run, q)
	has, err := a.look(ctx, q)
	if err != nil {
		return module.OptionsAnswer{}, err
	}
	own, shows, err := a.own(ctx)
	if err != nil {
		return module.OptionsAnswer{}, a.unseen(err)
	}
	out := module.OptionsAnswer{Where: a.tokensPage(), GrantScope: has.reach()}
	closed := a.closed(has, own, shows)
	for _, l := range levels {
		if why := closed[l.value]; why != nil {
			out.Levels = append(out.Levels, module.LevelOffer{Value: l.value, Closed: why})
		}
	}
	seen := map[string]bool{}
	for _, g := range has.groups {
		if seen[g.Name] || never(g.Name) || !has.offers(g.Name) {
			continue
		}
		seen[g.Name] = true
		offer := module.GrantOffer{Value: g.Name, Label: shown(g.Name), Group: "Zone", Reads: onlyReads(g.Name), InLevel: firstWith(g.Name)}
		if len(has.ids(g.Name, onZone)) == 0 {
			offer.Group, offer.Account = "Account", true
		}
		switch {
		case !shows:
			offer.Closed = &module.Closed{Why: "Cloudflare does not show what the company's token holds.",
				Fix: "Add " + tokensWrite.shown + " to the token at Cloudflare", URL: a.tokensPage()}
		case len(has.unheld(own.Policies, []permission{{name: g.Name}})) > 0:
			offer.Closed = &module.Closed{Why: "The company's token does not hold " + offer.Label + ".",
				Fix: "Add it to the token at Cloudflare", URL: a.tokensPage()}
		}
		out.Grants = append(out.Grants, offer)
	}
	slices.SortFunc(out.Grants, func(x, y module.GrantOffer) int {
		return strings.Compare(x.Group+" "+x.Label, y.Group+" "+y.Label)
	})
	return out, nil
}

var errNoToken = errors.New("this agent has no token at Cloudflare")

// change takes one step of a change to an agent's token.
func change(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	a := apiOf(run, q.Question)
	id := q.AccountID()
	switch q.Change {
	case "create":
		return a.create(ctx, run, q)
	case "revoke", "remove", "retire":
		return a.delete(ctx, id)
	case "disable":
		if q.Step > 0 {
			return a.delete(ctx, id)
		}
	}
	t, there, err := token{}, false, errNoToken
	if id != "" {
		t, there, err = a.token(ctx, id)
	}
	switch {
	case err != nil:
		return module.ChangeAnswer{}, a.changing(q.Change, err)
	case !there || t.ended(q.Now):
		return module.ChangeAnswer{Gone: true}, nil
	}
	switch q.Change {
	case "enable", "level", "grants":
		if t.Policies, err = a.may(ctx, q); err != nil {
			return module.ChangeAnswer{}, err
		}
		if q.Change == "enable" {
			t.Status = active
		}
	case "mint", "rotate":
		if q.Step == 0 {
			return a.renew(ctx, run, q, t)
		}
		// THE END AFTER THE VALUE: where this fails the new value ends early, and is
		// renewed again. The other way round an old value would live on.
		t.Ends = ends(q.Now)
	case "disable":
		t.Status = disabled
	default:
		return module.ChangeAnswer{}, fmt.Errorf("this module knows no change %q", q.Change)
	}
	if err := a.update(ctx, t); err != nil {
		return module.ChangeAnswer{}, a.changing(q.Change, err)
	}
	return module.ChangeAnswer{Off: q.Change == "disable"}, nil
}

// may is the policies of the access that q's agent is to have, or why it can't.
func (a api) may(ctx context.Context, q module.ChangeQuestion) ([]policy, error) {
	has, err := a.look(ctx, q.Question)
	if err != nil {
		return nil, err
	}
	own, shows, err := a.own(ctx)
	if err != nil {
		return nil, a.unseen(err)
	}
	want := q.Agent.Access
	if why := a.closed(has, own, shows)[want.Level]; why != nil {
		return nil, &module.Refused{Said: why.Why, Remedy: why.Fix + ", or choose another level for this agent", URL: why.URL}
	}
	policies, err := has.policies(want)
	if err != nil {
		return nil, &module.Refused{Said: "This access can't be given: " + err.Error() + ".", Remedy: "Change what this agent is given on the Agents tab"}
	}
	if shows {
		var of []permission
		for _, g := range want.Grants {
			of = append(of, permission{g.Permission, shown(g.Permission)})
		}
		if unheld := shownOf(has.unheld(own.Policies, of)); len(unheld) > 0 {
			return nil, &module.Refused{Said: "The company's token does not hold " + and(unheld) + ".",
				Remedy: "Add " + them(len(unheld)) + " to the token at Cloudflare, or take the grant off this agent", URL: a.tokensPage()}
		}
	}
	return policies, nil
}

// create makes the agent's token.
func (a api) create(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	policies, err := a.may(ctx, q)
	if err != nil {
		return module.ChangeAnswer{}, err
	}
	mine := api{http: run.For(q.Agent.Handle).HTTP("company"), account: a.account}
	keeping, kept := module.Keep(ctx, "agent.token", "result.value")
	var made token
	_, err = mine.do(keeping, http.MethodPost, a.of("/tokens"), nil,
		written{Name: tokenName(q.Agent.Handle), Policies: policies, Ends: ends(q.Now)}, &made)
	if err != nil {
		return module.ChangeAnswer{}, a.changing(q.Change, err)
	}
	if made.ID == "" {
		return module.ChangeAnswer{}, errors.New("a token was made and Cloudflare gave no id for it")
	}
	if err := a.unlessKept(ctx, kept, made.ID); err != nil {
		return module.ChangeAnswer{}, err
	}
	return module.ChangeAnswer{ID: made.ID, Name: made.Name, Made: made.ID}, nil
}

// renew gives a token its next value. The one of before stops working at once.
func (a api) renew(ctx context.Context, run *module.Run, q module.ChangeQuestion, t token) (module.ChangeAnswer, error) {
	mine := api{http: run.For(q.Agent.Handle).HTTP("company"), account: a.account}
	keeping, kept := module.Keep(ctx, "agent.token", "result")
	if _, err := mine.do(keeping, http.MethodPut, a.tokenPath(t.ID)+"/value", nil, struct{}{}, nil); err != nil {
		return module.ChangeAnswer{}, a.changing(q.Change, err)
	}
	if err := a.unlessKept(ctx, kept, t.ID); err != nil {
		return module.ChangeAnswer{}, err
	}
	return module.ChangeAnswer{Made: t.ID}, nil
}

// unlessKept deletes a token whose value the engine did not get: nobody could use it, and
// nobody would know of it.
func (a api) unlessKept(ctx context.Context, kept *module.Kept, id string) error {
	err := kept.Err()
	if err == nil {
		return nil
	}
	return errors.Join(fmt.Errorf("the token's value was not kept: %w", err), a.remove(ctx, id))
}

func (a api) delete(ctx context.Context, id string) (module.ChangeAnswer, error) {
	if id != "" {
		if err := a.remove(ctx, id); err != nil {
			return module.ChangeAnswer{}, a.changing("delete", err)
		}
	}
	return module.ChangeAnswer{Gone: true}, nil
}

// changing is err as a person is told it, where they can do something about it.
func (a api) changing(change string, err error) error {
	f, ok := errors.AsType[*fault](err)
	if !ok {
		return err
	}
	said := "Cloudflare refused the change."
	if f.said != "" {
		said = "Cloudflare refused the change: " + strings.TrimRight(f.said, ". ") + "."
	}
	switch f.outcome {
	case module.OutcomeRefused:
		return a.reading(err, "", tokensWrite)
	case module.OutcomeForbidden:
		return &module.Refused{Said: said, URL: a.tokensPage(),
			Remedy: "Give the company's token " + tokensWrite.shown + " and every permission this agent is given"}
	case module.OutcomeWrong:
		remedy := "Settle what Cloudflare names there, then try again"
		if change == "create" {
			remedy += ". An account has 500 of these tokens at most, so delete those that nobody uses"
		}
		return &module.Refused{Said: said, Remedy: remedy, URL: a.tokensPage()}
	}
	return err
}
