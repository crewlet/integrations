package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// scriptAgain is what a person does about every way in which the stack is not the one that
// this version of the module needs.
const scriptAgain = "Run the setup script again, which brings the stack up to date, and paste its last line. Change none of Crewlet's roles and policies by hand"

// fewRoles is how many more roles an account can have when a person is told.
const fewRoles = 20

// company looks whether the sign-in works, and holds everything of the stack to what the
// script would make now.
func company(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	var none module.CompanyAnswer
	a, c := accountOf(run, q.Question), q.Company
	if err := agree(c, a.region); err != nil {
		return none, err
	}
	issuer, err := issuerOf(c.Text("authority.certificate"))
	if err != nil {
		return none, err
	}
	has, version, err := a.stack(ctx, regionsOf(c), issuer)
	switch {
	case err != nil:
		return none, signingIn(err)
	case version != stackVersion:
		said := "The stack is of another version than this one of the module: it has " + version + ", and " + stackVersion + " is needed."
		if version == "" {
			said = "The stack says no version, so another program made it."
		}
		return none, &module.Refused{Said: said, Remedy: scriptAgain}
	case len(has) > 0:
		return none, &module.Refused{Said: "Crewlet signs in, but the stack is not the one that the script makes: " + some(has) + ".", Remedy: scriptAgain}
	}
	wide, err := a.split(ctx, c)
	if err != nil {
		return none, err
	}
	if len(wide) > 0 {
		return none, &module.Refused{Said: "Crewlet signs in, but one of its names opens the role of another: " + some(wide) + ".", Remedy: scriptAgain}
	}
	out := module.CompanyAnswer{Facts: []module.Fact{{Label: "Account", Value: a.id}, {Label: "Signs in as", Value: a.name(provisionerRole)}}}
	if used, most, err := a.roles(ctx); err == nil && most > 0 { // which is no reason to refuse anything
		out.Facts = append(out.Facts, module.Fact{Label: "IAM roles", Value: fmt.Sprintf("%d of %d", used, most)})
		if left := max(most-used, 0); left < fewRoles {
			out.Found = append(out.Found, module.Found{Kind: module.CoveragePartial, Title: "Few more roles can be made",
				Said: fmt.Sprintf("The account has %d of the %d IAM roles that its quota allows, and each agent needs one.", used, most), Remedy: "Ask AWS to raise the quota", URL: a.quotasPage()})
		}
	}
	// THE ATLAS'S ROLE REFUSES NOTHING: the agents work without it.
	if found, err := a.atlasLacks(ctx, c, issuer); err != nil {
		return none, err
	} else if found != nil {
		out.Found = append(out.Found, *found)
	}
	return out, nil
}

// agree holds the stack's output to the settings beside it: the sign-in goes to the home
// Region, and nowhere else is there a stack for it.
func agree(c module.Values, home string) error {
	id, partition, region := c.Text("stack.account"), c.Text("stack.partition"), c.Text("stack.region")
	if region != home {
		return &module.Refused{Said: "This is the output of a stack in " + region + ", and the home Region is " + home + ".", Remedy: "Run the script in the home Region, or choose the stack's"}
	}
	starts := func(service, kind string) string {
		return strings.Join([]string{"arn", partition, service, region, id, kind}, ":") + "/"
	}
	for part, kind := range map[string]string{"anchor": "trust-anchor", "provisioner": "profile", "seats": "profile", "atlas": "profile"} {
		arn := c.Text("stack." + part)
		if arn == "" && part == "atlas" {
			continue
		}
		if !strings.HasPrefix(arn, starts("rolesanywhere", kind)) {
			return &module.Refused{Said: "This is not the output of Crewlet's stack: its ARNs are not all of Roles Anywhere in one account and Region.", Remedy: "Paste the whole last line that the script prints"}
		}
	}
	return nil
}

// signingIn is err as a person is told it, where the sign-in or the provisioner's rights are
// what is wrong.
func signingIn(err error) error {
	f, ok := errors.AsType[*fault](err)
	switch {
	case !ok:
		return err
	case f.outcome == module.OutcomeRefused:
		return &module.Refused{Said: "AWS did not let Crewlet sign in: " + f.told(), Remedy: "The stack has to trust this connection's certificate, and the output has to be that stack's. " + scriptAgain}
	case denied(err):
		return &module.Refused{Said: "Crewlet's own role may not do this: " + f.told(), Remedy: scriptAgain}
	}
	return err
}

// stack is everything of the stack's that is not as the script makes it, but for the atlas's
// role, and the version that the stack says it has.
func (a account) stack(ctx context.Context, regions []string, issuer string) (wrong []string, version string, err error) {
	roles, err := a.rolesUnder(ctx, rolesPath)
	if err != nil {
		return nil, "", err
	}
	policies := stackPolicies(regions)
	names := []string{boundaryPolicy, iamReadPolicy}
	for _, l := range levelPolicies {
		names = append(names, l.policy)
	}
	for _, name := range names {
		why, err := a.policy(ctx, name, policies[name])
		if err != nil {
			return nil, "", err
		}
		if why != "" {
			wrong = append(wrong, a.name(name)+": "+why)
		}
	}
	for _, name := range []string{provisionerRole, brokerRole} {
		if _, there := roles[a.name(name)]; !there {
			wrong = append(wrong, a.name(name)+": it is missing")
			continue
		}
		why, says, err := a.role(ctx, name, issuer)
		if err != nil {
			return nil, "", err
		}
		wrong = append(wrong, why...)
		if name == provisionerRole {
			version = says
		}
	}
	return wrong, version, nil
}

