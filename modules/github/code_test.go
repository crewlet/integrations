package main

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// proposed is an open pull request as GitHub shows it, with these members in place of its
// own.
func proposed(with obj) obj {
	p := obj{
		"number": 41, "title": "Make it fast", "state": "open", "merged": false, "draft": false,
		"merged_at": nil, "closed_at": nil, "merge_commit_sha": older, "user": by("bo"),
		"head": obj{"ref": "faster", "sha": newest}, "base": obj{"ref": "main", "sha": older},
		"mergeable": true, "mergeable_state": "clean", "labels": []any{obj{"name": "speed"}, obj{"name": "api"}},
		"additions": 12, "deletions": 3, "requested_reviewers": []any{}, "requested_teams": []any{}, "auto_merge": nil,
	}
	for name, value := range with {
		p[name] = value
	}
	return p
}

// HOW A PULL REQUEST STANDS, by itself: what GitHub calls closed was merged where it says so
// elsewhere, and a commit it was merged as is told only then, since GitHub has a trial one there
// before.
func TestAPullRequestAsItStands(t *testing.T) {
	when := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	open := module.CodeChangeAnswer{Title: "Make it fast", State: module.CodeOpen, Author: "bo", Head: newest, Base: "main",
		Labels: []string{"speed", "api"}, Added: 12, Removed: 3, Merges: module.MergesClean, Why: "clean"}
	for name, c := range map[string]struct {
		with obj
		want func(*module.CodeChangeAnswer)
	}{
		"it could be merged":                      {obj{}, func(*module.CodeChangeAnswer) {}},
		"GitHub has yet to see whether it can be": {obj{"mergeable": nil, "mergeable_state": "unknown"}, func(a *module.CodeChangeAnswer) { a.Merges, a.Why = "", "unknown" }},
		"it conflicts":                            {obj{"mergeable": false, "mergeable_state": "dirty"}, func(a *module.CodeChangeAnswer) { a.Merges, a.Why = module.MergesConflict, "dirty" }},
		"it conflicts, by the state alone":        {obj{"mergeable_state": "dirty"}, func(a *module.CodeChangeAnswer) { a.Merges, a.Why = module.MergesConflict, "dirty" }},
		"a rule holds it":                         {obj{"mergeable_state": "blocked"}, func(a *module.CodeChangeAnswer) { a.Merges, a.Why = module.MergesHeld, "blocked" }},
		"it has to be brought up to date":         {obj{"mergeable_state": "behind"}, func(a *module.CodeChangeAnswer) { a.Merges, a.Why = module.MergesHeld, "behind" }},
		"a check failed that nobody requires":     {obj{"mergeable_state": "unstable"}, func(a *module.CodeChangeAnswer) { a.Why = "unstable" }},
		"a draft":                                 {obj{"draft": true}, func(a *module.CodeChangeAnswer) { a.Draft = true }},
		"its author is gone":                      {obj{"user": nil}, func(a *module.CodeChangeAnswer) { a.Author = "" }},
		"it was merged": {obj{"state": "closed", "merged": true, "merged_at": when, "closed_at": when.Add(time.Second)}, func(a *module.CodeChangeAnswer) {
			a.State, a.At, a.MergedAs = module.CodeMerged, when, older
		}},
		"it was closed": {obj{"state": "closed", "closed_at": when}, func(a *module.CodeChangeAnswer) { a.State, a.At = module.CodeClosed, when }},
	} {
		t.Run(name, func(t *testing.T) {
			hub := newGitHub(t)
			hub.at("/pulls/41", proposed(c.with))
			want := open
			c.want(&want)
			got, err := company(t, hub).CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 41})
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("it stands as\n  %+v, %v\nwant\n  %+v", got, err, want)
			}
			if asked := hub.were(); !slices.Equal(asked, []string{"adas-token /repos/acme/web/pulls/41"}) {
				t.Errorf("GitHub was asked for %q, and nobody wanted the reviews or the files", asked)
			}
		})
	}
}

