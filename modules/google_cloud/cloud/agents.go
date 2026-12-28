package cloud

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	// granted is how long Google may take until a role that was given holds, and applied the
	// same of any other change, as its documentation of IAM has them.
	granted = 10 * time.Minute
	applied = 3 * time.Minute

	// known is when to look again for an account that Google does not know everywhere yet.
	known = time.Minute

	tokenCreator = "roles/iam.serviceAccountTokenCreator"
)

func accountName(short string) string { return "ca-" + short }

// displayName is what Google's console calls the account of an agent, in the 100 bytes that Google
// allows. The description has the whole handle.
func displayName(m module.Agent) string {
	if name := "Crewlet " + m.Handle; len(name) <= 100 {
		return name
	}
	return "Crewlet " + m.Short
}

// bound is the roles that an account has, by the project, on those that were read.
func bound(email string, policies map[string]policy) map[string][]string {
	out := map[string][]string{}
	for project, p := range policies {
		if roles := p.all(member(email)); len(roles) > 0 {
			out[project] = roles
		}
	}
	return out
}

// grantsOn are the roles beside the level that an access has on a project. A grant that names no
// project holds on all of the agent's.
func grantsOn(a module.Access, project string) []string {
	var all []string
	for _, g := range a.Grants {
		if slices.Contains(g.Scope, project) || len(g.Scope) == 0 && slices.Contains(a.Scope, project) {
			all = append(all, g.Permission)
		}
	}
	return tidy(all)
}

// rolesFor is everything that an access has on a project.
func rolesFor(a module.Access, project string) []string {
	all := grantsOn(a, project)
	if slices.Contains(a.Scope, project) {
		all = append(all, rolesAt(a.Level, project)...)
	}
	return tidy(all)
}

// projectsOf are those that an access names anywhere.
func projectsOf(accesses ...*module.Access) []string {
	var all []string
	for _, a := range accesses {
		if a == nil {
			continue
		}
		all = append(all, a.Scope...)
		for _, g := range a.Grants {
			all = append(all, g.Scope...)
		}
	}
	return tidy(all)
}

// accessOf says in the company's words what an account has. WHERE THAT IS JUST WHAT IT WAS GIVEN
// LAST, it is that: a grant may be a role that a higher level has too, and the other way round.
func accessOf(has map[string][]string, last *module.Access) module.Access {
	if last != nil {
		projects := projectsOf(last)
		if len(has) == len(projects) && !slices.ContainsFunc(projects, func(p string) bool { return !slices.Equal(has[p], rolesFor(*last, p)) }) {
			return module.Access{Level: last.Level, Scope: last.Scope, Grants: last.Grants}
		}
	}
	var out module.Access
	at := map[string]bool{}
	beside := map[string][]string{}
	for _, project := range slices.Sorted(maps.Keys(has)) {
		roles := has[project]
		value := ""
		for _, l := range levels {
			if len(without(rolesAt(l.value, project), roles)) == 0 {
				value = l.value
			}
		}
		if value != "" {
			out.Scope, at[value] = append(out.Scope, project), true
		}
		for _, r := range without(roles, rolesAt(value, project)) {
			beside[r] = append(beside[r], project)
		}
	}
	if len(at) == 1 { // projects at two levels are at none, so that all are given the one again
		for value := range at {
			out.Level = value
		}
	}
	for _, r := range slices.Sorted(maps.Keys(beside)) {
		g := module.Grant{Permission: r, Scope: beside[r]}
		if slices.Equal(g.Scope, out.Scope) {
			g.Scope = nil
		}
		out.Grants = append(out.Grants, g)
	}
	return out
}

