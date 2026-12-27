package main

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// keyName is what every application key made here is called at Datadog, which is how one
// is told from a key that a person made on the same account.
const keyName = "crewlet"

// user is an account at Datadog, a person's or a service's.
type user struct {
	ID         string `json:"id"`
	Attributes struct {
		Email    string `json:"email"`
		Disabled bool   `json:"disabled"`
		Service  bool   `json:"service_account"`
	} `json:"attributes"`
	Relationships struct {
		Roles struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		} `json:"roles"`
	} `json:"relationships"`
}

// roles are the ids of the account's roles, in one order.
func (u user) roles() []string {
	var ids []string
	for _, r := range u.Relationships.Roles.Data {
		if r.ID != "" {
			ids = append(ids, r.ID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// key is an application key, without its value: Datadog shows that once.
type key struct {
	ID         string `json:"id"`
	Attributes struct {
		Name string `json:"name"`
	} `json:"attributes"`
}

func userPath(id string) string { return "/api/v2/users/" + url.PathEscape(id) }

func keysPath(account string) string {
	return "/api/v2/service_accounts/" + url.PathEscape(account) + "/application_keys"
}

// address is the agent's address at Datadog, which finds its account where nobody knows
// the id. A local part has 64 characters at the most, which a handle leaves room for.
func address(q module.Question, handle string) string {
	return "crewlet-" + strings.ToLower(handle) + "@" + q.Company.Text("email_domain")
}

// user is the account with that id, and nil where there is none.
func (dd api) user(ctx context.Context, id string) (*user, error) {
	var body struct {
		Data user `json:"data"`
	}
	err := dd.get(ctx, userPath(id), &body)
	switch {
	case gone(err):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return &body.Data, nil
}

// serviceAccounts are those whose address or name has text in it. A PERSON IS NEVER AMONG
// THEM: whatever is done with one of these is done to an agent's account.
func (dd api) serviceAccounts(ctx context.Context, text string) ([]user, error) {
	var out []user
	err := eachPage(func(page int) (int, error) {
		var body struct {
			Data []user `json:"data"`
		}
		if err := dd.get(ctx, paged("/api/v2/users", page)+"&filter="+url.QueryEscape(text), &body); err != nil {
			return 0, err
		}
		for _, u := range body.Data {
			if u.Attributes.Service {
				out = append(out, u)
			}
		}
		return len(body.Data), nil
	})
	return out, err
}

// at is the service account with exactly this address, and nil where there is none.
func (dd api) at(ctx context.Context, address string) (*user, error) {
	all, err := dd.serviceAccounts(ctx, address)
	if err != nil {
		return nil, err
	}
	for _, u := range all {
		if strings.EqualFold(u.Attributes.Email, address) {
			return &u, nil
		}
	}
	return nil, nil
}

// keys are the account's application keys.
func (dd api) keys(ctx context.Context, account string) ([]key, error) {
	var out []key
	err := eachPage(func(page int) (int, error) {
		var body struct {
			Data []key `json:"data"`
		}
		err := dd.get(ctx, paged(keysPath(account), page), &body)
		out = append(out, body.Data...)
		return len(body.Data), err
	})
	return out, err
}

// accounts reads every agent's service account: whether it is on, its role, and whether
// the key it works with is still there.
func accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	dd := asCompany(run, q.Question)
	all, err := dd.serviceAccounts(ctx, q.Company.Text("email_domain"))
	if err != nil {
		return module.AccountsAnswer{}, refused(q.Question, err, usersPermission)
	}
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, m module.Member) (module.Account, error) {
		dd := asCompany(run, q.Question)
		account, err := dd.accountOf(ctx, q.Question, m, all)
		if err != nil || account == nil {
			return module.Account{}, refused(q.Question, err, usersPermission)
		}
		keys, err := dd.keys(ctx, account.ID)
		if err != nil {
			return module.Account{}, refused(q.Question, err, keysPermission)
		}
		return module.Account{
			There: true, On: !account.Attributes.Disabled, ID: account.ID, Name: account.Attributes.Email,
			Access:     module.Access{Level: level(account.roles())},
			Credential: standing(m, keys),
		}, nil
	}), nil
}

// level is the one role an account is to have. ONE WITH MORE HAS NO LEVEL OF OURS, and so
// the sync brings it back to the one that was chosen.
func level(roles []string) string {
	switch len(roles) {
	case 0:
		return ""
	case 1:
		return roles[0]
	}
	return fmt.Sprintf("%s and %d more", roles[0], len(roles)-1)
}

// accountOf is the agent's account: the one the engine recorded, or the one at the
// agent's address where a create went out and its answer never came.
func (dd api) accountOf(ctx context.Context, q module.Question, m module.Member, all []user) (*user, error) {
	is := func(u user) bool { return strings.EqualFold(u.Attributes.Email, address(q, m.Handle)) }
	switch {
	case m.Account != nil:
		is = func(u user) bool { return u.ID == m.Account.ID }
	case m.Tried.IsZero():
		return nil, nil
	}
	if i := slices.IndexFunc(all, is); i >= 0 {
		return &all[i], nil
	}
	if m.Account == nil {
		return nil, nil
	}
	// The company may have chosen another domain since, which the listing goes by.
	return dd.user(ctx, m.Account.ID)
}

// standing is whether the account still has the key that the agent works with, or any of
// ours where the engine has no id for it.
func standing(m module.Member, keys []key) string {
	for _, k := range keys {
		if m.Credential != nil && m.Credential.ID != "" {
			if k.ID == m.Credential.ID {
				return module.Good
			}
		} else if k.Attributes.Name == keyName {
			return module.Good
		}
	}
	return module.Gone
}

// role is one of the organization's.
type role struct {
	ID         string `json:"id"`
	Attributes struct {
		Name string `json:"name"`
	} `json:"attributes"`
}

const adminRole = "Datadog Admin Role"

// own are the roles Datadog gives every organization, least first.
var own = []string{"Datadog Read Only Role", "Datadog Standard Role", adminRole}

// options are the organization's roles: Datadog's own, least first, and then the others
// by name, since nothing says which of those may do more.
func options(ctx context.Context, run *module.Run, q module.Question) (module.OptionsAnswer, error) {
	dd := asCompany(run, q)
	var all []role
	err := eachPage(func(page int) (int, error) {
		var body struct {
			Data []role `json:"data"`
		}
		err := dd.get(ctx, paged("/api/v2/roles", page), &body)
		all = append(all, body.Data...)
		return len(body.Data), err
	})
	if err != nil {
		return module.OptionsAnswer{}, refused(q, err, usersPermission)
	}
	place := func(r role) int {
		if i := slices.Index(own, r.Attributes.Name); i >= 0 {
			return i
		}
		return len(own)
	}
	slices.SortFunc(all, func(a, b role) int {
		if d := place(a) - place(b); d != 0 {
			return d
		}
		return strings.Compare(a.Attributes.Name+"\x00"+a.ID, b.Attributes.Name+"\x00"+b.ID)
	})
	answer := module.OptionsAnswer{Where: page(q, "users")}
	for _, r := range all {
		answer.Levels = append(answer.Levels, module.LevelOffer{Value: r.ID, Label: r.Attributes.Name, Administers: r.Attributes.Name == adminRole})
	}
	return answer, nil
}

// refused is err as what a person can do about it, where Datadog said no for want of a
// permission. Anything else is err itself.
func refused(q module.Question, err error, needs string) error {
	if no := faultOf(err, module.OutcomeRefused); no != nil {
		return &module.Refused{Said: "Datadog refused the organization's keys" + no.reason(), Remedy: "Replace the API key or the application key", URL: page(q, "application-keys")}
	}
	if no := faultOf(err, module.OutcomeForbidden); no != nil {
		return &module.Refused{
			Said:   "Datadog did not let Crewlet look after the agents' accounts" + no.reason(),
			Remedy: permissionFix(needs),
			URL:    page(q, "users"),
		}
	}
	return err
}