// WHOSE REVIEW COUNTS: the latest of each account's that says yes or no, for the commit that is
// there now. A comment takes no yes back.
func TestTheReviewsOfAPullRequest(t *testing.T) {
	gave := func(who, state, commit string) any { return obj{"user": by(who), "state": state, "commit_id": commit} }
	for name, c := range map[string]struct {
		given              []any
		reviewed, approved []string
	}{
		"nobody":                               {nil, nil, nil},
		"an approval":                          {[]any{gave("cy", "APPROVED", newest)}, []string{"cy"}, []string{"cy"}},
		"one of the commit before":             {[]any{gave("cy", "APPROVED", older)}, nil, nil},
		"one that was given again":             {[]any{gave("cy", "APPROVED", older), gave("cy", "APPROVED", newest)}, []string{"cy"}, []string{"cy"}},
		"taken back by asking for changes":     {[]any{gave("cy", "APPROVED", newest), gave("cy", "CHANGES_REQUESTED", newest)}, []string{"cy"}, nil},
		"given after asking for changes":       {[]any{gave("cy", "CHANGES_REQUESTED", older), gave("cy", "APPROVED", newest)}, []string{"cy"}, []string{"cy"}},
		"dismissed":                            {[]any{gave("cy", "DISMISSED", newest)}, nil, nil},
		"dismissed after an earlier one":       {[]any{gave("cy", "APPROVED", newest), gave("cy", "DISMISSED", newest)}, []string{"cy"}, nil},
		"followed by a comment":                {[]any{gave("cy", "APPROVED", newest), gave("cy", "COMMENTED", newest)}, []string{"cy"}, []string{"cy"}},
		"a comment alone":                      {[]any{gave("cy", "COMMENTED", newest)}, []string{"cy"}, nil},
		"one that is not sent yet":             {[]any{gave("cy", "PENDING", newest)}, nil, nil},
		"by an account that is gone":           {[]any{gave("", "APPROVED", newest)}, nil, nil},
		"by the author":                        {[]any{gave("bo", "COMMENTED", newest)}, nil, nil},
		"two accounts, by name in what counts": {[]any{gave("dee", "APPROVED", newest), gave("cy", "APPROVED", newest)}, []string{"dee", "cy"}, []string{"cy", "dee"}},
		"on the second page":                   {append(many(100, func(int) any { return gave("cy", "CHANGES_REQUESTED", newest) }), gave("cy", "APPROVED", newest)), []string{"cy"}, []string{"cy"}},
	} {
		t.Run(name, func(t *testing.T) {
			hub := newGitHub(t)
			hub.at("/pulls/41", proposed(nil))
			hub.at("/pulls/41/reviews", append([]any{}, c.given...))
			got, err := company(t, hub).CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 41, Reviews: true})
			if err != nil || !slices.Equal(got.Reviewed, c.reviewed) || !slices.Equal(got.Approved, c.approved) {
				t.Errorf("reviewed by %q and approved by %q (%v), want %q and %q", got.Reviewed, got.Approved, err, c.reviewed, c.approved)
			}
		})
	}
}

func TestWhatAPullRequestWaitsFor(t *testing.T) {
	hub := newGitHub(t)
	hub.at("/pulls/41", proposed(obj{"requested_reviewers": []any{by("cy"), by("dee")}, "requested_teams": []any{obj{"slug": "platform"}}, "auto_merge": obj{"merge_method": "squash"}}))
	hub.at("/pulls/41/reviews", []any{})
	engine := company(t, hub)
	got, err := engine.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 41, Reviews: true})
	if want := []string{"cy", "dee", "team:platform"}; err != nil || !slices.Equal(got.WaitsFor, want) || !got.MergesItself {
		t.Errorf("it waits for %q and merges itself: %t (%v), want %q and true", got.WaitsFor, got.MergesItself, err, want)
	}

	// ONE THAT IS OVER WAITS FOR NOBODY, though GitHub still lists whom it had asked.
	hub.at("/pulls/41", proposed(obj{"requested_reviewers": []any{by("cy")}, "state": "closed", "closed_at": "2026-12-26T10:00:00Z", "auto_merge": obj{}}))
	got, err = engine.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 41, Reviews: true})
	if err != nil || got.WaitsFor != nil || got.MergesItself {
		t.Errorf("one that is over waits for %q and merges itself: %t (%v)", got.WaitsFor, got.MergesItself, err)
	}
}

