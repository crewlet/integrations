package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// The levels, as the definition has them.
const (
	levelRead       = "read"
	levelOperate    = "operate"
	levelAdminister = "administer"
)

// The roles of a system user. AN ADMIN ONE REACHES ALL OF THE BUSINESS PORTFOLIO, so no agent's is.
const (
	roleAdmin    = "ADMIN"
	roleEmployee = "EMPLOYEE"
)

// tasksOf are Meta's tasks on an ad account that each level takes, the one that tells it first.
var tasksOf = map[string][]string{
	levelAdminister: {"MANAGE", "ADVERTISE", "ANALYZE"},
	levelOperate:    {"ADVERTISE", "ANALYZE"},
	levelRead:       {"ANALYZE"},
}

// scopesOf are the permissions that a token of each level has at the least.
var scopesOf = map[string][]string{
	levelAdminister: {"ads_management", "ads_read", "business_management"},
	levelOperate:    {"ads_management", "ads_read"},
	levelRead:       {"ads_read"},
}

// takes reports whether a token of that level may have the permission.
func takes(level, permission string) bool {
	switch level {
	case levelAdminister:
		return known(permission)
	case levelOperate:
		return known(permission) && permission != "business_management"
	}
	return slices.Contains(readOnly, permission)
}

// systemUser is one of the business portfolio's.
type systemUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

// userName is what an agent's system user is called at Meta, which finds it where nobody knows
// its ID.
func userName(handle string) string { return "crewlet-" + strings.ToLower(handle) }

// cantMake is why no agent can have a system user of its own, and nil where one can.
func (a *api) cantMake() *module.Closed {
	if a.has.Has("maker_token") && a.has.Has("business_id") {
		return nil
	}
	return &module.Closed{Why: "Nobody gave Crewlet the token of an Admin system user, which makes the agents' own",
		Fix: "Give it with the business portfolio's ID in the connection's settings."}
}

// users are the business portfolio's system users.
func (a *api) users(ctx context.Context) ([]systemUser, error) {
	var out []systemUser
	_, err := all(ctx, a, makerToken, at(a.has.Text("business_id"), "system_users"), params{"fields": "id,name,role", "limit": 100}, mostReach,
		func(one systemUser) (bool, error) {
			out = append(out, one)
			return true, nil
		})
	return out, err
}

// staff are the tasks that each user has on an ad account, by the user's ID.
func (a *api) staff(ctx context.Context, account string) (map[string][]string, error) {
	return a.tasks.do(account, func() (map[string][]string, error) {
		out := map[string][]string{}
		_, err := all(ctx, a, makerToken, at(account, "assigned_users"), params{"business": a.has.Text("business_id"), "fields": "id,tasks", "limit": 100}, mostReach,
			func(one struct {
				ID    string   `json:"id"`
				Tasks []string `json:"tasks"`
			}) (bool, error) {
				out[one.ID] = one.Tasks
				return true, nil
			})
		return out, err
	})
}

// holds are the tasks that a system user has on each ad account it is assigned. No answer of
// Meta's says both, and one without the other would have the engine change what is right.
func (a *api) holds(ctx context.Context, user string) (map[string][]string, error) {
	out := map[string][]string{}
	if _, err := all(ctx, a, makerToken, at(user, "assigned_ad_accounts"), params{"fields": "id", "limit": 100}, mostReach, func(one struct {
		ID string `json:"id"`
	}) (bool, error) {
		out[one.ID] = nil
		return true, nil
	}); err != nil {
		return nil, err
	}
	accounts := slices.Sorted(maps.Keys(out))
	has := make([][]string, len(accounts))
	if err := each(len(accounts), func(i int) error {
		staff, err := a.staff(ctx, accounts[i])
		if err != nil {
			return err
		}
		tasks, there := staff[user]
		if !there {
			return fmt.Errorf("the system user %s is assigned %s, and Meta does not name it among those who work there", user, accounts[i])
		}
		has[i] = tasks
		return nil
	}); err != nil {
		return nil, err
	}
	for i, account := range accounts {
		out[account] = has[i]
	}
	return out, nil
}

// levelOf is the level that tasks come to, and empty for none of them.
func levelOf(tasks []string) string {
	for _, level := range []string{levelAdminister, levelOperate, levelRead} {
		if slices.Contains(tasks, tasksOf[level][0]) {
			return level
		}
	}
	return ""
}

// accessOf is what a system user may do. WHERE ITS AD ACCOUNTS DIFFER, one that is not at the level
// the company wants is what counts, or nobody would ever set that right.
func accessOf(held map[string][]string, wanted string) module.Access {
	is := module.Access{Scope: slices.Sorted(maps.Keys(held))}
	for _, account := range is.Scope {
		if is.Level = levelOf(held[account]); is.Level != wanted {
			break
		}
	}
	return is
}