// accounts reads each agent's account by the ID that the engine keeps, and its roles on every
// project that Crewlet administers or once gave it. NONE IS TAKEN FOR AN AGENT'S BY ITS NAME.
func accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	g := googleOf(run, q.Question)
	found, err := g.activeProjects(ctx)
	if err != nil {
		return module.AccountsAnswer{}, g.signingIn(err)
	}
	named := map[string]bool{}
	for _, m := range q.Agents {
		for _, p := range projectsOf(m.Applied, &m.Access) {
			named[p] = true
		}
	}
	all := slices.Collect(maps.Keys(named))
	for _, p := range found {
		if p.ID != g.identity {
			all = append(all, p.ID)
		}
	}
	type read struct {
		project string
		policy  policy
		err     error
	}
	each, err := each(tidy(all), func(p string) (read, error) {
		of, no := g.projectPolicy(ctx, p)
		if noSignIn(no) || no != nil && unsettled(no) {
			return read{}, no
		}
		return read{p, of, no}, nil
	})
	if err != nil {
		return module.AccountsAnswer{}, g.signingIn(err)
	}
	policies, closed := map[string]policy{}, map[string]error{}
	for _, r := range each {
		if r.err == nil {
			policies[r.project] = r.policy
		} else {
			closed[r.project] = r.err
		}
	}
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, _ *module.Run, m module.Member) (module.Account, error) {
		is, there, err := g.find(ctx, m)
		if err != nil || !there {
			return module.Account{}, g.signingIn(err)
		}
		// WHERE IT WAS GIVEN SOMETHING, WHAT CAN'T BE READ IS NOT NOTHING.
		for _, p := range projectsOf(m.Applied) {
			if no := closed[p]; no != nil {
				return module.Account{}, g.changing(no, p)
			}
		}
		// A NEW ACCOUNT CAN BE THERE BEFORE ITS POLICY IS, and has none then.
		of, err := g.accountPolicy(ctx, is.Email)
		if err != nil && !isGone(err) {
			return module.Account{}, g.changing(err, "")
		}
		out := module.Account{There: true, On: !is.Disabled, ID: is.ID, Name: is.Email, Access: accessOf(bound(is.Email, policies), m.Applied)}
		// WITHOUT THIS THERE IS NO TOKEN, so it has no level: giving it one again brings both.
		if plain, _ := of.held(member(g.provisioner())); !slices.Contains(plain, tokenCreator) {
			out.Level = ""
		}
		return out, nil
	}), nil
}

// find is an agent's account: by its ID, or where nobody knows what came of making it, the one of
// its name that says it was made for this agent.
func (g google) find(ctx context.Context, m module.Member) (serviceAccount, bool, error) {
	if m.Account != nil {
		return g.account(ctx, m.Account.ID)
	}
	if m.Tried.IsZero() {
		return serviceAccount{}, false, nil
	}
	is, there, err := g.account(ctx, g.email(accountName(m.Short)))
	return is, there && is.About == aboutAgent(m.Handle), err
}

// change takes one step of a change to an agent's account.
func change(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	g := googleOf(run, q.Question)
	if q.Change == "create" && q.Step == 0 {
		return g.create(ctx, q.Agent)
	}
	reading := ctx
	if q.Agent.Settings.Text("account_id") != q.AccountID() {
		// One whose making was never answered was found by its name, and its ID is kept from here.
		reading, _ = module.Keep(ctx, "agent.account_id", "uniqueId")
	}
	is, there, err := g.account(reading, q.AccountID())
	switch {
	case err != nil:
		return module.ChangeAnswer{}, g.changing(err, "")
	case !there && q.Change == "create":
		return later, nil
	case !there:
		return module.ChangeAnswer{Gone: true}, nil
	}
	off := module.Access{}
	projects := projectsOf(&q.Agent.Access, q.Agent.Applied)
	if q.Have != nil {
		projects = tidy(append(projects, projectsOf(&q.Have.Access)...))
	}
	switch {
	case q.Change == "create" && q.Step == 1:
		return g.lend(ctx, is.Email)
	case q.Change == "enable" && q.Step == 0:
		if !is.Disabled {
			return module.ChangeAnswer{}, nil
		}
		return module.ChangeAnswer{Settles: applied}, g.changing(g.post(ctx, g.accountURL(is.ID)+":enable", map[string]any{}, nil), "")
	case slices.Contains([]string{"create", "enable", "level", "scope", "grants"}, q.Change):
		return g.give(ctx, is.Email, q.Agent.Access, projects)
	case q.Change == "disable" && q.Step == 0:
		// THE ACCOUNT FIRST: that stops the agent everywhere at once, whatever comes of the rest.
		if !is.Disabled {
			if err := g.post(ctx, g.accountURL(is.ID)+":disable", map[string]any{}, nil); err != nil {
				return module.ChangeAnswer{}, g.changing(err, "")
			}
		}
		return module.ChangeAnswer{Off: true, Settles: applied}, nil
	case q.Change == "disable":
		return g.converge(ctx, is.Email, off, projects)
	case q.Change == "remove" && q.Step == 0:
		return g.converge(ctx, is.Email, off, projects)
	case q.Change == "remove":
		if err := g.ask(ctx, "provisioner", http.MethodDelete, g.accountURL(is.ID), nil, nil); err != nil && !isGone(err) {
			return module.ChangeAnswer{}, g.changing(err, "")
		}
		return module.ChangeAnswer{Gone: true}, nil
	}
	return module.ChangeAnswer{}, fmt.Errorf("this module knows no change %q", q.Change)
}

