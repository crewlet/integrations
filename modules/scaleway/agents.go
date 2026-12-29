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
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// lifetime is how long an agent's API key is good for. The engine asks for the next one two
// weeks before that: Scaleway moves no key's end.
const lifetime = 90 * 24 * time.Hour

// answered is how long after a request to make an application Scaleway may have made it.
const answered = 2 * time.Minute

// The most characters that a name has at Scaleway.
const aName = 64

// nameOf is what a person sees in the Organization's lists. It says whose the application is
// and proves nothing: a second company of the same Organization may have an agent of that name.
func nameOf(handle string) string {
	name := "crewlet-" + handle
	return strings.TrimRight(name[:min(len(name), aName)], "-")
}

// describes begins what stands beside each application that this program makes.
const describes = "Crewlet agent "

func describe(handle string) string {
	return describes + handle + ". Managed by Crewlet: change it on the Agents tab."
}

// mark is how this program knows the keys it made from one that a person did.
const mark = "crewlet seat "

// identity is all that an agent has at Scaleway.
type identity struct {
	application
	policies []policy // this program's, the oldest first
	keys     []apiKey
}

// identity is the application of that id with what belongs to it, and false where Scaleway has
// none.
func (a api) identity(ctx context.Context, id, handle string) (identity, bool, error) {
	app, there, err := a.application(ctx, id)
	if err != nil || !there {
		return identity{}, false, err
	}
	policies, err := a.policies(ctx, id)
	if err != nil {
		return identity{}, false, err
	}
	policies = slices.DeleteFunc(policies, func(p policy) bool { return p.Name != nameOf(handle) })
	slices.SortFunc(policies, func(x, y policy) int { return cmp.Or(x.Made.Compare(y.Made), cmp.Compare(x.ID, y.ID)) })
	keys, err := a.keys(ctx, id)
	return identity{app, policies, keys}, err == nil, err
}

// made are the keys that this program made, but for one.
func (i identity) made(but string) []apiKey {
	return slices.DeleteFunc(slices.Clone(i.keys), func(k apiKey) bool {
		return k.Access == but || !strings.HasPrefix(k.Description, mark)
	})
}

// look is what the Organization has to give.
func (a api) look(ctx context.Context) (catalogue, error) {
	sets, err := a.sets(ctx)
	if err != nil {
		return nil, reading(err, "the Organization's permission sets", "IAMPolicyManager")
	}
	return newCatalogue(sets), nil
}

// give is what to do about a key whose application lacks these permission sets.
func give(sets ...string) string {
	named := "the permission set "
	if len(sets) > 1 {
		named = "the permission sets "
	}
	return "Add " + named + and(sets) + " to the policy of the key's application, in the rule whose scope is the Organization, with no condition on the resource"
}

// reading is err as a person is told it, where the company's key is what is wrong. needs are
// the permission sets that reading takes.
func reading(err error, what string, needs ...string) error {
	switch {
	case came(err, module.OutcomeRefused):
		return &module.Refused{Said: "Scaleway did not accept the company's API key.",
			Remedy: "Generate a new key for the application, and paste both halves of it", URL: keysPage}
	case came(err, module.OutcomeForbidden):
		return &module.Refused{Said: "Scaleway does not let the company's API key read " + what + ".", Remedy: give(needs...), URL: policiesPage}
	}
	return fmt.Errorf("reading %s: %w", what, err)
}

// unseen is err where the company's key was to read what it may do itself.
func unseen(err error, what, needs string) error {
	if came(err, module.OutcomeForbidden) {
		return &module.Refused{Said: "Crewlet can't see what the company's API key may do: Scaleway does not let it read its own " + what + ".", Remedy: give(needs), URL: policiesPage}
	}
	return reading(err, "its own "+what, needs)
}

// accounts reads each agent's application, by the id the engine recorded. None is taken for an
// agent's by its name.
func accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	a := apiOf(run, q.Question)
	has, err := a.look(ctx)
	if err != nil {
		return module.AccountsAnswer{}, err
	}
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, _ *module.Run, m module.Member) (module.Account, error) {
		out, err := a.account(ctx, has, m, q.Now)
		if err != nil {
			return module.Account{}, reading(err, "this agent's application", "IAMApplicationManager", "IAMPolicyManager")
		}
		return out, nil
	}), nil
}

