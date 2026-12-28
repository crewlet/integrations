package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// What a plan waits for, or an agent watches. Each is read as the first agent's app that
// holds the permission it takes and covers the repository.
var watched = map[string]module.Check{
	"workflow_run":     {Read: lastRun, Holds: mayRead(readsActions)},
	"run_log_contains": {Read: logsHold, Holds: mayRead(readsActions)},
	"checks":           {Read: cameTo, Holds: mayRead(readsChecks)},
	"deployment":       {Read: deployed, Holds: mayRead(readsDeployments)},
}

// permission is one that an app is given to read by: GitHub's name of it in an answer, and
// what its page on GitHub calls it.
type permission struct{ name, shown string }

var (
	readsActions     = permission{"actions", "Actions (Read-only)"}
	readsChecks      = permission{"checks", "Checks (Read-only)"}
	readsDeployments = permission{"deployments", "Deployments (Read-only)"}
)

func mayRead(p permission) func(context.Context, *module.Run, module.HoldsQuestion) (bool, error) {
	return func(ctx context.Context, run *module.Run, q module.HoldsQuestion) (bool, error) {
		for _, agent := range q.Agents {
			a, err := open(ctx, run.For(agent.Handle), q.Question, agent)
			if err != nil {
				return false, err
			}
			if a != nil && a.reads(p.name) {
				return true, nil
			}
		}
		return false, nil
	}
}

// look has read look at the repository that a check is about, as one app after another
// until one shows it. Nothing there is the empty answer.
func look(ctx context.Context, run *module.Run, q module.CheckQuestion, p permission, read func(asking) (module.CheckAnswer, error)) (module.CheckAnswer, error) {
	var none module.CheckAnswer
	repository := q.Args["repository"]
	for _, agent := range q.Agents {
		a, err := open(ctx, run.For(agent.Handle), q.Question, agent)
		if err != nil {
			return none, err
		}
		if a == nil || !a.reads(p.name) {
			continue
		}
		as := asking{api: a.api, who: agent.Handle, repository: repository}
		answer, err := read(as)
		if came(err, module.OutcomeGone) {
			// GitHub says the same of a repository that the app does not cover, and of a
			// workflow that the repository does not have.
			if err = as.get(ctx, as.path(""), nil, nil); err == nil {
				return none, nil
			}
		}
		if !hidden(err) {
			return answer, err
		}
	}
	return none, &module.Refused{Said: "GitHub lets no agent's app read this in " + repository + ".",
		Remedy: "Give an agent that works in it " + p.shown}
}

// completed is the status of a workflow's run that is over.
const completed = "completed"

