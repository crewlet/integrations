package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Who reports a check. GitLab requires a pipeline as a whole and never one of its jobs, so
// the pipeline is a check of its own beside them, and by another name than theirs, since a
// job can be called pipeline too.
const (
	thePipeline = "pipeline"
	byGitLab    = "gitlab"
	byJobs      = "gitlab-ci"
)

// rules are what a project requires of every merge.
type rules struct {
	// PipelineFirst is absent where GitLab doesn't show this account the project's settings.
	PipelineFirst *bool  `json:"only_allow_merge_if_pipeline_succeeds"`
	SkippedIsFine bool   `json:"allow_merge_on_skipped_pipeline"`
	Builds        string `json:"builds_access_level"` // `disabled` for a project without CI/CD
}

// pipeline is one run of a project's CI/CD.
type pipeline struct {
	ID     int64  `json:"id"`
	Commit string `json:"sha"`
	Ref    string `json:"ref"`
	Status string `json:"status"`
	Source string `json:"source"`
}

// job is one of a pipeline, or a status that somebody set beside the jobs.
type job struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	MayFail bool   `json:"allow_failure"`
	Author  person `json:"author"` // of a status alone
}

// beside are the pipelines that GitLab itself passes over when it says how a commit
// stands: they check nothing of it.
var beside = []string{
	"container_registry_push", "duo_workflow", "ondemand_dast_scan", "ondemand_dast_validation", "parent_pipeline",
	"pipeline_execution_policy_schedule", "security_orchestration_policy", "webide",
}

// codeChecks is what a branch requires before a merge, and what was reported on a commit.
//
// WHAT A JOB SAYS IS THE PIPELINE'S WORD, whoever pushed the commit that it ran for. A
// status that an account sets is that account's. Checks by services of others, which the
// highest plan has, belong to a merge request and not to a commit. GitLab holds the merge
// for them.
func codeChecks(ctx context.Context, run *module.Run, q module.CodeChecksQuestion) (module.CodeChecksAnswer, error) {
	gl := asAgent(run, q.CodeQuestion)
	a, err := gl.checks(ctx, q)
	return a, unseen(err, q.CodeQuestion, q.Repository)
}

func (gl api) checks(ctx context.Context, q module.CodeChecksQuestion) (a module.CodeChecksAnswer, err error) {
	var r rules
	if err = gl.get(ctx, projectPath(q.Repository), &r); err != nil {
		return a, err
	}
	a.Unsaid = r.PipelineFirst == nil
	if !a.Unsaid && *r.PipelineFirst {
		a.Required = []module.CodeRequired{{Name: thePipeline, By: byGitLab}}
	}
	if len(a.Required) == 0 && !q.Declared {
		return a, nil
	}
	commit := q.Commit
	if commit == "" {
		if commit, err = gl.tip(ctx, q.Repository, q.Branch); err != nil || commit == "" {
			return a, err
		}
	}
	all, err := gl.pipelines(ctx, q.Repository, commit)
	switch {
	case r.Builds == "disabled" && faultOf(err, module.OutcomeForbidden, module.OutcomeGone) != nil:
		return a, nil //nolint:nilerr // a project with its pipelines off has none to read
	case faultOf(err, module.OutcomeForbidden) != nil:
		a.Unread = []module.CodeUnread{{Needs: "the role Reporter in " + q.Repository + ", or a higher one"}}
		return a, nil //nolint:nilerr // it is told as what is unread
	case err != nil:
		return a, err
	}
	for _, p := range all {
		reports, err := gl.reports(ctx, q.Repository, p, r.SkippedIsFine)
		if err != nil {
			return a, err
		}
		a.Reports = append(a.Reports, reports...)
	}
	return a, nil
}

// pipelines are the newest ones of a commit, one of each kind on each branch: first those
// that GitLab judges its open merge requests by, then the newest.
//
// ONE FOR A MERGED RESULT IS NOT AMONG THE COMMIT'S OWN: it ran on a commit that GitLab
// made of this one and the branch it goes into. Only the merge request names it.
func (gl api) pipelines(ctx context.Context, repository, commit string) ([]pipeline, error) {
	at := projectPath(repository)
	own, err := list[pipeline](ctx, gl, at+"/pipelines?order_by=id&sort=desc&sha="+commit)
	if err != nil {
		return nil, err
	}
	requests, err := list[mergeRequest](ctx, gl, at+"/repository/commits/"+commit+"/merge_requests")
	if err != nil {
		return nil, err
	}
	var all []pipeline
	for _, m := range requests {
		if m.state() != module.CodeOpen || m.Head != commit {
			continue
		}
		if err := gl.get(ctx, mergeRequestPath(repository, m.IID), &m); err != nil {
			return nil, err
		}
		if m.Pipeline != nil {
			all = append(all, *m.Pipeline)
		}
	}
	var out []pipeline
	for _, p := range append(all, own...) {
		if !slices.Contains(beside, p.Source) && !slices.ContainsFunc(out, func(o pipeline) bool { return o.Source == p.Source && o.Ref == p.Ref }) {
			out = append(out, p)
		}
	}
	return out, nil
}

