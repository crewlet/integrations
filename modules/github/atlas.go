package main

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// The atlas is told of the organization's repositories, of the workflows of each, and of
// the environments that each deploys to. The company has no account of its own at GitHub,
// so all of it is read as the agents' apps.
//
// ONE REQUEST AFTER ANOTHER, as GitHub asks of its API's users: who makes more than some
// 900 in a minute is turned away for a while, whatever is left of the hour's allowance.
var parts = map[string]module.AtlasPart{
	"repositories": theRepositories,
	"workflows":    eachRepository(readsActions, workflows),
	"deployments":  eachRepository(readsDeployments, deployments),
}

// app is one agent's, with what it covers.
type app struct {
	api
	installation
	covers map[string]covered // by the path in small letters
}

// reads is whether the app may look at what this permission is about.
func (a *app) reads(permission string) bool { return a.Permissions[permission].Has(module.Read) }

// organization is what the agents' apps show of the company's.
type organization struct {
	apps []*app // in the company's order of the agents
	host string // where its repositories are, as a key of the atlas's has it

	// closed is whether an agent has an app that nothing could be read as, so what that one
	// alone covers is not known.
	closed bool
}

// theOrganization opens the apps of all the agents.
func theOrganization(ctx context.Context, run *module.Run, q module.AtlasQuestion) (*organization, error) {
	web, err := url.Parse(q.Company.Text("url"))
	if err != nil {
		return nil, err
	}
	o := &organization{host: web.Hostname() + strings.TrimSuffix(web.EscapedPath(), "/")}
	for _, agent := range q.Agents {
		a, err := open(ctx, run.For(agent.Handle), q.Question, agent)
		if err != nil {
			return nil, fmt.Errorf("the app of %s: %w", agent.Handle, err)
		}
		if a == nil {
			o.closed = true
			continue
		}
		all, err := a.covered(ctx)
		if hidden(err) {
			o.closed = true
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("the repositories of %s: %w", agent.Handle, err)
		}
		a.covers = map[string]covered{}
		for _, r := range all {
			a.covers[strings.ToLower(r.Path)] = r
		}
		o.apps = append(o.apps, a)
	}
	return o, nil
}

