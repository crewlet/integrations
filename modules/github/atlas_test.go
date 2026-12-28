package main

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// installed gives the apps of ada and bo what they hold of the organization and which
// repositories they cover.
func (g *github) installed(ada, bo installed) {
	covers := perApp{}
	for i, of := range []installed{ada, bo} {
		permissions := obj{"metadata": "read"}
		for _, name := range strings.Fields(of.may) {
			permissions[name] = "read"
		}
		g.answers[fmt.Sprintf("/app/installations/%d", 9001+i)] = obj{
			"id": 9001 + i, "app_id": 101 + i, "account": by("Acme"), "suspended_at": nil, "permissions": permissions}
		covers[[]string{"adas-token", "bos-token"}[i]] = rows{in: "repositories", all: of.covers}
	}
	g.answers["/installation/repositories"] = covers
}

type installed struct {
	may    string // beside what every app holds
	covers []any
}

// repository is one as a listing has it.
func repository(path string, more obj) obj {
	r := obj{"id": 1, "full_name": path, "default_branch": "main", "archived": false, "private": false, "visibility": "public", "pushed_at": "2026-12-26T10:00:00Z"}
	maps.Copy(r, more)
	return r
}

// told is an answer in lines, with the company's account and its GitHub cut short.
func told(answer module.AtlasAnswer) []string {
	var out []string
	short := strings.NewReplacer("github/https-github-acme-example-acme", "ACME", "github.acme.example/acme/", "/").Replace
	for _, e := range answer.Entries {
		line := e.Kind + " " + e.Key
		if e.Named {
			line = "named " + line
		}
		for _, name := range slices.Sorted(maps.Keys(e.Says)) {
			line += ", " + name + " " + e.Says[name]
		}
		for _, r := range e.Relates {
			line += ", " + r.As + " " + r.To.Key
		}
		out = append(out, short(line))
	}
	for _, u := range answer.Unread {
		out = append(out, short("unread "+u.Kind+" "+u.Key))
	}
	if answer.More {
		out = append(out, "more")
	}
	return out
}

