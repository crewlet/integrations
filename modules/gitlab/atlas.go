package main

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/crewlet/integrations/sdk/go/module"
)

// project is one of the company's, as a listing has it.
type project struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Path       string `json:"path_with_namespace"`
	Branch     string `json:"default_branch"`
	Archived   bool   `json:"archived"`
	Empty      bool   `json:"empty_repo"`
	Visibility string `json:"visibility"`

	// Builds and Environments are `disabled` where the project has none.
	Builds       string `json:"builds_access_level"`
	Environments string `json:"environments_access_level"`
}

// projects are all of the group's and of the groups in it. THOSE THAT ANOTHER GROUP ONLY
// SHARES with it are that group's.
func (o *owner) projects(ctx context.Context) ([]project, error) {
	return list[project](ctx, o.api, groupPath(o.group.ID)+"/projects?include_subgroups=true&with_shared=false&order_by=id&sort=asc")
}

// everyProject are the group's, and those beside it that the company names. hidden are the
// paths of those that GitLab does not show, and the company's own check tells of them.
func (o *owner) everyProject(ctx context.Context, q module.Question) (all []project, hidden []string, err error) {
	if all, err = o.projects(ctx); err != nil {
		return nil, nil, err
	}
	for _, path := range listed(q) {
		if slices.ContainsFunc(all, func(p project) bool { return strings.EqualFold(p.Path, path) }) {
			continue
		}
		var p project
		err := o.get(ctx, projectPath(path), &p)
		if faultOf(err, module.OutcomeGone, module.OutcomeForbidden) != nil {
			hidden = append(hidden, path)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		all = append(all, p)
	}
	return all, hidden, nil
}

// account is the entry of the group, whose key the engine makes of the settings.
var account = module.Target{Kind: "vendor_account"}

// repository is the project's entry: the address people know it by, without its scheme.
func (gl api) repository(path string) module.Target {
	_, address, _ := strings.Cut(gl.web, "://")
	return module.Target{Kind: "repository", Key: address + "/" + path}
}

// unshown are the entries of the projects that GitLab did not show, which the atlas keeps as
// they were: a role that somebody took away is no project deleted.
func (gl api) unshown(paths []string) (all []module.Target) {
	for _, path := range paths {
		all = append(all, gl.repository(path))
	}
	return all
}

func (p project) at() string { return "projects[" + number(p.ID) + "]" }

// says are the facts that have a value.
func says(facts map[string]string) map[string]string {
	for name, value := range facts {
		if value == "" {
			delete(facts, name)
		}
	}
	return facts
}

// theGroup is the account itself.
func theGroup(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	o, err := opened(ctx, run, q.Question)
	if err != nil {
		return module.AtlasAnswer{}, err
	}
	group := module.Entry{At: "group", Kind: account.Kind, Says: says(map[string]string{"account_name": o.group.Name, "account_ref": o.group.Path})}
	return module.AtlasAnswer{Entries: []module.Entry{group}}, nil
}

// projects are the company's repositories.
func projects(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	o, err := opened(ctx, run, q.Question)
	if err != nil {
		return module.AtlasAnswer{}, err
	}
	all, hidden, err := o.everyProject(ctx, q.Question)
	if err != nil {
		return module.AtlasAnswer{}, o.unread(err, "projects")
	}
	out := module.AtlasAnswer{Unread: o.unshown(hidden)}
	for _, p := range all {
		status := "active"
		if p.Archived {
			status = "archived"
		}
		entry := o.repository(p.Path)
		out.Entries = append(out.Entries, module.Entry{
			At: p.at(), Kind: entry.Kind, Key: entry.Key,
			Says:    says(map[string]string{"name": p.Name, "default_branch": p.Branch, "visibility": p.Visibility, "status": status}),
			Relates: []module.Relation{{As: "belongs_to", To: account}},
		})
	}
	return out, nil
}

// mostEnvironments is how many of a project's environments are read, those nearest to
// production first: some projects have one for each of their customers, and each costs a
// request of its own.
const mostEnvironments = 20

// mostReads is how many requests the pipelines are read with, of the 10,000 that a run
// may make. Past that the atlas keeps what it has.
const mostReads = 9000

// reading counts the requests of one part.
type reading struct {
	*owner
	reads atomic.Int64
	all   int // the projects there are
}

func (r *reading) one(ctx context.Context, path string, out any) error {
	if r.reads.Add(1) > mostReads {
		return module.TooMany(r.all)
	}
	return r.get(ctx, path, out)
}

// pipelines are each project's pipeline and its environments.
//
// A PROJECT THAT REFUSES EITHER IS UNREAD ALONE. The company's token is an owner's, who may
// see both in all of the group, so it is one that the company named beside it.
func pipelines(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	o, err := opened(ctx, run, q.Question)
	if err != nil {
		return module.AtlasAnswer{}, err
	}
	all, hidden, err := o.everyProject(ctx, q.Question)
	if err != nil {
		return module.AtlasAnswer{}, o.unread(err, "projects")
	}
	r := &reading{owner: o, all: len(all)}
	found := make([]module.AtlasAnswer, len(all))
	err = each(all, func(i int, p project) error {
		// What is archived or empty runs nothing.
		if p.Archived || p.Empty {
			return nil
		}
		for _, read := range []func(context.Context, project) ([]module.Entry, error){r.pipeline, r.environments} {
			entries, unread := read(ctx, p)
			if faultOf(unread, module.OutcomeForbidden, module.OutcomeGone) != nil {
				found[i].Unread = []module.Target{r.repository(p.Path)}
				continue
			}
			if unread != nil {
				return unread
			}
			found[i].Entries = append(found[i].Entries, entries...)
		}
		return nil
	})
	if err != nil {
		return module.AtlasAnswer{}, o.unread(err, "pipelines")
	}
	out := module.AtlasAnswer{Unread: o.unshown(hidden)}
	for _, of := range found {
		out.Entries, out.Unread = append(out.Entries, of.Entries...), append(out.Unread, of.Unread...)
	}
	return out, nil
}

// results are GitLab's words for how a pipeline or a deployment stands, in the atlas's. A
// deployment that waits for somebody's approval has not run yet.
var results = map[string]string{
	"success": "passed", "failed": "failed", "canceled": "cancelled", "canceling": "cancelled",
	"skipped": "skipped", "running": "running", "created": "queued", "blocked": "queued",
}

// pipeline is what the project's CI configuration runs, once it has run to an end on the
// default branch.
func (r *reading) pipeline(ctx context.Context, p project) ([]module.Entry, error) {
	if p.Builds == "disabled" || p.Branch == "" {
		return nil, nil
	}
	var last []struct {
		Status string `json:"status"`
	}
	err := r.one(ctx, projectPath(number(p.ID))+"/pipelines?per_page=1&scope=finished&order_by=id&sort=desc&ref="+url.QueryEscape(p.Branch), &last)
	if err != nil || len(last) == 0 {
		return nil, err
	}
	repo := r.repository(p.Path)
	return []module.Entry{{
		At: p.at() + ".pipelines", Kind: "pipeline", Key: repo.Key + "#pipeline",
		Says:    says(map[string]string{"name": p.Name + " pipeline", "last_result": results[last[0].Status]}),
		Relates: []module.Relation{{As: "built_from", To: repo}, {As: "belongs_to", To: account}},
	}}, nil
}

// environment is one that a project deploys to.
type environment struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Tier string `json:"tier"`
	URL  string `json:"external_url"`
}