// open is an agent's app, and nil where nothing of the organization can be read as it: it
// is gone or suspended, its key is another's, or it is installed somewhere else.
func open(ctx context.Context, run *module.Run, q module.Question, agent module.Agent) (*app, error) {
	a := &app{api: apiOf(run, q, "agent")}
	err := apiOf(run, q, "app").get(ctx, "/app/installations/"+url.PathEscape(agent.Settings.Text("installation_id")), nil, &a.installation)
	if hidden(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if a.SuspendedAt != "" || !strings.EqualFold(a.Account.Login, q.Company.Text("org")) {
		return nil, nil
	}
	return a, nil
}

// hidden is whether GitHub keeps something from an app: it says no, or that there is no
// such thing, which it says of what an app may not see as well.
func hidden(err error) bool {
	return came(err, module.OutcomeRefused, module.OutcomeForbidden, module.OutcomeGone)
}

// all are the repositories that any app covers, in the order of their paths, each as the
// first agent's app has it.
func (o *organization) all() []covered {
	found := map[string]covered{}
	for _, a := range slices.Backward(o.apps) {
		maps.Copy(found, a.covers)
	}
	out := make([]covered, 0, len(found))
	for _, path := range slices.Sorted(maps.Keys(found)) {
		out = append(out, found[path])
	}
	return out
}

// entry is a repository's: the address that people know it by, without its scheme.
func (o *organization) entry(r covered) module.Target {
	return module.Target{Kind: "repository", Key: o.host + "/" + r.Path}
}

// theCompany is the entry of the organization, whose key the engine makes of the settings.
var theCompany = module.Target{Kind: "vendor_account"}

func (r covered) at() string { return "repositories[" + r.Path + "]" }

func theRepositories(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	o, err := theOrganization(ctx, run, q)
	if err != nil {
		return module.AtlasAnswer{}, err
	}
	answer := module.AtlasAnswer{More: o.closed}
	for _, r := range o.all() {
		status, seen := "active", r.Visibility
		if r.Archived {
			status = "archived"
		}
		if seen == "" && r.Private { // as a server says it that has no such word yet
			seen = "private"
		}
		of := o.entry(r)
		answer.Entries = append(answer.Entries, module.Entry{
			At: r.at(), Kind: of.Kind, Key: of.Key,
			Says:    says(map[string]string{"default_branch": r.Branch, "status": status, "visibility": seen}),
			Relates: []module.Relation{{As: "belongs_to", To: theCompany}},
		})
	}
	return answer, nil
}

// says are the facts that have a value.
func says(facts map[string]string) map[string]string {
	maps.DeleteFunc(facts, func(_, value string) bool { return value == "" })
	return facts
}

// pipelines reads one sort of a repository's pipelines, as one app. of is its entry.
type pipelines func(ctx context.Context, a *app, r covered, of module.Target) ([]module.Entry, error)

// eachRepository is a part that takes this permission, read of one repository after another.
//
// A REPOSITORY WHOSE PIPELINES NO APP MAY SEE is told as unread, so the atlas keeps what it
// has of them. One whose pipelines were read is named, so that those which are gone leave.
// What is archived runs nothing: it is named and not read.
func eachRepository(p permission, read pipelines) module.AtlasPart {
	return func(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
		o, err := theOrganization(ctx, run, q)
		if err != nil {
			return module.AtlasAnswer{}, err
		}
		answer := module.AtlasAnswer{More: o.closed}
		for _, r := range o.all() {
			of, found, seen := o.entry(r), []module.Entry(nil), true
			if !r.Archived {
				if found, seen, err = o.see(ctx, r, p, read); err != nil {
					return module.AtlasAnswer{}, fmt.Errorf("the %s of %s: %w", q.Part, r.Path, err)
				}
			}
			if !seen {
				answer.Unread = append(answer.Unread, of)
				continue
			}
			answer.Entries = append(append(answer.Entries, module.Entry{At: r.at(), Kind: of.Kind, Key: of.Key, Named: true}), found...)
		}
		return answer, nil
	}
}

// see reads r as the first app that shows it. seen is false where none does: none that
// covers it holds the permission, or GitHub refused each one that does. An agent's token
// can carry less than its app was given.
func (o *organization) see(ctx context.Context, r covered, p permission, read pipelines) (found []module.Entry, seen bool, err error) {
	for _, a := range o.apps {
		if _, covers := a.covers[strings.ToLower(r.Path)]; !covers || !a.reads(p.name) {
			continue
		}
		if found, err = read(ctx, a, r, o.entry(r)); !hidden(err) {
			return found, true, err
		}
	}
	return nil, false, nil
}

// pipeline is the entry of what builds or deploys r.
func pipeline(at string, of module.Target, sort, name string, facts map[string]string) module.Entry {
	return module.Entry{
		At: at, Kind: "pipeline", Key: of.Key + "#" + sort + ":" + module.KeySegment(name), Says: says(facts),
		Relates: []module.Relation{{As: "built_from", To: of}, {As: "belongs_to", To: theCompany}},
	}
}

// workflow is one that GitHub runs for a repository.
type workflow struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Path  string `json:"path"`
	State string `json:"state"`
}

// file is the workflow's own, and empty where the repository does not declare it: GitHub
// lists what it runs for features of its own among them, such as Dependabot's.
func (w workflow) file() string {
	file, declared := strings.CutPrefix(w.Path, ".github/workflows/")
	if !declared || w.State == "deleted" {
		return ""
	}
	return file
}

// stands is the workflow's state in the atlas's words. It can be switched off in several
// ways, by hand or for want of activity.
func (w workflow) stands() string {
	switch {
	case w.State == "active":
		return "active"
	case strings.HasPrefix(w.State, "disabled_"):
		return "disabled"
	}
	return ""
}

// results are the conclusions of a run in the atlas's words. One that says nothing of the
// code is none of them, such as one that waits for a person.
var results = map[string]string{
	"success": "passed", "neutral": "passed", "failure": "failed", "timed_out": "errored",
	"startup_failure": "errored", "cancelled": "cancelled", "skipped": "skipped",
}