// A REVIEW THAT WAS NOT READ MIGHT BE THE ONE THAT SAYS NO, so a list without an end is a fault.
func TestMoreReviewsThanAreRead(t *testing.T) {
	hub := newGitHub(t)
	hub.at("/pulls/41", proposed(nil))
	engine := company(t, hub)
	review := func(i int) any {
		return obj{"user": by(fmt.Sprintf("r%d", i)), "state": "COMMENTED", "commit_id": older}
	}
	hub.at("/pulls/41/reviews", many(1000, review))
	if _, err := engine.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 41, Reviews: true}); err != nil {
		t.Errorf("a thousand of them: %v", err)
	}
	hub.at("/pulls/41/reviews", many(1001, review))
	_, err := engine.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 41, Reviews: true})
	failed(t, err, "more than 1000")
}

// THE FILES: a renamed one was at another path before, which may be somebody else's to look
// after.
func TestTheFilesOfAPullRequest(t *testing.T) {
	hub := newGitHub(t)
	hub.at("/pulls/41", proposed(nil))
	engine := company(t, hub)
	asks := module.CodeChangeQuestion{Repository: web, Number: 41, Files: true}

	hub.at("/pulls/41/files", []any{obj{"filename": "go.mod", "status": "modified"}, obj{"filename": "api/new.go", "previous_filename": "old.go", "status": "renamed"}})
	got, err := engine.CodeChange("ada", asks)
	if want := []string{"go.mod", "api/new.go", "old.go"}; err != nil || !slices.Equal(got.Paths, want) || !got.Whole {
		t.Errorf("its files are %q, all of them: %t (%v), want %q", got.Paths, got.Whole, err, want)
	}

	// GitHub ends its list at 3000 files, and does not say that there are more.
	hub.at("/pulls/41/files", many(3000, func(i int) any { return obj{"filename": fmt.Sprintf("f%d", i)} }))
	got, err = engine.CodeChange("ada", asks)
	if err != nil || len(got.Paths) != 3000 || got.Whole {
		t.Errorf("%d files, all of them: %t (%v), want 3000 that need not be all", len(got.Paths), got.Whole, err)
	}
}

// WHO MAY NOT LOOK IS PASSED OVER, and what nobody would get an answer to is a fault. What GitHub
// hides from an app and what there is not come with one answer.
func TestWhatGitHubDoesNotShow(t *testing.T) {
	reads := func(e *moduletest.Engine) error {
		_, err := e.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 41, Reviews: true})
		return err
	}
	for name, c := range map[string]struct {
		pull, reviews any
		check         func(t *testing.T, err error)
	}{
		"it is not there, or hidden": {nil, []any{}, func(t *testing.T, err error) {
			refused(t, err, "GitHub does not show the app of ada acme/web#41.", "")
		}},
		"the app lacks a permission": {proposed(nil), no{status: 403, said: "Resource not accessible by integration"}, func(t *testing.T, err error) {
			refused(t, err, "GitHub refuses the app of ada acme/web#41: Resource not accessible by integration.", "Give its app Pull requests (Read-only)")
		}},
		"the credential is none any more": {no{status: 401, said: "Bad credentials"}, []any{}, func(t *testing.T, err error) {
			refused(t, err, "GitHub gives the app of ada no access: Bad credentials.", "")
		}},
		"GitHub is down":               {no{status: 502}, []any{}, func(t *testing.T, err error) { failed(t, err, "502") }},
		"it is no pull request's JSON": {raw("<html>"), []any{}, func(t *testing.T, err error) { failed(t, err, "reading GitHub's answer") }},
	} {
		t.Run(name, func(t *testing.T) {
			hub := newGitHub(t)
			if c.pull != nil {
				hub.at("/pulls/41", c.pull)
			}
			hub.at("/pulls/41/reviews", c.reviews)
			c.check(t, reads(company(t, hub)))
		})
	}
}

