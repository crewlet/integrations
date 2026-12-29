package main

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// needed is what the company's key has to hold in the Organization, and standIn what holds
// one of these as well.
var (
	needed  = []string{"IAMApplicationManager", "IAMPolicyManager", "ProjectReadOnly"}
	standIn = map[string][]string{
		"IAMApplicationManager": {"IAMManager"},
		"IAMPolicyManager":      {"IAMManager"},
		"ProjectReadOnly":       {"IAMManager", "ProjectManager", "OrganizationManager"},
	}
)

// forAtlas is what the key can hold for the atlas, and what that shows there.
var forAtlas = []struct{ set, shows string }{
	{"InstancesReadOnly", "servers"},
	{"KubernetesReadOnly", "Kubernetes clusters"},
	{"LoadBalancersReadOnly", "Load Balancers"},
	{"RelationalDatabasesReadOnly", "databases"},
	{"RedisReadOnly", "Redis clusters"},
	{bucketsRead, "Object Storage buckets"},
	{"DomainsDNSReadOnly", "DNS zones"},
	{"ContainersReadOnly", "Serverless Containers"},
	{"FunctionsReadOnly", "Serverless Functions"},
}

// company looks at the key that makes the agents' own: whose it is, that it holds what it
// needs, that a level can be given, and what else it could show.
func company(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	a := apiOf(run, q.Question)
	key, app, err := a.own(ctx, q.Company.Text("access_key"))
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	rules, err := a.held(ctx, app.ID)
	if err != nil {
		return module.CompanyAnswer{}, reading(err, "its own policies", "IAMPolicyManager")
	}
	if missing := missing(rules); len(missing) > 0 {
		return module.CompanyAnswer{}, &module.Refused{Said: "The application " + app.Name + " does not hold " + and(missing) + ", or holds " + them(len(missing)) + " under a condition on the resource.",
			Remedy: "Give it " + them(len(missing)) + " in a rule whose scope is the Organization, with no such condition: an API key says of no application that it is its own", URL: policiesPage}
	}
	has, err := a.look(ctx)
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	projects, err := a.projects(ctx)
	if err != nil {
		return module.CompanyAnswer{}, reading(err, "the Organization's projects", "ProjectReadOnly")
	}
	out := module.CompanyAnswer{Ends: key.Ends, Facts: []module.Fact{{Label: "Application", Value: app.Name}, {Label: "Projects", Value: strconv.Itoa(len(projects))}}}
	closed := has.closed()
	for i, l := range levels {
		why := closed[l.value]
		switch {
		case why == nil:
			continue
		case i == 0:
			return module.CompanyAnswer{}, &module.Refused{Said: "No agent can be given a level yet. " + why.Why, Remedy: why.Fix, URL: why.URL}
		}
		out.Found = append(out.Found, module.Found{Kind: module.LevelUnavailable, Title: "The level " + l.label + " can't be given",
			Said: why.Why, Remedy: why.Fix, URL: why.URL})
		break // each level after it lacks the same
	}
	if more := beyond(rules); len(more) > 0 {
		out.Found = append(out.Found, module.Found{Kind: module.GrantExcess, Title: "The key holds more than it needs",
			Said: "Its application holds " + some(more) + " as well, which this module has no use for.", Remedy: "Take " + them(len(more)) + " out of its policies", URL: policiesPage})
	}
	strangers, err := a.strangers(ctx, app.ID)
	if err != nil {
		return module.CompanyAnswer{}, reading(err, "the agents' applications", "IAMApplicationManager", "IAMPolicyManager")
	}
	if len(strangers) > 0 {
		out.Found = append(out.Found, module.Found{Kind: module.GrantExcess, Title: "Agents hold what Crewlet did not give",
			Said:   "On the agents' applications there is " + some(strangers) + ", which somebody made at Scaleway. So these agents may do more than their level says.",
			Remedy: "Delete what they should not have. Crewlet deletes none of it while the agent is on", URL: applicationsPage})
	}
	if names, shows := seeMore(rules); len(names) > 0 {
		out.Found = append(out.Found, module.Found{Kind: module.CoveragePartial, Title: "See more in the atlas",
			Said:   "The key can show " + and(shows) + " as well. Everything else works without that.",
			Remedy: "Give its application " + and(names) + " on all current and future projects, or leave it as it is", URL: policiesPage})
	}
	return out, nil
}