// workflows are those the repository declares, each with how its newest finished run on the
// default branch went.
func workflows(ctx context.Context, a *app, r covered, of module.Target) ([]module.Entry, error) {
	at := "/repos/" + refPath(r.Path) + "/actions"
	all, err := list(ctx, a.api, at+"/workflows", nil, workflowPages, func(p struct {
		Workflows []workflow `json:"workflows"`
	}) []workflow {
		return p.Workflows
	})
	all = slices.DeleteFunc(all, func(w workflow) bool { return w.file() == "" })
	if err != nil || len(all) == 0 {
		return nil, err
	}
	last := map[int64]string{}
	if r.Branch != "" {
		// THE NEWEST HUNDRED, AND NO MORE: a workflow without a run among them has not run
		// lately, and has no result here. What ran for a pull request is that one's result.
		var runs struct {
			Runs []struct {
				Workflow   int64  `json:"workflow_id"`
				Conclusion string `json:"conclusion"`
			} `json:"workflow_runs"`
		}
		if err := a.get(ctx, at+"/runs", page(url.Values{"branch": {r.Branch}, "status": {"completed"}, "exclude_pull_requests": {"true"}}, 1), &runs); err != nil {
			return nil, err
		}
		for _, run := range slices.Backward(runs.Runs) {
			last[run.Workflow] = run.Conclusion
		}
	}
	slices.SortFunc(all, func(a, b workflow) int { return cmp.Compare(a.Path, b.Path) })
	var out []module.Entry
	for _, w := range all {
		out = append(out, pipeline(r.at()+".workflows["+strconv.FormatInt(w.ID, 10)+"]", of, "workflow", w.file(),
			map[string]string{"name": w.Name, "pipeline_state": w.stands(), "last_result": results[last[w.ID]]}))
	}
	return out, nil
}

// How much is read of one repository: more workflows than anybody has, and the deployments
// that tell which environments there are, newest first.
const (
	workflowPages   = 10
	deploymentPages = 3

	// maxEnvironments are the environments that were deployed to last. Each costs a request
	// for how that went, and a repository can have one for each of its customers.
	maxEnvironments = 20
)

// deployment is one to an environment.
type deployment struct {
	ID          int64  `json:"id"`
	Environment string `json:"environment"`
	Transient   bool   `json:"transient_environment"`
}

// environments are the names that say what an environment is for, in the atlas's words.
var environments = map[string]string{
	"prod": "production", "production": "production", "staging": "staging",
	"dev": "development", "development": "development", "test": "test",
}

// states are those of a deployment in the atlas's words. An `inactive` one was replaced or
// taken down, which says nothing of how it went.
var states = map[string]string{
	"success": "passed", "failure": "failed", "error": "errored", "in_progress": "running",
	"queued": "queued", "pending": "queued", "waiting": "queued",
}

// deployments are the lasting environments that the repository deploys to, each with how
// that went last, and the address that it put the code behind. A transient one, such as a
// preview, is gone by design.
func deployments(ctx context.Context, a *app, r covered, of module.Target) ([]module.Entry, error) {
	at := "/repos/" + refPath(r.Path) + "/deployments"
	var latest []deployment
	for number := 1; number <= deploymentPages; number++ {
		var got []deployment
		if err := a.get(ctx, at, page(nil, number), &got); err != nil {
			return nil, err
		}
		for _, d := range got {
			if !d.Transient && d.Environment != "" && !slices.ContainsFunc(latest, func(l deployment) bool { return l.Environment == d.Environment }) {
				latest = append(latest, d)
			}
		}
		if len(got) < aPage {
			break
		}
	}
	var out []module.Entry
	for _, d := range latest[:min(len(latest), maxEnvironments)] {
		var last []struct {
			State string `json:"state"`
			URL   string `json:"environment_url"`
		}
		if err := a.get(ctx, fmt.Sprintf("%s/%d/statuses", at, d.ID), url.Values{"per_page": {"1"}}, &last); err != nil {
			return nil, err
		}
		state, served := "", ""
		if len(last) > 0 {
			state, served = last[0].State, last[0].URL
		}
		where := r.at() + ".deployments[" + strconv.FormatInt(d.ID, 10) + "]"
		by := pipeline(where, of, "environment", d.Environment, map[string]string{
			"name": d.Environment, "environment": environments[strings.ToLower(strings.TrimSpace(d.Environment))], "last_result": states[state],
		})
		out = append(append(out, by), behind(where+".environment_url", served, module.Target{Kind: by.Kind, Key: by.Key})...)
	}
	return out, nil
}

// behind are the address that a pipeline deploys to, and its host's name. Neither lives at
// GitHub, so both are only named.
//
// WITHOUT USER, QUERY AND FRAGMENT, where a copy of an address carries a credential.
func behind(where, address string, by module.Target) []module.Entry {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" {
		return nil
	}
	named := func(kind, key string) module.Entry {
		return module.Entry{At: where, Kind: kind, Key: key, Named: true, Relates: []module.Relation{{As: "deployed_by", To: by}}}
	}
	out := []module.Entry{named("endpoint", (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}).String())}
	if _, err := netip.ParseAddr(u.Hostname()); err != nil {
		out = append(out, named("hostname", u.Hostname()))
	}
	return out
}