// A RATE LIMIT LOOKS LIKE A MISSING PERMISSION at GitHub, and ends the asking: the next agent's
// app may have its own allowance, and the repository would be taken for hidden from it all the
// same.
func TestARateLimitIsNoRefusal(t *testing.T) {
	for name, answer := range map[string]no{
		"nothing is left of the hour": {403, "API rate limit exceeded for installation ID 9001.", map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "4102444800"}},
		"too many at once":            {403, "You have exceeded a secondary rate limit. Please wait a few minutes before you try again.", nil},
		"asked to wait":               {403, "Slow down", map[string]string{"Retry-After": "3600"}},
		"by its own status":           {429, "Too many requests", map[string]string{"Retry-After": "3600"}},
	} {
		t.Run(name, func(t *testing.T) {
			hub := newGitHub(t)
			hub.at("/pulls/41", answer)
			_, err := company(t, hub).CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 41})
			failed(t, err, "busy")
		})
	}
}

// protection is what GitHub says of a branch, with these members of its required checks.
func protection(checks any) obj {
	return obj{"name": "main", "commit": obj{"sha": newest}, "protected": true, "protection": obj{"enabled": true, "required_status_checks": checks}}
}

var unprotected = obj{"name": "main", "commit": obj{"sha": newest}, "protected": false, "protection": obj{"enabled": false, "required_status_checks": nil}}

func ruled(checks ...any) any {
	return obj{"type": "required_status_checks", "parameters": obj{"required_status_checks": checks}}
}

// WHAT A BRANCH REQUIRES stands in two places at GitHub, and a pull request needs what either of
// them says.
func TestTheChecksThatABranchRequires(t *testing.T) {
	for name, c := range map[string]struct {
		branch, rules any
		want          []module.CodeRequired
		unsaid        bool
	}{
		"nothing": {unprotected, []any{}, nil, false},
		"by its protection, from anybody and from one app": {
			protection(obj{"enforcement_level": "non_admins", "contexts": []any{"build", "lint", "old"}, "checks": []any{
				obj{"context": "build", "app_id": 15368}, obj{"context": "lint", "app_id": nil}}}), []any{},
			[]module.CodeRequired{{Name: "build", By: "15368"}, {Name: "lint"}, {Name: "old"}}, false,
		},
		"by a rule, where any app is written as -1": {
			unprotected, []any{obj{"type": "deletion"}, ruled(obj{"context": "build", "integration_id": 15368}, obj{"context": "lint", "integration_id": -1}), ruled(obj{"context": "docs"})},
			[]module.CodeRequired{{Name: "build", By: "15368"}, {Name: "lint"}, {Name: "docs"}}, false,
		},
		"by both, each of them once": {
			protection(obj{"enforcement_level": "everyone", "contexts": []any{"build"}, "checks": []any{obj{"context": "build", "app_id": 15368}}}),
			[]any{ruled(obj{"context": "build", "integration_id": 15368}, obj{"context": "docs", "integration_id": 3})},
			[]module.CodeRequired{{Name: "build", By: "15368"}, {Name: "docs", By: "3"}}, false,
		},
		"by a protection that is not enforced": {protection(obj{"enforcement_level": "off", "contexts": []any{"build"}, "checks": []any{obj{"context": "build", "app_id": 1}}}), []any{}, nil, false},
		"by a protection without checks":       {protection(nil), []any{}, nil, false},
		"by a protection that is not shown":    {obj{"name": "main", "commit": obj{"sha": newest}, "protected": true}, []any{ruled(obj{"context": "docs"})}, nil, true},
		"by a GitHub without rules":            {unprotected, nil, nil, false},
		"by a plan without rules":              {unprotected, no{status: 403, said: "Upgrade to GitHub Pro or make this repository public to enable this feature."}, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			hub := newGitHub(t)
			hub.at("/branches/main", c.branch)
			if c.rules != nil {
				hub.at("/rules/branches/main", c.rules)
			}
			hub.at("/commits/"+newest+"/check-runs"+query("filter", "latest"), rows{in: "check_runs"})
			hub.at("/commits/"+newest+"/statuses", []any{})
			got, err := company(t, hub).CodeChecks("ada", module.CodeChecksQuestion{Repository: web, Branch: "main"})
			if err != nil || !slices.Equal(got.Required, c.want) || got.Unsaid != c.unsaid {
				t.Errorf("it requires %+v, unsaid: %t (%v)\nwant %+v, %t", got.Required, got.Unsaid, err, c.want, c.unsaid)
			}
		})
	}
}