func (a api) account(ctx context.Context, has catalogue, m module.Member, now time.Time) (module.Account, error) {
	var id string
	if m.Account != nil {
		id = m.Account.ID
	} else if found, err := a.lost(ctx, m); err != nil || found == "" {
		return module.Account{}, err
	} else {
		id = found
	}
	is, there, err := a.identity(ctx, id, m.Handle)
	if err != nil || !there {
		return module.Account{}, err
	}
	// WITHOUT A POLICY ITS KEY OPENS NOTHING, which is an application that is off.
	out := module.Account{There: true, On: len(is.policies) > 0, ID: is.ID, Name: is.Name, Credential: module.Gone}
	var rules []rule
	for _, p := range is.policies {
		of, err := a.rules(ctx, p.ID)
		if err != nil {
			return module.Account{}, err
		}
		rules = append(rules, of...)
	}
	if out.On {
		out.Access = has.access(a.org, rules, m.Applied)
	}
	key := m.Settings.Text("access_key")
	i := slices.IndexFunc(is.keys, func(k apiKey) bool { return k.Access == key })
	// One without an end was not made here, and one whose project is not the one that the
	// agent's box has was changed at Scaleway or in a step that broke off.
	if i < 0 || !is.keys[i].Ends.After(now) || is.keys[i].Project != m.Settings.Text("project") {
		return out, nil
	}
	out.Credential, out.Ends = module.Good, is.keys[i].Ends
	for _, k := range is.made(key) {
		if out.Retired = append(out.Retired, module.Retired{Label: k.Access, Since: k.Made}); len(out.Retired) == 20 {
			break // the next look has the rest
		}
	}
	return out, nil
}

// lost is the application of an agent whose create went out and was never answered.
//
// ONLY ONE MADE AT THAT MOMENT, and only where it is the one: any other of that name is not
// known to be ours.
func (a api) lost(ctx context.Context, m module.Member) (string, error) {
	if m.Tried.IsZero() {
		return "", nil
	}
	all, err := a.applications(ctx)
	if err != nil {
		return "", err
	}
	all = slices.DeleteFunc(all, func(app application) bool {
		return app.Name != nameOf(m.Handle) || app.Description != describe(m.Handle) ||
			app.Made.Before(m.Tried.Truncate(time.Second)) || app.Made.After(m.Tried.Add(answered))
	})
	if len(all) != 1 {
		return "", nil
	}
	return all[0].ID, nil
}

// options is what an agent can be given now: which levels can't be, the projects, and every
// permission set that can stand beside a level.
func options(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	a := apiOf(run, q.Question)
	sets, err := a.sets(ctx)
	if err != nil {
		return module.OptionsAnswer{}, reading(err, "the Organization's permission sets", "IAMPolicyManager")
	}
	projects, err := a.projects(ctx)
	if err != nil {
		return module.OptionsAnswer{}, reading(err, "the Organization's projects", "ProjectReadOnly")
	}
	out := module.OptionsAnswer{Where: applicationsPage, Scope: &module.ScopeOffer{}}
	closed := newCatalogue(sets).closed()
	for _, l := range levels {
		if why := closed[l.value]; why != nil {
			out.Levels = append(out.Levels, module.LevelOffer{Value: l.value, Closed: why})
		}
	}
	for _, p := range projects {
		out.Scope.Entries = append(out.Scope.Entries, module.ScopeEntry{Value: p.ID, Label: p.Name})
	}
	slices.SortFunc(out.Scope.Entries, func(x, y module.ScopeEntry) int {
		return cmp.Or(cmp.Compare(x.Label, y.Label), cmp.Compare(x.Value, y.Value))
	})
	for _, s := range sets {
		if s.Scope != inProjects && s.Scope != inOrganization || slices.Contains(never, s.Name) {
			continue
		}
		offer := module.GrantOffer{Value: s.Name, Label: s.Name, Account: s.Scope == inOrganization, Reads: onlyReads(s.Name), InLevel: firstWith(s.Name)}
		if len(s.Categories) > 0 {
			offer.Group = s.Categories[0]
		}
		if s.Name == bucketsWrite {
			offer.Note, offer.AtMostHours = bucketsWriteNote, bucketsWriteLong
		}
		out.Grants = append(out.Grants, offer)
	}
	slices.SortFunc(out.Grants, func(x, y module.GrantOffer) int {
		return cmp.Or(cmp.Compare(x.Group, y.Group), cmp.Compare(x.Value, y.Value))
	})
	return out, nil
}

// change takes one step of a change to what an agent has at Scaleway.
func change(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	c := changer{api: apiOf(run, q.Question), q: q}
	c.mine = api{http: run.For(q.Agent.Handle).HTTP("company"), org: c.org}
	did, err := c.step(ctx)
	if err != nil {
		return did, changing(err)
	}
	return did, nil
}

// changer takes one step. What brings the agent a value goes out through mine, so that the
// engine keeps it as the agent's.
type changer struct {
	api
	mine api
	q    module.ChangeQuestion
}

