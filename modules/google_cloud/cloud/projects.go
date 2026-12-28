package cloud

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"
)

// WHICH PROJECTS AGENTS MAY USE IS READ AT GOOGLE, and stands in no setting: they are those on
// which the provisioner has something that administers them. One is offered only while what it
// has there is what the script gives it, to the letter.

// prepared is one of the company's projects, as the provisioner's rights on it leave it.
type prepared struct {
	project
	policy policy
	lacks  []lack
	grants []role // what an agent can have there beside its level
}

// lack is one reason not to offer a project, and what a person does about it.
type lack struct{ said, remedy string }

const runAgain = "Name it under **Projects to prepare** and run the setup script again"

// powerful are the roles that give any role on a project where nothing holds them.
var powerful = []string{"roles/owner", "roles/editor", "roles/iam.securityAdmin", projectAdmin}

const projectAdmin = "roles/resourcemanager.projectIamAdmin"

// hold is what holds the provisioner on a project: the roles that each condition of its lists,
// the powerful roles it has under none, and whether a condition is one that could let it do more.
type hold struct {
	lists  [][]string
	loose  []string
	strays bool
}

func (p policy) holds(who string) hold {
	var h hold
	for _, b := range p.Bindings {
		switch {
		case !slices.Contains(b.Members, who):
		case b.Condition == nil && slices.Contains(powerful, b.Role):
			h.loose = append(h.loose, b.Role)
		case b.Condition == nil || b.Role != projectAdmin:
		default:
			if roles, ok := rolesOf(b.Condition.Expression); ok {
				h.lists = append(h.lists, roles)
			} else {
				h.strays = true
			}
		}
	}
	h.loose = tidy(h.loose)
	return h
}

// has is whether one of the conditions lists exactly these roles.
func (h hold) has(roles []string) bool {
	return slices.ContainsFunc(h.lists, func(l []string) bool { return slices.Equal(l, tidy(roles)) })
}

// beside are the roles of the conditions that are no level's: what the company lets agents ask for.
func (h hold) beside(project string) []string {
	var all []string
	for _, l := range h.lists {
		if !slices.ContainsFunc(levels, func(of level) bool { return slices.Equal(l, tidy(of.on(project))) }) {
			all = append(all, l...)
		}
	}
	return tidy(all)
}

// lacks is why the provisioner's rights on a project keep agents off it.
func (h hold) lacks(project string) []lack {
	var all []lack
	if len(h.loose) > 0 {
		all = append(all, lack{"Crewlet's provisioner has " + list(h.loose) + " there without a condition, so it could give anybody anything", "Take that away from it on the project's IAM page, and keep the conditions"})
	}
	if h.strays {
		all = append(all, lack{"a condition on the provisioner's Project IAM Admin is no list of roles, so it could give more than a level", "Delete that binding on the project's IAM page. " + runAgain})
	}
	var missing []string
	for _, l := range levels {
		if !h.has(l.on(project)) {
			missing = append(missing, l.label)
		}
	}
	if len(missing) > 0 {
		all = append(all, lack{"no condition of the provisioner's lists exactly the roles of " + list(missing), runAgain})
	}
	return all
}

// projects reads every project that the provisioner administers, set up or half set up.
func (g google) projects(ctx context.Context) ([]prepared, error) {
	found, err := g.activeProjects(ctx)
	if err != nil {
		return nil, err
	}
	found = slices.DeleteFunc(found, func(p project) bool { return p.ID == g.identity })
	roles := &rolesRead{google: g}
	all, err := each(found, func(p project) (*prepared, error) { return g.prepared(ctx, p, roles) })
	if err != nil {
		return nil, err
	}
	var out []prepared
	for _, p := range all {
		if p != nil {
			out = append(out, *p)
		}
	}
	return out, nil
}

