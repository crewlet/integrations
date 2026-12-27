package main

import (
	"context"
	"net/http"
	"net/url"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	usersPermission = "User Access Manage"
	keysPermission  = "Service Account Write"

	integrationsFix = "Give the user behind the application key a role that may manage integrations, such as the Datadog Admin Role"
)

func permissionFix(needs string) string {
	return "Give the user behind the application key the permission " + needs + ", which the Datadog Admin Role holds"
}

// org is the organization that the two keys are of.
type org struct {
	Name string `json:"name"`
	ID   string `json:"public_id"`
}

// organization reads whose keys sign dd's requests. NO ROUTE OF THE NEWER API NAMES THE
// ORGANIZATION, so this one stays with the older.
func (dd api) organization(ctx context.Context) (org, error) {
	var body struct {
		Orgs []org `json:"orgs"`
	}
	if err := dd.get(ctx, "/api/v1/org", &body); err != nil {
		return org{}, err
	}
	if len(body.Orgs) == 0 {
		return org{}, &module.Refused{Said: "Datadog took both keys and named no organization.", Remedy: "Create both keys in the organization you want to connect"}
	}
	return body.Orgs[0], nil
}

// proven is the organization, once both keys are.
//
// WHICH KEY IS WRONG takes a second question: Datadog refuses the pair with the same
// words for either, and one route judges the API key alone.
func proven(ctx context.Context, run *module.Run, q module.Question) (org, error) {
	found, err := asCompany(run, q).organization(ctx)
	no := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden)
	if no == nil {
		return found, err
	}
	err = api{http: run.HTTP("api_key"), site: q.Company.Text("site")}.get(ctx, "/api/v1/validate", nil)
	if first := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden); first != nil {
		return org{}, &module.Refused{
			Said:   "Datadog refused the API key" + first.reason(),
			Remedy: "Check that it is the key of an organization in the region chosen here, or create a new one",
			URL:    page(q, "api-keys"),
		}
	}
	if err != nil {
		return org{}, err
	}
	return org{}, &module.Refused{
		Said:   "The API key is good, but Datadog refused the application key" + no.reason(),
		Remedy: "Check that it belongs to the same organization, or create a new one",
		URL:    page(q, "application-keys"),
	}
}

// company looks at the two keys. A person who tests them is told as well what they may
// not do yet, which a sync finds where it needs it.
func company(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	of, err := proven(ctx, run, q.Question)
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	answer := module.CompanyAnswer{Facts: []module.Fact{{Label: "Organization", Value: of.Name}, {Label: "Region", Value: q.Company.Text("site")}}}
	if !q.Test {
		return answer, nil
	}
	dd := asCompany(run, q.Question)
	needed := []struct{ what, fix, path string }{
		{"the users", permissionFix(usersPermission), "/api/v2/users?page[size]=1"},
		{"the roles", permissionFix(usersPermission), "/api/v2/roles?page[size]=1"},
		{"the webhooks", integrationsFix, hookPath(q.Company.Text("webhook_name"))},
	}
	paths := make([]string, 0, len(needed)+len(listings))
	for _, n := range needed {
		paths = append(paths, n.path)
	}
	for _, l := range listings {
		paths = append(paths, l.one)
	}
	said := dd.tried(ctx, paths)
	for i, n := range needed {
		// A webhook that is not there yet is one that could be read.
		if err := said[i]; err != nil && !gone(err) {
			if no := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden); no != nil {
				return module.CompanyAnswer{}, &module.Refused{
					Said:   "Both keys are good, but they may not read " + n.what + no.reason(),
					Remedy: n.fix,
					URL:    page(q.Question, "users"),
				}
			}
			return module.CompanyAnswer{}, err
		}
	}
	for i, l := range listings {
		// ANYTHING BUT A PLAIN NO IS LEFT: the atlas says it when it reads.
		if faultOf(said[len(needed)+i], module.OutcomeForbidden) != nil {
			answer.Found = append(answer.Found, module.Found{
				Kind: module.CoveragePartial, Title: "Atlas without " + l.name,
				Said:   "The atlas can't show the organization's " + l.name + ".",
				Remedy: "Give the user behind the application key a role with the permission " + l.needs,
				URL:    page(q.Question, "roles"), About: "app_key",
			})
		}
	}
	return answer, nil
}

// tried asks for each path, side by side, and is what came of each. Nothing of the
// answers is kept.
func (dd api) tried(ctx context.Context, paths []string) []error {
	said := make([]error, len(paths))
	var all sync.WaitGroup
	for i, path := range paths {
		all.Go(func() { said[i] = dd.call(ctx, http.MethodGet, path, nil, nil) })
	}
	all.Wait()
	return said
}

// hookPath is the one webhook of that name. DATADOG LISTS NONE: a webhook is only ever
// found by its name.
func hookPath(name string) string { return hooksPath + "/" + url.PathEscape(name) }

const hooksPath = "/api/v1/integration/webhooks/configuration/webhooks"