// tiers are GitLab's words for what an environment is for, nearest to production first,
// and the atlas's.
var tiers = []struct{ tier, is string }{
	{"production", "production"}, {"staging", "staging"}, {"testing", "test"}, {"development", "development"}, {"other", ""},
}

func (e environment) rank() int {
	for i, t := range tiers {
		if t.tier == e.Tier {
			return i
		}
	}
	return len(tiers)
}

func (e environment) is() string {
	if i := e.rank(); i < len(tiers) {
		return tiers[i].is
	}
	return ""
}

// environments are those the project deploys to now, each as the pipeline that does so,
// and the address that each serves.
func (r *reading) environments(ctx context.Context, p project) ([]module.Entry, error) {
	if p.Environments == "disabled" {
		return nil, nil
	}
	var all []environment
	for page := 1; ; page++ {
		var rows []environment
		if err := r.one(ctx, fmt.Sprintf("%s/environments?states=available&per_page=%d&page=%d", projectPath(number(p.ID)), rowsAPage, page), &rows); err != nil {
			return nil, err
		}
		if all = append(all, rows...); len(rows) < rowsAPage || page == maxPages {
			break
		}
	}
	// The same ones each time, or the atlas would change with every read.
	slices.SortFunc(all, func(a, b environment) int {
		return cmp.Or(cmp.Compare(a.rank(), b.rank()), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	repo := r.repository(p.Path)
	var out []module.Entry
	for _, e := range all[:min(len(all), mostEnvironments)] {
		path := projectPath(number(p.ID)) + "/environments/" + number(e.ID)
		var full struct {
			Last *struct {
				Status string `json:"status"`
			} `json:"last_deployment"`
		}
		err := r.one(ctx, path, &full)
		if gone(err) {
			continue // stopped and deleted since
		}
		if err != nil {
			return nil, err
		}
		result := ""
		if full.Last != nil {
			result = results[full.Last.Status]
		}
		at := p.at() + ".environments[" + number(e.ID) + "]"
		entry := module.Target{Kind: "pipeline", Key: repo.Key + "#environment:" + module.KeySegment(e.Name)}
		out = append(out, module.Entry{
			At: at, Kind: entry.Kind, Key: entry.Key,
			Says:    says(map[string]string{"name": e.Name, "environment": e.is(), "last_result": result}),
			Relates: []module.Relation{{As: "built_from", To: repo}, {As: "belongs_to", To: account}},
		})
		if address := plain(e.URL); address != "" {
			out = append(out, module.Entry{
				At: at + ".external_url", Kind: "endpoint", Key: address, Named: true,
				Relates: []module.Relation{{As: "deployed_by", To: entry}},
			})
		}
	}
	return out, nil
}

// plain is an address WITHOUT ITS USER, QUERY AND FRAGMENT, where a copy of one carries a
// credential, and empty for what is no address.
func plain(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}).String()
}

// unread is why a part was not read, where GitLab said no.
func (o *owner) unread(err error, what string) error {
	no := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden, module.OutcomeGone)
	if no == nil {
		return err
	}
	return &module.Refused{
		Said:   "GitLab did not show @" + o.me.Username + " the group's " + what + no.reason(),
		Remedy: "Make @" + o.me.Username + " an owner of the group", URL: o.members(),
	}
}