// lately is a run of a workflow.
type lately struct {
	ID         int64  `json:"id"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Commit     string `json:"head_sha"`
	UpdatedAt  string `json:"updated_at"`
}

// newestRun is the last one of a workflow, on a branch and of those that are over where it is
// asked so, and nil where there is none.
func (a asking) newestRun(ctx context.Context, workflow, branch string, over bool) (*lately, error) {
	query := url.Values{"per_page": {"1"}}
	if branch != "" {
		query.Set("branch", branch)
	}
	if over {
		query.Set("status", completed)
	}
	var got struct {
		Runs []lately `json:"workflow_runs"`
	}
	if err := a.get(ctx, a.path("/actions/workflows/"+url.PathEscape(workflow)+"/runs"), query, &got); err != nil || len(got.Runs) == 0 {
		return nil, err
	}
	return &got.Runs[0], nil
}

// read is what a check says of what it found, without what has no value.
func read(pending bool, values map[string]string) module.CheckAnswer {
	return module.CheckAnswer{Values: says(values), Pending: pending}
}

func lastRun(ctx context.Context, run *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
	return look(ctx, run, q, readsActions, func(gh asking) (module.CheckAnswer, error) {
		last, err := gh.newestRun(ctx, q.Args["workflow"], q.Args["branch"], false)
		if err != nil || last == nil {
			return module.CheckAnswer{}, err
		}
		state := last.Status
		if state == completed {
			state = last.Conclusion
		}
		return read(last.Status != completed, map[string]string{"state": state, "commit": last.Commit, "changed_at": instant(last.UpdatedAt)}), nil
	})
}

// instant is a time of GitHub's as every check writes one, and empty for what is none.
func instant(of string) string {
	t, err := time.Parse(time.RFC3339, of)
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// logsHold looks for a text in the logs of a workflow's last run that is over. NO WORD OF
// THEM LEAVES THE PROGRAM, only whether the text is there.
func logsHold(ctx context.Context, run *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
	return look(ctx, run, q, readsActions, func(gh asking) (module.CheckAnswer, error) {
		over, err := gh.newestRun(ctx, q.Args["workflow"], "", true)
		if err != nil {
			return module.CheckAnswer{}, err
		}
		values, found := map[string]string{}, false
		if over != nil {
			if found, err = gh.logHas(ctx, over.ID, q.Args["text"]); err != nil {
				return module.CheckAnswer{}, err
			}
			values = map[string]string{"found": strconv.FormatBool(found), "run_id": strconv.FormatInt(over.ID, 10)}
		}
		if found {
			return read(false, values), nil
		}
		// THAT IT IS NOT THERE is only settled once no newer run is going, which may yet
		// write it.
		newest, err := gh.newestRun(ctx, q.Args["workflow"], "", false)
		if err != nil {
			return module.CheckAnswer{}, err
		}
		return read(newest != nil && newest.Status != completed, values), nil
	})
}

// maxLogs bounds what the logs of a run unpack to. CI's shrink to about an eighth, and the
// engine hands over 8 MiB at the most, so whatever came fits. What does not is made to
// unpack to a thousand times as much.
const maxLogs = 64 << 20

// logHas is whether a run's logs hold the text. GitHub answers with where an archive of them
// is, and the engine goes there.
//
// LOGS THAT ARE GONE ARE A REFUSAL: GitHub drops them after a while, and a check that found
// nothing there would be waited on for ever.
func (a asking) logHas(ctx context.Context, id int64, text string) (bool, error) {
	resp, err := a.open(ctx, http.MethodGet, a.path("/actions/runs/"+strconv.FormatInt(id, 10)+"/logs"), nil, nil, inJSON)
	if came(err, module.OutcomeGone) {
		return false, &module.Refused{Said: fmt.Sprintf("GitHub has the logs of run %d in %s no longer.", id, a.repository), Remedy: "Run the workflow again"}
	}
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	packed, err := io.ReadAll(resp.Body)
	if err != nil {
		return false, fmt.Errorf("reading the logs of run %d: %w", id, err)
	}
	archive, err := zip.NewReader(bytes.NewReader(packed), int64(len(packed)))
	if err != nil {
		return false, fmt.Errorf("the logs of run %d: %w", id, err)
	}
	left := int64(maxLogs)
	for _, f := range archive.File {
		in, err := f.Open()
		if err != nil {
			return false, fmt.Errorf("the logs of run %d: %w", id, err)
		}
		// One byte more than is left, to tell what ends there from what goes on.
		some := &io.LimitedReader{R: in, N: left + 1}
		found, err := holds(some, []byte(text))
		_ = in.Close()
		if left = some.N - 1; err == nil && !found && left < 0 {
			err = fmt.Errorf("they are longer than %d MiB", maxLogs>>20)
		}
		if err != nil {
			return false, fmt.Errorf("the logs of run %d: %w", id, err)
		}
		if found {
			return true, nil
		}
	}
	return false, nil
}

// holds is whether the text is in what r has. The end of each piece is looked at again with
// the next, since the text may stand across the two.
func holds(r io.Reader, text []byte) (bool, error) {
	buf := make([]byte, len(text)+64<<10)
	kept := 0
	for {
		n, err := r.Read(buf[kept:])
		have := buf[:kept+n]
		if bytes.Contains(have, text) {
			return true, nil
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		kept = copy(buf, have[max(0, len(have)-len(text)+1):])
	}
}

// cameTo is how all the check runs on a branch, a tag or a commit went. One that failed
// settles it, whatever the others come to.
//
// WHAT AN AGENT'S OWN APP REPORTED COUNTS FOR NOTHING: it may post a passing run on its own
// change.
func cameTo(ctx context.Context, run *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
	return look(ctx, run, q, readsChecks, func(gh asking) (module.CheckAnswer, error) {
		ref := q.Args["ref"]
		runs, err := list(ctx, gh.api, gh.path("/commits/"+refPath(ref)+"/check-runs"), url.Values{"filter": {"latest"}}, somePages,
			func(p struct {
				Runs []checkRun `json:"check_runs"`
			}) []checkRun {
				return p.Runs
			})
		if f, ok := errors.AsType[*fault](err); ok && f.status == http.StatusUnprocessableEntity {
			return module.CheckAnswer{}, nil // which GitHub says of a name that no commit has yet
		}
		if err != nil {
			return module.CheckAnswer{}, err
		}
		runs = slices.DeleteFunc(runs, func(r checkRun) bool {
			return slices.ContainsFunc(q.Agents, func(a module.Agent) bool {
				return a.Settings.Text("app_id") == strconv.FormatInt(r.App.ID, 10)
			})
		})
		if len(runs) == 0 {
			return module.CheckAnswer{}, nil
		}
		state := "success"
		for _, r := range runs {
			switch r.result() {
			case module.CodeFailed:
				state = "failure"
			case module.CodePending:
				if state == "success" {
					state = "pending"
				}
			}
		}
		return read(state == "pending", map[string]string{"state": state, "total": strconv.Itoa(len(runs))}), nil
	})
}

// deployed is how the last deployment to an environment stands.
func deployed(ctx context.Context, run *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
	return look(ctx, run, q, readsDeployments, func(gh asking) (module.CheckAnswer, error) {
		one := url.Values{"per_page": {"1"}}
		var last []struct {
			ID     int64  `json:"id"`
			Commit string `json:"sha"`
		}
		if err := gh.get(ctx, gh.path("/deployments"), url.Values{"environment": {q.Args["environment"]}, "per_page": one["per_page"]}, &last); err != nil || len(last) == 0 {
			return module.CheckAnswer{}, err
		}
		var stands []struct {
			State     string `json:"state"`
			UpdatedAt string `json:"updated_at"`
		}
		if err := gh.get(ctx, gh.path("/deployments/"+strconv.FormatInt(last[0].ID, 10)+"/statuses"), one, &stands); err != nil {
			return module.CheckAnswer{}, err
		}
		if len(stands) == 0 { // nobody has reported on it yet
			return read(true, map[string]string{"commit": last[0].Commit}), nil
		}
		result := states[stands[0].State]
		return read(result == "queued" || result == "running",
			map[string]string{"state": stands[0].State, "commit": last[0].Commit, "changed_at": instant(stands[0].UpdatedAt)}), nil
	})
}
