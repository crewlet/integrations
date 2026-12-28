package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	// applies is how long AWS takes until a policy that was attached or detached holds in a
	// session that is open: measured, about two minutes.
	applies = 2 * time.Minute

	// answered is how long after a request to make a role AWS may have made it.
	answered = 2 * time.Minute

	// A role that was just made takes no policy yet for some seconds.
	between = 3 * time.Second
	patient = time.Minute
)

// roleName is an agent's role. AN AGENT'S SHORT NAME ENDS IN ITS HASH, which keeps two whose
// handles begin alike apart: the certificate's name has it too, and whom the role lets in.
func (a account) roleName(short string) string { return a.name("crewlet-{company}-") + short }

func describe(handle string) string {
	return "Crewlet agent " + handle + ". Managed by Crewlet: change it on the Agents tab."
}

// iamRole is a role as IAM has it.
type iamRole struct {
	ID    string    `xml:"RoleId"`
	Name  string    `xml:"RoleName"`
	Made  time.Time `xml:"CreateDate"`
	About string    `xml:"Description"`
	Trust string    `xml:"AssumeRolePolicyDocument"`
	Bound string    `xml:"PermissionsBoundary>PermissionsBoundaryArn"` // which no listing has
	Tags  []struct {
		Key   string
		Value string
	} `xml:"Tags>member"`

	attached, inline []string // its managed policies by their ARNs, and its own by their names
}

// rolesUnder are the roles whose path begins so, by their names: rolesPath has all of the
// company's, and agentsPath its agents'. EXISTENCE IS READ OFF THIS LIST: AWS answers for one that
// isn't there that the provisioner may not read it, since it knows no path of it.
func (a account) rolesUnder(ctx context.Context, path string) (map[string]iamRole, error) {
	all := map[string]iamRole{}
	err := pages("the roles under "+a.name(path), func(place string) (string, error) {
		var out struct {
			Roles []iamRole `xml:"ListRolesResult>Roles>member"`
			Next  string    `xml:"ListRolesResult>Marker"`
		}
		err := a.iam(ctx, "ListRoles", from(url.Values{"PathPrefix": {a.name(path)}, "MaxItems": {"1000"}}, "Marker", place), &out)
		for _, r := range out.Roles {
			all[r.Name] = r
		}
		return out.Next, err
	})
	return all, err
}

// readRole is one role that is there, with every policy it has.
func (a account) readRole(ctx context.Context, name string) (iamRole, error) {
	var is struct {
		Role iamRole `xml:"GetRoleResult>Role"`
	}
	if err := a.iam(ctx, "GetRole", url.Values{"RoleName": {name}}, &is); err != nil {
		return iamRole{}, err
	}
	r := is.Role
	err := pages("the policies of "+name, func(place string) (string, error) {
		var out struct {
			ARNs []string `xml:"ListAttachedRolePoliciesResult>AttachedPolicies>member>PolicyArn"`
			Next string   `xml:"ListAttachedRolePoliciesResult>Marker"`
		}
		err := a.iam(ctx, "ListAttachedRolePolicies", from(url.Values{"RoleName": {name}}, "Marker", place), &out)
		r.attached = append(r.attached, out.ARNs...)
		return out.Next, err
	})
	if err != nil {
		return iamRole{}, err
	}
	err = pages("the policies of "+name, func(place string) (string, error) {
		var out struct {
			Names []string `xml:"ListRolePoliciesResult>PolicyNames>member"`
			Next  string   `xml:"ListRolePoliciesResult>Marker"`
		}
		bad := a.iam(ctx, "ListRolePolicies", from(url.Values{"RoleName": {name}}, "Marker", place), &out)
		r.inline = append(r.inline, out.Names...)
		return out.Next, bad
	})
	return r, err
}

// has is what a role's policies come to: whether it is off, its level where they are exactly
// those of one, AWS's own policies beside that, and what no change of Crewlet's gives.
type has struct {
	off     bool
	level   string
	grants  []string
	strange []string
}

// levelOf is which of levelPolicies a policy is, and less than 0 for any other.
func (a account) levelOf(arn string) int {
	return slices.IndexFunc(levelPolicies, func(l struct{ level, policy string }) bool { return arn == a.name(policyARN+l.policy) })
}

