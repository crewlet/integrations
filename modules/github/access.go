package main

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// An agent's account at GitHub is an app that is that agent's alone. GitHub lets only a person
// make one, install it, give it more than it has and delete it. The rest the app does itself,
// signed with its own key: it says what it is and what it has, and it suspends its
// installation, takes that up again and ends it.

// given are the permissions that the definition has, in its order: GitHub's name of each, what
// its pages call it, and the events that an app may subscribe to by it.
var given = []struct {
	permission
	events []string
}{
	{permission{"contents", "Contents"}, nil},
	{permission{"issues", "Issues"}, []string{"issues", "issue_comment"}},
	{permission{"pull_requests", "Pull requests"}, []string{"pull_request", "pull_request_review", "pull_request_review_comment"}},
	{permission{"checks", "Checks"}, nil},
	{permission{"actions", "Actions"}, []string{"workflow_run"}},
	{permission{"deployments", "Deployments"}, nil},
	{permission{"workflows", "Workflows"}, nil},
}

// levels are permissions by GitHub's names for them.
type levels map[string]module.PermissionLevel

// lacks are those of want that l has not, as GitHub's pages have them, and the events that an
// app may subscribe to with them.
func (l levels) lacks(want levels) (shown, events []string) {
	for _, p := range given {
		if l[p.name].Has(want[p.name]) {
			continue
		}
		level := "Read-only"
		if want[p.name] == module.Write {
			level = "Read and write"
		}
		shown = append(shown, p.shown+" ("+level+")")
		if l[p.name] == "" {
			events = append(events, p.events...)
		}
	}
	return shown, events
}

// registration is an app as its settings at GitHub have it, which each installation is asked for.
type registration struct {
	ID          int64   `json:"id"`
	Slug        string  `json:"slug"`
	Owner       account `json:"owner"`
	Permissions levels  `json:"permissions"`

	// Events are what its webhook brings.
	Events []string `json:"events"`
}

// installation is an app in an organization, as GitHub tells the app itself.
type installation struct {
	ID          int64   `json:"id"`
	Account     account `json:"account"`
	Page        string  `json:"html_url"` // where an owner of the organization changes what it has
	Permissions levels  `json:"permissions"`
	SuspendedAt string  `json:"suspended_at"`
	SuspendedBy account `json:"suspended_by"`
}

// ownApp is an agent's app, asked as the app itself.
type ownApp struct {
	api
	registration
	at    *installation // in the company's organization, nil where it is not installed there
	run   *module.Run
	q     module.Question
	agent module.Agent
}

// settingsAt is a page of the organization's settings.
func settingsAt(q module.Question, path string) string { return pageAt(q, settingsPath(q, path)) }

func settingsPath(q module.Question, path string) string {
	return "/organizations/" + url.PathEscape(q.Company.Text("org")) + "/settings/" + path
}

// appPath is one page of an app's settings.
func appPath(slug, page string) string { return "apps/" + url.PathEscape(slug) + "/" + page }

// appOf is an agent's app, and nil for an agent that has none.
func appOf(ctx context.Context, run *module.Run, q module.Question, agent module.Agent) (*ownApp, error) {
	if !agent.Settings.Has("private_key") {
		return nil, nil
	}
	a := &ownApp{api: apiOf(run, q, "app"), run: run, q: q, agent: agent}
	err := a.get(ctx, "/app", nil, &a.registration)
	// WHERE CREWLET'S CLOCK IS WRONG GitHub refuses what the app signs as well, and says which
	// claim of it is off. The key is good then.
	if f, ok := errors.AsType[*fault](err); ok && f.outcome == module.OutcomeRefused && !strings.Contains(f.said, "claim") {
		return nil, &module.Refused{
			Said: said("GitHub no longer accepts the key of "+agent.Name+"'s app", f), Remedy: "Delete the app at GitHub, then check again and create it anew",
			URL: settingsAt(q, appPath(agent.Settings.Text("slug"), "advanced")),
		}
	}
	if came(err, module.OutcomeGone) {
		return nil, nil // Somebody deleted it there.
	}
	if err != nil {
		return nil, err
	}
	at := &installation{}
	if err := a.get(ctx, a.whereInstalled(), nil, at); err == nil {
		a.at = at
	} else if !came(err, module.OutcomeGone) {
		return nil, err
	}
	return a, nil
}

