package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// tokenName is what every token made here is called at GitLab, which is how one is told
// from a token that a person made on the same account.
const tokenName = "crewlet"

// role is one that GitLab has: its own, or one that the group or the instance made of one
// of those, with an id.
type role struct {
	level int
	value string // as the engine keeps it
	label string
	id    int64
}

// GitLab's own number for who may push, for who manages a project, and for who owns it.
const (
	pushes  = 30
	manages = 40
	owns    = 50
)

// own are GitLab's own roles, least first.
var own = []role{
	{level: 10, value: "guest", label: "Guest"},
	{level: 15, value: "planner", label: "Planner"},
	{level: 20, value: "reporter", label: "Reporter"},
	{level: pushes, value: "developer", label: "Developer"},
	{level: manages, value: "maintainer", label: "Maintainer"},
	{level: owns, value: "owner", label: "Owner"},
}

// madeRole begins the value of a role that somebody made, before its id.
const madeRole = "role_"

// scopes are what a token may do for a role. What may write takes `api`, and there is
// nothing less that lets an agent comment. A role below that needs to read alone.
func (r role) scopes() []string {
	if r.level >= pushes {
		return []string{"api"}
	}
	return []string{"read_api", "read_repository"}
}

func (r role) administers() bool { return r.level >= manages }

// made reads the roles that somebody made: the group's at GitLab.com, and the instance's
// on one's own. Only an Ultimate plan has them, and GitLab says of any other that there
// is no such list.
func (o *owner) made(ctx context.Context) ([]role, error) {
	type row struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
		Base int    `json:"base_access_level"`
	}
	for _, path := range []string{groupPath(o.group.ID) + "/member_roles", "/member_roles"} {
		rows, err := list[row](ctx, o.api, path)
		if faultOf(err, module.OutcomeGone, module.OutcomeForbidden) != nil {
			continue
		}
		var out []role
		for _, r := range rows {
			out = append(out, role{level: r.Base, value: madeRole + number(r.ID), label: r.Name, id: r.ID})
		}
		slices.SortStableFunc(out, func(a, b role) int { return a.level - b.level })
		return out, err
	}
	return nil, nil
}

// role is the one with that value. ONE THAT IS NOT THERE ANY MORE IS A REFUSAL, and
// another is never taken in its place.
func (o *owner) role(ctx context.Context, value string) (role, error) {
	is := func(r role) bool { return r.value == value }
	if i := slices.IndexFunc(own, is); i >= 0 {
		return own[i], nil
	}
	no := &module.Refused{Said: "No GitLab role is chosen for this agent.", Remedy: "Choose one on the Agents tab"}
	if value == "" {
		return role{}, no
	}
	made, err := o.made(ctx)
	if err != nil {
		return role{}, err
	}
	if i := slices.IndexFunc(made, is); i >= 0 {
		return made[i], nil
	}
	no.Said = "GitLab has no role with the id " + strings.TrimPrefix(value, madeRole) + " any more, or doesn't show it to this token."
	no.Remedy, no.URL = "Choose another role on the Agents tab", o.members()
	return role{}, no
}

// options are the roles there are, and the projects an agent can be narrowed to: those
// the company names, or else all of the group's.
func options(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	o, err := opened(ctx, run, q.Question)
	if err != nil {
		return module.OptionsAnswer{}, err
	}
	made, err := o.made(ctx)
	if err != nil {
		return module.OptionsAnswer{}, o.refused(err)
	}
	answer := module.OptionsAnswer{Where: o.members(), VendorAccount: o.group.Path, Scope: &module.ScopeOffer{}}
	for _, r := range slices.Concat(own, made) {
		offer := module.LevelOffer{Value: r.value, Label: r.label, Administers: r.administers()}
		if r.id != 0 {
			offer.Note = "A role of your own, made of " + called(r.level) + "."
		}
		answer.Levels = append(answer.Levels, offer)
	}
	for _, path := range listed(q.Question) {
		answer.Scope.Entries = append(answer.Scope.Entries, module.ScopeEntry{Value: path})
	}
	if len(answer.Scope.Entries) > 0 {
		return answer, nil
	}
	all, err := o.projects(ctx)
	if err != nil {
		answer.Scope.Open, answer.Scope.WhyNot = true, "The group's projects could not be listed: "+err.Error()
		return answer, nil //nolint:nilerr // the page says why there is no list
	}
	for _, p := range all {
		if p.Archived {
			continue
		}
		if len(answer.Scope.Entries) == mostOffered {
			answer.Scope.Open = true
			break
		}
		answer.Scope.Entries = append(answer.Scope.Entries, module.ScopeEntry{Value: p.Path, Label: p.Name})
	}
	return answer, nil
}

// mostOffered is how many projects the engine takes to choose from.
const mostOffered = 500

func called(level int) string {
	for _, r := range own {
		if r.level == level {
			return r.label
		}
	}
	return "level " + strconv.Itoa(level)
}

