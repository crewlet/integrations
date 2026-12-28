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

// tokenLasts is how long a token works. Atlassian lets one work for 365 days at the most,
// and this leaves room for a sync that comes late.
const tokenLasts = 300 * 24 * time.Hour

// settling is how long a product may refuse a new account. Jira did so for some 70 seconds
// where that was measured, and Atlassian says nothing of it.
const settling = 5 * time.Minute

// change takes one step of a change, in the order the definition has them.
func change(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	s, at, err := opened(ctx, run, q.Question)
	if err != nil {
		return module.ChangeAnswer{}, err
	}
	c := &changing{site: s, at: at, q: q}
	steps := map[string][]func(context.Context) (module.ChangeAnswer, error){
		"create":  {c.create, c.settle, c.mint},
		"enable":  {c.settle, c.mint, c.retire},
		"level":   {c.settle},
		"scope":   {c.settle},
		"mint":    {c.mint, c.retire},
		"rotate":  {c.mint, c.retire},
		"retire":  {c.retire},
		"disable": {c.disable},
		"revoke":  {c.revoke},
		"remove":  {c.remove},
	}[q.Change]
	if q.Step < 0 || q.Step >= len(steps) {
		return module.ChangeAnswer{}, fmt.Errorf("the definition has no step %d of a change %q", q.Step, q.Change)
	}
	return steps[q.Step](ctx)
}

// changing is one step on one agent's account.
type changing struct {
	*site
	at ground
	q  module.ChangeQuestion
}

// account is the agent's, and nil where it is gone. IT IS A SERVICE ACCOUNT, OR NOTHING IS
// DONE TO IT: with a wrong id on record a person's own would be changed or deleted.
func (c *changing) account(ctx context.Context) (*account, error) {
	id := c.q.AccountID()
	if id == "" {
		return nil, errors.New("the agent has no account to change")
	}
	all, err := c.org.accounts(ctx)
	if err != nil {
		return nil, c.refused(err)
	}
	a, err := c.byID(ctx, all, id)
	if err != nil || a == nil || a.page != "" {
		return a, c.refused(err)
	}
	for _, before := range c.q.Before {
		if before.ID == id { // made a moment ago
			return a, nil
		}
	}
	return nil, fmt.Errorf("the organization doesn't list %s among its service accounts, so nothing is done to it", id)
}

// create makes the service account, or takes the one that the agent has already: the other
// product made it, or it is there after a restore of an older backup. Then its older tokens
// go, since nobody knows who has them.
func (c *changing) create(ctx context.Context) (module.ChangeAnswer, error) {
	all, err := c.org.accounts(ctx)
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	if a := marked(all, c.q.Agent.Handle); a != nil {
		answer := module.ChangeAnswer{ID: a.ID, Name: a.Name, Did: "Took over its service account from before"}
		if len(c.q.Agent.Beside) > 0 {
			answer.Did = "Took the service account that it has at Atlassian already"
		}
		if _, err := c.revokeBut(ctx, a.ID, ""); err != nil {
			return module.ChangeAnswer{}, c.refused(err)
		}
		return answer, nil
	}
	// Whether the answer brings the address too is for the mint to see, which reads it from
	// the listing otherwise.
	keeping, _ := module.Keep(ctx, "agent.email", "email")
	var made account
	name := nameFor(c.q.Agent.Agent)
	if err := c.org.call(keeping, http.MethodPost, c.org.accountsPath(), map[string]string{"displayName": name, "description": "An agent of Crewlet's"}, &made); err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	if made.ID == "" {
		return module.ChangeAnswer{}, errors.New("a service account was made, and Atlassian did not say which")
	}
	return module.ChangeAnswer{ID: made.ID, Name: cmp.Or(made.Name, name)}, nil
}