// ran is a check's run by an app.
func ran(id int, name, status, conclusion string, app any) any {
	var ended any
	if conclusion != "" {
		ended = conclusion
	}
	return obj{"id": id, "name": name, "head_sha": newest, "status": status, "conclusion": ended, "app": app}
}

var actions = obj{"id": 15368, "slug": "github-actions"}

// WHAT WAS REPORTED ON A COMMIT, the newest first, and each with the account whose word it is:
// what an agent's own app says of its work counts for nothing.
func TestWhatWasReportedOnACommit(t *testing.T) {
	hub := newGitHub(t)
	hub.at("/branches/main", protection(obj{"enforcement_level": "everyone", "contexts": []any{"build"}, "checks": []any{}}))
	hub.at("/rules/branches/main", []any{})
	stale := ran(99, "build", "completed", "success", actions)
	stale.(obj)["head_sha"] = older
	hub.at("/commits/"+newest+"/check-runs"+query("filter", "latest"), rows{in: "check_runs", all: []any{
		ran(3, "build", "completed", "failure", actions), ran(7, "build", "completed", "success", actions), stale,
		ran(5, "docs", "in_progress", "", actions), ran(4, "size", "completed", "neutral", actions), ran(2, "site", "completed", "skipped", actions),
		ran(1, "slow", "completed", "timed_out", obj{"id": 101, "slug": "acme-ada"}),
		ran(8, "nobody's yes", "completed", "success", nil), ran(6, "nobody's no", "completed", "failure", nil),
	}})
	hub.at("/commits/"+newest+"/statuses", []any{
		obj{"context": "ci/old", "state": "success", "creator": by("bo")}, obj{"context": "ci/old", "state": "failure", "creator": by("bo")},
		obj{"context": "ci/slow", "state": "pending", "creator": by("bo")}, obj{"context": "ci/bad", "state": "error", "creator": nil},
		obj{"context": "ci/whose", "state": "success", "creator": nil},
	})
	engine := company(t, hub)
	got, err := engine.CodeChecks("ada", module.CodeChecksQuestion{Repository: web, Branch: "main"})
	app := func(name string, result module.CodeResult) module.CodeReport {
		return module.CodeReport{Name: name, By: "15368", Account: "github-actions[bot]", Result: result}
	}
	want := []module.CodeReport{
		app("build", module.CodePassed), {Name: "nobody's no", Result: module.CodeFailed}, app("docs", module.CodePending), app("size", module.CodeSkipped),
		app("build", module.CodeFailed), app("site", module.CodeSkipped), {Name: "slow", By: "101", Account: bot, Result: module.CodeFailed},
		{Name: "ci/old", Account: "bo", Result: module.CodePassed}, {Name: "ci/old", Account: "bo", Result: module.CodeFailed},
		{Name: "ci/slow", Account: "bo", Result: module.CodePending}, {Name: "ci/bad", Result: module.CodeFailed},
	}
	if err != nil || !reflect.DeepEqual(got.Reports, want) || got.Unread != nil {
		t.Errorf("reported\n  %+v, unread %+v (%v)\nwant\n  %+v", got.Reports, got.Unread, err, want)
	}

	// A STATUS NAMES NO APP, so where each check has to come from one there is nothing in them.
	hub.were()
	hub.at("/branches/main", protection(obj{"enforcement_level": "everyone", "contexts": []any{"build"}, "checks": []any{obj{"context": "build", "app_id": 15368}}}))
	if _, err := engine.CodeChecks("ada", module.CodeChecksQuestion{Repository: web, Branch: "main"}); err != nil {
		t.Error(err)
	}
	for _, asked := range hub.were() {
		if strings.Contains(asked, "/statuses") {
			t.Errorf("GitHub was asked for %s, and each check has to come from an app", asked)
		}
	}
}