// member is somebody in the group or in a project.
type member struct {
	ID    int64 `json:"id"`
	Level int   `json:"access_level"`
	Role  *struct {
		ID int64 `json:"id"`
	} `json:"member_role"`
}

// value is the member's role as the engine keeps one. A level this program doesn't know
// has a value too, which nobody chose, and so the sync puts it right.
func (m member) value() string {
	if m.Role != nil && m.Role.ID != 0 {
		return madeRole + number(m.Role.ID)
	}
	for _, r := range own {
		if r.level == m.Level {
			return r.value
		}
	}
	return "level_" + strconv.Itoa(m.Level)
}

// token is a personal access token, without its value: GitLab shows that once.
type token struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Revoked bool     `json:"revoked"`
	Active  bool     `json:"active"`
	Scopes  []string `json:"scopes"`
	Ends    date     `json:"expires_at"`
}

// ours is whether it was made here and still works. One that a person made has another
// name, and is never touched.
func (t token) ours() bool { return t.Name == tokenName && t.Active && !t.Revoked }

// accountsPath is where the agents' accounts are.
//
// THE GROUP'S OWN ROUTES WHERE IT OWNS THEM: those of the instance take an administrator,
// whom GitLab.com has none of for a customer.
func (o *owner) accountsPath() string {
	if o.instance {
		return "/service_accounts"
	}
	return groupPath(o.group.ID) + "/service_accounts"
}

// tokensPath is where an account's tokens are made, and revoked where the group owns it.
func (o *owner) tokensPath(account int64) string {
	if o.instance {
		return "/users/" + number(account) + "/personal_access_tokens"
	}
	return o.accountsPath() + "/" + number(account) + "/personal_access_tokens"
}

func (o *owner) tokens(ctx context.Context, account int64) ([]token, error) {
	path := o.tokensPath(account)
	if o.instance {
		path = "/personal_access_tokens?user_id=" + number(account)
	}
	all, err := list[token](ctx, o.api, path)
	return slices.DeleteFunc(all, func(t token) bool { return !t.ours() }), err
}