// settle gives the account the product, and the role in what the agent is to have and
// nowhere else. What is new comes before anything goes, so that it never has nothing.
func (c *changing) settle(ctx context.Context) (module.ChangeAnswer, error) {
	a, err := c.account(ctx)
	if err != nil || a == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	level, err := c.level(ctx)
	if err != nil {
		return module.ChangeAnswer{}, err
	}
	if err = c.org.grant(ctx, a.ID, c.grants, c.cloud); err != nil {
		if gone(err) {
			// "Not found in the directory" is what Atlassian says of an account that it made a
			// moment ago. So this is no refusal: the next sync tries again.
			return module.ChangeAnswer{}, fmt.Errorf("the agent's account can't be given %s yet: %w", c.name, err)
		}
		return module.ChangeAnswer{}, c.refused(err)
	}
	places, levels := near(c.q.Question, c.q.Agent, c.q.Have), levelsOf(c.q.Agent, c.q.Have)
	r, err := rosterOf(ctx, c.at, places, levels)
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	want := wanted(c.q.Question, c.q.Agent.Access)
	if level != "" {
		for _, place := range want {
			if r[place] == nil {
				return module.ChangeAnswer{}, &module.Refused{
					Said:   c.name + " shows no " + c.one + " with the key " + place + ", so the agent can have no role there.",
					Remedy: "Correct the " + c.places + " of the agent or of this connection",
				}
			}
			if err := c.give(ctx, place, a.ID, r[place][a.ID], level); err != nil {
				return module.ChangeAnswer{}, err
			}
		}
	}
	for _, place := range places {
		if level != "" && slices.Contains(want, place) {
			continue
		}
		if err := c.give(ctx, place, a.ID, r[place][a.ID], ""); err != nil {
			return module.ChangeAnswer{}, err
		}
	}
	return module.ChangeAnswer{}, nil
}

// level is the one the agent is to have, and empty for the product alone. ONE THAT IS NOT
// THERE ANY MORE IS A REFUSAL, and another is never taken in its place.
func (c *changing) level(ctx context.Context) (string, error) {
	is := c.q.Agent.Level
	if is == productOnly {
		return "", nil
	}
	no := &module.Refused{Said: "No role in " + c.name + " is chosen for this agent.", Remedy: "Choose one on the Agents tab"}
	if is == "" {
		return "", no
	}
	all, err := c.at.levels(ctx)
	if err != nil {
		return "", c.refused(err)
	}
	if !slices.ContainsFunc(all, func(l module.LevelOffer) bool { return l.Value == is }) {
		no.Said, no.Remedy = c.name+" has no longer the role that was chosen for this agent.", "Choose another role on the Agents tab"
		return "", no
	}
	return is, nil
}

// give is [ground.give], and writes nothing where nothing differs.
func (c *changing) give(ctx context.Context, place, account string, has []string, level string) error {
	if level == "" && len(has) == 0 || len(has) == 1 && has[0] == level {
		return nil
	}
	err := c.at.give(ctx, place, account, has, level)
	no := denied(err)
	switch {
	case no == nil:
		return err
	case no.outcome == module.OutcomeRefused:
		return c.refused(err)
	case c.q.Agent.Applied == nil && level != "":
		// AN ACCOUNT THAT NEVER HAD A ROLE MAY BE TOO NEW for the product, which then says that
		// there is no such user.
		return fmt.Errorf("the agent's account can't be given a role in %s yet: %w", place, err)
	}
	return &module.Refused{
		Said:   c.name + " did not change the agent's role in " + place + no.reason(),
		Remedy: "Check that the administrator whose API token the Atlassian connection has administers that " + c.one,
	}
}

// mint makes a token for the product, which the engine keeps before this program reads the
// answer.
//
// ONE THAT WAS NOT KEPT IS REVOKED: Atlassian shows a token once, and one more would come with
// each sync. IT IS NOT TRIED: a product refuses a new account's token for a minute.
func (c *changing) mint(ctx context.Context) (module.ChangeAnswer, error) {
	a, err := c.account(ctx)
	if err != nil || a == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	first := c.q.Agent.Credential == nil
	if first && c.q.Change == "mint" { // the grant may be what failed before
		if err = c.org.grant(ctx, a.ID, c.grants, c.cloud); err != nil {
			return module.ChangeAnswer{}, c.refused(err)
		}
	}
	if !c.q.Agent.Settings.Has("email") {
		if err = c.org.keepEmail(ctx, *a); err != nil {
			return module.ChangeAnswer{}, c.refused(err)
		}
	}
	keeping, kept := module.Keep(ctx, "agent.token", "token")
	var made token
	err = c.org.call(keeping, http.MethodPost, tokensPath(a.ID), map[string]any{
		"label":  fmt.Sprintf("%s%d", c.labelOf(), c.q.Now.UnixMilli()), // an account has no two of one label
		"scopes": c.scopes,
		"expiry": c.q.Now.Add(tokenLasts).UTC().Format(time.RFC3339),
	}, &made)
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	if err := kept.Err(); err != nil {
		if made.ID != "" { // DETACHED, or a run that is over leaves it
			err = errors.Join(err, c.org.revoke(context.WithoutCancel(ctx), a.ID, made.ID))
		}
		return module.ChangeAnswer{}, err
	}
	answer := module.ChangeAnswer{Made: made.ID}
	if first {
		answer.Settles = settling
	}
	return answer, nil
}

