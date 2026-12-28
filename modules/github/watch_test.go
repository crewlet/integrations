package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// watching is a GitHub where both agents' apps cover the repository and hold all that a
// check takes.
func watching(t *testing.T) *github {
	gh := newGitHub(t)
	all := installed{may: "actions checks deployments", covers: []any{repository(web, nil)}}
	gh.installed(all, all)
	gh.at("", repository(web, nil))
	return gh
}

// reads holds what a check came to: its values, with "pending" at the end where it is.
func reads(t *testing.T, what string, vendor http.Handler, check string, args map[string]string, want string) {
	t.Helper()
	with := map[string]string{"repository": web}
	maps.Copy(with, args)
	got, err := company(t, vendor).Check(check, with)
	var said []string
	for _, name := range slices.Sorted(maps.Keys(got.Values)) {
		said = append(said, name+" "+got.Values[name])
	}
	if got.Pending {
		said = append(said, "pending")
	}
	if is := strings.Join(said, ", "); err != nil || is != want {
		t.Errorf("%s: %q (%v), want %q", what, is, err, want)
	}
}

func aRun(id int, status, conclusion string) any {
	run := obj{"id": id, "name": "CI", "status": status, "conclusion": nil, "head_sha": newest, "updated_at": "2026-12-27T10:00:00Z"}
	if conclusion != "" {
		run["conclusion"] = conclusion
	}
	return run
}

const ciRuns = "/actions/workflows/ci.yml/runs"

// TestAWorkflowsLatestRun holds that a run is read as GitHub says it stands, on the branch
// that was named and on any where none was, and that one which is not over is not settled.
func TestAWorkflowsLatestRun(t *testing.T) {
	ci := map[string]string{"workflow": "ci.yml"}
	for what, c := range map[string]struct {
		runs []any
		want string
	}{
		"one that passed":    {[]any{aRun(8, "completed", "success"), aRun(7, "completed", "failure")}, "changed_at 2026-12-27T10:00:00Z, commit " + newest + ", state success"},
		"one that timed out": {[]any{aRun(8, "completed", "timed_out")}, "changed_at 2026-12-27T10:00:00Z, commit " + newest + ", state timed_out"},
		"one that still goes": {[]any{aRun(8, "in_progress", ""), aRun(7, "completed", "success")},
			"changed_at 2026-12-27T10:00:00Z, commit " + newest + ", state in_progress, pending"},
		"none": {nil, ""},
	} {
		gh := watching(t)
		gh.at(ciRuns, rows{in: "workflow_runs", all: c.runs})
		reads(t, what, gh, "workflow_run", ci, c.want)
	}
	gh := watching(t)
	gh.at(ciRuns, rows{in: "workflow_runs", all: []any{aRun(8, "completed", "failure")}})
	gh.at(ciRuns+query("branch", "release/1.2"), rows{in: "workflow_runs", all: []any{aRun(5, "completed", "cancelled")}})
	reads(t, "on a branch", gh, "workflow_run", map[string]string{"workflow": "ci.yml", "branch": "release/1.2"},
		"changed_at 2026-12-27T10:00:00Z, commit "+newest+", state cancelled")
	reads(t, "of a workflow that is not there", gh, "workflow_run", map[string]string{"workflow": "other.yml"}, "")
}

// withLogs is GitHub with what the logs of a run are packed in, which it gives out from a
// host of its own.
func withLogs(gh *github, run int, packed []byte) http.Handler {
	at := fmt.Sprintf("https://logs.example.net/%d?signature=s3cret", run)
	gh.at(fmt.Sprintf("/actions/runs/%d/logs", run), no{status: http.StatusFound, header: map[string]string{"Location": at}})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != at {
			gh.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(packed)
	})
}