func (c changer) step(ctx context.Context) (module.ChangeAnswer, error) {
	id, handle := c.q.AccountID(), c.q.Agent.Handle
	if c.q.Change == "create" && c.q.Step == 0 {
		return c.create(ctx)
	}
	if id == "" {
		if c.q.Change == "revoke" || c.q.Change == "remove" || c.q.Change == "disable" {
			return module.ChangeAnswer{Gone: true}, nil
		}
		return module.ChangeAnswer{}, errors.New("this agent has no application at Scaleway")
	}
	// READ ANEW, and never taken from the last look: a step acts on what is there now.
	is, there, err := c.identity(ctx, id, handle)
	if err != nil {
		return module.ChangeAnswer{}, err
	}
	if !there {
		return module.ChangeAnswer{Gone: true}, nil
	}
	switch c.q.Change {
	case "create":
		return c.mint(ctx, is)
	case "enable":
		if err := c.give(ctx, is); err != nil {
			return module.ChangeAnswer{}, err
		}
		if c.q.Have != nil && c.q.Have.Credential == module.Good {
			return module.ChangeAnswer{}, nil
		}
		did, err := c.mint(ctx, is)
		if err != nil {
			return did, err
		}
		did.Did = "Wrote its policy again and made it an API key"
		return did, c.end(ctx, is.made(did.Made))
	case "level", "scope", "grants":
		return module.ChangeAnswer{}, c.give(ctx, is)
	case "mint", "rotate":
		if c.q.Step == 0 {
			return c.mint(ctx, is)
		}
		now := ""
		for _, b := range c.q.Before {
			now = cmp.Or(b.Made, now)
		}
		return module.ChangeAnswer{}, c.endOthers(ctx, is, now)
	case "retire":
		return module.ChangeAnswer{}, c.endOthers(ctx, is, c.q.Agent.Settings.Text("access_key"))
	case "disable":
		if c.q.Step == 0 {
			return module.ChangeAnswer{Off: true}, c.close(ctx, is)
		}
		fallthrough
	case "revoke", "remove":
		if err := c.close(ctx, is); err != nil {
			return module.ChangeAnswer{}, err
		}
		return module.ChangeAnswer{Gone: true}, c.remove(ctx, "applications", is.ID)
	}
	return module.ChangeAnswer{}, fmt.Errorf("this module knows no change %q", c.q.Change)
}

// may is the policy of the access that the agent is to have, or why it can't.
func (c changer) may(ctx context.Context) ([]rule, error) {
	has, err := c.look(ctx)
	if err != nil {
		return nil, err
	}
	want := c.q.Agent.Access
	if why := has.closed()[want.Level]; why != nil {
		return nil, &module.Refused{Said: why.Why, Remedy: why.Fix + ", or choose another level for this agent", URL: why.URL}
	}
	rules, err := has.rules(c.org, want)
	if err != nil {
		return nil, &module.Refused{Said: "This access can't be given: " + err.Error() + ".", Remedy: "Change what this agent is given on the Agents tab"}
	}
	return rules, nil
}

// home is the project that the agent's key and its box work in where a command names none.
func (c changer) home() string { return tidy(c.q.Agent.Scope)[0] }

func (c changer) write(ctx context.Context, application string, rules []rule) error {
	return c.do(ctx, http.MethodPost, iam+"/policies", nil, map[string]any{
		"name": nameOf(c.q.Agent.Handle), "description": describe(c.q.Agent.Handle), "organization_id": c.org,
		"application_id": application, "rules": rules}, nil)
}

// create makes the agent's application with its policy. One whose policy Scaleway refuses is
// taken back: it could do nothing.
func (c changer) create(ctx context.Context) (module.ChangeAnswer, error) {
	rules, err := c.may(ctx)
	if err != nil {
		return module.ChangeAnswer{}, err
	}
	var app application
	if err := c.do(ctx, http.MethodPost, iam+"/applications", nil, map[string]any{
		"name": nameOf(c.q.Agent.Handle), "description": describe(c.q.Agent.Handle), "organization_id": c.org}, &app); err != nil {
		return module.ChangeAnswer{}, err
	}
	if app.ID == "" {
		return module.ChangeAnswer{}, errors.New("an application was made and Scaleway gave no id for it")
	}
	if err := c.write(ctx, app.ID, rules); err != nil {
		return module.ChangeAnswer{}, errors.Join(err, c.remove(ctx, "applications", app.ID))
	}
	return module.ChangeAnswer{ID: app.ID, Name: app.Name}, nil
}

