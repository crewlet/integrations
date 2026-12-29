package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// productOnly is the level of an agent that has the product and no role in any place. It can
// do there what the site lets everybody do who has the product.
const productOnly = "product"

// options are the levels there are, and the places the company names.
func options(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	s, at, err := opened(ctx, run, q.Question)
	if err != nil {
		return module.OptionsAnswer{}, err
	}
	levels, err := s.offers(ctx, at)
	if err != nil {
		return module.OptionsAnswer{}, s.refused(err)
	}
	answer := module.OptionsAnswer{
		Levels: levels, Scope: &module.ScopeOffer{},
		Where: s.org.console("service-accounts"), VendorAccount: hostOf(s.root),
	}
	for _, place := range listed(q.Question) {
		answer.Scope.Entries = append(answer.Scope.Entries, module.ScopeEntry{Value: place})
	}
	err = each(answer.Scope.Entries, func(i int, e module.ScopeEntry) error {
		name, no := at.called(ctx, e.Value)
		if hidden(no) {
			return nil // the company's own check tells of it
		}
		answer.Scope.Entries[i].Label = name
		return no
	})
	return answer, s.refused(err)
}

// offers are the levels that an agent can have, least first.
func (s *site) offers(ctx context.Context, at ground) ([]module.LevelOffer, error) {
	first := module.LevelOffer{Value: productOnly, Label: "Product access only", Note: "No role of its own: what " + s.name + " lets everybody do who has it."}
	levels, err := at.levels(ctx)
	return append([]module.LevelOffer{first}, levels...), err
}

// wanted are the places an agent is to have: its scope, or all that the company names.
func wanted(q module.Question, m module.Access) []string {
	if len(m.Scope) > 0 {
		return keys(m.Scope)
	}
	return listed(q)
}

// near are the places in which an agent may have a role that came from here.
func near(q module.Question, m module.Member, have *module.Account) []string {
	all := [][]string{listed(q), m.Scope}
	if m.Applied != nil {
		all = append(all, m.Applied.Scope)
	}
	if have != nil {
		all = append(all, have.Scope)
	}
	return keys(all...)
}

// roster is who has which levels, by the place and the account's id. A place that the product
// doesn't show is not in it.
type roster map[string]map[string][]string

func rosterOf(ctx context.Context, at ground, places []string) (roster, error) {
	found := make([]map[string][]string, len(places))
	err := each(places, func(i int, place string) error {
		all, err := at.holders(ctx, place)
		if hidden(err) {
			return nil
		}
		if all == nil {
			all = map[string][]string{}
		}
		found[i] = all
		return err
	})
	out := roster{}
	for i, place := range places {
		if found[i] != nil {
			out[place] = found[i]
		}
	}
	return out, err
}

// has is what the account has: the level that is wanted where it has no other, or else one
// that differs, and where. The sync puts right what is not as it is wanted.
func (r roster) has(id string, q module.Question, m module.Member) module.Access {
	is := module.Access{Level: productOnly}
	var in []string
	for _, place := range keys(slices.Collect(maps.Keys(r))) {
		held := r[place][id]
		if len(held) > 0 {
			in = append(in, place)
		}
		for _, level := range held {
			if is.Level == productOnly || is.Level == m.Level {
				is.Level = level
			}
		}
	}
	whole := slices.DeleteFunc(wanted(q, m.Access), func(place string) bool { return len(m.Scope) == 0 && r[place] == nil })
	if len(in) == 0 || slices.Equal(in, whole) {
		is.Scope = m.Scope
	} else {
		is.Scope = in
	}
	return is
}

// labelOf begins the label of each token made here for the product. Those of a person, and
// those for the other product, have another.
func (p product) labelOf() string { return "crewlet-" + p.word + "-" }

// ours are the tokens of an account that were made here for the product.
func (s *site) ours(ctx context.Context, account string) ([]token, error) {
	all, err := s.org.tokens(ctx, account)
	return slices.DeleteFunc(all, func(t token) bool { return !strings.HasPrefix(t.Label, s.labelOf()) }), err
}