// later is the answer of a step that needs an account to be known at Google where it is not yet.
// The next look finds that something is missing, and has it given.
var later = module.ChangeAnswer{Settles: known, Did: "Google does not know the new account everywhere yet. Crewlet does the rest in a minute"}

func (g google) create(ctx context.Context, m module.Member) (module.ChangeAnswer, error) {
	name := accountName(m.Short)
	var made serviceAccount
	keeping, kept := module.Keep(ctx, "agent.account_id", "uniqueId")
	err := g.post(keeping, g.accountsURL(), map[string]any{"accountId": name, "serviceAccount": map[string]string{
		"displayName": displayName(m.Agent), "description": aboutAgent(m.Handle)}}, &made)
	f, ok := asFault(err)
	switch {
	case ok && f.status == http.StatusConflict:
		// NOT TAKEN FOR THIS AGENT'S: nobody knows whose it is, or it is still being deleted.
		return module.ChangeAnswer{}, &module.Refused{Said: "There is an account " + g.email(name) + " already, and Crewlet did not make it for this agent as it is now.",
			Remedy: "Delete it if nobody uses it, then try again. One that was deleted a moment ago is gone in a few minutes", URL: page("serviceaccounts", g.identity)}
	case ok && (f.status == http.StatusTooManyRequests || f.code == "RESOURCE_EXHAUSTED"):
		return module.ChangeAnswer{}, &module.Refused{Said: g.identity + " has as many service accounts as Google allows it: " + f.told(),
			Remedy: "Delete those that nobody uses, or ask Google to raise the project's Service Account Count", URL: page("quotas", g.identity)}
	case err != nil:
		return module.ChangeAnswer{}, g.changing(err, "")
	case made.ID == "" || made.Email == "":
		return module.ChangeAnswer{}, errors.New("an account was made, and Google gave no ID for it")
	case kept.Err() != nil:
		return module.ChangeAnswer{ID: made.ID, Name: made.Email}, kept.Err()
	}
	return module.ChangeAnswer{ID: made.ID, Name: made.Email}, nil
}

// lend lets the provisioner make an account's tokens, on that account alone.
func (g google) lend(ctx context.Context, email string) (module.ChangeAnswer, error) {
	changed, err := g.changeAccount(ctx, email, func(p *policy) bool { return p.give(member(g.provisioner()), []string{tokenCreator}) })
	switch {
	case isGone(err):
		return later, nil
	case err != nil:
		return module.ChangeAnswer{}, g.changing(err, "")
	case changed:
		return module.ChangeAnswer{Settles: granted}, nil
	}
	return module.ChangeAnswer{}, nil
}

// give makes an account have an access, and the provisioner able to make its tokens.
func (g google) give(ctx context.Context, email string, want module.Access, projects []string) (module.ChangeAnswer, error) {
	if levelAt(want.Level) < 0 {
		return module.ChangeAnswer{}, fmt.Errorf("%q is no level", want.Level)
	}
	closed, err := g.closed(ctx)
	if err != nil {
		return module.ChangeAnswer{}, g.changing(err, "")
	}
	if why := closed[want.Level]; why != nil {
		return module.ChangeAnswer{}, &module.Refused{Said: why.Why, Remedy: why.Fix, URL: why.URL}
	}
	if err = g.mayGive(ctx, want); err != nil {
		return module.ChangeAnswer{}, err
	}
	lent, err := g.lend(ctx, email)
	if err != nil || lent.Did != "" {
		return lent, err
	}
	did, err := g.converge(ctx, email, want, projects)
	did.Settles = max(did.Settles, lent.Settles)
	return did, err
}

// mayGive is why a role beside the level can't be given, whatever level that is. It ends with the
// grant, and so has to do no more than Operator, who leaves nothing that outlives a token.
func (g google) mayGive(ctx context.Context, want module.Access) error {
	for _, grant := range want.Grants {
		r, there, err := g.role(ctx, grant.Permission)
		if err != nil {
			return g.changing(err, "")
		}
		no := ""
		if !there {
			no = "Google has no role " + grant.Permission + "."
		} else if may := barred(operator, r.Permissions); len(may) > 0 {
			no = "No agent is given " + grant.Permission + ", which allows " + some(may) + "."
		}
		if no != "" {
			return &module.Refused{Said: no, Remedy: "Take the grant away from this agent, and the role off **Roles agents may ask for**. Then run the setup script again", URL: console + "roles"}
		}
	}
	return nil
}