func tells(t *testing.T, what string, answer module.AtlasAnswer, err error, want ...string) {
	t.Helper()
	if got := told(answer); err != nil || !slices.Equal(got, want) {
		t.Errorf("%s: %v\n%s\nwant\n%s", what, err, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestTheAtlasHasEveryRepository holds that what any agent's app covers is told once, with
// GitHub's own words for how it stands and who may see it.
func TestTheAtlasHasEveryRepository(t *testing.T) {
	gh := newGitHub(t)
	gh.installed(installed{covers: []any{repository("acme/web", nil), repository("Acme/Site", obj{"visibility": "internal", "private": true})}},
		installed{covers: []any{repository("acme/web", nil),
			// As a server says it that has no word for who may see it.
			repository("acme/infra", obj{"archived": true, "private": true, "visibility": nil, "default_branch": "trunk"}),
			repository("acme/new", obj{"default_branch": nil})}})
	got, err := company(t, gh).Atlas("repositories")
	tells(t, "the organization", got, err,
		"repository /infra, default_branch trunk, status archived, visibility private, belongs_to ACME",
		"repository /new, status active, visibility public, belongs_to ACME",
		"repository github.acme.example/Acme/Site, default_branch main, status active, visibility internal, belongs_to ACME",
		"repository /web, default_branch main, status active, visibility public, belongs_to ACME")
	want := []string{"adas-token /installation/repositories 1", "app 101 /app/installations/9001",
		"app 102 /app/installations/9002", "bos-token /installation/repositories 1"}
	if asked := gh.were(); !slices.Equal(asked, want) {
		t.Errorf("GitHub was asked\n%s", strings.Join(asked, "\n"))
	}
}

// AN APP THAT NOTHING CAN BE READ AS MAY HAVE COVERED MORE, so the answer says that there
// may be more, and what the other one covers is told all the same.
func TestAnAppThatShowsNothingIsMissed(t *testing.T) {
	const ada = "/app/installations/9001"
	for what, change := range map[string]func(*github){
		"one that is gone":                func(g *github) { g.answers[ada] = nil },
		"one whose key is another's":      func(g *github) { g.answers[ada] = no{status: http.StatusUnauthorized, said: "Bad credentials"} },
		"one that somebody suspended":     func(g *github) { g.answers[ada].(obj)["suspended_at"] = "2026-12-01T00:00:00Z" },
		"one that is installed elsewhere": func(g *github) { g.answers[ada].(obj)["account"] = by("ada-at-home") },
		"one suspended a moment later": func(g *github) {
			g.answers["/installation/repositories"].(perApp)["adas-token"] = no{status: http.StatusForbidden, said: "This installation has been suspended"}
		},
		"one whose token is good no longer": func(g *github) {
			g.answers["/installation/repositories"].(perApp)["adas-token"] = no{status: http.StatusUnauthorized, said: "Bad credentials"}
		},
	} {
		gh := newGitHub(t)
		gh.installed(installed{covers: []any{repository("acme/web", nil)}}, installed{covers: []any{repository("acme/infra", nil)}})
		change(gh)
		got, err := company(t, gh).Atlas("repositories")
		tells(t, what, got, err, "repository /infra, default_branch main, status active, visibility public, belongs_to ACME", "more")
		got, err = company(t, gh).Atlas("workflows")
		tells(t, what+", for the workflows", got, err, "unread repository /infra", "more")
	}
}

// A READ THAT BREAKS OFF IS A FAULT, and never a shorter one: what GitHub was too busy to
// show would leave the atlas.
func TestAReadThatBreaksOffTellsNothing(t *testing.T) {
	down := no{status: http.StatusBadGateway, said: "Server Error"}
	spent := no{status: http.StatusForbidden, said: "API rate limit exceeded", header: map[string]string{"X-RateLimit-Remaining": "0", "Retry-After": "3600"}}
	all := installed{may: "actions deployments", covers: []any{repository("acme/web", nil)}}
	flow := []any{obj{"id": 1, "name": "CI", "path": ".github/workflows/ci.yml", "state": "active"}}
	for at, part := range map[string]string{
		"/app/installations/9002": "repositories", "/repos/acme/web/actions/workflows": "workflows",
		"/repos/acme/web/actions/runs" + query("branch", "main", "status", "completed", "exclude_pull_requests", "true"): "workflows",
		"/repos/acme/web/deployments": "deployments", "/repos/acme/web/deployments/7/statuses": "deployments",
	} {
		for _, answer := range []no{down, spent} {
			gh := newGitHub(t)
			gh.installed(all, all)
			gh.at("/actions/workflows", rows{in: "workflows", all: flow})
			gh.at("/deployments", []any{obj{"id": 7, "environment": "production"}})
			gh.answers[at] = answer
			got, err := company(t, gh).Atlas(part)
			failed(t, err, answer.said)
			if len(got.Entries) != 0 || got.More {
				t.Errorf("%s answers %d, and %s tells %q", at, answer.status, part, told(got))
			}
		}
	}
}

// TestTheAtlasHasTheWorkflows holds that a repository's own workflows are told, each with
// how its newest finished run on the default branch went, and that one whose workflows no
// app may see is said to be unread.
func TestTheAtlasHasTheWorkflows(t *testing.T) {
	gh := newGitHub(t)
	gh.installed(installed{may: "actions", covers: []any{repository("acme/web", nil), repository("acme/bare", obj{"default_branch": nil}), repository("acme/empty", nil)}},
		installed{may: "deployments", covers: []any{repository("acme/web", nil), repository("acme/infra", nil), repository("acme/old", obj{"archived": true})}})
	flow := func(id int, name, path, state string) any {
		return obj{"id": id, "name": name, "path": path, "state": state}
	}
	gh.at("/actions/workflows", rows{in: "workflows", all: []any{
		flow(2, "Nightly [slow]", ".github/workflows/nightly build.yml", "disabled_inactivity"),
		flow(1, "CI", ".github/workflows/ci.yml", "active"),
		flow(3, "Dependabot Updates", "dynamic/dependabot/dependabot-updates", "active"),
		flow(4, "Gone", ".github/workflows/gone.yml", "deleted"),
		flow(5, "Odd", ".github/workflows/odd.yml", "sleeping"),
	}})
	run := func(of int, conclusion string) any { return obj{"workflow_id": of, "conclusion": conclusion} }
	lately := query("branch", "main", "status", "completed", "exclude_pull_requests", "true")
	gh.at("/actions/runs"+lately, rows{in: "workflow_runs", all: []any{run(1, "failure"), run(5, "action_required"), run(1, "success"), run(2, "startup_failure")}})
	gh.answers["/repos/acme/bare/actions/workflows"] = rows{in: "workflows", all: []any{flow(9, "Try", ".github/workflows/try.yml", "active")}}
	gh.answers["/repos/acme/empty/actions/workflows"] = rows{in: "workflows"}
	got, err := company(t, gh).Atlas("workflows")
	tells(t, "the workflows", got, err,
		"named repository /bare", "pipeline /bare#workflow:try.yml, name Try, pipeline_state active, built_from /bare, belongs_to ACME",
		"named repository /empty", "named repository /old", "named repository /web",
		"pipeline /web#workflow:ci.yml, last_result failed, name CI, pipeline_state active, built_from /web, belongs_to ACME",
		"pipeline /web#workflow:nightly~20build.yml, last_result errored, name Nightly [slow], pipeline_state disabled, built_from /web, belongs_to ACME",
		"pipeline /web#workflow:odd.yml, name Odd, built_from /web, belongs_to ACME",
		"unread repository /infra")
	for _, asked := range gh.were() {
		if strings.Contains(asked, "/repos/") && !strings.HasPrefix(asked, "adas-token /repos/acme/") || strings.Contains(asked, "/bare/actions/runs") || strings.Contains(asked, "/empty/actions/runs") {
			t.Errorf("GitHub was asked %s", asked)
		}
	}
}

// AN AGENT'S TOKEN CAN CARRY LESS THAN ITS APP HOLDS, so a refusal passes the repository on
// to the next agent, and only the last one's leaves it unread.
func TestARepositoryIsReadAsTheAppThatShowsIt(t *testing.T) {
	forbidden := no{status: http.StatusForbidden, said: "Resource not accessible by integration"}
	flows := rows{in: "workflows", all: []any{obj{"id": 1, "name": "CI", "path": ".github/workflows/ci.yml", "state": "active"}}}
	for what, c := range map[string]struct {
		ada, bo any
		want    []string
	}{
		"the first":  {flows, forbidden, []string{"named repository /web", "pipeline /web#workflow:ci.yml, name CI, pipeline_state active, built_from /web, belongs_to ACME"}},
		"the second": {forbidden, flows, []string{"named repository /web", "pipeline /web#workflow:ci.yml, name CI, pipeline_state active, built_from /web, belongs_to ACME"}},
		"none":       {forbidden, no{status: http.StatusNotFound, said: "Not Found"}, []string{"unread repository /web"}},
	} {
		gh := newGitHub(t)
		both := installed{may: "actions", covers: []any{repository("acme/web", obj{"default_branch": nil})}}
		gh.installed(both, both)
		gh.at("/actions/workflows", perApp{"adas-token": c.ada, "bos-token": c.bo})
		got, err := company(t, gh).Atlas("workflows")
		tells(t, what, got, err, c.want...)
	}

	// AND NO APP IS ASKED ABOUT A REPOSITORY THAT IT IS NOT INSTALLED ON: an organization can
	// have thousands that all but one of its agents never see.
	gh := newGitHub(t)
	gh.installed(installed{may: "actions", covers: []any{repository("acme/web", nil)}}, installed{may: "actions", covers: []any{repository("acme/app", nil)}})
	gh.at("/actions/workflows", flows)
	gh.answers["/repos/acme/app/actions/workflows"] = flows
	if _, err := company(t, gh).Atlas("workflows"); err != nil {
		t.Fatal(err)
	}
	for _, asked := range gh.were() {
		if strings.HasPrefix(asked, "adas-token /repos/acme/app/") || strings.HasPrefix(asked, "bos-token /repos/acme/web/") {
			t.Errorf("%s: that app is not installed there", asked)
		}
	}
}

// TestTheAtlasHasWhereTheCodeRuns holds that each lasting environment is told once, by its
// newest deployment, with the address that one put the code behind, and without what such
// an address may carry of a credential.
func TestTheAtlasHasWhereTheCodeRuns(t *testing.T) {
	gh := newGitHub(t)
	gh.installed(installed{may: "deployments", covers: []any{repository("acme/web", nil)}}, installed{})
	to := func(id int, name string, more obj) any {
		d := obj{"id": id, "environment": name, "transient_environment": false}
		maps.Copy(d, more)
		return d
	}
	gh.at("/deployments", []any{to(9, "Production", nil), to(8, "pr-41", obj{"transient_environment": true}), to(7, "Production", nil),
		to(6, "eu west/2", nil), to(5, "", nil), to(4, "staging", nil), to(3, "dev", nil), to(2, "app", nil)})
	status := func(id int, state, address string) {
		gh.at(fmt.Sprintf("/deployments/%d/statuses", id), []any{obj{"state": state, "environment_url": address}, obj{"state": "queued"}}[:1])
	}
	status(9, "success", "https://ada:s3cret@shop.example.com:8443/eu?key=s3cret#top")
	status(6, "in_progress", "http://192.0.2.7/")
	status(4, "inactive", "shop-staging")
	status(2, "success", "exp://u.example.com/shop")
	gh.at("/deployments/3/statuses", []any{})
	got, err := company(t, gh).Atlas("deployments")
	tells(t, "the environments", got, err, "named repository /web",
		"pipeline /web#environment:Production, environment production, last_result passed, name Production, built_from /web, belongs_to ACME",
		"named endpoint https://shop.example.com:8443/eu, deployed_by /web#environment:Production",
		"named hostname shop.example.com, deployed_by /web#environment:Production",
		"pipeline /web#environment:eu~20west~2f2, last_result running, name eu west/2, built_from /web, belongs_to ACME",
		"named endpoint http://192.0.2.7/, deployed_by /web#environment:eu~20west~2f2",
		"pipeline /web#environment:staging, environment staging, name staging, built_from /web, belongs_to ACME",
		"pipeline /web#environment:dev, environment development, name dev, built_from /web, belongs_to ACME",
		"pipeline /web#environment:app, last_result passed, name app, built_from /web, belongs_to ACME")
}

// EACH ENVIRONMENT COSTS A REQUEST, and a repository can have one for each of its customers:
// those that were deployed to last are told, however many pages they are on.
func TestOnlySoManyEnvironmentsAreRead(t *testing.T) {
	gh := newGitHub(t)
	gh.installed(installed{may: "deployments", covers: []any{repository("acme/web", nil)}}, installed{})
	gh.at("/deployments", many(4*aPage, func(i int) any {
		gh.at(fmt.Sprintf("/deployments/%d/statuses", i), []any{obj{"state": "success"}})
		return obj{"id": i, "environment": fmt.Sprintf("customer-%d", i/10)}
	}))
	got, err := company(t, gh).Atlas("deployments")
	if err != nil || len(got.Entries) != 1+maxEnvironments || got.Entries[maxEnvironments].Key != "github.acme.example/acme/web#environment:customer-19" {
		t.Errorf("%d entries, %v:\n%s", len(got.Entries), err, strings.Join(told(got), "\n"))
	}
	pages := 0
	for _, asked := range gh.were() {
		if strings.HasPrefix(asked, "adas-token /repos/acme/web/deployments ") {
			pages++
		}
	}
	if pages != deploymentPages {
		t.Errorf("%d pages of deployments were read", pages)
	}
}
