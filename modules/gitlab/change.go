package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// change takes one step of a change, in the order the definition has them.
func change(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	o, err := opened(ctx, run, q.Question)
	if err != nil {
		return module.ChangeAnswer{}, err
	}
	c := &changing{owner: o, run: run, q: q}
	steps := map[string][]func(context.Context) (module.ChangeAnswer, error){
		"create":  {c.create, c.settle, c.mint},
		"enable":  {c.enable, c.settle, c.mint, c.retire},
		"level":   {c.settle, c.mintForRole, c.retire},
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
	*owner
	run *module.Run
	q   module.ChangeQuestion
}

// account reads the agent's account anew, and is nil where it is gone.
func (c *changing) account(ctx context.Context) (*user, error) {
	id := c.q.AccountID()
	if id == "" {
		return nil, errors.New("the agent has no account to change")
	}
	u, err := c.agents(ctx, id)
	return u, c.refused(err)
}

// create makes the service account. It can do nothing until the next step makes it a
// member.
func (c *changing) create(ctx context.Context) (module.ChangeAnswer, error) {
	name := username(c.q.Question, c.q.Agent.Handle)
	held, err := c.held(ctx, name)
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	if held != nil {
		return c.adopt(ctx, *held)
	}
	if err := c.free(ctx, name); err != nil {
		return module.ChangeAnswer{}, err
	}
	var made user
	err = c.call(ctx, http.MethodPost, c.accountsPath(), map[string]string{"name": cmp.Or(c.q.Agent.Name, c.q.Agent.Handle), "username": name}, &made)
	if no := faultOf(err, module.OutcomeWrong); no != nil && strings.Contains(no.said, "already been taken") {
		// GITLAB DELETES AN ACCOUNT IN ITS OWN TIME, and until then keeps the name of one
		// that no listing has any more. So this is no refusal: the next sync tries again.
		return module.ChangeAnswer{}, fmt.Errorf("GitLab still holds the name %s of an account that it is deleting: %w", name, err)
	}
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	return module.ChangeAnswer{ID: number(made.ID), Name: made.Username, Also: []string{made.Username}}, nil
}

// adopt takes the account of the company's that has the agent's name already, which is
// there after a restore of an older backup. Its older tokens go first, since nobody knows
// who has them.
//
// ONE THAT IS OFF WAITS FOR A PERSON: nothing says who turned it off, or why.
func (c *changing) adopt(ctx context.Context, held user) (module.ChangeAnswer, error) {
	if held.off() {
		return module.ChangeAnswer{}, &module.Refused{
			Said:   "This agent's service account, @" + held.Username + ", is at GitLab already and is " + held.State + ".",
			Remedy: "Turn it on there if the agent is to have it, or delete it",
			URL:    c.members(),
		}
	}
	if _, err := c.revokeBut(ctx, held.ID, ""); err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	return module.ChangeAnswer{ID: number(held.ID), Name: held.Username, Also: []string{held.Username}, Did: "Took over its service account from before"}, nil
}

// free is a refusal where somebody else at GitLab has the name.
func (c *changing) free(ctx context.Context, name string) error {
	var all []user
	if err := c.get(ctx, "/users?username="+url.QueryEscape(name), &all); err != nil {
		return c.refused(err)
	}
	if len(all) == 0 {
		return nil
	}
	return &module.Refused{
		Said:   "Somebody else at GitLab has the username " + name + ", and it is not the account of an agent of yours.",
		Remedy: "Choose another start for the agents' usernames in the settings",
		URL:    c.link("/" + name),
	}
}

// enable turns the account on again, by the way that belongs to how it is off. One that
// nobody blocked has nothing to be done: its memberships come with the next step.
func (c *changing) enable(ctx context.Context) (module.ChangeAnswer, error) {
	u, err := c.account(ctx)
	if err != nil || u == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	if !u.off() {
		return module.ChangeAnswer{Did: "Its account was not blocked"}, nil
	}
	way := map[string]string{"blocked": "unblock", "deactivated": "activate", "banned": "unban"}[u.State]
	if way == "" {
		return module.ChangeAnswer{}, &module.Refused{
			Said:   "@" + u.Username + " is " + u.State + " at GitLab, which Crewlet can't undo.",
			Remedy: "Undo it where it was done, then try again",
			URL:    c.members(),
		}
	}
	err = c.call(ctx, http.MethodPost, "/users/"+number(u.ID)+"/"+way, nil, nil)
	if no := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden); no != nil {
		return module.ChangeAnswer{}, &module.Refused{
			Said:   "GitLab did not let Crewlet turn on @" + u.Username + ", which is " + u.State + no.reason(),
			Remedy: "Have an administrator of this GitLab turn it on, or connect with an administrator's token",
			URL:    c.members(),
		}
	}
	return module.ChangeAnswer{}, c.refused(err)
}