// own is the company's key and the application that it belongs to.
func (a api) own(ctx context.Context, access string) (apiKey, application, error) {
	var key apiKey
	err := a.do(ctx, http.MethodGet, iam+"/api-keys/"+url.PathEscape(access), nil, nil, &key)
	switch {
	case came(err, module.OutcomeRefused):
		return key, application{}, &module.Refused{Said: "Scaleway does not accept this secret key.",
			Remedy: "Look whether it is the other half of the access key and has not ended, or generate a new key", URL: keysPage}
	case came(err, module.OutcomeGone):
		return key, application{}, &module.Refused{Said: "Scaleway has no API key with this access key.", Remedy: "Paste both halves of one key", URL: keysPage}
	case err != nil:
		return key, application{}, reading(err, "its own details", "IAMApplicationManager")
	case key.Application == "":
		// A user's holds all that the user may do, and ends when they leave.
		return key, application{}, &module.Refused{Said: "This API key is a user's.", Remedy: "Generate one for an application of its own, as the steps say", URL: keysPage}
	}
	app, there, err := a.application(ctx, key.Application)
	switch {
	case err != nil:
		return key, app, reading(err, "the application it belongs to", "IAMApplicationManager")
	case !there || app.Organization != a.org:
		return key, app, &module.Refused{Said: "This API key belongs to another Organization.", Remedy: "Correct the Organization ID, or generate a key in that Organization", URL: organizationPage}
	}
	return key, app, nil
}

// held are the rules of every policy of an application.
func (a api) held(ctx context.Context, application string) ([]rule, error) {
	policies, err := a.policies(ctx, application)
	if err != nil {
		return nil, err
	}
	var all []rule
	for _, p := range policies {
		of, err := a.rules(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		all = append(all, of...)
	}
	return all, nil
}

// missing is what the key needs and does not hold in the whole Organization. ONE UNDER A
// CONDITION ON THE RESOURCE counts as missing: no key has what such a condition could look at,
// so that Scaleway refuses the agents' keys with it. One on the request, such as an address,
// is a good idea.
func missing(rules []rule) []string {
	return slices.DeleteFunc(slices.Clone(needed), func(need string) bool {
		return slices.ContainsFunc(rules, func(r rule) bool {
			return r.Organization != "" && !strings.Contains(r.Condition, "resource.") &&
				slices.ContainsFunc(append([]string{need}, standIn[need]...), func(s string) bool { return slices.Contains(r.Sets, s) })
		})
	})
}

func everySet(rules []rule) []string {
	var all []string
	for _, r := range rules {
		all = append(all, r.Sets...)
	}
	return tidy(all)
}

// beyond is what the key holds and this module never uses.
func beyond(rules []rule) []string {
	return slices.DeleteFunc(everySet(rules), func(s string) bool { return slices.Contains(needed, s) || shown(s) != "" })
}

// shown is what a set shows in the atlas.
func shown(set string) string {
	for _, p := range forAtlas {
		if p.set == set {
			return p.shows
		}
	}
	return ""
}

// seeMore is what the key could be given for the atlas, and what that would show.
func seeMore(rules []rule) (names, shows []string) {
	has := everySet(rules)
	for _, p := range forAtlas {
		if !slices.Contains(has, p.set) {
			names, shows = append(names, p.set), append(shows, p.shows)
		}
	}
	return names, shows
}

// strangers are the policies and keys on the agents' applications that this program did not
// make. An application is known for an agent's by what this program writes beside it, which a
// second company in this Organization writes too: its own are none of this module's either.
func (a api) strangers(ctx context.Context, own string) ([]string, error) {
	apps, err := a.applications(ctx)
	if err != nil {
		return nil, err
	}
	agents := map[string]string{} // the name that each application was made under
	for _, app := range apps {
		if handle, is := strings.CutPrefix(app.Description, describes); is && app.ID != own {
			handle, _, _ = strings.Cut(handle, ".")
			agents[app.ID] = nameOf(handle)
		}
	}
	if len(agents) == 0 {
		return nil, nil
	}
	policies, err := a.policies(ctx, "")
	if err != nil {
		return nil, err
	}
	keys, err := a.keys(ctx, "")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range policies {
		if agent, is := agents[p.Application]; is && p.Name != agent {
			out = append(out, "the policy "+p.Name+" on "+agent)
		}
	}
	for _, k := range keys {
		if agent, is := agents[k.Application]; is && !strings.HasPrefix(k.Description, mark) {
			out = append(out, "the key "+k.Access+" on "+agent)
		}
	}
	slices.Sort(out)
	return out, nil
}
