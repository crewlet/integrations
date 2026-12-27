package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/crewlet/integrations/sdk/go/module"
)

// change takes one step of a change, in the order the definition has them.
func change(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	c := &changing{api: asCompany(run, q.Question), q: q}
	switch q.Change {
	case "create":
		if q.Step == 0 {
			return c.create(ctx)
		}
		return c.mint(ctx)
	case "enable":
		switch q.Step {
		case 0:
			return c.onAccount(ctx, c.enable)
		case 1:
			return c.mint(ctx)
		}
		return c.retire(ctx)
	case "mint", "rotate":
		if q.Step == 0 {
			return c.mint(ctx)
		}
		return c.retire(ctx)
	case "level":
		return c.onAccount(ctx, c.move)
	case "disable":
		return c.onAccount(ctx, c.disable)
	case "revoke":
		return c.revoke(ctx)
	case "remove":
		// OFF FIRST: an account that is off can do nothing with a key that is left.
		answer, err := c.onAccount(ctx, c.disable)
		if err != nil || answer.Gone {
			return answer, err
		}
		keys, err := c.revoke(ctx)
		keys.Off = true
		return keys, err
	}
	return module.ChangeAnswer{}, fmt.Errorf("the definition has no change %q", q.Change)
}

// changing is one step on one agent's account.
type changing struct {
	api
	q module.ChangeQuestion
}

// account is the id of the agent's account: the one a step before this one made, or the
// one the engine recorded.
func (c *changing) account() string {
	for _, b := range slices.Backward(c.q.Before) {
		if b.ID != "" {
			return b.ID
		}
	}
	if c.q.Agent.Account != nil {
		return c.q.Agent.Account.ID
	}
	if c.q.Have != nil {
		return c.q.Have.ID
	}
	return ""
}

// onAccount reads the account anew for do, which changes it. One that is gone is said to
// be, and the engine makes another.
func (c *changing) onAccount(ctx context.Context, do func(context.Context, user) (module.ChangeAnswer, error)) (module.ChangeAnswer, error) {
	id := c.account()
	if id == "" {
		return module.ChangeAnswer{}, errors.New("the agent has no account to change")
	}
	account, err := c.user(ctx, id)
	switch {
	case err != nil:
		return module.ChangeAnswer{}, c.refused(err, usersPermission)
	case account == nil:
		return module.ChangeAnswer{Gone: true}, nil
	}
	return do(ctx, *account)
}

// create makes the service account WITH ITS ROLE, in one request: one made without would
// have the organization's default role until the next.
func (c *changing) create(ctx context.Context) (module.ChangeAnswer, error) {
	if err := c.roleExists(ctx); err != nil {
		return module.ChangeAnswer{}, err
	}
	email := address(c.q.Question, c.q.Agent.Handle)
	level := map[string]any{"data": []any{map[string]string{"type": "roles", "id": c.q.Agent.Level}}}
	var made struct {
		Data user `json:"data"`
	}
	err := c.call(ctx, http.MethodPost, "/api/v2/service_accounts", map[string]any{"data": map[string]any{
		"type":          "users",
		"attributes":    map[string]any{"email": email, "name": cmp.Or(c.q.Agent.Name, c.q.Agent.Handle) + " (Crewlet)", "service_account": true},
		"relationships": map[string]any{"roles": level},
	}}, &made)
	if no, ok := errors.AsType[*fault](err); ok && no.status == http.StatusConflict {
		return c.adopt(ctx, email, no)
	}
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err, usersPermission)
	}
	return module.ChangeAnswer{ID: made.Data.ID, Name: email}, nil
}