// logs packs the logs of a run's jobs as GitHub does.
func logs(t *testing.T, jobs ...string) []byte {
	t.Helper()
	var packed bytes.Buffer
	into := zip.NewWriter(&packed)
	for i, text := range append([]string{""}, jobs...) {
		name := fmt.Sprintf("build/%d_step.txt", i)
		if i == 0 {
			name = "build/"
		}
		f, err := into.Create(name)
		if err == nil && text != "" {
			_, err = io.WriteString(f, text)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := into.Close(); err != nil {
		t.Fatal(err)
	}
	return packed.Bytes()
}

// TestWhatALogHolds holds that a text is found wherever it stands in the last finished run's
// logs, and that its being absent is settled only while no newer run could still write it.
func TestWhatALogHolds(t *testing.T) {
	const text = "migrated 41 rows"
	long := strings.Repeat("x", 64<<10-5)
	finished, going := aRun(7, "completed", "success"), aRun(8, "in_progress", "")
	for what, c := range map[string]struct {
		finished, latest []any
		jobs             []string
		want             string
	}{
		"it is there":                      {[]any{finished}, []any{going}, []string{"a", "10:00 migrated 41 rows\n"}, "found true, run_id 7"},
		"it stands across two pieces":      {[]any{finished}, []any{finished}, []string{long + text}, "found true, run_id 7"},
		"it is the very end of a long one": {[]any{finished}, []any{finished}, []string{long + long + long + text}, "found true, run_id 7"},
		"a half of it in each of two":      {[]any{finished}, []any{finished}, []string{"migrated ", "41 rows"}, "found false, run_id 7"},
		"it is not there":                  {[]any{finished}, []any{finished}, []string{"migrated 4 rows"}, "found false, run_id 7"},
		"there are no logs":                {[]any{finished}, []any{finished}, nil, "found false, run_id 7"},
		"they are as long as they may be":  {[]any{finished}, []any{finished}, []string{strings.Repeat("\x00", maxLogs)}, "found false, run_id 7"},
		"a newer run may yet write it":     {[]any{finished}, []any{going}, []string{"migrated 4 rows"}, "found false, run_id 7, pending"},
		"the first run still goes":         {nil, []any{going}, nil, "pending"},
		"nothing ever ran":                 {nil, nil, nil, ""},
	} {
		gh := watching(t)
		gh.at(ciRuns+query("status", "completed"), rows{in: "workflow_runs", all: c.finished})
		gh.at(ciRuns, rows{in: "workflow_runs", all: c.latest})
		reads(t, what, withLogs(gh, 7, logs(t, c.jobs...)), "run_log_contains", map[string]string{"workflow": "ci.yml", "text": text}, c.want)
	}
}

// spoilt is an archive that got broken on its way.
func spoilt(t *testing.T) []byte {
	t.Helper()
	var packed bytes.Buffer
	into := zip.NewWriter(&packed)
	f, err := into.CreateHeader(&zip.FileHeader{Name: "build/1_step.txt", Method: zip.Store})
	if err == nil {
		_, err = io.WriteString(f, "building")
	}
	if err = errors.Join(err, into.Close()); err != nil {
		t.Fatal(err)
	}
	return bytes.Replace(packed.Bytes(), []byte("building"), []byte("breaking"), 1)
}

// LOGS THAT CANNOT BE READ THROUGH SAY NOTHING: that the text is not there would be an
// answer about a part of them.
func TestLogsThatCannotBeReadThrough(t *testing.T) {
	bomb := logs(t, strings.Repeat("\x00", maxLogs/2), strings.Repeat("\x00", maxLogs/2+1))
	args := map[string]string{"repository": web, "workflow": "ci.yml", "text": "done"}
	of := func(packed []byte) http.Handler {
		gh := watching(t)
		runs := rows{in: "workflow_runs", all: []any{aRun(7, "completed", "success")}}
		gh.at(ciRuns, runs)
		gh.at(ciRuns+query("status", "completed"), runs)
		if packed == nil {
			gh.at("/actions/runs/7/logs", no{status: http.StatusGone, said: "Server Error"})
			return gh
		}
		return withLogs(gh, 7, packed)
	}
	for says, packed := range map[string][]byte{
		"they are longer than 64 MiB": bomb,
		"not a valid zip file":        []byte("<html>"),
		"checksum error":              spoilt(t),
	} {
		got, err := company(t, of(packed)).Check("run_log_contains", args)
		failed(t, err, says)
		if len(got.Values) != 0 {
			t.Errorf("%s, and it came to %v", says, got.Values)
		}
	}
	_, err := company(t, of(nil)).Check("run_log_contains", args)
	refused(t, err, "GitHub has the logs of run 7 in acme/web no longer.", "Run the workflow again")
}

// TestHowTheChecksWentTogether holds that one failure settles it, that a run which goes on
// leaves it open else, and that WHAT AN AGENT'S OWN APP REPORTED COUNTS FOR NOTHING.
func TestHowTheChecksWentTogether(t *testing.T) {
	actions, adas, bos := obj{"id": 15368, "slug": "github-actions"}, obj{"id": 101, "slug": "acme-ada"}, obj{"id": 102, "slug": "acme-bo"}
	passed, failure, going := ran(1, "build", "completed", "success", actions), ran(2, "test", "completed", "failure", actions), ran(3, "lint", "in_progress", "", actions)
	for what, c := range map[string]struct {
		runs []any
		want string
	}{
		"all passed":                      {[]any{passed, ran(4, "docs", "completed", "skipped", actions), ran(5, "size", "completed", "neutral", actions)}, "state success, total 3"},
		"one failed and one goes on":      {[]any{passed, failure, going}, "state failure, total 3"},
		"one goes on and one failed":      {[]any{going, failure}, "state failure, total 2"},
		"one goes on":                     {[]any{passed, going, passed}, "state pending, total 3, pending"},
		"one that waits for a person":     {[]any{passed, ran(6, "gate", "completed", "action_required", actions)}, "state failure, total 2"},
		"nobody has reported":             {nil, ""},
		"only the agents' apps have":      {[]any{ran(7, "mine", "completed", "success", adas), ran(8, "his", "completed", "failure", bos)}, ""},
		"an agent's app beside the build": {[]any{going, ran(9, "build", "completed", "failure", bos)}, "state pending, total 1, pending"},
	} {
		gh := watching(t)
		gh.at("/commits/release/1.2/check-runs"+query("filter", "latest"), rows{in: "check_runs", all: c.runs})
		reads(t, what, gh, "checks", map[string]string{"ref": "release/1.2"}, c.want)
	}
	gh := watching(t)
	gh.at("/commits/soon/check-runs"+query("filter", "latest"), no{status: http.StatusUnprocessableEntity, said: "No commit found for SHA: soon"})
	reads(t, "of a branch that is not there yet", gh, "checks", map[string]string{"ref": "soon"}, "")
}

// TestHowADeploymentStands holds that the newest deployment to the environment is read, by
// the newest that was reported on it.
func TestHowADeploymentStands(t *testing.T) {
	status := func(state string) any { return obj{"state": state, "updated_at": "2026-12-27T11:30:00+01:00"} }
	for what, c := range map[string]struct {
		statuses []any
		want     string
	}{
		"it came through":          {[]any{status("success"), status("in_progress")}, "changed_at 2026-12-27T10:30:00Z, commit " + newest + ", state success"},
		"it failed":                {[]any{status("error")}, "changed_at 2026-12-27T10:30:00Z, commit " + newest + ", state error"},
		"another took its place":   {[]any{status("inactive")}, "changed_at 2026-12-27T10:30:00Z, commit " + newest + ", state inactive"},
		"it goes on":               {[]any{status("in_progress")}, "changed_at 2026-12-27T10:30:00Z, commit " + newest + ", state in_progress, pending"},
		"it waits for a person":    {[]any{status("waiting")}, "changed_at 2026-12-27T10:30:00Z, commit " + newest + ", state waiting, pending"},
		"nobody has reported":      {nil, "commit " + newest + ", pending"},
		"a time that is not a one": {[]any{obj{"state": "success", "updated_at": "just now"}}, "commit " + newest + ", state success"},
	} {
		gh := watching(t)
		gh.at("/deployments"+query("environment", "EU west"), []any{obj{"id": 9, "sha": newest}, obj{"id": 8, "sha": older}})
		gh.at("/deployments/9/statuses", append([]any{}, c.statuses...))
		reads(t, what, gh, "deployment", map[string]string{"environment": "EU west"}, c.want)
	}
	gh := watching(t)
	gh.at("/deployments"+query("environment", "nowhere"), []any{})
	reads(t, "to one that nothing went to", gh, "deployment", map[string]string{"environment": "nowhere"}, "")
}

// A CHECK IS MADE AS THE FIRST APP THAT SHOWS IT, and only where none does is it refused,
// with what to give one of them.
func TestACheckIsMadeAsAnAppThatMay(t *testing.T) {
	works := rows{in: "workflow_runs", all: []any{aRun(8, "completed", "success")}}
	forbidden := no{status: http.StatusForbidden, said: "Resource not accessible by integration"}
	missing := no{status: http.StatusNotFound, said: "Not Found"}
	ok := "changed_at 2026-12-27T10:00:00Z, commit " + newest + ", state success"
	args := map[string]string{"repository": web, "workflow": "ci.yml"}
	for what, change := range map[string]func(*github){
		"the first may":                  func(g *github) { g.at(ciRuns, perApp{"adas-token": works}) },
		"the first lacks the permission": func(g *github) { g.installed(installed{may: "checks"}, installed{may: "actions"}) },
		"the first is suspended":         func(g *github) { g.answers["/app/installations/9001"].(obj)["suspended_at"] = "2026-12-01T00:00:00Z" },
		"the first's token carries less": func(g *github) { g.at(ciRuns, perApp{"adas-token": forbidden, "bos-token": works}) },
		"the first does not cover it": func(g *github) {
			g.at(ciRuns, perApp{"bos-token": works})
			g.at("", perApp{"bos-token": repository(web, nil)})
		},
		"the first's token is good no more": func(g *github) {
			g.at(ciRuns, perApp{"adas-token": no{status: http.StatusUnauthorized, said: "Bad credentials"}, "bos-token": works})
		},
	} {
		gh := watching(t)
		gh.at(ciRuns, works)
		change(gh)
		reads(t, what, gh, "workflow_run", args, ok)
	}
	for what, change := range map[string]func(*github){
		"neither holds the permission": func(g *github) { g.installed(installed{may: "checks"}, installed{may: "deployments"}) },
		"both are refused":             func(g *github) { g.at(ciRuns, forbidden) },
		"neither covers it":            func(g *github) { g.at(ciRuns, missing); g.at("", missing) },
	} {
		gh := watching(t)
		gh.at(ciRuns, works)
		change(gh)
		_, err := company(t, gh).Check("workflow_run", args)
		t.Log(what)
		refused(t, err, "GitHub lets no agent's app read this in acme/web.", "Give an agent that works in it Actions (Read-only)")
	}
	for at, answer := range map[string]any{
		ciRuns: no{status: http.StatusBadGateway, said: "Server Error"},
		"":     no{status: http.StatusBadGateway, said: "Server Error"}, // asked for where the workflow is not there
	} {
		gh := watching(t)
		gh.at(at, answer)
		_, err := company(t, gh).Check("workflow_run", args)
		failed(t, err, "Server Error")
	}
}

// TestWhichChecksAreOffered holds that a check is offered as long as any agent's app holds
// the permission that it takes.
func TestWhichChecksAreOffered(t *testing.T) {
	gh := newGitHub(t)
	gh.installed(installed{may: "actions"}, installed{may: "deployments"})
	engine := company(t, gh)
	for check, want := range map[string]bool{"workflow_run": true, "run_log_contains": true, "deployment": true, "checks": false} {
		if got, err := engine.Holds(check); err != nil || got != want {
			t.Errorf("%s is offered: %v (%v), want %v", check, got, err, want)
		}
	}
	gh.answers["/app/installations/9001"].(obj)["permissions"].(obj)["checks"] = "write"
	if got, err := engine.Holds("checks"); err != nil || !got {
		t.Errorf("an app that may write checks may not read them: %v (%v)", got, err)
	}
	gh.answers["/app/installations/9001"] = no{status: http.StatusBadGateway, said: "Server Error"}
	_, err := engine.Holds("workflow_run")
	failed(t, err, "Server Error")
}