func (a account) reads(r iamRole) has {
	var is has
	levels, iamRead := map[string]bool{}, false
	for _, arn := range r.attached {
		called := a.levelOf(arn)
		switch {
		case arn == a.name(denyAllARN):
			is.off = true
		case arn == a.name(policyARN+iamReadPolicy):
			iamRead = true
		case strings.HasPrefix(arn, a.name(awsPoliciesARN)):
			is.grants = append(is.grants, arn)
		case called >= 0:
			levels[levelPolicies[called].level] = true
		default:
			is.strange = append(is.strange, "the policy "+policyName(arn))
		}
	}
	for _, name := range r.inline {
		is.strange = append(is.strange, "the inline policy "+name)
	}
	is.grants = tidy(is.grants)
	for i, l := range levelPolicies {
		if len(levels) == i+1 && !slices.ContainsFunc(levelPolicies[:i+1], func(l struct{ level, policy string }) bool { return !levels[l.level] }) {
			is.level = l.level
		}
	}
	if iamRead != a.iamRead {
		is.level = "" // so that it is given its level again, with that or without it
	}
	return is
}

// wants are the policies that give an access.
func (a account) wants(access module.Access) ([]string, error) {
	i := slices.IndexFunc(levelPolicies, func(l struct{ level, policy string }) bool { return l.level == access.Level })
	if i < 0 {
		return nil, fmt.Errorf("%q is no level", access.Level)
	}
	var all []string
	for _, l := range levelPolicies[:i+1] {
		all = append(all, a.name(policyARN+l.policy))
	}
	if a.iamRead {
		all = append(all, a.name(policyARN+iamReadPolicy))
	}
	for _, g := range access.Grants {
		if why := a.never(g.Permission); why != "" {
			return nil, &module.Refused{Said: "No agent is given " + policyName(g.Permission) + ": it " + why + ".", Remedy: "Take it away from this agent on the Agents tab"}
		}
		all = append(all, g.Permission)
	}
	return tidy(all), nil
}

// accounts reads the role of each agent, by the id that the engine recorded. None is taken for
// an agent's by its name.
func accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	a := accountOf(run, q.Question)
	listed, err := a.rolesUnder(ctx, agentsPath)
	if err != nil {
		return module.AccountsAnswer{}, signingIn(err)
	}
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, _ *module.Run, m module.Member) (module.Account, error) {
		r, there := listed[a.roleName(m.Short)]
		if there = there && (m.Account != nil && r.ID == m.Account.ID || m.Account == nil && a.lost(r, m)); !there {
			return module.Account{}, nil
		}
		return a.account(ctx, r.Name, m)
	}), nil
}

// lost is whether a role is the one of an agent whose create was never answered: made at that
// moment, for this agent, and open to it alone.
func (a account) lost(r iamRole, m module.Member) bool {
	return !m.Tried.IsZero() && r.About == describe(m.Handle) && differs(r.Trust, a.of(agentTrust(m.Short))) == "" &&
		!r.Made.Before(m.Tried.Truncate(time.Second)) && !r.Made.After(m.Tried.Add(answered))
}

func (a account) account(ctx context.Context, name string, m module.Member) (module.Account, error) {
	r, err := a.readRole(ctx, name)
	if err != nil {
		return module.Account{}, signingIn(err)
	}
	is := a.reads(r)
	out := module.Account{There: true, On: !is.off, ID: r.ID, Name: r.Name}
	if is.off {
		return out, nil
	}
	for _, arn := range is.grants {
		out.Grants = append(out.Grants, module.Grant{Permission: arn})
	}
	// ONLY WHERE IT IS THAT AND NOTHING ELSE: the engine gives any other its level again, and
	// says then what is in the way.
	if len(is.strange) == 0 && a.unbound(r) == nil && differs(r.Trust, a.of(agentTrust(m.Short))) == "" {
		out.Level = is.level
	}
	return out, nil
}

// change takes one step of a change to an agent's role.
func change(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	a := accountOf(run, q.Question)
	did, err := a.step(ctx, q)
	return did, a.changing(err)
}