// adopt takes the service account that has the agent's address already, which is there
// after a restore of an older backup: Datadog never deletes one, and the address can't be
// used again. Its older keys go first, since nobody knows who has them.
//
// ONE THAT IS OFF WAITS FOR A PERSON: nothing says who turned it off, or why.
func (c *changing) adopt(ctx context.Context, email string, taken *fault) (module.ChangeAnswer, error) {
	account, err := c.at(ctx, email)
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err, usersPermission)
	}
	if account == nil {
		return module.ChangeAnswer{}, &module.Refused{
			Said:   "Another user at Datadog has this agent's address, " + email + taken.reason(),
			Remedy: "Give that user another address, or choose another domain for the agents' addresses",
			URL:    page(c.q.Question, "users"),
		}
	}
	if account.Attributes.Disabled {
		return module.ChangeAnswer{}, &module.Refused{
			Said:   "This agent's service account, " + email + ", is at Datadog already and turned off.",
			Remedy: "Turn it on there if the agent is to have it",
			URL:    page(c.q.Question, "users"),
		}
	}
	if err := c.deleteKeys(ctx, account.ID); err != nil {
		return module.ChangeAnswer{}, c.refused(err, keysPermission)
	}
	if _, err := c.enable(ctx, *account); err != nil {
		return module.ChangeAnswer{}, err
	}
	return module.ChangeAnswer{ID: account.ID, Name: email, Did: "Took over its service account from before"}, nil
}

// roleExists is a refusal where the chosen role is not at Datadog any more. ANOTHER IS
// NEVER TAKEN IN ITS PLACE.
func (c *changing) roleExists(ctx context.Context) error {
	id := c.q.Agent.Level
	if id == "" {
		return &module.Refused{Said: "No Datadog role is chosen for this agent.", Remedy: "Choose one on the Agents tab"}
	}
	err := c.get(ctx, "/api/v2/roles/"+url.PathEscape(id), nil)
	if gone(err) {
		return &module.Refused{Said: "Datadog has no role with the id " + id + " any more.", Remedy: "Choose another one on the Agents tab", URL: page(c.q.Question, "roles")}
	}
	return c.refused(err, usersPermission)
}

// enable turns the account on and gives it its role. It has no key until the next step,
// so nobody works with a role it had before.
func (c *changing) enable(ctx context.Context, account user) (module.ChangeAnswer, error) {
	if err := c.roleExists(ctx); err != nil {
		return module.ChangeAnswer{}, err
	}
	if account.Attributes.Disabled {
		if err := c.call(ctx, http.MethodPatch, userPath(account.ID), map[string]any{"data": map[string]any{
			"type": "users", "id": account.ID, "attributes": map[string]any{"disabled": false},
		}}, nil); err != nil {
			return module.ChangeAnswer{}, c.refused(err, usersPermission)
		}
	}
	return c.move(ctx, account)
}

// move leaves the account with the chosen role alone. The new one is added before any
// other goes, so that it never has none.
func (c *changing) move(ctx context.Context, account user) (module.ChangeAnswer, error) {
	if err := c.roleExists(ctx); err != nil {
		return module.ChangeAnswer{}, err
	}
	level, has := c.q.Agent.Level, account.roles()
	if !slices.Contains(has, level) {
		if err := c.member(ctx, http.MethodPost, level, account.ID); err != nil {
			return module.ChangeAnswer{}, c.refused(err, usersPermission)
		}
	}
	for _, other := range has {
		if other == level {
			continue
		}
		if err := c.member(ctx, http.MethodDelete, other, account.ID); err != nil && !gone(err) {
			return module.ChangeAnswer{}, c.refused(err, usersPermission)
		}
	}
	return module.ChangeAnswer{}, nil
}

func (c *changing) member(ctx context.Context, method, role, account string) error {
	return c.call(ctx, method, "/api/v2/roles/"+url.PathEscape(role)+"/users",
		map[string]any{"data": map[string]string{"type": "users", "id": account}}, nil)
}

func (c *changing) disable(ctx context.Context, account user) (module.ChangeAnswer, error) {
	if !account.Attributes.Disabled {
		// Datadog's way to disable a user is to delete it, which deletes nothing.
		if err := c.call(ctx, http.MethodDelete, userPath(account.ID), nil, nil); err != nil {
			return module.ChangeAnswer{}, c.refused(err, usersPermission)
		}
	}
	return module.ChangeAnswer{Off: true}, nil
}