// systemUsers reads what each agent has at Meta. Meta turns no system user off, so one that is
// assigned no ad account is off.
func systemUsers(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	a := apiOf(run, q.Question)
	if len(q.Agents) == 0 {
		return module.AccountsAnswer{}, nil
	}
	if no := a.cantMake(); no != nil {
		return module.AccountsAnswer{}, &module.Refused{Said: no.Why + ".", Remedy: no.Fix}
	}
	users, err := a.users(ctx)
	if err != nil {
		return module.AccountsAnswer{}, unmade(err)
	}
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, m module.Member) (module.Account, error) {
		var is func(systemUser) bool
		switch {
		case m.Account != nil:
			is = func(u systemUser) bool { return u.ID == m.Account.ID }
		case !m.Tried.IsZero():
			is = func(u systemUser) bool { return u.Name == userName(m.Handle) && u.Role != roleAdmin }
		default:
			return module.Account{}, nil
		}
		i := slices.IndexFunc(users, is)
		if i < 0 {
			return module.Account{}, nil
		}
		if users[i].Role == roleAdmin {
			return module.Account{}, noAdmin(users[i].Name)
		}
		held, err := a.holds(ctx, users[i].ID)
		if err != nil {
			return module.Account{}, unmade(err)
		}
		account := module.Account{There: true, On: len(held) > 0, ID: users[i].ID, Name: inLine(users[i].Name, 100), Access: accessOf(held, m.Level)}
		if !m.Settings.Has("token") {
			return account, nil
		}
		own := apiOf(run, q.Question)
		own.agent = m.Handle
		t, err := own.token(ctx, agentToken, true)
		if err != nil {
			return module.Account{}, unmade(err)
		}
		account.Credential, account.Ends = module.Good, t.Ends
		if t.wrong(agentToken, q.Company.Text("app_id")) != "" || !t.fits(account.Level) {
			account.Credential, account.Ends = module.Gone, t.Ends
		}
		return account, nil
	}), nil
}

// fits reports whether the token has what an agent of that level needs, and no more than it may
// have. It says nothing of an agent without a level, who is assigned nothing.
func (t token) fits(level string) bool {
	return level == "" || covers(t.Scopes, scopesOf[level]) &&
		!slices.ContainsFunc(t.Scopes, func(permission string) bool { return !takes(level, permission) })
}

func noAdmin(name string) *module.Refused {
	return &module.Refused{Said: "The system user " + inLine(name, 100) + " is an Admin one, which reaches all of the business portfolio.",
		Remedy: "Make it an Employee one in Business Settings, under System users", URL: home}
}

// unmade is an answer of Meta's to a look at the system users, or to a change of one: what a person
// has to do about it, or a fault where Meta is only down.
func unmade(err error) error {
	f, ok := errorOf(err)
	switch {
	case !ok || f.down():
		return err
	case f.outcome == module.OutcomeRefused:
		return &module.Refused{Said: "Meta does not take the admin system user's token any more" + colon(f.said),
			Remedy: "Generate a new one for it, with business_management, and paste it in the connection's settings", URL: home}
	}
	return &module.Refused{Said: "Meta does not let the admin system user look after the agents' system users" + colon(f.said),
		Remedy: "Settle in Business Settings what it names, under System users, then try again", URL: home}
}

// changes are the steps of each change, in the order that the definition has their sentences.
//
// THE OLD TOKENS GO BEFORE THERE IS A NEW ONE: Meta names no token, so nobody could delete the old
// one alone once the engine has the new. The agent's calls are refused in between.
var changes = map[string][]func(*making, context.Context) (module.ChangeAnswer, error){
	"create":  {(*making).user, (*making).assign, (*making).mint},
	"enable":  {(*making).assign, (*making).revoke, (*making).mint},
	"level":   {(*making).assign, (*making).revoke, (*making).mint},
	"scope":   {(*making).assign},
	"mint":    {(*making).revoke, (*making).mint},
	"rotate":  {(*making).revoke, (*making).mint},
	"disable": {(*making).disable},
	"revoke":  {(*making).revoke},
	"remove":  {(*making).remove},
}

// making is one step of a change to an agent's system user.
type making struct {
	*api
	q module.ChangeQuestion
}

