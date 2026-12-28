package cloud

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// identityAPIs are those that the identity project needs: accounts, their tokens, the sign-in
// itself, and what the provisioner reads and changes on projects.
var identityAPIs = []string{
	"iam.googleapis.com", "iamcredentials.googleapis.com", "sts.googleapis.com",
	"cloudresourcemanager.googleapis.com", "serviceusage.googleapis.com",
}

// provisionerMay is what the provisioner does in the identity project: everything with accounts,
// and turning on the API of a product.
var provisionerMay = []string{
	"iam.serviceAccounts.create", "iam.serviceAccounts.delete", "iam.serviceAccounts.disable", "iam.serviceAccounts.enable",
	"iam.serviceAccounts.get", "iam.serviceAccounts.getIamPolicy", "iam.serviceAccounts.list", "iam.serviceAccounts.setIamPolicy",
	enable,
}

const enable = "serviceusage.services.enable"

const scriptAgain = "Copy the setup script again and run it in Cloud Shell, which is safe to do twice"

// accountsAllowed is how many accounts Google allows a project before anybody asks for more.
const accountsAllowed = 100

// What an account of Crewlet's says of itself. AN ACCOUNT IS CREWLET'S BY ITS NAME AND THIS: the
// name alone may be anybody's.
const (
	madeForAgent = "Made by Crewlet for its agent "
	readerAbout  = "Made by Crewlet to read for the company."
)

func aboutAgent(handle string) string { return madeForAgent + handle + "." }

// ours is whether an account in the identity project is one that the script or this module makes.
func (g google) ours(a serviceAccount) bool {
	name, _, _ := strings.Cut(a.Email, "@")
	switch {
	case name == "crewlet-provisioner", name == "crewlet-atlas":
		return true
	case name == "crewlet-reader":
		return a.About == readerAbout
	case strings.HasPrefix(name, "ca-"), strings.HasPrefix(name, "cg-"):
		return strings.HasPrefix(a.About, madeForAgent)
	}
	return false
}

// company looks whether the connection works, one part after the other: the sign-in, the
// identity project's APIs, what the provisioner may do there, whose accounts are in it, and
// which projects agents may use. It reads and changes nothing.
func company(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	var none module.CompanyAnswer
	g := googleOf(run, q.Question)
	on, err := g.services(ctx, g.identity)
	if err != nil {
		return none, g.reading(err, "the APIs that are on in "+g.identity)
	}
	if off := without(identityAPIs, on); len(off) > 0 {
		return none, &module.Refused{Said: "Crewlet signs in, and " + g.identity + " lacks what it needs: " + list(off) + ".", Remedy: scriptAgain, URL: "https://console.cloud.google.com/apis/library?project=" + g.identity}
	}
	var may struct {
		Permissions []string `json:"permissions"`
	}
	if err = g.post(ctx, projectsAPI+g.identity+":testIamPermissions", map[string]any{"permissions": provisionerMay}, &may); err != nil {
		return none, g.reading(err, "what it may do in "+g.identity)
	}
	if lacks := without(provisionerMay, may.Permissions); len(lacks) > 0 {
		return none, &module.Refused{Said: "Crewlet's provisioner may not do all that it needs in " + g.identity + ": it lacks " + some(lacks) + ".", Remedy: scriptAgain, URL: page("iam", g.identity)}
	}
	accounts, err := g.allAccounts(ctx)
	if err != nil {
		return none, g.reading(err, "the service accounts of "+g.identity)
	}
	all, err := g.projects(ctx)
	if err != nil {
		return none, g.reading(err, "the projects that agents may use")
	}

	out := module.CompanyAnswer{Facts: []module.Fact{
		{Label: "Acts as", Value: g.provisioner()},
		{Label: "Service accounts", Value: fmt.Sprintf("%d, and Google allows %d unless you asked for more", len(accounts), accountsAllowed)},
	}}
	var others []string
	for _, a := range accounts {
		if !g.ours(a) {
			others = append(others, a.Email)
		}
	}
	if len(others) > 0 {
		out.Found = append(out.Found, module.Found{Kind: module.GrantExcess, Title: "Other accounts in the identity project", URL: page("serviceaccounts", g.identity),
			Said: "Crewlet's provisioner can act as every account in " + g.identity + ", and not all are Crewlet's: " + some(others) + ".", Remedy: "Move what uses them to another project, and delete them here"})
	}
	var usable, unfit []string
	for _, p := range all {
		if len(p.lacks) == 0 {
			usable = append(usable, p.ID)
			continue
		}
		unfit = append(unfit, p.ID)
		var said, remedies []string
		for _, l := range p.lacks {
			said = append(said, l.said)
			if !slices.Contains(remedies, l.remedy) {
				remedies = append(remedies, l.remedy)
			}
		}
		out.Found = append(out.Found, module.Found{Kind: module.GrantShort, Title: p.ID + " isn't offered to agents", Said: strings.Join(said, "; ") + ".", Remedy: strings.Join(remedies, ". "), URL: page("iam", p.ID)})
	}
	for _, name := range without(q.Company.List("projects"), append(slices.Concat(usable, unfit), g.identity)) {
		out.Found = append(out.Found, module.Found{Kind: module.GrantShort, About: "projects", Title: name + " isn't prepared", URL: page("iam", name),
			Said: "Crewlet's provisioner has no rights on " + name + " yet.", Remedy: "Run the setup script as an Owner of that project"})
	}
	if len(usable) > 0 {
		out.Facts = append(out.Facts, module.Fact{Label: "Agents may use", Value: some(usable)})
	} else if len(out.Found) < maxFound {
		out.Found = append(out.Found, module.Found{Kind: module.GrantShort, About: "projects", Title: "No project for agents yet",
			Said: "No project is prepared, so no agent can be given one.", Remedy: "Name one under **Projects to prepare** and run the setup script again"})
	}
	if more := len(out.Found) - maxFound; more > 0 {
		out.Found = append(out.Found[:maxFound-1], module.Found{Kind: module.GrantShort, Title: "More projects aren't offered",
			Said: count(more+1, "more project") + " can't be offered to agents.", Remedy: "Settle those above first, then test again"})
	}
	return out, nil
}

// maxFound is the most that an answer may find.
const maxFound = 20

// signingIn is err as a person is told it, where Google does not let Crewlet in.
func (g google) signingIn(err error) error {
	f, ok := asFault(err)
	switch {
	case !ok || f.outcome != module.OutcomeRefused:
		return err
	case f.exchange:
		return &module.Refused{Said: "Google does not trust what Crewlet signs: " + f.told(), URL: page("workload-identity-pools", g.identity),
			Remedy: scriptAgain + ", so that the provider has this connection's key. The Provider is the last line that it prints"}
	}
	return &module.Refused{Said: "Google knows Crewlet, and does not let it act as " + g.provisioner() + ": " + f.told(), Remedy: scriptAgain, URL: page("serviceaccounts", g.identity)}
}

// reading is err as a person is told it, where something could not be read.
func (g google) reading(err error, what string) error {
	f, ok := asFault(err)
	if !ok || f.outcome == module.OutcomeRefused || unsettled(err) {
		return g.signingIn(err)
	}
	return &module.Refused{Said: "Crewlet signs in, and may not read " + what + ": " + f.told(), Remedy: scriptAgain, URL: page("iam", g.identity)}
}