func (a *ownApp) whereInstalled() string {
	return "/orgs/" + url.PathEscape(a.q.Company.Text("org")) + "/installation"
}

func (a *ownApp) installed() string {
	return "/app/installations/" + strconv.FormatInt(a.at.ID, 10)
}

// recorded is whether Crewlet has this installation on record, which the agent's tokens are
// asked for with. One that somebody made anew has another number.
func (a *ownApp) recorded() bool {
	return strconv.FormatInt(a.at.ID, 10) == a.agent.Settings.Text("installation_id")
}

// page is one of the app's settings pages.
func (a *ownApp) page(name string) string { return settingsAt(a.q, appPath(a.Slug, name)) }

// no is err as a person is to hear it, where GitHub does not do this.
func (a *ownApp) no(err error, what string) error {
	f, ok := errors.AsType[*fault](err)
	if !ok || f.outcome == module.OutcomeBusy || f.outcome == module.OutcomeDown {
		return err
	}
	return &module.Refused{Said: said("GitHub does not "+what, f), Remedy: "Look at the app's settings at GitHub, then try again", URL: a.page("installations")}
}

// accounts says what each agent's app is and has.
func accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, m module.Member) (module.Account, error) {
		a, err := appOf(ctx, run, q.Question, m.Agent)
		if a == nil || err != nil {
			return module.Account{}, err
		}
		return a.account(ctx, m.Access)
	}), nil
}

// account is what the app comes to for an agent that the company wants this for.
func (a *ownApp) account(ctx context.Context, want module.Access) (module.Account, error) {
	is := module.Account{
		There: true, ID: strconv.FormatInt(a.ID, 10), Name: a.Slug, Also: []string{botOf(a.Slug)},
		Ceiling: a.Permissions, Credential: module.Good,
	}
	if a.at == nil || a.at.SuspendedAt != "" || !a.recorded() {
		return is, nil
	}
	is.On = true
	is.Access.Permissions = levels{}
	for name, level := range want.Permissions {
		if has := level.Lower(a.at.Permissions[name]); has != "" {
			is.Access.Permissions[name] = has
		}
	}
	out, err := a.leavesOut(ctx, want.Scope)
	is.Scope = slices.DeleteFunc(slices.Clone(want.Scope), func(r string) bool { return slices.Contains(out, r) })
	return is, err
}

// leavesOut are those of the repositories that the app is not installed on.
//
// EACH IS ASKED FOR BY ITSELF. GitHub lists what an installation covers to the agent's token
// alone, and it makes no token at all where one of the repositories is not covered.
func (a *ownApp) leavesOut(ctx context.Context, repositories []string) (out []string, err error) {
	for _, r := range repositories {
		var at installation
		if err := a.get(ctx, "/repos/"+refPath(r)+"/installation", nil, &at); err != nil && !came(err, module.OutcomeGone) {
			return nil, err
		}
		if at.ID != a.at.ID {
			out = append(out, r)
		}
	}
	return out, nil
}

// offered is how many repositories the engine takes of what an agent can be narrowed to.
const offered = 500

// options are the repositories that the agents' apps show. A person may name others: an agent
// that is narrowed to one has a token that shows no more than that.
func options(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	shows := make([][]covered, len(q.Agents))
	reads := make([]func() error, len(q.Agents))
	for i, agent := range q.Agents {
		gh := apiOf(run.For(agent.Handle), q.Question, "agent")
		reads[i] = func() (err error) {
			shows[i], err = gh.firstCovered(ctx, offered)
			if hidden(err) {
				return nil
			}
			return err
		}
	}
	found := map[string]module.ScopeEntry{}
	err := together(reads...)
	for _, r := range slices.Concat(shows...) {
		found[r.Path] = module.ScopeEntry{Value: r.Path}
	}
	all := slices.Sorted(maps.Keys(found))
	scope := &module.ScopeOffer{Open: true}
	if len(all) == 0 {
		scope.WhyNot = "No agent's app shows a repository yet. Name the first yourself."
	}
	for _, path := range all[:min(offered, len(all))] {
		scope.Entries = append(scope.Entries, found[path])
	}
	return module.OptionsAnswer{
		Scope: scope, Where: settingsAt(q.Question, "installations"), VendorAccount: q.Company.Text("org"),
	}, err
}

