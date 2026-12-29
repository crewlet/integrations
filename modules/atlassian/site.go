package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// product is one of the two that an agent can be given.
type product struct {
	title string // as people call it
	word  string // the first word of its key at Atlassian, and what marks our tokens for it

	// grants is what it is called where an account is given it. FOR JIRA THAT IS
	// jira-software: Atlassian takes `jira` as well, says yes, and gives nothing.
	grants string

	// scopes are what a token for it may do. What the account may do in each place says its
	// role there.
	scopes []string

	// places is the setting that names them, and one what each is.
	places, one string

	me string // where the product says who asks

	opens func(site) ground
}

// ground is a product as far as an agent's access goes: places, and levels held in each.
type ground interface {
	// levels are those there are, least first.
	levels(ctx context.Context) ([]module.LevelOffer, error)

	// called is the name of a place. One that the product doesn't show is gone.
	called(ctx context.Context, place string) (string, error)

	// holders is who has which levels in a place, by the account's id. One that nobody can
	// choose stands there too.
	holders(ctx context.Context, place string) (map[string][]string, error)

	// give makes level the only one of these that the account has in the place. An empty one
	// takes all away.
	give(ctx context.Context, place, account string, has []string, level string) error

	// short is what the administrator's sign-in lacks for that, and empty for nothing.
	short(ctx context.Context) (string, error)
}

var catalog = map[string]product{
	"atlassian_jira": {
		title: "Jira", word: "jira", grants: "jira-software", places: "projects", one: "project", me: "/rest/api/3/myself",
		scopes: []string{"read:jira-work", "write:jira-work", "read:jira-user"},
		opens:  func(s site) ground { return jira{s.api} },
	},
	"atlassian_confluence": {
		title: "Confluence", word: "confluence", grants: "confluence", places: "spaces", one: "space", me: "/wiki/rest/api/user/current",
		scopes: []string{
			"read:page:confluence", "write:page:confluence", "read:comment:confluence", "write:comment:confluence",
			"read:space:confluence", "read:content-details:confluence", "search:confluence",
			// A token keeps for good what it was made with. So it has these before a tool needs them.
			"delete:page:confluence", "read:label:confluence", "write:label:confluence",
			"read:attachment:confluence", "write:attachment:confluence",
		},
		opens: func(s site) ground { return &confluence{api: s.api} },
	},
}

// site is the company's, for one product where a question is about one. Its requests are
// signed as the administrator.
type site struct {
	api
	product
	org   organization
	cloud string // its id at Atlassian
}

// addressOf is the site's address, without a slash at the end.
func addressOf(v module.Values) string { return strings.TrimRight(v.Text("site"), "/") }

// opened is the site for the product that the question is about.
func opened(ctx context.Context, run *module.Run, q module.Question) (*site, ground, error) {
	p := catalog[q.Product]
	s := &site{
		api:     api{http: run.HTTP("company"), name: p.title, root: addressOf(q.Base)},
		product: p, org: organizationOf(run, q.Base), cloud: q.Base.Text("cloud_id"),
	}
	if s.cloud == "" { // nobody has looked at the site itself yet
		all, err := s.org.workspaces(ctx)
		if err != nil {
			return nil, nil, s.org.refused(err)
		}
		if s.cloud, _, err = s.org.onSite(all, s.root); err != nil {
			return nil, nil, err
		}
	}
	return s, p.opens(*s), nil
}

// onSite is the id of the site at that address, and what it has. One that the organization
// doesn't have is a refusal.
func (o organization) onSite(all []workspace, address string) (cloud string, has []string, err error) {
	var others []string
	for _, w := range all {
		host := w.host()
		switch {
		case w.cloud() == "" || host == "":
		case host == hostOf(address):
			cloud = w.cloud()
			has = append(has, w.product())
		case !slices.Contains(others, host):
			others = append(others, host)
		}
	}
	if cloud != "" {
		return cloud, has, nil
	}
	no := &module.Refused{
		Said:   "The organization has no site at " + address + ".",
		Remedy: "Correct the site's address, or give the id and the key of the organization that it belongs to",
		URL:    o.console("products"),
	}
	if len(others) > 0 {
		slices.Sort(others)
		no.Said += " It has " + few(others) + "."
	}
	return "", nil, no
}

// company looks at the organization's key and at the administrator's sign-in.
func company(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	o, address := organizationOf(run, q.Company), addressOf(q.Company)
	all, err := o.workspaces(ctx)
	if err != nil {
		return module.CompanyAnswer{}, o.refused(err)
	}
	cloud, has, err := o.onSite(all, address)
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	// THE PROOF THAT THE KEY HAS NO SCOPES: the listing above takes one that has, and this
	// one refuses it whatever they are.
	if err := o.get(ctx, o.accountsPath()+"?limit=1", nil); err != nil {
		return module.CompanyAnswer{}, o.refused(err)
	}
	var names, me []string
	for _, word := range []string{"jira", "confluence"} {
		if p := catalog["atlassian_"+word]; slices.Contains(has, word) {
			names, me = append(names, p.title), append(me, p.me)
		}
	}
	if len(names) == 0 {
		return module.CompanyAnswer{}, &module.Refused{
			Said: "The site " + address + " has neither Jira nor Confluence.", Remedy: "Correct the site's address", URL: o.console("products"),
		}
	}
	var who struct {
		Name string `json:"displayName"`
	}
	at := api{http: run.HTTP("company"), name: names[0], root: address}
	if err := at.get(ctx, me[0], &who); err != nil {
		if no := denied(err); no != nil {
			return module.CompanyAnswer{}, notSignedIn(no)
		}
		return module.CompanyAnswer{}, err
	}
	answer := module.CompanyAnswer{Facts: []module.Fact{
		{Label: "Signed in as", Value: who.Name}, {Label: "On the site", Value: strings.Join(names, " and ")},
	}}
	if !q.Test {
		answer.Keep = map[string]string{"cloud_id": cloud}
	}
	return answer, nil
}

