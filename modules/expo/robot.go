package main

import (
	"context"
	"errors"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// actor is who a token acts as at Expo: a robot, or a person.
type actor struct {
	Kind string `json:"__typename"`
	ID   string `json:"id"`
	Name string `json:"displayName"`
}

func (a actor) String() string {
	if name := strings.TrimSpace(a.Name); name != "" {
		return name
	}
	return a.ID
}

func (a actor) robot() bool { return a.Kind == "Robot" }

// errDead is a token that Expo takes no longer.
var errDead = errors.New("the token is dead")

// viewer is whose token signs a's requests, or [errDead].
func (a api) viewer(ctx context.Context) (actor, error) {
	var data struct {
		Me *actor `json:"meActor"`
	}
	err := a.ask(ctx, "Viewer", ` { meActor { __typename id displayName } }`, nil, &data)
	switch {
	case said(err, module.OutcomeRefused):
		return actor{}, errDead
	case err != nil:
		return actor{}, err
	case data.Me == nil || data.Me.ID == "":
		return actor{}, errDead
	}
	return *data.Me, nil
}

// role is what an actor may do on an account, as Expo calls it.
type role string

const (
	roleViewer role = "VIEW_ONLY"
	roleAdmin  role = "ADMIN"
	roleOwner  role = "OWNER"
	roleCustom role = "CUSTOM"
)

// named is each role an agent's robot may have: the definition's level, and what Expo's
// pages call it. A ROBOT IS JUDGED BY ITS ROLE, never by the permissions that the role
// happens to carry.
var named = map[role]struct{ level, name string }{
	roleViewer:        {"viewer", "Viewer"},
	"RUNNER":          {"runner", "Runner"},
	"DEVELOPER":       {"developer", "Developer"},
	"RELEASE_MANAGER": {"release_manager", "Release Manager"},
}

// title is what Expo's pages call r.
func (r role) title() string {
	switch r {
	case roleAdmin:
		return "Admin"
	case roleOwner:
		return "Owner"
	}
	if n, ok := named[r]; ok {
		return n.name
	}
	return string(r)
}

// held is r as something that a robot has.
func (r role) held() string {
	if r == roleCustom {
		return "a custom role"
	}
	return "the role " + r.title()
}

var (
	// errNoRole is an actor without a role on the account.
	errNoRole = errors.New("no role on the account")

	// errUnsaid is Expo not saying the role, which is never guessed from permissions.
	errUnsaid = errors.New("no role in Expo's answer")
)

// roleOn is what the token's actor may do on the account of that name.
//
// IT RESTS ON A FIELD EXPO HAS DEPRECATED: a role stands nowhere else in its API. Once
// the field is gone the query is no longer valid, which is [errUnsaid] too.
func (a api) roleOn(ctx context.Context, account string) (role, error) {
	var data struct {
		Account struct {
			ByName *struct {
				Viewer *struct {
					Role role `json:"role"`
				} `json:"viewerUserPermission"`
			} `json:"byName"`
		} `json:"account"`
	}
	err := a.ask(ctx, "Role", `($account: String!) { account { byName(accountName: $account) { viewerUserPermission { role } } } }`,
		map[string]any{"account": account}, &data)
	if f, ok := errors.AsType[*fault](err); ok && f.code == "GRAPHQL_VALIDATION_FAILED" {
		return "", errUnsaid
	}
	switch {
	case said(err, module.OutcomeForbidden, module.OutcomeGone):
		return "", errNoRole
	case err != nil:
		return "", err
	case data.Account.ByName == nil || data.Account.ByName.Viewer == nil:
		return "", errNoRole
	case data.Account.ByName.Viewer.Role == "":
		return "", errUnsaid
	}
	return data.Account.ByName.Viewer.Role, nil
}

// tokensPage is where a person makes an account's robots and their tokens. The account's
// name has letters, digits, dots, hyphens and underscores alone, by its shape.
func tokensPage(account string) string {
	return "https://expo.dev/accounts/" + account + "/settings/access-tokens"
}