// prepared looks at one project, and has nil for one that is none of Crewlet's. ONE THAT CANNOT
// BE READ IS THAT PROJECT'S PROBLEM: the others are offered all the same.
func (g google) prepared(ctx context.Context, p project, roles *rolesRead) (*prepared, error) {
	out := &prepared{project: p}
	unread := func(what string, err error, remedy string) error {
		if noSignIn(err) || unsettled(err) {
			return err
		}
		f, _ := asFault(err)
		out.lacks = append(out.lacks, lack{"Google did not let Crewlet read " + what + ": " + strings.TrimRight(f.told(), "."), remedy})
		return nil
	}
	var err error
	if out.policy, err = g.projectPolicy(ctx, p.ID); err != nil {
		if answered(err, module.OutcomeForbidden, module.OutcomeGone) {
			return nil, nil // it only sees that the project is there
		}
		return out, unread("its policy", err, runAgain)
	}
	h := out.policy.holds(member(g.provisioner()))
	if len(h.lists) == 0 && len(h.loose) == 0 && !h.strays {
		return nil, nil
	}
	out.lacks = h.lacks(p.ID)
	const offList = "Take it off the condition **Crewlet grants list** on the project's IAM page"
	for _, name := range h.beside(p.ID) {
		r, there, err := roles.role(ctx, name)
		if err != nil {
			if err = unread(name, err, runAgain); err != nil {
				return nil, err
			}
			continue
		}
		if !there {
			out.lacks = append(out.lacks, lack{"its grants list has " + name + ", and Google has no such role", offList})
		} else if may := barred(operator, r.Permissions); len(may) > 0 {
			// WHAT A GRANT GIVES ENDS WITH IT, so it is held to what Operator may, at any level.
			out.lacks = append(out.lacks, lack{"its grants list has " + name + ", which allows " + some(may), offList})
		} else {
			out.grants = append(out.grants, r)
		}
	}
	switch r, there, err := g.role(ctx, operatorOn(p.ID)); {
	case err != nil:
		if err = unread("its role "+operatorRole, err, runAgain); err != nil {
			return nil, err
		}
	case !there:
		out.lacks = append(out.lacks, lack{"it has no role " + operatorRole, runAgain})
	default:
		more, less := without(tidy(r.Permissions), operatorMay), without(operatorMay, r.Permissions)
		if len(more) > 0 {
			out.lacks = append(out.lacks, lack{"its role " + operatorRole + " allows " + some(more) + " too", runAgain})
		}
		if len(less) > 0 {
			out.lacks = append(out.lacks, lack{"its role " + operatorRole + " does not allow " + some(less), runAgain})
		}
	}
	return out, nil
}

// rolesRead reads each role once, however many projects list it.
type rolesRead struct {
	google
	all sync.Map // of a func, by the role's name
}

func (r *rolesRead) role(ctx context.Context, name string) (role, bool, error) {
	type answer struct {
		role  role
		there bool
		err   error
	}
	read, _ := r.all.LoadOrStore(name, sync.OnceValue(func() answer {
		is, there, err := r.google.role(ctx, name)
		return answer{is, there, err}
	}))
	a := read.(func() answer)()
	return a.role, a.there, a.err
}

// reads is whether a role changes nothing. ONE WITH A VERB THAT IS NOT KNOWN DOES.
func reads(permissions []string) bool {
	return !slices.ContainsFunc(permissions, func(p string) bool {
		verb := p[strings.LastIndexByte(p, '.')+1:]
		return !slices.ContainsFunc([]string{"get", "list", "search", "aggregatedList", "query", "read", "view"}, func(v string) bool { return strings.HasPrefix(verb, v) })
	})
}

// maxEntries is the most projects that a form lists.
const maxEntries = 500

// options is what an agent can be given: the levels but for those that are closed, the projects
// that are set up, and beside a level the roles that their grants lists have.
func options(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	g := googleOf(run, q.Question)
	closed, err := g.closed(ctx)
	if err != nil {
		return module.OptionsAnswer{}, g.signingIn(err)
	}
	all, err := g.projects(ctx)
	if err != nil {
		return module.OptionsAnswer{}, g.signingIn(err)
	}
	out := module.OptionsAnswer{Where: console + "iam", VendorAccount: g.identity, Scope: &module.ScopeOffer{}}
	for _, l := range levels {
		if why := closed[l.value]; why != nil {
			out.Levels = append(out.Levels, module.LevelOffer{Value: l.value, Closed: why})
		}
	}
	offered := map[string]role{}
	for _, p := range all {
		if len(p.lacks) > 0 {
			continue
		}
		if len(out.Scope.Entries) == maxEntries {
			out.Scope.Open = true
			break
		}
		out.Scope.Entries = append(out.Scope.Entries, module.ScopeEntry{Value: p.ID, Label: cmp.Or(p.Name, p.ID)})
		out.GrantScope = append(out.GrantScope, p.ID)
		for _, r := range p.grants {
			offered[r.Name] = r
		}
	}
	for name, r := range offered {
		of := module.GrantOffer{Value: name, Label: cmp.Or(r.Title, name), Reads: reads(r.Permissions)}
		if rest, googles := strings.CutPrefix(name, "roles/"); googles {
			of.Group, _, _ = strings.Cut(rest, ".")
		}
		for _, l := range levels {
			if slices.Contains(l.roles, name) {
				of.InLevel = l.value
			}
		}
		out.Grants = append(out.Grants, of)
	}
	slices.SortFunc(out.Grants, func(x, y module.GrantOffer) int { return cmp.Compare(x.Value, y.Value) })
	return out, nil
}