// settle makes the account a member of what the agent is to have, with its role, and of
// nothing else. What is new comes before anything goes, so that it never has nothing.
func (c *changing) settle(ctx context.Context) (module.ChangeAnswer, error) {
	u, err := c.account(ctx)
	if err != nil || u == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	is, err := c.role(ctx, c.q.Agent.Level)
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	wanted := paths(c.q.Agent.Scope)
	if len(wanted) == 0 {
		wanted = []string{""} // the group itself
	}
	for _, place := range wanted {
		if err := c.join(ctx, place, u.ID, is); err != nil {
			return module.ChangeAnswer{}, err
		}
	}
	for _, place := range c.places() {
		if slices.ContainsFunc(wanted, func(w string) bool { return strings.EqualFold(w, place) }) {
			continue
		}
		if _, err := c.leave(ctx, place, u.ID); err != nil {
			return module.ChangeAnswer{}, err
		}
	}
	return module.ChangeAnswer{}, nil
}

// places are all in which the agent may be a member, the group as an empty one.
func (c *changing) places() []string {
	all := near(c.q.Question, c.q.Agent, c.q.Have)
	all = slices.DeleteFunc(all, func(p string) bool { return strings.EqualFold(p, c.group.Path) })
	return append([]string{""}, all...)
}

func (c *changing) in(place string) string { return cmp.Or(place, c.group.Path) }

// member is the account's own membership there, and nil for none.
func (c *changing) member(ctx context.Context, place string, id int64) (*member, error) {
	var m member
	err := c.get(ctx, c.place(place)+"/members/"+number(id), &m)
	if gone(err) {
		return nil, nil
	}
	if err != nil {
		return nil, c.refused(err)
	}
	return &m, nil
}

// join makes the account a member there with this role, and writes nothing where it is.
func (c *changing) join(ctx context.Context, place string, id int64, is role) error {
	now, err := c.member(ctx, place, id)
	if err != nil || now != nil && now.value() == is.value {
		return err
	}
	body := map[string]any{"access_level": is.level}
	if is.id != 0 {
		body["member_role_id"] = is.id
	}
	method, path := http.MethodPost, c.place(place)+"/members"
	if now == nil {
		body["user_id"] = id
	} else {
		method, path = http.MethodPut, path+"/"+number(id)
		if is.id == 0 {
			body["member_role_id"] = nil // else the role that somebody made stays
		}
	}
	err = c.call(ctx, method, path, body, nil)
	if no := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden, module.OutcomeGone, module.OutcomeWrong); no != nil {
		return &module.Refused{
			Said:   "GitLab did not make the agent a member of " + c.in(place) + " as " + is.label + no.reason(),
			Remedy: "Check that it is there, and that @" + c.me.Username + " may give that role in it",
			URL:    c.members(),
		}
	}
	return err
}

// leave ends the account's own membership there, and is whether there was one.
//
// THE GROUP ALONE: GitLab would else take the memberships of its projects as well, which
// a move from the group to one of them has only just made.
func (c *changing) leave(ctx context.Context, place string, id int64) (bool, error) {
	now, err := c.member(ctx, place, id)
	if err != nil || now == nil {
		return false, err
	}
	path := c.place(place) + "/members/" + number(id)
	if place == "" {
		path += "?skip_subresources=true"
	}
	if err := c.call(ctx, http.MethodDelete, path, nil, nil); err != nil && !gone(err) {
		return false, c.refused(err)
	}
	return true, nil
}

// mintForRole makes another token where the role takes other scopes than the one in use
// has, and leaves that one otherwise.
func (c *changing) mintForRole(ctx context.Context) (module.ChangeAnswer, error) {
	u, err := c.account(ctx)
	if err != nil || u == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	is, err := c.role(ctx, c.q.Agent.Level)
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	tokens, err := c.tokens(ctx, u.ID)
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	if in := c.q.Agent.Credential; in != nil {
		for _, t := range tokens {
			if number(t.ID) == in.ID && slices.Equal(slices.Sorted(slices.Values(t.Scopes)), is.scopes()) {
				return module.ChangeAnswer{Did: "Kept its access token, which has the scopes the role needs"}, nil
			}
		}
	}
	return c.mint(ctx)
}