func (a account) step(ctx context.Context, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	name := a.roleName(q.Agent.Short)
	if q.Change == "create" {
		if q.Step == 0 {
			return a.create(ctx, name, q.Agent)
		}
		want, err := a.wants(q.Agent.Access)
		if err != nil {
			return module.ChangeAnswer{}, err
		}
		// It was made a moment ago, so it has nothing and may not be listed yet.
		return module.ChangeAnswer{Settles: applies}, a.give(ctx, name, nil, want, q.Agent.Access.Level != "")
	}
	listed, err := a.rolesUnder(ctx, agentsPath)
	if err != nil {
		return module.ChangeAnswer{}, err
	}
	if r, there := listed[name]; !there || r.ID != q.AccountID() {
		return module.ChangeAnswer{Gone: true}, nil
	}
	r, err := a.readRole(ctx, name)
	if err != nil {
		return module.ChangeAnswer{}, err
	}
	deny := a.name(denyAllARN)
	switch q.Change {
	case "enable", "level", "grants":
		if err := a.strange(r, q.Agent.Short); err != nil {
			return module.ChangeAnswer{}, err
		}
		want, err := a.wants(q.Agent.Access)
		if err != nil {
			return module.ChangeAnswer{}, err
		}
		return module.ChangeAnswer{Settles: applies}, a.give(ctx, name, r.attached, want, false)
	case "disable":
		if err := a.unbound(r); err != nil {
			return module.ChangeAnswer{}, err
		}
		if q.Step == 0 {
			// THE REFUSAL FIRST: it ends every session at once, whatever comes of the rest.
			return module.ChangeAnswer{Off: true, Settles: applies}, a.give(ctx, name, nil, []string{deny}, false)
		}
		return module.ChangeAnswer{}, a.give(ctx, name, a.ours(r.attached), []string{deny}, false)
	case "remove":
		return module.ChangeAnswer{Gone: true}, a.remove(ctx, r)
	}
	return module.ChangeAnswer{}, fmt.Errorf("this module knows no change %q", q.Change)
}

// create makes an agent's role: inside the boundary, open to that agent's sign-in alone, and
// with no policy yet. ONE THAT IS THERE ALREADY IS NOT TAKEN: nobody knows whose it is.
func (a account) create(ctx context.Context, name string, m module.Member) (module.ChangeAnswer, error) {
	params := url.Values{"RoleName": {name}, "Path": {a.name(agentsPath)}, "Description": {describe(m.Handle)},
		"AssumeRolePolicyDocument": {compact(a.of(agentTrust(m.Short)))}, "PermissionsBoundary": {a.name(policyARN + boundaryPolicy)}}
	for i, t := range [][2]string{{"crewlet:managed-by", "crewlet"}, {"crewlet:company", a.slug}, {"crewlet:seat", m.Short}} {
		at := fmt.Sprintf("Tags.member.%d.", i+1)
		params.Set(at+"Key", t[0])
		params.Set(at+"Value", t[1])
	}
	var made struct {
		Role iamRole `xml:"CreateRoleResult>Role"`
	}
	err := a.write(ctx, "CreateRole", params, &made)
	switch {
	case coded(err, "EntityAlreadyExists"):
		return module.ChangeAnswer{}, &module.Refused{Said: "There is a role " + name + " already, and nobody knows whether Crewlet made it.",
			Remedy: "Delete it in IAM if nobody uses it, then try again", URL: a.rolePage(name)}
	case err != nil:
		return module.ChangeAnswer{}, err
	case made.Role.ID == "":
		return module.ChangeAnswer{}, errors.New("a role was made and AWS gave no id for it")
	}
	return module.ChangeAnswer{ID: made.Role.ID, Name: name}, nil
}

// ours are the policies of has that Crewlet may detach: its levels' and AWS's own.
func (a account) ours(has []string) []string {
	return slices.DeleteFunc(slices.Clone(has), func(arn string) bool {
		return a.levelOf(arn) < 0 && arn != a.name(policyARN+iamReadPolicy) && !strings.HasPrefix(arn, a.name(awsPoliciesARN))
	})
}

// give makes a role that has these policies have those. EVERY ONE IS ATTACHED BEFORE ANY IS
// DETACHED, and the refusal of everything goes last, so a change that ends halfway leaves an
// agent with what it had, or off.
func (a account) give(ctx context.Context, name string, has, want []string, isNew bool) error {
	for _, arn := range want {
		if slices.Contains(has, arn) {
			continue
		}
		if err := a.attach(ctx, name, arn, isNew); err != nil {
			return err
		}
	}
	deny, last := a.name(denyAllARN), false
	for _, arn := range has {
		switch {
		case slices.Contains(want, arn):
		case arn == deny:
			last = true
		default:
			if err := a.detach(ctx, name, arn); err != nil {
				return err
			}
		}
	}
	if last {
		return a.detach(ctx, name, deny)
	}
	return nil
}