// THE COMMIT ASKED ABOUT IS THE ONE THAT IS READ, and what nobody requires is read only where the
// engine wants it all.
func TestWhichCommitsReportsAreRead(t *testing.T) {
	hub := newGitHub(t)
	hub.at("/branches/main", unprotected)
	hub.at("/rules/branches/main", []any{})
	engine := company(t, hub)
	branch := []string{"adas-token /repos/acme/web/branches/main", "adas-token /repos/acme/web/rules/branches/main 1"}
	runs := func(commit string) string { return "/commits/" + commit + "/check-runs?filter=latest" }
	for name, c := range map[string]struct {
		asks module.CodeChecksQuestion
		want []string
	}{
		"nothing is required":       {module.CodeChecksQuestion{Repository: web, Branch: "main", Commit: older}, branch},
		"all, of the branch":        {module.CodeChecksQuestion{Repository: web, Branch: "main", Declared: true}, append(slices.Clone(branch), "adas-token /repos/acme/web"+runs(newest)+" 1")},
		"all, of the commit it has": {module.CodeChecksQuestion{Repository: web, Branch: "main", Commit: older, Declared: true}, append(slices.Clone(branch), "adas-token /repos/acme/web"+runs(older)+" 1")},
	} {
		hub.at(runs(newest), rows{in: "check_runs"})
		hub.at(runs(older), rows{in: "check_runs"})
		if _, err := engine.CodeChecks("ada", c.asks); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		asked := hub.were()
		slices.Sort(c.want)
		if !slices.Equal(asked, c.want) {
			t.Errorf("%s: GitHub was asked for\n  %q\nwant\n  %q", name, asked, c.want)
		}
	}
}

// WHAT THIS APP MAY NOT READ IS TOLD, and is no refusal: the engine then says of a check that it
// can't be seen, and not that it is missing.
func TestReportsThatAnAppMayNotRead(t *testing.T) {
	hub := newGitHub(t)
	hub.at("/branches/main", protection(obj{"enforcement_level": "everyone", "contexts": []any{"build"}, "checks": []any{}}))
	hub.at("/rules/branches/main", []any{})
	hidden := no{status: 403, said: "Resource not accessible by integration"}
	hub.at("/commits/"+newest+"/check-runs?filter=latest", hidden)
	hub.at("/commits/"+newest+"/statuses", hidden)
	engine := company(t, hub)
	asks := module.CodeChecksQuestion{Repository: web, Branch: "main"}
	got, err := engine.CodeChecks("ada", asks)
	if want := []module.CodeUnread{{Needs: "Checks"}, {Needs: "Commit statuses", Unnamed: true}}; err != nil || !slices.Equal(got.Unread, want) || got.Reports != nil {
		t.Errorf("unread are %+v, and reported was %+v (%v), want %+v", got.Unread, got.Reports, err, want)
	}

	hub.at("/commits/"+newest+"/check-runs?filter=latest", no{status: 500})
	_, err = engine.CodeChecks("ada", asks)
	failed(t, err, "500")
	hub.at("/commits/"+newest+"/check-runs?filter=latest", nil)
	_, err = engine.CodeChecks("ada", asks)
	refused(t, err, "GitHub does not show the app of ada the commit "+newest+" of acme/web.", "")
	hub.at("/rules/branches/main", hidden)
	_, err = engine.CodeChecks("ada", asks)
	refused(t, err, "GitHub refuses the app of ada the branch main of acme/web: Resource not accessible by integration.", "Give its app Contents (Read-only)")
}