// mint makes a token, which the engine keeps before this program reads the answer, and
// tries it.
//
// ONE THAT WAS NOT KEPT, AND ONE THAT GITLAB REFUSES, IS REVOKED: GitLab shows a token
// once, and one that is refused at once is an account that can't sign in. Left there, one
// more would come with each sync.
func (c *changing) mint(ctx context.Context) (module.ChangeAnswer, error) {
	u, err := c.account(ctx)
	if err != nil || u == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	is, err := c.role(ctx, c.q.Agent.Level)
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	keeping, kept := module.Keep(ctx, "agent.token", "token")
	var made token
	if err := c.call(keeping, http.MethodPost, c.tokensPath(u.ID), map[string]any{"name": tokenName, "scopes": is.scopes()}, &made); err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	undo := func(why error) error {
		if made.ID == 0 {
			return why
		}
		return errors.Join(why, c.revokeOne(context.WithoutCancel(ctx), u.ID, made.ID))
	}
	if err := kept.Err(); err != nil {
		return module.ChangeAnswer{}, undo(err)
	}
	agent := api{http: c.run.HTTP("agent"), web: c.web}
	if err := agent.get(ctx, "/user", nil); faultOf(err, module.OutcomeRefused) != nil {
		if err := undo(nil); err != nil {
			return module.ChangeAnswer{}, err
		}
		return module.ChangeAnswer{}, &module.Refused{
			Said:   "GitLab refused a token that it had made for @" + u.Username + " a moment before, so that account can't sign in.",
			Remedy: "Look at the account at GitLab, then try again",
			URL:    c.members(),
		}
	}
	return module.ChangeAnswer{Made: number(made.ID)}, nil
}

// retire revokes the tokens of ours that the one in use replaces. Where that one is not
// on the account nothing is revoked: the agent may still work with an older one.
func (c *changing) retire(ctx context.Context) (module.ChangeAnswer, error) {
	u, err := c.account(ctx)
	if err != nil || u == nil {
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
	revoked, err := c.revokeBut(ctx, u.ID, keep)
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	return module.ChangeAnswer{Did: "Revoked " + count(revoked, "older access token")}, nil
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return number(int64(n)) + " " + what + "s"
}

// revokeBut revokes the account's tokens that were made here, but for the one with that
// id, and is how many there were.
func (c *changing) revokeBut(ctx context.Context, account int64, keep string) (int, error) {
	tokens, err := c.tokens(ctx, account)
	if err != nil {
		return 0, err
	}
	if keep != "" && !slices.ContainsFunc(tokens, func(t token) bool { return number(t.ID) == keep }) {
		return 0, errors.New("the access token in use is not on the account, so no other is revoked")
	}
	revoked := 0
	for _, t := range tokens {
		if number(t.ID) == keep {
			continue
		}
		if err := c.revokeOne(ctx, account, t.ID); err != nil {
			return revoked, err
		}
		revoked++
	}
	return revoked, nil
}

func (c *changing) revokeOne(ctx context.Context, account, id int64) error {
	path := c.tokensPath(account) + "/" + number(id)
	if c.instance {
		path = "/personal_access_tokens/" + number(id)
	}
	if err := c.call(ctx, http.MethodDelete, path, nil, nil); err != nil && !gone(err) {
		return err
	}
	return nil
}

// disable turns the account off and keeps it: blocked where the company's token is an
// administrator's, and otherwise a member of nothing.
func (c *changing) disable(ctx context.Context) (module.ChangeAnswer, error) {
	u, err := c.account(ctx)
	if err != nil || u == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	if u.off() {
		return module.ChangeAnswer{Off: true, Did: "Its account was " + u.State + " already"}, nil
	}
	if c.me.Admin {
		if err := c.call(ctx, http.MethodPost, "/users/"+number(u.ID)+"/block", nil, nil); err != nil {
			return module.ChangeAnswer{}, c.refused(err)
		}
		return module.ChangeAnswer{Off: true, Did: "Blocked @" + u.Username}, nil
	}
	left := 0
	for _, place := range c.places() {
		was, err := c.leave(ctx, place, u.ID)
		if err != nil {
			return module.ChangeAnswer{}, err
		}
		if was {
			left++
		}
	}
	return module.ChangeAnswer{Off: true, Did: "Ended " + count(left, "membership") + " of @" + u.Username + ". Only an administrator's token can block it, so the account stays, with no access"}, nil
}

func (c *changing) revoke(ctx context.Context) (module.ChangeAnswer, error) {
	u, err := c.account(ctx)
	if err != nil || u == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	revoked, err := c.revokeBut(ctx, u.ID, "")
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err)
	}
	return module.ChangeAnswer{Dead: []string{"token"}, Did: "Revoked " + count(revoked, "access token")}, nil
}

func (c *changing) remove(ctx context.Context) (module.ChangeAnswer, error) {
	u, err := c.account(ctx)
	if err != nil || u == nil {
		return module.ChangeAnswer{Gone: err == nil}, err
	}
	if err := c.call(ctx, http.MethodDelete, c.accountsPath()+"/"+number(u.ID), nil, nil); err != nil && !gone(err) {
		return module.ChangeAnswer{}, c.refused(err)
	}
	return module.ChangeAnswer{Gone: true}, nil
}