// firstCovered are the first of the repositories that an agent's app is installed on.
func (a api) firstCovered(ctx context.Context, most int) (all []covered, err error) {
	for number := 1; len(all) < most; number++ {
		var got struct {
			Repositories []covered `json:"repositories"`
		}
		if err := a.get(ctx, "/installation/repositories", page(nil, number), &got); err != nil {
			return nil, err
		}
		all = append(all, got.Repositories...)
		if len(got.Repositories) < aPage {
			break
		}
	}
	return all, nil
}

// changes takes one step of a change to an agent's app.
func changes(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	var answer module.ChangeAnswer
	a, err := appOf(ctx, run, q.Question, q.Agent.Agent)
	switch {
	case err != nil:
		return answer, err
	case a == nil && q.Change == "create":
		answer.Waits = &module.Waits{For: "Create the GitHub App of " + q.Agent.Name + ".", Trip: "create"}
		return answer, nil
	case a == nil:
		answer.Gone = true
		return answer, nil
	}
	switch q.Change {
	case "create", "enable":
		answer.ID, answer.Name, answer.Also = strconv.FormatInt(a.ID, 10), a.Slug, []string{botOf(a.Slug)}
		if q.Change == "enable" || q.Step > 0 {
			answer.Waits, err = a.turnOn(ctx, q.Agent.Access)
		}
	case "level":
		answer.Waits = a.raise(q.Agent.Permissions)
	case "scope":
		answer.Waits, err = a.cover(ctx, q.Agent.Scope)
	case "disable":
		answer.Off = true
		if a.at != nil && a.at.SuspendedAt == "" {
			err = a.do(ctx, http.MethodPut, a.installed()+"/suspended", nil, nil, nil)
		}
		err = a.no(err, "suspend the installation of "+q.Agent.Name+"'s app")
	case "remove":
		answer.Off = true
		if q.Step > 0 {
			answer.Waits = &module.Waits{For: "Delete the app " + a.Slug + " at GitHub. The button is at the end of its page.", URL: a.page("advanced")}
		} else if a.at != nil {
			err = a.no(a.do(ctx, http.MethodDelete, a.installed(), nil, nil, nil), "uninstall "+q.Agent.Name+"'s app")
		}
	}
	return answer, err
}

// turnOn has the installation take up its work again, or is what a person has to do first.
func (a *ownApp) turnOn(ctx context.Context, want module.Access) (*module.Waits, error) {
	org := a.q.Company.Text("org")
	if by := a.Owner.Login; a.at == nil && by != "" && !strings.EqualFold(by, org) {
		// AN APP IS ITS OWNER'S ALONE: ours are private, and nobody else can install one.
		return &module.Waits{
			For: "Remove the app " + a.Slug + " from " + a.agent.Name + ". It belongs to " + by + ", so it can't be installed in " + org + ", whose own is created next.",
		}, nil
	}
	if a.at == nil {
		return &module.Waits{For: "Install the app " + a.Slug + " in " + org + ".", Trip: "install"}, nil
	}
	if a.at.SuspendedAt != "" {
		// ONE THAT A PERSON SUSPENDED IS A PERSON'S TO TAKE UP AGAIN: they may have had a reason.
		by := ""
		if a.at.SuspendedBy.Type == "User" {
			by = ", which " + a.at.SuspendedBy.Login + " suspended"
		} else if err := a.do(ctx, http.MethodDelete, a.installed()+"/suspended", nil, nil, nil); err == nil {
			a.at.SuspendedAt = ""
		} else if !came(err, module.OutcomeForbidden, module.OutcomeWrong) {
			return nil, a.no(err, "take up the installation of "+a.agent.Name+"'s app again")
		}
		if a.at.SuspendedAt != "" {
			return &module.Waits{For: "Unsuspend the app " + a.Slug + " in " + org + by + ".", URL: a.at.Page}, nil
		}
	}
	if !a.recorded() {
		if err := a.remember(ctx); err != nil {
			return nil, err
		}
	}
	if w := a.raise(want.Permissions); w != nil {
		return w, nil
	}
	if w, err := a.cover(ctx, want.Scope); w != nil || err != nil {
		return w, err
	}
	return nil, a.meetBot(ctx)
}