func TestWhetherACommitIsInAnother(t *testing.T) {
	hub := newGitHub(t)
	engine := company(t, hub)
	compared := "/compare/" + older + "..." + newest
	for status, want := range map[string]bool{"ahead": true, "identical": true, "behind": false, "diverged": false} {
		hub.at(compared, obj{"status": status, "commits": []any{}})
		if got, err := engine.CodeContains("ada", module.CodeContainsQuestion{Repository: web, Ancestor: older, Commit: newest}); err != nil || got != want {
			t.Errorf("%s: %t (%v), want %t", status, got, err, want)
		}
	}
	hub.at(compared, obj{"status": "sideways"})
	_, err := engine.CodeContains("ada", module.CodeContainsQuestion{Repository: web, Ancestor: older, Commit: newest})
	failed(t, err, "sideways")

	// BY THE BRANCH'S COMMIT AND NOT BY ITS NAME, for which GitHub would take a tag.
	hub.were()
	hub.at("/git/ref/heads/release/1.0", obj{"ref": "refs/heads/release/1.0", "object": obj{"type": "commit", "sha": newest}})
	hub.at(compared, obj{"status": "ahead"})
	got, err := engine.CodeContains("ada", module.CodeContainsQuestion{Repository: web, Ancestor: older, Branch: "release/1.0"})
	want := []string{"adas-token /repos/acme/web/compare/" + older + "..." + newest, "adas-token /repos/acme/web/git/ref/heads/release/1.0"}
	if asked := hub.were(); err != nil || !got || !slices.Equal(asked, want) {
		t.Errorf("%t (%v), after %q\nwant true, after %q", got, err, asked, want)
	}
	// A repository without a commit has none in its branch.
	hub.at("/git/ref/heads/main", no{status: 409, said: "Git Repository is empty."})
	if got, err := engine.CodeContains("ada", module.CodeContainsQuestion{Repository: web, Ancestor: older, Branch: "main"}); err != nil || got {
		t.Errorf("a repository without a commit holds one: %t (%v)", got, err)
	}
}