// changeUser takes one step of a change to an agent's system user.
func changeUser(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	c := &making{api: apiOf(run, q.Question), q: q}
	c.agent = q.Agent.Handle
	steps := changes[q.Change]
	if q.Step >= len(steps) {
		return module.ChangeAnswer{}, fmt.Errorf("the change %q has no step %d", q.Change, q.Step)
	}
	if no := c.cantMake(); no != nil {
		return module.ChangeAnswer{}, &module.Refused{Said: no.Why + ".", Remedy: no.Fix}
	}
	if q.AccountID() == "" && q.Change != "create" {
		return module.ChangeAnswer{}, errors.New("the agent has no system user to change")
	}
	answer, err := steps[q.Step](c, ctx)
	if err != nil {
		return answer, unmade(err)
	}
	return answer, nil
}

// does makes one change at Meta, as the admin system user.
func (c *making) does(ctx context.Context, method, path string, with params) error {
	return c.into(ctx, makerToken, method, path, with, &struct{}{})
}

// codeMost is Meta's "maximum number of system users", which it says as the code or below it.
const codeMost = 3949

// user makes the agent's system user, or takes the one with its name, which is there where the
// agent was removed before: Meta deletes none, and counts each. Its older tokens go first, since
// nobody knows who has them.
func (c *making) user(ctx context.Context) (module.ChangeAnswer, error) {
	var none module.ChangeAnswer
	name := userName(c.q.Agent.Handle)
	users, err := c.users(ctx)
	if err != nil {
		return none, err
	}
	if i := slices.IndexFunc(users, func(u systemUser) bool { return u.Name == name }); i >= 0 {
		if users[i].Role == roleAdmin {
			return none, noAdmin(name)
		}
		if err = c.does(ctx, http.MethodDelete, at(users[i].ID, "access_tokens"), nil); err != nil {
			return none, err
		}
		return module.ChangeAnswer{ID: users[i].ID, Name: name, Did: "Took over its system user from before"}, nil
	}
	var made struct {
		ID string `json:"id"`
	}
	err = c.into(ctx, makerToken, http.MethodPost, at(c.has.Text("business_id"), "system_users"), params{"name": name, "role": roleEmployee}, &made)
	if f, ok := errorOf(err); ok && (f.code == codeMost || f.subcode == codeMost) {
		return none, &module.Refused{Said: fmt.Sprintf("Meta allows the business portfolio no more system users than the %d it has, and deletes none.", len(users)),
			Remedy: "Let this agent work with the company's account, or get Full access to the Marketing API, with which Meta allows more", URL: apps}
	}
	if err != nil {
		return none, err
	}
	if made.ID == "" {
		return none, errors.New("a system user was made, and Meta did not say its ID")
	}
	return module.ChangeAnswer{ID: made.ID, Name: name}, nil
}

// assign leaves the system user with the agent's ad accounts alone, at the tasks of its level.
func (c *making) assign(ctx context.Context) (module.ChangeAnswer, error) {
	var none module.ChangeAnswer
	tasks, user := tasksOf[c.q.Agent.Level], c.q.AccountID()
	if len(tasks) == 0 || len(c.q.Agent.Scope) == 0 {
		return none, &module.Refused{Said: "No level or no ad account is chosen for this agent.", Remedy: "Choose both on the Agents tab"}
	}
	held, err := c.holds(ctx, user)
	if err != nil {
		return none, err
	}
	for _, account := range c.q.Agent.Scope {
		if accountID(account) != account {
			return none, refuse("%q is no ad account, which is act_ and its digits.", inLine(account, 40))
		}
		if has, there := held[account]; there && levelOf(has) == c.q.Agent.Level {
			continue
		}
		if err := c.does(ctx, http.MethodPost, at(account, "assigned_users"), params{"user": user, "tasks": tasks, "business": c.has.Text("business_id")}); err != nil {
			return none, err
		}
	}
	return none, c.takeBack(ctx, held, c.q.Agent.Scope)
}

// takeBack takes the ad accounts from the system user but for those in keep.
func (c *making) takeBack(ctx context.Context, held map[string][]string, keep []string) error {
	c.remember(ctx, c.of("accounts"), reached{}) // else an agent reads for minutes what it had
	for _, account := range slices.Sorted(maps.Keys(held)) {
		if slices.Contains(keep, account) {
			continue
		}
		if err := c.does(ctx, http.MethodDelete, at(account, "assigned_users"), params{"user": c.q.AccountID(), "business": c.has.Text("business_id")}); err != nil {
			return err
		}
	}
	return nil
}

func (c *making) disable(ctx context.Context) (module.ChangeAnswer, error) {
	held, err := c.holds(ctx, c.q.AccountID())
	if err == nil {
		err = c.takeBack(ctx, held, nil)
	}
	return module.ChangeAnswer{Off: err == nil}, err
}