// policy is how one of the stack's managed policies differs from what it should say.
func (a account) policy(ctx context.Context, name string, want obj) (string, error) {
	arn := a.name(policyARN + name)
	var is struct {
		Version string `xml:"GetPolicyResult>Policy>DefaultVersionId"`
	}
	if err := a.iam(ctx, "GetPolicy", url.Values{"PolicyArn": {arn}}, &is); err != nil {
		if coded(err, "NoSuchEntity") {
			return "it is missing", nil
		}
		return "", err
	}
	var says struct {
		Document string `xml:"GetPolicyVersionResult>PolicyVersion>Document"`
	}
	if err := a.iam(ctx, "GetPolicyVersion", url.Values{"PolicyArn": {arn}, "VersionId": {is.Version}}, &says); err != nil {
		return "", err
	}
	return differs(says.Document, a.of(want)), nil
}

// role is how one of the stack's roles differs from what it should be: whom it lets in, and
// its one policy.
func (a account) role(ctx context.Context, name, issuer string) (wrong []string, version string, err error) {
	want, called := stackRoles()[name], a.name(name)
	is, err := a.readRole(ctx, called)
	if err != nil {
		return nil, "", err
	}
	say := func(why string) { wrong = append(wrong, called+": "+why) }
	if why := differs(is.Trust, a.of(want.trust(issuer))); why != "" {
		say("in who may use it, " + why)
	}
	if len(is.attached) > 0 || !slices.Equal(is.inline, []string{called}) {
		say("it has other policies than its own one")
	}
	if slices.Contains(is.inline, called) {
		var says struct {
			Document string `xml:"GetRolePolicyResult>PolicyDocument"`
		}
		if err := a.iam(ctx, "GetRolePolicy", url.Values{"RoleName": {called}, "PolicyName": {called}}, &says); err != nil {
			return nil, "", err
		}
		if why := differs(says.Document, a.of(want.may)); why != "" {
			say("in what it may do, " + why)
		}
	}
	for _, t := range is.Tags {
		if t.Key == versionTag {
			version = t.Value
		}
	}
	return wrong, version, nil
}

// split tries what each certificate must be refused: the trust of a role is all that keeps an
// agent's name from the provisioner's.
func (a account) split(ctx context.Context, c module.Values) ([]string, error) {
	const nobody, provisioner, lister = "certified_nobody", "certified_provisioner", "certified_atlas"
	type try struct{ certificate, says, profile, role string }
	tries := []try{
		{nobody, "an agent's certificate opens the provisioner", "stack.provisioner", provisionerARN},
		{provisioner, "the provisioner's certificate opens the broker", "stack.seats", brokerARN},
	}
	if c.Has("stack.atlas") {
		tries = append(tries,
			try{lister, "the atlas's certificate opens the provisioner", "stack.provisioner", provisionerARN},
			try{lister, "the atlas's certificate opens the broker", "stack.seats", brokerARN},
			try{provisioner, "the provisioner's certificate opens the atlas's role", "stack.atlas", atlasARN},
			try{nobody, "an agent's certificate opens the atlas's role", "stack.atlas", atlasARN})
	}
	var wide []string
	for _, t := range tries {
		opens, err := a.opens(ctx, t.certificate, c.Text(t.profile), t.role)
		if err != nil {
			return nil, err
		}
		if opens {
			wide = append(wide, t.says)
		}
	}
	return wide, nil
}

// roles is how many roles the account has, and may have.
func (a account) roles(ctx context.Context) (used, most int, err error) {
	var out struct {
		Entries []struct {
			Key   string `xml:"key"`
			Value int    `xml:"value"`
		} `xml:"GetAccountSummaryResult>SummaryMap>entry"`
	}
	if err := a.iam(ctx, "GetAccountSummary", nil, &out); err != nil {
		return 0, 0, err
	}
	for _, e := range out.Entries {
		switch e.Key {
		case "Roles":
			used = e.Value
		case "RolesQuota":
			most = e.Value
		}
	}
	return used, most, nil
}

// atlasLacks is what keeps the atlas from what the account runs, where the company asked for
// that.
func (a account) atlasLacks(ctx context.Context, c module.Values, issuer string) (*module.Found, error) {
	if !c.On("atlas_read") {
		return nil, nil
	}
	found := &module.Found{Kind: module.CoveragePartial, Title: "The atlas can't list the account yet", Remedy: scriptAgain + ". The agents work without it"}
	if !c.Has("stack.atlas") {
		found.Said = "The stack's output has no role for the atlas."
		return found, nil
	}
	roles, err := a.rolesUnder(ctx, rolesPath)
	if err != nil {
		return nil, signingIn(err)
	}
	if _, there := roles[a.name(atlasRole)]; !there {
		found.Said = "The role " + a.name(atlasRole) + " is missing."
		return found, nil
	}
	wrong, _, err := a.role(ctx, atlasRole, issuer)
	switch {
	case err != nil:
		return nil, signingIn(err)
	case len(wrong) > 0:
		found.Said = "The atlas's role is not the one that the script makes: " + some(wrong) + "."
	default:
		return nil, nil
	}
	return found, nil
}