// mint makes a key, which the engine keeps before this program reads the answer.
//
// ONE THAT WAS NOT KEPT IS DELETED: Datadog shows a key once, so nobody could ever use
// it or know of it.
func (c *changing) mint(ctx context.Context) (module.ChangeAnswer, error) {
	account := c.account()
	if account == "" {
		return module.ChangeAnswer{}, errors.New("the agent has no account to make a key for")
	}
	keeping, kept := module.Keep(ctx, "agent.app_key", "data.attributes.key")
	var made struct {
		Data key `json:"data"`
	}
	err := c.call(keeping, http.MethodPost, keysPath(account), map[string]any{"data": map[string]any{
		"type": "application_keys", "attributes": map[string]string{"name": keyName},
	}}, &made)
	if gone(err) {
		return module.ChangeAnswer{Gone: true}, nil
	}
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err, keysPermission)
	}
	if err := kept.Err(); err != nil {
		if made.Data.ID == "" {
			return module.ChangeAnswer{}, err
		}
		return module.ChangeAnswer{}, errors.Join(err, c.deleteKey(context.WithoutCancel(ctx), account, made.Data.ID))
	}
	return module.ChangeAnswer{Made: made.Data.ID}, nil
}

// retire deletes the keys of ours that the one just made replaces, and no key that a
// person made. Where that one is not on the account nothing is deleted: the agent may
// still work with an older one.
func (c *changing) retire(ctx context.Context) (module.ChangeAnswer, error) {
	var keep string
	for _, b := range c.q.Before {
		keep = cmp.Or(b.Made, keep)
	}
	keys, err := c.keys(ctx, c.account())
	if err != nil {
		return module.ChangeAnswer{}, c.refused(err, keysPermission)
	}
	if keep == "" || !slices.ContainsFunc(keys, func(k key) bool { return k.ID == keep }) {
		return module.ChangeAnswer{}, errors.New("the new application key is not on the account, so no older one is deleted")
	}
	for _, k := range keys {
		if k.ID == keep || k.Attributes.Name != keyName {
			continue
		}
		if err := c.deleteKey(ctx, c.account(), k.ID); err != nil {
			return module.ChangeAnswer{}, c.refused(err, keysPermission)
		}
	}
	return module.ChangeAnswer{}, nil
}

// revoke deletes every key of the account, a person's too: they would work again with it.
func (c *changing) revoke(ctx context.Context) (module.ChangeAnswer, error) {
	account := c.account()
	if account == "" {
		return module.ChangeAnswer{}, errors.New("the agent has no account whose keys to delete")
	}
	if err := c.deleteKeys(ctx, account); err != nil && !gone(err) {
		return module.ChangeAnswer{}, c.refused(err, keysPermission)
	}
	return module.ChangeAnswer{Dead: []string{"app_key"}}, nil
}

func (c *changing) deleteKeys(ctx context.Context, account string) error {
	keys, err := c.keys(ctx, account)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err := c.deleteKey(ctx, account, k.ID); err != nil {
			return err
		}
	}
	return nil
}

func (c *changing) deleteKey(ctx context.Context, account, id string) error {
	err := c.call(ctx, http.MethodDelete, keysPath(account)+"/"+url.PathEscape(id), nil, nil)
	if gone(err) {
		return nil
	}
	return err
}

// refused is err as a refusal, with Datadog's reason and what to do. What a person can do
// nothing about stays a fault, and is tried again.
func (c *changing) refused(err error, needs string) error {
	if faultOf(err, module.OutcomeRefused, module.OutcomeForbidden) != nil {
		return refused(c.q.Question, err, needs)
	}
	if no := faultOf(err, module.OutcomeGone, module.OutcomeWrong); no != nil {
		return &module.Refused{Said: "Datadog refused the change" + no.reason(), Remedy: "Settle at Datadog what it names, then try again", URL: page(c.q.Question, "users")}
	}
	return err
}