// give writes the agent's policy whole, and moves its keys out of a project that it has no
// longer: Object Storage works in a key's own project, whatever a policy says.
func (c changer) give(ctx context.Context, is identity) error {
	rules, err := c.may(ctx)
	if err != nil {
		return err
	}
	if len(is.policies) == 0 {
		if err := c.write(ctx, is.ID, rules); err != nil {
			return err
		}
	} else {
		if err := c.do(ctx, http.MethodPut, iam+"/rules", nil, map[string]any{"policy_id": is.policies[0].ID, "rules": rules}, nil); err != nil {
			return err
		}
		for _, second := range is.policies[1:] { // left by a request that was not answered
			if err := c.remove(ctx, "policies", second.ID); err != nil {
				return err
			}
		}
	}
	for _, k := range is.made("") {
		if slices.Contains(c.q.Agent.Scope, k.Project) {
			continue
		}
		to, kept := ctx, (*module.Kept)(nil)
		if k.Access == c.q.Agent.Settings.Text("access_key") {
			to, kept = module.Keep(ctx, "agent.project", "default_project_id")
		}
		if err := c.mine.do(to, http.MethodPatch, iam+"/api-keys/"+url.PathEscape(k.Access), nil, map[string]any{"default_project_id": c.home()}, nil); err != nil {
			return err
		}
		if kept != nil && kept.Err() != nil {
			return kept.Err()
		}
	}
	return nil
}

// mint makes the agent an API key. One that the engine did not get is deleted: nobody could
// use it, and nobody would know of it.
func (c changer) mint(ctx context.Context, is identity) (module.ChangeAnswer, error) {
	if len(c.q.Agent.Scope) == 0 {
		return module.ChangeAnswer{}, &module.Refused{Said: "This agent has no project.", Remedy: "Choose one for it on the Agents tab"}
	}
	keeping, kept := module.Keep(ctx, "agent.secret_key", "secret_key")
	keeping, _ = module.Keep(keeping, "agent.access_key", "access_key")
	keeping, _ = module.Keep(keeping, "agent.project", "default_project_id")
	var key apiKey
	if err := c.mine.do(keeping, http.MethodPost, iam+"/api-keys", nil, map[string]any{
		"application_id": is.ID, "description": mark + c.q.Agent.Handle, "default_project_id": c.home(),
		"expires_at": c.q.Now.Add(lifetime).UTC().Truncate(time.Second)}, &key); err != nil {
		return module.ChangeAnswer{}, err
	}
	if key.Access == "" {
		return module.ChangeAnswer{}, errors.New("a key was made and Scaleway did not say which")
	}
	if err := kept.Err(); err != nil {
		return module.ChangeAnswer{}, errors.Join(fmt.Errorf("the key was not kept: %w", err), c.remove(ctx, "api-keys", key.Access))
	}
	return module.ChangeAnswer{Made: key.Access}, nil
}

func (c changer) end(ctx context.Context, keys []apiKey) error {
	for _, k := range keys {
		if err := c.remove(ctx, "api-keys", k.Access); err != nil {
			return err
		}
	}
	return nil
}

// endOthers deletes the agent's keys but for the one it uses, and none where nobody knows which
// that is.
func (c changer) endOthers(ctx context.Context, is identity, used string) error {
	if used == "" {
		return errors.New("nobody knows which key this agent uses, so none is one that it uses no longer")
	}
	return c.end(ctx, is.made(used))
}

// close deletes every key of the application, so that the agent stops at once, and then its
// policy. A key that a person made there goes too: the application is this program's.
func (c changer) close(ctx context.Context, is identity) error {
	if err := c.end(ctx, is.keys); err != nil {
		return err
	}
	for _, p := range is.policies {
		if err := c.remove(ctx, "policies", p.ID); err != nil {
			return err
		}
	}
	return nil
}

// changing is err as a person is told it, where they can do something about it.
func changing(err error) error {
	f, ok := errors.AsType[*fault](err)
	if !ok {
		return err
	}
	said := "Scaleway refused the change."
	if f.said != "" {
		said = "Scaleway refused the change: " + strings.TrimRight(f.said, ". ") + "."
	}
	switch {
	case f.kind == "quotas_exceeded":
		return &module.Refused{Said: said, URL: quotasPage,
			Remedy: "The Organization has as many applications, policies or API keys as its quota allows. Delete those that nobody uses, or have the quota raised"}
	case f.status == http.StatusBadRequest && strings.Contains(strings.ToLower(f.said), "expir"):
		return &module.Refused{Said: said, URL: securityPage,
			Remedy: "The Organization's security settings let an API key live less than 90 days. Let it live for 90"}
	case f.outcome == module.OutcomeRefused:
		return reading(err, "")
	case f.outcome == module.OutcomeForbidden:
		return &module.Refused{Said: said, Remedy: give(needed...), URL: policiesPage}
	case f.outcome == module.OutcomeWrong:
		return &module.Refused{Said: said, URL: applicationsPage, Remedy: "Settle what Scaleway names there, then try again"}
	}
	return err
}