// meetBot has the engine keep the number of the user that the app writes as, by which GitHub
// knows a commit of the agent's. Where GitHub has no such user to show, commits are by the
// name and address that the company has for the agent, and nothing else is less for it.
//
// IT IS ASKED AS THE AGENT, whose first token this is: an app itself may read no user.
func (a *ownApp) meetBot(ctx context.Context) error {
	if a.agent.Settings.Has("bot_id") {
		return nil
	}
	ctx, id := module.Keep(ctx, "agent.bot_id", "id")
	err := apiOf(a.run, a.q, "agent").get(ctx, "/users/"+url.PathEscape(botOf(a.Slug)), nil, nil)
	switch {
	case came(err, module.OutcomeGone, module.OutcomeForbidden):
		return nil
	case err != nil:
		return a.no(err, "take the first token of "+a.agent.Name+"'s app")
	}
	return id.Err()
}

// remember has the engine keep the number of the installation.
func (a *ownApp) remember(ctx context.Context) error {
	ctx, id := module.Keep(ctx, "agent.installation_id", "id")
	if err := a.get(ctx, a.whereInstalled(), nil, nil); err != nil {
		return err
	}
	return id.Err()
}

// raise is what a person has to do until the app's tokens can have these permissions, and nil
// for nothing. The app is asked first, by its owner, and then the installation of it: that
// asks an owner of the organization for whatever the app got new.
func (a *ownApp) raise(want levels) *module.Waits {
	if lacks, events := a.Permissions.lacks(want); len(lacks) > 0 {
		todo := "Add " + and(lacks) + " to the permissions of the app " + a.Slug
		if len(events) > 0 {
			todo += ", and tick the events " + and(shownEvents(events)) + " below them"
		}
		return &module.Waits{For: todo + ".", URL: a.page("permissions")}
	}
	if a.at == nil {
		return nil
	}
	if lacks, _ := a.at.Permissions.lacks(want); len(lacks) > 0 {
		return &module.Waits{
			For: "Have an owner of " + a.q.Company.Text("org") + " accept " + and(lacks) + " for the app " + a.Slug + ".", URL: a.at.Page,
		}
	}
	return nil
}

// cover is what a person has to do until the app is installed on these repositories.
func (a *ownApp) cover(ctx context.Context, want []string) (*module.Waits, error) {
	if a.at == nil {
		return nil, nil
	}
	out, err := a.leavesOut(ctx, want)
	if len(out) == 0 || err != nil {
		return nil, err
	}
	if n := len(out); n > 3 {
		out = append(out[:2:2], strconv.Itoa(n-2)+" more")
	}
	return &module.Waits{For: "Add " + and(out) + " to the installation of the app " + a.Slug + ".", URL: a.at.Page}, nil
}

// shownEvents are events as GitHub's pages call them: "Issue comment".
func shownEvents(events []string) []string {
	out := make([]string, len(events))
	for i, e := range events {
		e = strings.ReplaceAll(e, "_", " ")
		out[i] = strings.ToUpper(e[:1]) + e[1:]
	}
	return out
}

// and lists words as a sentence does.
func and(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	last := len(words) - 1
	return strings.Join(words[:last], ", ") + " and " + words[last]
}