// revoke has every token of the system user's refused from now on.
func (c *making) revoke(ctx context.Context) (module.ChangeAnswer, error) {
	if err := c.does(ctx, http.MethodDelete, at(c.q.AccountID(), "access_tokens"), nil); err != nil {
		return module.ChangeAnswer{}, err
	}
	c.remember(ctx, c.of("token/"+agentToken), token{}) // what Meta said of it holds no longer
	return module.ChangeAnswer{Dead: []string{"token"}}, nil
}

func (c *making) remove(ctx context.Context) (module.ChangeAnswer, error) {
	if answer, err := c.revoke(ctx); err != nil {
		return answer, err
	}
	answer, err := c.disable(ctx)
	answer.Gone = err == nil
	return answer, err
}

// mint makes the agent's token, which the engine keeps before this program reads the answer. ONE
// THAT WAS NOT KEPT IS REVOKED: Meta shows a token once.
func (c *making) mint(ctx context.Context) (module.ChangeAnswer, error) {
	var none module.ChangeAnswer
	user, app := c.q.AccountID(), c.has.Text("app_id")
	scopes, err := c.scopes(ctx)
	if err != nil {
		return none, err
	}
	// The app may be the system user's already. Meta doesn't document what it says to that, so what
	// it says counts only where it gives no token either.
	added := c.does(ctx, http.MethodPost, at(user, "applications"), params{"business_app": app})
	keeping, kept := module.Keep(ctx, "agent.token", "access_token")
	err = c.does(keeping, http.MethodPost, at(user, "access_tokens"),
		params{"business_app": app, "scope": strings.Join(scopes, ","), "set_token_expires_in_60_days": true})
	if err != nil {
		if f, ok := errorOf(added); ok && f.said != "" {
			if no, ok := errorOf(err); ok && !no.down() {
				no.said = strings.TrimSpace(no.said + " Meta did not add the app to the system user: " + f.said)
			}
		}
		return none, err
	}
	if err := kept.Err(); err != nil {
		return none, errors.Join(err, c.does(context.WithoutCancel(ctx), http.MethodDelete, at(user, "access_tokens"), nil))
	}
	return none, nil
}

// scopes are the permissions of a new token: what its level takes, and what else of that the
// company's own tokens have, which shows that Meta lets the app have it.
func (c *making) scopes(ctx context.Context) ([]string, error) {
	level := c.q.Agent.Level
	out := slices.Clone(scopesOf[level])
	for _, name := range tokenNames {
		if !c.has.Has(name + "_token") {
			continue
		}
		t, err := c.token(ctx, name, false)
		if err != nil {
			return nil, err
		}
		for _, permission := range t.Scopes {
			if t.Valid && permission != "public_profile" && takes(level, permission) && !slices.Contains(out, permission) {
				out = append(out, permission)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// maker looks at the admin system user's token, which is there to make the agents' own.
func (a *api) maker(ctx context.Context) (token, *module.Refused, error) {
	const again = "Generate one for an Admin system user of the business portfolio, for your app, with business_management"
	t, err := a.token(ctx, makerToken, true)
	if err != nil {
		return t, nil, err
	}
	if no := t.wrong(makerToken, a.has.Text("app_id")); no != "" {
		return t, &module.Refused{Said: no, Remedy: again, URL: home}, nil
	}
	users, err := a.users(ctx)
	if f, ok := errorOf(err); ok && !f.down() {
		return t, &module.Refused{Said: "Meta does not list the system users of the business portfolio " + a.has.Text("business_id") + colon(f.said),
			Remedy: "Compare the ID with the one in Business Settings, under Business info, and make sure that the token is of its Admin system user", URL: home}, nil
	}
	if err != nil {
		return t, nil, err
	}
	if !slices.ContainsFunc(users, func(u systemUser) bool { return u.ID == t.User && u.Role == roleAdmin }) {
		return t, &module.Refused{Said: "The " + inWords(makerToken) + " is of none of the business portfolio's Admin system users, and only those make others.", Remedy: again, URL: home}, nil
	}
	return t, nil, nil
}

// asItself is the token of the agent's own system user, where that covers a call.
func (a *api) asItself(ctx context.Context, need []string) (string, error) {
	t, err := a.token(ctx, agentToken, false)
	if err != nil {
		return "", err
	}
	if no := t.wrong(agentToken, a.has.Text("app_id")); no != "" {
		return "", &module.Refused{Said: no, Remedy: "Crewlet makes a new one by itself. Try again in a few minutes"}
	}
	if missing := lacks(t.Scopes, need); len(missing) > 0 {
		return "", &module.Refused{Said: "Your own token lacks the permission " + strings.Join(missing, " and ") + ".",
			Remedy: "Ask a person to give the company's tokens that permission where your level takes it, and then to make yours anew on the connection's Agents tab"}
	}
	return agentToken, nil
}