// A MERGE IS OF THE COMMIT THAT WAS APPROVED, and comes to one of four things: it is made, the
// branch has moved, GitHub holds it, or this app may not.
func TestAMerge(t *testing.T) {
	const at = "PUT /repos/" + web + "/pulls/41/merge"
	for name, c := range map[string]struct {
		answer any
		want   module.CodeMergeAnswer
	}{
		"made":                   {obj{"merged": true, "sha": older, "message": "Pull Request successfully merged"}, module.CodeMergeAnswer{Commit: older}},
		"not made, by a yes":     {obj{"merged": false, "message": "Not yet"}, module.CodeMergeAnswer{NotMade: module.NotMadeHeld}},
		"the branch has moved":   {no{status: 409, said: "Head branch was modified. Review and try the merge again."}, module.CodeMergeAnswer{NotMade: module.NotMadeMoved}},
		"held by a rule":         {no{status: 405, said: "Required status check \"build\" is expected."}, module.CodeMergeAnswer{NotMade: module.NotMadeHeld}},
		"not merged in this way": {no{status: 422, said: "Squash merges are not allowed on this repository."}, module.CodeMergeAnswer{NotMade: module.NotMadeHeld}},
	} {
		t.Run(name, func(t *testing.T) {
			hub := newGitHub(t)
			hub.answers[at] = c.answer
			got, err := company(t, hub).CodeMerge("ada", module.CodeMergeQuestion{Repository: web, Number: 41, Head: newest, Method: "squash"})
			if err != nil || got != c.want {
				t.Errorf("it came to %+v (%v), want %+v", got, err, c.want)
			}
			if want := `{"merge_method":"squash","sha":"` + newest + `"}`; !slices.Equal(hub.sent, []string{want}) {
				t.Errorf("GitHub was sent %q, want %q", hub.sent, want)
			}
		})
	}
	hub := newGitHub(t)
	hub.answers[at] = no{status: 403, said: "Resource not accessible by integration"}
	engine := company(t, hub)
	asks := module.CodeMergeQuestion{Repository: web, Number: 41, Head: newest, Method: "merge"}
	_, err := engine.CodeMerge("ada", asks)
	refused(t, err, "GitHub refuses the app of ada acme/web#41: Resource not accessible by integration.",
		"Give its app Contents (Read and write), and let the rules of the branch have it merge")
	hub.answers[at] = no{status: 500, said: "Oops"}
	_, err = engine.CodeMerge("ada", asks)
	failed(t, err, "Oops")
}

func TestTheRepositoriesOfAnApp(t *testing.T) {
	hub := newGitHub(t)
	engine := company(t, hub)
	row := func(i int) any {
		return obj{"full_name": fmt.Sprintf("acme/r%d", i), "default_branch": "main", "archived": i == 1, "pushed_at": "2026-12-26T10:00:00Z", "private": true}
	}
	const at = "/installation/repositories"
	hub.answers[at] = rows{in: "repositories", all: many(101, row)}
	got, err := engine.CodeRepositories("bo")
	if err != nil || len(got) != 101 {
		t.Fatalf("%d repositories (%v), want 101", len(got), err)
	}
	if want := (module.CodeRepository{Path: "acme/r1", Branch: "main", Archived: true, Stamp: "2026-12-26T10:00:00Z"}); got[1] != want {
		t.Errorf("the second is %+v, want %+v", got[1], want)
	}
	if asked := hub.were(); !slices.Equal(asked, []string{"bos-token " + at + " 1", "bos-token " + at + " 2"}) {
		t.Errorf("GitHub was asked %q", asked)
	}
	hub.answers[at] = rows{in: "repositories", all: many(10_001, row)}
	_, err = engine.CodeRepositories("bo")
	failed(t, err, "more than 10000")
	hub.answers[at] = no{status: http.StatusUnauthorized, said: "Bad credentials"}
	_, err = engine.CodeRepositories("bo")
	refused(t, err, "GitHub gives the app of bo no access: Bad credentials.", "")
}

// THREE HUNDRED BRANCHES ARE ENOUGH, with a word that there are more.
func TestTheBranchesOfARepository(t *testing.T) {
	hub := newGitHub(t)
	engine := company(t, hub)
	row := func(i int) any { return obj{"name": fmt.Sprintf("b%d", i), "commit": obj{"sha": newest}} }
	for n, want := range map[int]struct {
		branches int
		more     bool
	}{0: {0, false}, 2: {2, false}, 100: {100, false}, 300: {300, false}, 301: {300, true}} {
		hub.at("/branches", many(n, row))
		got, err := engine.CodeBranches("ada", module.CodeBranchesQuestion{Repository: web})
		if err != nil || len(got.Branches) != want.branches || got.More != want.more {
			t.Errorf("of %d there are %d, and more: %t (%v)", n, len(got.Branches), got.More, err)
		}
	}
	hub.at("/branches", nil)
	_, err := engine.CodeBranches("ada", module.CodeBranchesQuestion{Repository: web})
	refused(t, err, "GitHub does not show the app of ada the branches of acme/web.", "")
}
