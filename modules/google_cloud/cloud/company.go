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

// shell is where the script is run. A BUTTON STANDS BESIDE WHAT TO DO, and opens the page that is
// given with it. So where the script is what helps, that page is this one, and no other that shows
// what is wrong.
const shell = "https://shell.cloud.google.com/"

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
		return none, &module.Refused{Said: "Crewlet signs in, and " + g.identity + " lacks what it needs: " + list(off) + ".", Remedy: scriptAgain + ". It turns on what is off, which can take Google some minutes", URL: shell}
	}
	var may struct {
		Permissions []string `json:"permissions"`
	}
	if err = g.post(ctx, projectsAPI+g.identity+":testIamPermissions", map[string]any{"permissions": provisionerMay}, &may); err != nil {
		return none, g.reading(err, "what it may do in "+g.identity)
	}
	if lacks := without(provisionerMay, may.Permissions); len(lacks) > 0 {
		return none, &module.Refused{Said: "Crewlet's provisioner may not do all that it needs in " + g.identity + ": it lacks " + some(lacks) + ".", Remedy: scriptAgain, URL: shell}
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
		at := page("iam", p.ID)
		if slices.Equal(remedies, []string{runAgain}) {
			at = shell
		}
		out.Found = append(out.Found, module.Found{Kind: module.GrantShort, Title: p.ID + " isn't offered to agents", Said: strings.Join(said, "; ") + ".", Remedy: strings.Join(remedies, ". "), URL: at})
	}
	for _, name := range without(q.Company.List("projects"), append(slices.Concat(usable, unfit), g.identity)) {
		out.Found = append(out.Found, module.Found{Kind: module.GrantShort, About: "projects", Title: name + " isn't prepared", URL: shell,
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
	if !ok || f.outcome != module.OutcomeRefused {
		return err
	}
	if f.exchange {
		return g.untrusted(f)
	}
	if no := g.unfit(f); no != nil {
		return no
	}
	no := &module.Refused{URL: page("serviceaccounts", g.identity)}
	switch {
	case slices.Contains(f.reasons, accountOff):
		no.Said = "The account " + g.provisioner() + " is turned off or deleted."
		no.Remedy = "Turn it on among the identity project's service accounts. If it isn't there, run the setup script again, which makes it"
	case f.code == "NOT_FOUND":
		no.Said = "Google has no account " + g.provisioner() + "."
		no.Remedy, no.URL = scriptAgain+". It makes the account again", shell
	default:
		no.Said = "Google knows Crewlet, and does not let it act as " + g.provisioner() + ": " + f.told()
		no.Remedy, no.URL = scriptAgain+". If you ran it only now, wait some minutes and test again", shell
	}
	return no
}

// untrusted is Google's no to what the engine signs. The word for it is one of OAuth's (RFC 6749,
// 5.2, and RFC 8693, 2.2.2). NOTHING HANGS ON THE SENTENCE BESIDE IT but for a provider that trusts
// another issuer, whose sentence Google documents.
func (g google) untrusted(f *fault) *module.Refused {
	no := &module.Refused{URL: page("workload-identity-pools", g.identity)}
	switch {
	case f.code == "invalid_target":
		no.Said = "Google has no provider with this name, or it is turned off or deleted."
		no.Remedy = "Under Provider, paste the whole last line that the setup script prints. If it is there already, turn the provider and its pool on at Google, or restore them. " +
			"Right after the script's first run, wait some minutes and test again"
	case strings.Contains(f.said, "issuer") && strings.Contains(f.said, "does not match the expected"):
		no.Said = "This provider was made for another identity project than " + g.identity + ": " + f.told()
		no.Remedy = "Type the Identity project ID that the setup script had when it printed this provider, or copy the script again, run it and paste its last line"
	default:
		no.Said = "Google does not trust what Crewlet signs."
		if f.said != "" {
			no.Said = "Google does not trust what Crewlet signs: " + f.told()
		}
		no.Remedy, no.URL = scriptAgain+", so that the provider has this connection's key. Then paste its last line under Provider again", shell
	}
	return no
}

// unfit is what is wrong with the identity project itself, whatever was asked of Google, and nil
// where Google's no is about something else.
func (g google) unfit(f *fault) *module.Refused {
	switch {
	case f.off != "":
		return &module.Refused{Said: f.off + " is off in " + g.identity + ", and Crewlet can't work without it.",
			Remedy: scriptAgain + ". It turns the API on, which can take Google some minutes", URL: shell}
	case slices.Contains(f.reasons, noProject):
		return &module.Refused{Said: "Google has no project " + g.identity + ", or somebody deleted it.",
			Remedy: "Look whether the Identity project ID is right. Restore a project that was deleted, or type another ID and run the setup script again", URL: "https://console.cloud.google.com/cloud-resource-manager"}
	}
	return nil
}

// reading is err as a person is told it, where something could not be read.
func (g google) reading(err error, what string) error {
	f, ok := asFault(err)
	if !ok || f.outcome == module.OutcomeRefused || unsettled(err) {
		return g.signingIn(err)
	}
	if no := g.unfit(f); no != nil {
		return no
	}
	return &module.Refused{Said: "Crewlet signs in, and may not read " + what + ": " + f.told(), Remedy: scriptAgain, URL: shell}
}