// user is the account with that id, and nil where there is none.
func (o *owner) user(ctx context.Context, id string) (*user, error) {
	var u user
	err := o.get(ctx, "/users/"+id, &u)
	switch {
	case gone(err):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return &u, nil
}

// agents is the agent's account with that id, and nil where it is gone. IT IS A SERVICE
// ACCOUNT, OR NOTHING IS DONE TO IT: with a wrong id on record a person's own would be
// changed, blocked or deleted.
func (o *owner) agents(ctx context.Context, id string) (*user, error) {
	u, err := o.user(ctx, id)
	if u != nil && !u.Bot {
		return nil, fmt.Errorf("@%s at GitLab is a person's account, so nothing is done to it", u.Username)
	}
	return u, err
}

// username is the agent's at GitLab.
func username(q module.Question, handle string) string {
	return q.Company.Text("username_prefix") + "-" + strings.ToLower(handle)
}

// held is the service account of that name which the company owns, and nil where there is
// none.
//
// NEVER BY THE NAME ALONE: a username is one of the whole instance's, and GitLab.com's are
// everybody's. One that a person or another group has is not the agent's.
func (o *owner) held(ctx context.Context, name string) (*user, error) {
	all, err := list[user](ctx, o.api, o.accountsPath())
	if err != nil {
		return nil, err
	}
	for _, u := range all {
		if strings.EqualFold(u.Username, name) {
			// The listing leaves the state out.
			return o.user(ctx, number(u.ID))
		}
	}
	return nil, nil
}

// roster is who is in the group and in each project, by their ids.
type roster struct {
	group    map[int64]member
	projects map[string]map[int64]member
}

// place is where an agent can be a member: the group, or one project.
func (o *owner) place(project string) string {
	if project == "" {
		return groupPath(o.group.ID)
	}
	return projectPath(project)
}

// roster reads who is a member there. ONLY WHO IS ONE ITSELF, and not through a group
// above: GitLab changes no other membership here.
func (o *owner) roster(ctx context.Context, projects []string) (*roster, error) {
	places := append([]string{""}, projects...)
	found := make([]map[int64]member, len(places))
	err := each(places, func(i int, project string) error {
		all, err := list[member](ctx, o.api, o.place(project)+"/members")
		if project != "" && gone(err) {
			return nil // the company's own check tells of a project that is not there
		}
		found[i] = make(map[int64]member, len(all))
		for _, m := range all {
			found[i][m.ID] = m
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	r := &roster{group: found[0], projects: map[string]map[int64]member{}}
	for i, project := range projects {
		r.projects[project] = found[i+1]
	}
	return r, nil
}

// near are the projects in which an agent may be a member: those the company names, and
// those it is or was to have.
func near(q module.Question, m module.Member, have *module.Account) []string {
	all := [][]string{listed(q), m.Scope}
	if m.Applied != nil {
		all = append(all, m.Applied.Scope)
	}
	if have != nil {
		all = append(all, have.Scope)
	}
	return paths(all...)
}

// accounts reads every agent's service account: whether it is on, its role and where it
// has it, and the token it works with.
func accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	o, err := opened(ctx, run, q.Question)
	if err != nil {
		return module.AccountsAnswer{}, err
	}
	var projects []string
	for _, m := range q.Agents {
		projects = paths(projects, near(q.Question, m, nil))
	}
	// The group itself stands in a scope that told of a membership too many.
	projects = slices.DeleteFunc(projects, func(p string) bool { return strings.EqualFold(p, o.group.Path) })
	all, err := o.roster(ctx, projects)
	if err != nil {
		return module.AccountsAnswer{}, o.refused(err)
	}
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, _ *module.Run, m module.Member) (module.Account, error) {
		account, err := o.accountOf(ctx, q.Question, m)
		if err != nil || account == nil {
			return module.Account{}, o.refused(err)
		}
		tokens, err := o.tokens(ctx, account.ID)
		if err != nil {
			return module.Account{}, o.refused(err)
		}
		return o.stands(*account, m, all, tokens), nil
	}), nil
}

// accountOf is the agent's account: the one the engine recorded, or the one with the
// agent's name where a create went out and its answer never came.
func (o *owner) accountOf(ctx context.Context, q module.Question, m module.Member) (*user, error) {
	switch {
	case m.Account != nil:
		return o.agents(ctx, m.Account.ID)
	case m.Tried.IsZero():
		return nil, nil
	}
	return o.held(ctx, username(q, m.Handle))
}

// stands is how the account stands.
func (o *owner) stands(u user, m module.Member, all *roster, tokens []token) module.Account {
	a := module.Account{There: true, ID: number(u.ID), Name: u.Username, Also: []string{u.Username}, Credential: module.Gone}
	a.Access = module.Access{Level: all.level(u.ID, m.Level), Scope: o.scope(all, u.ID, m.Scope)}
	for _, t := range tokens {
		using := m.Credential == nil || m.Credential.ID == "" || m.Credential.ID == number(t.ID)
		if using && a.Credential == module.Gone {
			a.Credential, a.Ends = module.Good, t.Ends.Time
			continue
		}
		if len(a.Retired) < mostRetired {
			a.Retired = append(a.Retired, module.Retired{Label: "access token " + number(t.ID)})
		}
	}
	// WITHOUT AN ADMINISTRATOR'S TOKEN NOTHING CAN BE BLOCKED, and an account that is off
	// is one that is a member of nothing and has no token. One that was given nothing yet
	// looks the same, and is only not finished.
	stripped := !o.me.Admin && a.Level == "" && a.Credential == module.Gone && m.Applied != nil
	a.On = !u.off() && !stripped
	return a
}

// mostRetired is how many tokens the engine takes that are in use no longer.
const mostRetired = 20

// level is the role the account has: the one that is wanted where it has that everywhere,
// or else the one that differs, which the sync then puts right.
func (r *roster) level(id int64, wanted string) string {
	has := ""
	look := func(in map[int64]member) {
		if m, there := in[id]; there && (has == "" || has == wanted) {
			has = m.value()
		}
	}
	look(r.group)
	for _, project := range r.names() {
		look(r.projects[project])
	}
	return has
}

func (r *roster) names() []string {
	var out []string
	for project := range r.projects {
		out = append(out, project)
	}
	slices.Sort(out)
	return out
}

// scope is where the account is a member: nothing for the whole group, and each project
// as the agent's own scope has it. A member of the group and of a project as well has
// one too many, and is told with both.
func (o *owner) scope(all *roster, id int64, wanted []string) []string {
	var out []string
	for _, project := range all.names() {
		if _, there := all.projects[project][id]; !there {
			continue
		}
		for _, w := range wanted {
			if strings.EqualFold(strings.Trim(w, "/ "), project) {
				project = w
			}
		}
		out = append(out, project)
	}
	if _, whole := all.group[id]; whole && len(out) > 0 {
		out = append(out, o.group.Path)
	}
	return out
}

// refused is err as what a person can do about it, where GitLab said no to the company's
// token. Anything else is err itself.
func (o *owner) refused(err error) error {
	no := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden, module.OutcomeGone)
	if no == nil {
		return err
	}
	r := &module.Refused{Said: "GitLab did not let Crewlet look after the agents' accounts" + no.reason(), URL: o.members()}
	switch {
	case o.instance && no.outcome == module.OutcomeGone:
		r.Remedy = "This GitLab has no accounts of the whole instance, as GitLab.com has none. Let the group own them"
	case o.instance:
		r.Remedy = "Use an administrator's token, or let the group own the accounts"
	default:
		r.Remedy = fmt.Sprintf("Make @%s an owner of %s, or use an owner's token. At GitLab.com the owner has to verify their identity first", o.me.Username, o.group.Path)
	}
	return r
}

// until is a time as a person reads it.
func until(at time.Time) string { return at.UTC().Format("2006-01-02 15:04") + " UTC" }