// notSignedIn is a site's no to the administrator's sign-in.
func notSignedIn(no *fault) *module.Refused {
	return &module.Refused{
		Said:   no.name + " refused the administrator's email address and API token" + no.reason(),
		Remedy: "Create an API token without scopes for that account, and paste it here",
		URL:    "https://id.atlassian.com/manage-profile/security/api-tokens",
	}
}

// productCheck looks at one product: that the site has it, that the administrator may give
// an agent access there, and that each place the company names is there.
func productCheck(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	p := catalog[q.Product]
	o := organizationOf(run, q.Base)
	all, err := o.workspaces(ctx)
	if err != nil {
		return module.CompanyAnswer{}, o.refused(err)
	}
	_, has, err := o.onSite(all, addressOf(q.Base))
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	if !slices.Contains(has, p.word) {
		return module.CompanyAnswer{}, &module.Refused{
			Said: "The site " + addressOf(q.Base) + " has no " + p.title + ".", Remedy: "Add " + p.title + " to the site, or remove this connection", URL: o.console("products"),
		}
	}
	s, at, err := opened(ctx, run, q.Question)
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	var answer module.CompanyAnswer
	lacks, err := at.short(ctx)
	if err != nil {
		if no := faultOf(err, module.OutcomeRefused); no != nil {
			return module.CompanyAnswer{}, notSignedIn(no)
		}
		return module.CompanyAnswer{}, err
	}
	if lacks != "" {
		answer.Found = append(answer.Found, module.Found{
			Kind: module.GrantShort, Title: "Not an administrator of " + p.title, Said: lacks,
			Remedy: "Use an administrator's email address and API token at the Atlassian connection, or make that person an administrator of " + p.title,
		})
	}
	names, missing, err := s.called(ctx, at, listed(q.Question))
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	answer.Facts = []module.Fact{{Label: strings.ToUpper(p.places[:1]) + p.places[1:], Value: few(names)}}
	if len(names) == 0 {
		answer.Facts = nil
	}
	if len(missing) > 0 {
		answer.Found = append(answer.Found, module.Found{
			Kind: module.CoveragePartial, Title: "Not every " + p.one + " is there", About: p.places,
			Said:   p.title + " shows no " + p.one + " with the key " + few(missing) + ".",
			Remedy: "Correct the key, take it off the list, or let the administrator see that " + p.one,
		})
	}
	return answer, nil
}

// called are the names of these places, and the keys of those that the product doesn't show.
func (s *site) called(ctx context.Context, at ground, places []string) (names, missing []string, err error) {
	found := make([]string, len(places))
	err = each(places, func(i int, place string) error {
		name, no := at.called(ctx, place)
		if hidden(no) {
			return nil
		}
		found[i] = name
		if no == nil && name == "" {
			found[i] = place
		}
		return no
	})
	for i, name := range found {
		if name == "" {
			missing = append(missing, places[i])
		} else {
			names = append(names, name)
		}
	}
	return names, missing, err
}

// hidden is whether a product says that there is no such place, or not for whoever asks.
func hidden(err error) bool {
	return faultOf(err, module.OutcomeGone, module.OutcomeForbidden) != nil
}

// listed are the places that the company names.
func listed(q module.Question) []string { return keys(q.Company.List(catalog[q.Product].places)) }

// keys are these in one order, each once. Atlassian writes them in capital letters and takes
// them as anybody does, BUT FOR A PERSON'S OWN SPACE: its key begins with ~, and in capitals it
// is no space's.
func keys(all ...[]string) []string {
	var out []string
	for _, some := range all {
		for _, key := range some {
			if key = strings.TrimSpace(key); !strings.HasPrefix(key, "~") {
				key = strings.ToUpper(key)
			}
			if key != "" {
				out = append(out, key)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// refused is err as what a person can do about it, where the product said no to the
// administrator. Anything else is err itself.
func (s *site) refused(err error) error {
	no := denied(err)
	switch {
	case no == nil:
		return err
	case no.name != s.name:
		return s.org.refused(err)
	case no.outcome == module.OutcomeRefused:
		return notSignedIn(no)
	}
	return &module.Refused{
		Said:   fmt.Sprintf("%s did not let Crewlet look after the agents' access%s", s.name, no.reason()),
		Remedy: "Let the administrator whose API token the Atlassian connection has administer " + s.name + " and its " + s.places,
	}
}