// converge makes an account have what an access says on each of the projects, and nothing else
// there.
//
// ONE WRITE FOR EACH LIST OF THE PROVISIONER'S CONDITIONS, since a write is allowed where one of
// them lists every role that it touches. What the account is to have is given before anything is
// taken, so that it never has less than both the old access and the new one.
func (g google) converge(ctx context.Context, email string, want module.Access, projects []string) (module.ChangeAnswer, error) {
	var out module.ChangeAnswer
	who := member(email)
	var strange []string
	for _, project := range projects {
		is, err := g.projectPolicy(ctx, project)
		if err != nil {
			return out, g.changing(err, project)
		}
		target, has := rolesFor(want, project), is.all(who)
		listed := is.holds(member(g.provisioner())).beside(project)
		for _, r := range target {
			if !ofALevel(r, project) && !slices.Contains(listed, r) {
				return out, &module.Refused{Said: "The grants list of " + project + " does not have " + r + ", so Crewlet can't give it there.", URL: page("iam", project),
					Remedy: "Add it under **Roles agents may ask for** and run the setup script again, or take the grant away from this agent"}
			}
		}
		for _, r := range has {
			if !ofALevel(r, project) && !slices.Contains(listed, r) {
				strange = append(strange, r+" on "+project)
			}
		}
		var lists [][]string
		for _, l := range levels {
			lists = append(lists, l.on(project))
		}
		for _, r := range listed {
			if !ofALevel(r, project) {
				lists = append(lists, []string{r})
			}
		}
		write := func(roles []string, does func(*policy, string, []string) bool, settles time.Duration) error {
			if len(roles) == 0 {
				return nil
			}
			changed, err := g.changeProject(ctx, project, func(p *policy) bool { return does(p, who, roles) })
			if changed {
				out.Settles = max(out.Settles, settles)
			}
			return err
		}
		for _, roles := range lists {
			give := slices.DeleteFunc(slices.Clone(roles), func(r string) bool { return !slices.Contains(target, r) })
			err := write(give, (*policy).give, granted)
			if unknownYet(err, email) {
				return later, nil
			}
			if err != nil {
				return out, g.changing(err, project)
			}
		}
		for _, roles := range slices.Backward(lists) {
			take := slices.DeleteFunc(slices.Clone(roles), func(r string) bool { return slices.Contains(target, r) || !slices.Contains(has, r) })
			if err := write(take, (*policy).take, applied); err != nil {
				return out, g.changing(err, project)
			}
		}
	}
	if len(strange) > 0 {
		return out, &module.Refused{Said: "Somebody gave " + email + " something that no level has, and Crewlet may not take it away: " + some(strange) + ".",
			Remedy: "Take it away from the account on the project's IAM page", URL: console + "iam"}
	}
	return out, nil
}

// changing is err as a person is told it, where they can do something about it. project is the
// one that it was about, and empty for the identity project.
func (g google) changing(err error, project string) error {
	f, ok := asFault(err)
	if !ok || f.outcome == module.OutcomeRefused || unsettled(err) {
		return g.signingIn(err)
	}
	at := page("iam", cmp.Or(project, g.identity))
	switch {
	case strings.Contains(f.said, "allowedPolicyMember") || strings.Contains(f.said, "do not belong to a permitted customer"):
		return &module.Refused{Said: "Your organization lets no account of " + g.identity + " into " + project + ": " + f.told(), URL: page("orgpolicies", project),
			Remedy: "Add the identity project's organization to the policy iam.allowedPolicyMemberDomains or iam.managed.allowedPolicyMembers there"}
	case f.outcome == module.OutcomeForbidden && project != "":
		return &module.Refused{Said: "Crewlet may not change who works in " + project + ": " + f.told(), Remedy: runAgain, URL: at}
	case f.outcome == module.OutcomeForbidden:
		return &module.Refused{Said: "Crewlet may not manage the accounts of " + g.identity + ": " + f.told(), Remedy: scriptAgain, URL: at}
	}
	return &module.Refused{Said: "Google refused that: " + f.told(), Remedy: "Settle what Google names there, then try again", URL: at}
}