// accounts reads every agent's service account: its role and where it has it, and the token
// it works with at the product.
func accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	s, at, err := opened(ctx, run, q.Question)
	if err != nil {
		return module.AccountsAnswer{}, err
	}
	all, err := s.org.accounts(ctx)
	if err != nil {
		return module.AccountsAnswer{}, s.refused(err)
	}
	var places []string
	for _, m := range q.Agents {
		places = keys(places, near(q.Question, m, nil))
	}
	r, err := rosterOf(ctx, at, places)
	if err != nil {
		return module.AccountsAnswer{}, s.refused(err)
	}
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, m module.Member) (module.Account, error) {
		a, err := s.accountOf(ctx, all, m)
		if err != nil || a == nil {
			return module.Account{}, s.refused(err)
		}
		tokens, err := s.ours(ctx, a.ID)
		if gone(err) {
			return module.Account{}, nil
		}
		if err != nil {
			return module.Account{}, s.refused(err)
		}
		is := stands(*a, q.Question, m, r, tokens)
		return is, s.lets(ctx, run, q.Question, m, is)
	}), nil
}

// lets is why the product no longer lets an agent in whose account and token are both there.
// Atlassian tells of no account which products it has, so the product is asked as the agent.
//
// ONLY OF ONE THAT IS TO BE ON: the engine takes no step on an account that it was refused,
// and one that is turned off has to come to its end. A NEW TOKEN IS LEFT ALONE while the
// product may not know it yet.
func (s *site) lets(ctx context.Context, run *module.Run, q module.Question, m module.Member, is module.Account) error {
	if !m.On || !is.On || is.Credential != module.Good || !m.Settings.Has("token") ||
		m.Credential == nil || q.Now.Sub(m.Credential.Since) < settling {
		return nil
	}
	err := atGateway(run, q).get(ctx, s.me, nil)
	no := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden)
	if no == nil {
		return err
	}
	return &module.Refused{
		Said:   s.name + " does not let this agent in, though its service account and its API token are there" + no.reason(),
		Remedy: "Check at Atlassian that the account still has " + s.name + ". To give it " + s.name + " again, turn the agent off here, and on again once that is done",
		URL:    s.org.console("service-accounts"),
	}
}

// accountOf is the agent's account: the one the engine recorded, or the one with the agent's
// mark where a create went out and its answer never came, or where another product has made
// one.
func (s *site) accountOf(ctx context.Context, all []account, m module.Member) (*account, error) {
	if m.Account == nil {
		if m.Tried.IsZero() && len(m.Beside) == 0 {
			return nil, nil
		}
		return marked(all, m.Handle), nil
	}
	return s.byID(ctx, all, m.Account.ID)
}

func marked(all []account, handle string) *account {
	if i := slices.IndexFunc(all, func(a account) bool { return a.isFor(handle) }); i >= 0 {
		return &all[i]
	}
	return nil
}

// byID is the service account with that id, and nil where there is none.
//
// ONE THAT THE LISTING LEAVES OUT IS ASKED FOR ITSELF, since the listing may be older than
// the account: one taken for gone would be made a second time.
func (s *site) byID(ctx context.Context, all []account, id string) (*account, error) {
	if i := slices.IndexFunc(all, func(a account) bool { return a.ID == id }); i >= 0 {
		return &all[i], nil
	}
	_, err := s.org.tokens(ctx, id)
	if gone(err) {
		return nil, nil
	}
	return &account{ID: id}, err
}

// mostRetired is how many tokens the engine takes that are in use no longer.
const mostRetired = 20

// stands is how the account stands at the product. ONE THAT ANOTHER PRODUCT MADE IS NOT THERE
// for this one until it has a role or a token here.
func stands(at account, q module.Question, m module.Member, r roster, tokens []token) module.Account {
	a := module.Account{There: true, ID: at.ID, Name: at.Name, Credential: module.Gone, Access: r.has(at.ID, q, m)}
	for _, t := range tokens {
		using := m.Credential == nil || m.Credential.ID == "" || m.Credential.ID == t.ID
		if using && a.Credential == module.Gone {
			a.Credential, a.Ends = module.Good, t.Ends.at()
		} else if len(a.Retired) < mostRetired {
			a.Retired = append(a.Retired, module.Retired{Label: t.Label, Since: t.Since.at()})
		}
	}
	bare := len(tokens) == 0 && a.Level == productOnly
	if bare && m.Account == nil {
		return module.Account{}
	}
	// A SERVICE ACCOUNT CAN'T BE BLOCKED, and one that is off is one with no role and no token.
	// One that was given nothing yet looks the same, and is only not finished.
	a.On = !bare || m.Applied == nil
	if !m.Settings.Has("email") {
		a.Credential = module.Gone // a token alone doesn't sign in, and making another brings both
	}
	return a
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}