// retire revokes the tokens for the product that the one in use replaces. Where that one is
// not on the account nothing is revoked: the agent may still work with an older one.
func (c *changing) retire(ctx context.Context) (module.ChangeAnswer, error) {
	a, err := c.account(ctx)
	if err != nil || a == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	keep := ""
	for _, b := range c.q.Before {
		keep = cmp.Or(b.Made, keep)
	}
	if keep == "" && c.q.Agent.Credential != nil {
		keep = c.q.Agent.Credential.ID
	}
	if keep == "" {
		return module.ChangeAnswer{}, errors.New("nobody knows which token the agent works with, so none is revoked")
	}
	revoked, err := c.revokeBut(ctx, a.ID, keep)
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	return module.ChangeAnswer{Did: "Revoked " + count(revoked, "older API token")}, nil
}

// revokeBut revokes the account's tokens for the product, but for the one with that id, and
// is how many there were.
func (c *changing) revokeBut(ctx context.Context, account, keep string) (revoked int, err error) {
	tokens, err := c.ours(ctx, account)
	if err != nil {
		return 0, err
	}
	if keep != "" && !slices.ContainsFunc(tokens, func(t token) bool { return t.ID == keep }) {
		return 0, errors.New("the API token in use is not on the account, so no other is revoked")
	}
	for _, t := range tokens {
		if t.ID == keep {
			continue
		}
		if err := c.org.revoke(ctx, account, t.ID); err != nil {
			return revoked, err
		}
		revoked++
	}
	return revoked, nil
}

// strip takes the roles in the product and the tokens for it from the account, and says so.
func (c *changing) strip(ctx context.Context, a *account) (did string, err error) {
	places := near(c.q.Question, c.q.Agent, c.q.Have)
	r, err := rosterOf(ctx, c.at, places, levelsOf(c.q.Agent, c.q.Have))
	if err != nil {
		return "", c.refused(err)
	}
	left := 0
	for _, place := range places {
		held := r[place][a.ID]
		if len(held) > 0 {
			left++
		}
		if err = c.give(ctx, place, a.ID, held, ""); err != nil {
			return "", err
		}
	}
	revoked, err := c.revokeBut(ctx, a.ID, "")
	if err != nil {
		return "", c.refused(err)
	}
	return fmt.Sprintf("Took its role in %s and revoked %s", count(left, c.one), count(revoked, "API token")), nil
}

// disable leaves the account with no role and no token. NOTHING TAKES ONE PRODUCT AWAY AGAIN:
// Atlassian has no such call for a service account, so it stays among those who have it.
func (c *changing) disable(ctx context.Context) (module.ChangeAnswer, error) {
	a, err := c.account(ctx)
	if err != nil || a == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	did, err := c.strip(ctx, a)
	if err != nil {
		return module.ChangeAnswer{}, err
	}
	return module.ChangeAnswer{Off: true, Dead: []string{"token"}, Did: did + ". Atlassian can't block a service account, so it stays, with nothing to sign in with"}, nil
}

func (c *changing) revoke(ctx context.Context) (module.ChangeAnswer, error) {
	a, err := c.account(ctx)
	if err != nil || a == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	revoked, err := c.revokeBut(ctx, a.ID, "")
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	return module.ChangeAnswer{Dead: []string{"token"}, Did: "Revoked " + count(revoked, "API token")}, nil
}

// remove deletes the account, or leaves it to the other product where the agent is there.
func (c *changing) remove(ctx context.Context) (module.ChangeAnswer, error) {
	a, err := c.account(ctx)
	if err != nil || a == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	if len(c.q.Agent.Beside) > 0 {
		did, err := c.strip(ctx, a)
		if err != nil {
			return module.ChangeAnswer{}, err
		}
		var others []string
		for _, b := range c.q.Agent.Beside {
			others = append(others, cmp.Or(catalog[b.Name].title, b.Name))
		}
		return module.ChangeAnswer{Gone: true, Did: did + ". The account stays for " + strings.Join(others, " and ")}, nil
	}
	if err := c.org.delete(ctx, a.ID); err != nil && !gone(err) {
		return module.ChangeAnswer{}, c.refused(err)
	}
	return module.ChangeAnswer{Gone: true}, nil
}