// reports are what one pipeline says: as a whole, each of its jobs, and the statuses that
// accounts set beside them.
func (gl api) reports(ctx context.Context, repository string, p pipeline, skippedIsFine bool) ([]module.CodeReport, error) {
	at := fmt.Sprintf("%s/pipelines/%d", projectPath(repository), p.ID)
	jobs, err := list[job](ctx, gl, at+"/jobs?include_retried=true")
	if err != nil {
		return nil, err
	}
	bridges, err := list[job](ctx, gl, at+"/bridges")
	if err != nil {
		return nil, err
	}
	jobs = append(jobs, bridges...)
	statuses, err := list[job](ctx, gl, fmt.Sprintf("%s/repository/commits/%s/statuses?pipeline_id=%d&all=true&order_by=id&sort=desc", projectPath(repository), p.Commit, p.ID))
	if err != nil {
		return nil, err
	}
	statuses = slices.DeleteFunc(statuses, func(s job) bool {
		return slices.ContainsFunc(jobs, func(j job) bool { return j.ID == s.ID })
	})
	newest := func(x, y job) int { return cmp.Compare(y.ID, x.ID) }
	slices.SortFunc(jobs, newest)
	slices.SortFunc(statuses, newest)
	jobs = lastOf(jobs, func(j job) string { return j.Name })
	statuses = lastOf(statuses, func(s job) string { return s.Name + "\x00" + s.Author.Username })

	out := whole(p, jobs, statuses, skippedIsFine)
	for _, j := range jobs {
		out = append(out, module.CodeReport{Name: j.Name, By: byJobs, Result: resultOf(j)})
	}
	for _, s := range statuses {
		out = append(out, module.CodeReport{Name: s.Name, By: s.Author.Username, Account: s.Author.Username, Result: resultOf(s)})
	}
	return out, nil
}

// lastOf keeps the first of each, which is the newest of one that was run again.
func lastOf(all []job, by func(job) string) []job {
	seen := map[string]bool{}
	return slices.DeleteFunc(all, func(j job) bool {
		was := seen[by(j)]
		seen[by(j)] = true
		return was
	})
}

// whole is what the pipeline says as one check.
//
// GITLAB'S OWN WORD IS NOT ENOUGH. A status takes the place of a job of the same name, so
// an agent could set one over a job that failed, and the pipeline would pass. It passes
// here only where its jobs do as well. A pipeline of statuses alone is what the accounts
// say who set them, each for itself and the worst first.
func whole(p pipeline, jobs, statuses []job, skippedIsFine bool) []module.CodeReport {
	if p.Source != "external" {
		result := worst(resultOf(job{Status: p.Status}), allOf(jobs))
		if p.Status == "skipped" && !skippedIsFine {
			result = module.CodeFailed
		}
		return []module.CodeReport{{Name: thePipeline, By: byGitLab, Result: result}}
	}
	by := map[string][]job{}
	for _, s := range statuses {
		by[s.Author.Username] = append(by[s.Author.Username], s)
	}
	var out []module.CodeReport
	for who, set := range by {
		out = append(out, module.CodeReport{Name: thePipeline, By: byGitLab, Account: who, Result: allOf(set)})
	}
	slices.SortFunc(out, func(x, y module.CodeReport) int {
		return cmp.Or(cmp.Compare(badness[y.Result], badness[x.Result]), strings.Compare(x.Account, y.Account))
	})
	return out
}

// badness orders the results. One that was skipped is as good as one that passed.
var badness = map[module.CodeResult]int{module.CodePending: 1, module.CodeFailed: 2}

func worst(x, y module.CodeResult) module.CodeResult {
	if badness[y] > badness[x] {
		return y
	}
	return x
}

// allOf is what these jobs come to. One that may fail keeps nothing back.
func allOf(jobs []job) module.CodeResult {
	result := module.CodePassed
	for _, j := range jobs {
		if one := resultOf(j); !j.MayFail || one != module.CodeFailed {
			result = worst(result, one)
		}
	}
	return result
}

// resultOf is how a job, a status or a pipeline ended. One that waits for a person is not
// needed where it may fail, which is how GitLab marks a job that is only there to be used.
func resultOf(j job) module.CodeResult {
	switch j.Status {
	case "success":
		return module.CodePassed
	case "failed", "canceled":
		return module.CodeFailed
	case "skipped":
		return module.CodeSkipped
	case "manual":
		if j.MayFail {
			return module.CodeSkipped
		}
	}
	return module.CodePending
}