func (a account) attach(ctx context.Context, name, arn string, isNew bool) error {
	for until := time.Now().Add(patient); ; {
		err := a.write(ctx, "AttachRolePolicy", url.Values{"RoleName": {name}, "PolicyArn": {arn}}, nil)
		if !isNew || !coded(err, "NoSuchEntity") || time.Now().After(until) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(between):
		}
	}
}

func (a account) detach(ctx context.Context, name, arn string) error {
	err := a.write(ctx, "DetachRolePolicy", url.Values{"RoleName": {name}, "PolicyArn": {arn}}, nil)
	if coded(err, "NoSuchEntity") {
		return nil
	}
	return err
}

// remove deletes a role, which ends its sessions. AWS deletes none that has a policy.
func (a account) remove(ctx context.Context, r iamRole) error {
	if len(r.attached) > 0 {
		if err := a.unbound(r); err != nil {
			return err
		}
	}
	if is := a.reads(r); len(is.strange) > 0 {
		return &module.Refused{Said: r.Name + " has " + some(is.strange) + ", which Crewlet may not take away.", Remedy: "Take that away from the role in IAM, then try again", URL: a.rolePage(r.Name)}
	}
	for _, arn := range r.attached {
		if err := a.detach(ctx, r.Name, arn); err != nil {
			return err
		}
	}
	err := a.write(ctx, "DeleteRole", url.Values{"RoleName": {r.Name}}, nil)
	if coded(err, "NoSuchEntity") {
		return nil
	}
	return err
}

// unbound refuses a role that somebody took out of the boundary: nothing holds what its policies
// give. CREWLET CAN DO NOTHING ABOUT IT, since its own role may attach and detach policies only
// where the boundary is, that which refuses everything among them.
func (a account) unbound(r iamRole) error {
	if r.Bound == a.name(policyARN+boundaryPolicy) {
		return nil
	}
	return &module.Refused{Said: "Somebody changed or removed the permissions boundary of " + r.Name + ", so nothing holds what it can do, and Crewlet may not change it.", URL: a.rolePage(r.Name),
		Remedy: "Set its permissions boundary to " + a.name(boundaryPolicy) + " again in IAM, or delete the role there"}
}

// strange refuses to change a role that somebody else gave something, which Crewlet may not
// take away, opened to somebody else, or took out of the boundary.
func (a account) strange(r iamRole, short string) error {
	if err := a.unbound(r); err != nil {
		return err
	}
	if why := differs(r.Trust, a.of(agentTrust(short))); why != "" {
		return &module.Refused{Said: "Somebody changed who may use " + r.Name + ": " + why + ".", URL: a.rolePage(r.Name),
			Remedy: "Turn this agent off and remove its role, so that Crewlet makes another one"}
	}
	if is := a.reads(r); len(is.strange) > 0 {
		return &module.Refused{Said: r.Name + " has " + some(is.strange) + " too, which no level gives.", Remedy: "Take that away from the role in IAM. Crewlet may not", URL: a.rolePage(r.Name)}
	}
	return nil
}

// changing is err as a person is told it, where they can do something about it.
func (a account) changing(err error) error {
	f, ok := errors.AsType[*fault](err)
	switch {
	case !ok:
		return err
	case f.outcome == module.OutcomeRefused, denied(err):
		return signingIn(err)
	case f.code == "LimitExceeded":
		return &module.Refused{Said: "AWS refused the change: " + f.told(), URL: a.quotasPage(),
			Remedy: "The account has as many roles, or this role as many policies, as its quota allows. Delete roles that nobody uses, take a grant away, or have the quota raised"}
	case f.outcome == module.OutcomeWrong || f.outcome == module.OutcomeGone:
		return &module.Refused{Said: "AWS refused the change: " + f.told(), Remedy: "Settle in IAM what AWS names there, then try again", URL: a.rolesPage()}
	}
	return err
}
