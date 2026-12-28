package searchconsole

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// owners is how an agent reads who owns a property once that has changed.
var owners = map[string]string{"owners": "owners[]"}

// planned is the plan of a call in one of the agent's properties.
func planned(ctx context.Context, q module.PlanQuestion, call *growth.Call, site string, err error) (module.PlanAnswer, error) {
	if err != nil {
		return module.PlanAnswer{}, err
	}
	act := growth.Act{Call: call, To: says(call, site), About: site, Account: module.PlanAccount{ID: site, Name: site}, Target: site}
	if strings.HasPrefix(call.Op.ID, "siteVerification.") && call.Op.Method != http.MethodDelete {
		act.Answer = owners
	}
	if call.Op.Why != "" {
		act.Notes = append(act.Notes, call.Op.Why)
	}
	return catalog.Plan(ctx, q.Tool, act)
}

// says is what a call does, as the middle of the question that an administrator reads.
func says(call *growth.Call, site string) string {
	switch call.Op.ID {
	case "webmasters.sitemaps.submit":
		return "submit the sitemap " + call.Path["feedpath"] + " for " + site
	case "webmasters.sitemaps.delete":
		return "take the sitemap " + call.Path["feedpath"] + " off the report of " + site
	case "webmasters.sites.add":
		return "add " + site + " to its own properties"
	case "webmasters.sites.delete":
		return "remove " + site + " from its own properties, and its access with it"
	case "siteVerification.webResource.insert":
		return "become an owner of " + site
	case "siteVerification.webResource.delete":
		return "stop being an owner of " + site
	case "indexing.urlNotifications.publish":
		page, _ := call.Field("url").(string)
		if kind, _ := call.Field("type").(string); kind == "URL_DELETED" {
			return "tell Google that " + page + " is gone"
		}
		return "tell Google that " + page + " is new or has changed"
	}
	return "change who owns " + site
}

// submit gives Google a sitemap.
func submit(ctx context.Context, _ *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Site    string `json:"site"`
		Sitemap string `json:"sitemap"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	call, err := catalog.New("webmasters.sitemaps.submit", map[string]string{"siteUrl": a.Site, "feedpath": a.Sitemap}, nil, nil)
	call, site, err := made(q.Agent.Scope, call, err)
	return planned(ctx, q, call, site, err)
}

// notify tells Google about a page with a job posting or a live stream.
func notify(ctx context.Context, _ *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		URL  string `json:"url"`
		Gone bool   `json:"gone"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	kind := "URL_UPDATED"
	if a.Gone {
		kind = "URL_DELETED"
	}
	call, err := catalog.New("indexing.urlNotifications.publish", nil, nil, map[string]any{"url": a.URL, "type": kind})
	call, site, err := made(q.Agent.Scope, call, err)
	return planned(ctx, q, call, site, err)
}

// verify makes the agent's account an owner of a property, whose token is in its place.
func verify(ctx context.Context, _ *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Site   string `json:"site"`
		Method string `json:"method"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	call, site, err := verifying("siteVerification.webResource.insert", a.Site, a.Method, q.Agent.Scope)
	return planned(ctx, q, call, site, err)
}

// updateOwners adds owners to a property and takes others off. Google takes the whole list, so
// it is made from the one that is there now.
func updateOwners(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	var a struct {
		Site   string   `json:"site"`
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return none, err
	}
	if len(a.Add)+len(a.Remove) == 0 {
		return none, growth.Refuse("Give in add or in remove whose email it is about.")
	}
	for _, email := range slices.Concat(a.Add, a.Remove) {
		if name, host, is := strings.Cut(email, "@"); !is || name == "" || host == "" || strings.ContainsAny(email, " ,;") {
			return none, growth.Refuse("%q is no email.", growth.Line(email, 80))
		}
	}
	_, _, id := resource(a.Site)
	call, err := catalog.New("siteVerification.webResource.update", map[string]string{"id": id}, nil, nil)
	call, site, err := made(q.Agent.Scope, call, err)
	if err != nil {
		return none, err
	}
	if err = before(ctx, run, call); err != nil {
		return none, err
	}
	is := func(email string) func(string) bool {
		return func(other string) bool { return strings.EqualFold(email, other) }
	}
	was, _ := growth.Lookup(call.Was, "owners").([]any)
	var list []string
	for _, v := range was {
		if email, text := v.(string); text {
			list = append(list, email)
		}
	}
	for _, email := range a.Remove {
		i := slices.IndexFunc(list, is(email))
		if i < 0 {
			return none, growth.Refuse("%s is no owner of %s.", email, site)
		}
		list = slices.Delete(list, i, i+1)
	}
	for _, email := range a.Add {
		if !slices.ContainsFunc(list, is(email)) {
			list = append(list, email)
		}
	}
	call.Body = map[string]any{"site": growth.Lookup(call.Was, "site"), "owners": list}
	return planned(ctx, q, call, site, itself(q, call))
}

// change makes any other change of the tool's kind.
func change(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a growth.Asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	call, site, err := asked(a, q.Tool, q.Agent.Level, q.Agent.Scope)
	if err != nil {
		return module.PlanAnswer{}, err
	}
	if len(call.Body) > 0 && call.Path["id"] != "" {
		if err = before(ctx, run, call); err != nil {
			return module.PlanAnswer{}, err
		}
		err = itself(q, call)
	}
	return planned(ctx, q, call, site, err)
}

// before reads what a call changes, as that is now.
func before(ctx context.Context, run *module.Run, call *growth.Call) error {
	if err := growth.Do(ctx, run.HTTP(call.Op.As), http.MethodGet, call.Resource(), nil, &call.Was); err != nil {
		return growth.Told(err, catalog.At)
	}
	return nil
}

// itself refuses a list of owners that leaves the agent's own account out: that is a call of its
// own, whose question says it.
func itself(q module.PlanQuestion, call *growth.Call) error {
	self := growth.Email(q.Question, q.Agent.Agent)
	has := func(of map[string]any) bool {
		return strings.Contains(strings.ToLower(fmt.Sprint(growth.Lookup(of, "owners"))), self)
	}
	if growth.Lookup(call.Body, "owners") != nil && has(call.Was) && !has(call.Body) {
		return growth.Refuse("This takes your own account off the owners. Call administer with siteVerification.webResource.delete for that.")
	}
	return nil
}
