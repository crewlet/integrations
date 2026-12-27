package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// code is what the company's rules about its code rest on. Each question is about one
// agent and is asked with the account of that agent alone.
var code = module.Code{
	Change: codeChange, Checks: codeChecks, Contains: codeContains, Merge: codeMerge,
	Repositories: codeRepositories, Branches: codeBranches,
	Commit: codeCommit, Files: codeFiles, File: codeFile,
}

// unseen is err as a no to this agent's account, where it was one: GitLab says that a
// project is not there to whoever may not see it.
func unseen(err error, q module.CodeQuestion, repository string) error {
	if no := faultOf(err, module.OutcomeRefused); no != nil {
		return &module.Refused{
			Said:   "GitLab refused the access token of " + q.Agent.Name + no.reason(),
			Remedy: "Make a new access token for " + q.Agent.Name,
		}
	}
	if no := faultOf(err, module.OutcomeForbidden); no != nil {
		return &module.Refused{
			Said:   q.Agent.Name + " may not look at this in " + repository + no.reason(),
			Remedy: "Give " + q.Agent.Name + " a higher role in " + repository,
		}
	}
	if no := faultOf(err, module.OutcomeGone); no != nil {
		return &module.Refused{Said: q.Agent.Name + " doesn't see this in " + repository + no.reason()}
	}
	return err
}

// person is an account as the events name it.
type person struct {
	Username string `json:"username"`
}

// mergeRequest is one as GitLab has it.
type mergeRequest struct {
	IID     int       `json:"iid"`
	Title   string    `json:"title"`
	State   string    `json:"state"`
	Merged  time.Time `json:"merged_at"`
	Closed  time.Time `json:"closed_at"`
	Author  person    `json:"author"`
	Draft   bool      `json:"draft"`
	Head    string    `json:"sha"`
	Base    string    `json:"target_branch"`
	Labels  []string  `json:"labels"`
	Merges  string    `json:"detailed_merge_status"`
	Itself  bool      `json:"merge_when_pipeline_succeeds"`
	Squash  bool      `json:"squash_on_merge"`
	Changes string    `json:"changes_count"` // "1000+" where GitLab keeps no more

	MergeCommit  string `json:"merge_commit_sha"`
	SquashCommit string `json:"squash_commit_sha"`

	Pipeline *pipeline `json:"head_pipeline"`
}

func mergeRequestPath(repository string, number int) string {
	return projectPath(repository) + "/merge_requests/" + strconv.Itoa(number)
}

func (m mergeRequest) state() module.CodeState {
	switch m.State {
	case "merged":
		return module.CodeMerged
	case "closed":
		return module.CodeClosed
	}
	return module.CodeOpen // `locked` is one that is being merged.
}

// mergedAs is the commit that the branch moved to. A project that only moves its branches
// forward makes none for the merge, so it is the squashed one there, or the change's own.
func (m mergeRequest) mergedAs() string {
	for _, commit := range []string{m.MergeCommit, m.SquashCommit, m.Head} {
		if commit != "" {
			return commit
		}
	}
	return ""
}

// merges is whether GitLab would merge it now, and its own word for what is in the way.
func (m mergeRequest) merges() (module.CodeMerging, string) {
	switch m.Merges {
	case "", "unchecked", "checking", "preparing", "approvals_syncing", "not_open":
		return "", "" // It has not said, or there is nothing left to merge.
	case "mergeable":
		return module.MergesClean, ""
	case "conflict":
		return module.MergesConflict, "conflict"
	}
	return module.MergesHeld, strings.ReplaceAll(m.Merges, "_", " ")
}

// codeChange is how a merge request stands.
func codeChange(ctx context.Context, run *module.Run, q module.CodeChangeQuestion) (module.CodeChangeAnswer, error) {
	gl, at := asAgent(run, q.CodeQuestion), mergeRequestPath(q.Repository, q.Number)
	var m mergeRequest
	if err := gl.get(ctx, at, &m); err != nil {
		return module.CodeChangeAnswer{}, unseen(err, q.CodeQuestion, q.Repository)
	}
	a := module.CodeChangeAnswer{
		Title: m.Title, State: m.state(), Author: m.Author.Username, Draft: m.Draft,
		Head: m.Head, Base: m.Base, Labels: m.Labels,
	}
	switch a.State {
	case module.CodeMerged:
		a.At, a.MergedAs = m.Merged, m.mergedAs()
	case module.CodeClosed:
		a.At = m.Closed
	case module.CodeOpen:
		if a.Head == "" {
			return module.CodeChangeAnswer{}, &module.Refused{Said: fmt.Sprintf("%s!%d has no commit", q.Repository, q.Number)}
		}
		a.Merges, a.Why = m.merges()
	}
	if q.Reviews {
		a.MergesItself = a.State == module.CodeOpen && m.Itself
		if err := gl.reviews(ctx, at, m.Head, &a); err != nil {
			return module.CodeChangeAnswer{}, unseen(err, q.CodeQuestion, q.Repository)
		}
	}
	if q.Files {
		if err := gl.paths(ctx, at, m.Changes, &a); err != nil {
			return module.CodeChangeAnswer{}, unseen(err, q.CodeQuestion, q.Repository)
		}
	}
	return a, nil
}

// reviews says who was asked for a review and who gave one of head.
//
// GITLAB TIES NO REVIEW TO A COMMIT, and unless a project takes approvals back at each
// push, one of last week stands for what was pushed today. So a review is one of head only
// where it was given after head came.
func (gl api) reviews(ctx context.Context, at, head string, a *module.CodeChangeAnswer) error {
	came, err := gl.since(ctx, at, head)
	if err != nil {
		return err
	}
	var approvals struct {
		By []struct {
			User person    `json:"user"`
			At   time.Time `json:"approved_at"` // not there before GitLab 18.4
		} `json:"approved_by"`
	}
	if err := gl.get(ctx, at+"/approvals", &approvals); err != nil {
		return err
	}
	for _, one := range approvals.By {
		if !came.IsZero() && !one.At.Before(came) {
			a.Approved = append(a.Approved, one.User.Username)
		}
	}
	a.Reviewed = slices.Clone(a.Approved)

	reviewers, err := list[struct {
		User  person `json:"user"`
		State string `json:"state"`
	}](ctx, gl, at+"/reviewers")
	if err != nil {
		return err
	}
	var gave []string
	for _, one := range reviewers {
		switch one.State {
		case "unreviewed", "review_started":
			a.WaitsFor = append(a.WaitsFor, one.User.Username)
		case "reviewed", "requested_changes", "unapproved":
			gave = append(gave, one.User.Username)
		}
	}
	if len(gave) == 0 || came.IsZero() {
		return nil
	}
	wrote, err := gl.wrote(ctx, at, came)
	if err != nil {
		return err
	}
	for _, who := range gave {
		if wrote[who] && !slices.Contains(a.Reviewed, who) {
			a.Reviewed = append(a.Reviewed, who)
		}
	}
	return nil
}

// since is when head became the newest commit, and zero where GitLab has not kept that yet.
// Another version with the same head is one whose base moved.
func (gl api) since(ctx context.Context, at, head string) (time.Time, error) {
	versions, err := list[struct {
		Head string    `json:"head_commit_sha"`
		At   time.Time `json:"created_at"`
	}](ctx, gl, at+"/versions")
	if err != nil {
		return time.Time{}, err
	}
	var came time.Time
	for _, v := range versions { // the newest first
		if v.Head != head {
			break
		}
		came = v.At
	}
	return came, nil
}

// mostNotes is how many pages of notes are read for who wrote one since the newest commit.
const mostNotes = 5

// wrote are those who left a note since then. A review leaves one, whatever it says.
func (gl api) wrote(ctx context.Context, at string, since time.Time) (map[string]bool, error) {
	all := map[string]bool{}
	for page := 1; page <= mostNotes; page++ {
		var notes []struct {
			Author person    `json:"author"`
			At     time.Time `json:"created_at"`
		}
		err := gl.get(ctx, fmt.Sprintf("%s/notes?order_by=created_at&sort=desc&per_page=%d&page=%d", at, rowsAPage, page), &notes)
		if err != nil {
			return nil, err
		}
		for _, n := range notes {
			if n.At.Before(since) {
				return all, nil
			}
			all[n.Author.Username] = true
		}
		if len(notes) < rowsAPage {
			break
		}
	}
	return all, nil
}

// paths says which files it touches. They are whole where they are as many as GitLab
// counted, which writes a plus behind the number where it stopped counting.
func (gl api) paths(ctx context.Context, at, counted string, a *module.CodeChangeAnswer) error {
	files, err := list[struct {
		Old string `json:"old_path"`
		New string `json:"new_path"`
	}](ctx, gl, at+"/diffs")
	if err != nil {
		return err
	}
	for _, f := range files {
		for _, path := range []string{f.Old, f.New} {
			if path != "" && !slices.Contains(a.Paths[max(0, len(a.Paths)-1):], path) {
				a.Paths = append(a.Paths, path)
			}
		}
	}
	a.Whole = counted == strconv.Itoa(len(files)) || counted == "" && len(files) == 0
	return nil
}

// codeMerge merges a merge request at one commit and no other, which GitLab compares
// itself as it merges.
func codeMerge(ctx context.Context, run *module.Run, q module.CodeMergeQuestion) (module.CodeMergeAnswer, error) {
	gl, at := asAgent(run, q.CodeQuestion), mergeRequestPath(q.Repository, q.Number)
	var m mergeRequest
	if err := gl.get(ctx, at, &m); err != nil {
		return module.CodeMergeAnswer{}, unseen(err, q.CodeQuestion, q.Repository)
	}
	switch {
	case m.state() != module.CodeOpen:
		return module.CodeMergeAnswer{NotMade: module.NotMadeHeld}, nil
	case m.Head != q.Head:
		return module.CodeMergeAnswer{NotMade: module.NotMadeMoved}, nil
	}
	// Whether the commits become one is a setting of the merge request's, which the
	// project may have fixed for all of them. GitLab passes over a `squash` of false in
	// the merge itself.
	if squash := q.Method == "squash"; m.Squash != squash {
		if err := gl.call(ctx, http.MethodPut, at, map[string]any{"squash": squash}, &m); err != nil {
			return module.CodeMergeAnswer{}, unmerged(err, q, m.Base)
		}
		if m.Squash != squash {
			always, instead := "always squashes", "squash"
			if squash {
				always, instead = "never squashes", "merge"
			}
			return module.CodeMergeAnswer{}, &module.Refused{
				Said:   q.Repository + " " + always + " the commits of a merge request",
				Remedy: "Merge it with the method " + instead + ", or change that in the project's settings",
			}
		}
	}
	err := gl.call(ctx, http.MethodPut, at+"/merge", map[string]any{"sha": q.Head}, &m)
	if no, ok := errors.AsType[*fault](err); ok {
		switch no.status {
		case http.StatusConflict: // The sha is not that of the newest commit.
			return module.CodeMergeAnswer{NotMade: module.NotMadeMoved}, nil
		case http.StatusMethodNotAllowed, http.StatusNotAcceptable, http.StatusUnprocessableEntity:
			return module.CodeMergeAnswer{NotMade: module.NotMadeHeld}, nil
		}
	}
	if err != nil {
		return module.CodeMergeAnswer{}, unmerged(err, q, m.Base)
	}
	if m.state() != module.CodeMerged {
		return module.CodeMergeAnswer{}, fmt.Errorf("GitLab took the merge of %s!%d, which is %s now", q.Repository, q.Number, m.State)
	}
	return module.CodeMergeAnswer{Commit: m.mergedAs()}, nil
}

// unmerged is err as why this account may not merge. GitLab answers that with the status
// of a bad token, which this one is not: it has just read the merge request.
func unmerged(err error, q module.CodeMergeQuestion, base string) error {
	no := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden)
	if no == nil {
		return unseen(err, q.CodeQuestion, q.Repository)
	}
	return &module.Refused{
		Said:   fmt.Sprintf("%s may not merge into %s of %s%s", q.Agent.Name, base, q.Repository, no.reason()),
		Remedy: fmt.Sprintf("Give %s a role in %s that may merge into %s", q.Agent.Name, q.Repository, base),
	}
}

// codeContains is whether one commit is in the history of another, or of a branch.
func codeContains(ctx context.Context, run *module.Run, q module.CodeContainsQuestion) (bool, error) {
	gl, of := asAgent(run, q.CodeQuestion), q.Commit
	if of == "" {
		tip, err := gl.tip(ctx, q.Repository, q.Branch)
		if err != nil {
			return false, unseen(err, q.CodeQuestion, q.Repository)
		}
		if tip == "" {
			return false, nil
		}
		of = tip
	}
	if of == q.Ancestor {
		return true, nil
	}
	var shared struct {
		ID string `json:"id"`
	}
	refs := url.Values{"refs[]": {q.Ancestor, of}}
	err := gl.get(ctx, projectPath(q.Repository)+"/repository/merge_base?"+refs.Encode(), &shared)
	if no, ok := errors.AsType[*fault](err); ok {
		// Two histories may share nothing, and an ancestor that the repository doesn't
		// have is in none of its.
		if no.outcome == module.OutcomeGone && strings.Contains(no.said, "Merge Base") ||
			no.status == http.StatusBadRequest && strings.Contains(no.said, "Could not find") && !strings.Contains(no.said, of) {
			return false, nil
		}
	}
	if err != nil {
		return false, unseen(err, q.CodeQuestion, q.Repository)
	}
	return shared.ID == q.Ancestor, nil
}

// tip is the newest commit of a branch, and empty where there is no such branch.
func (gl api) tip(ctx context.Context, repository, branch string) (string, error) {
	var b struct {
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	err := gl.get(ctx, projectPath(repository)+"/repository/branches/"+url.PathEscape(branch), &b)
	// It says the same of a project that this account does not see, by another name.
	if no := faultOf(err, module.OutcomeGone); no != nil && strings.Contains(no.said, "Branch") {
		return "", nil
	}
	return b.Commit.ID, err
}

// codeRepositories are the projects that this account is a member of, by itself or by a
// group. GITLAB'S TIME OF THE LAST ACTIVITY IS NO STAMP: it moves once an hour at the
// most, so a second push would look like none.
func codeRepositories(ctx context.Context, run *module.Run, q module.CodeQuestion) ([]module.CodeRepository, error) {
	all, err := list[project](ctx, asAgent(run, q), "/projects?membership=true&order_by=id&sort=asc")
	if err != nil {
		return nil, unseen(err, q, "GitLab")
	}
	out := make([]module.CodeRepository, 0, len(all))
	for _, p := range all {
		out = append(out, module.CodeRepository{Path: p.Path, Branch: p.Branch, Archived: p.Archived})
	}
	return out, nil
}

// mostBranches is how many branches an answer has.
const mostBranches = 500

// codeBranches are a repository's branches.
func codeBranches(ctx context.Context, run *module.Run, q module.CodeBranchesQuestion) (module.CodeBranchesAnswer, error) {
	gl, a := asAgent(run, q.CodeQuestion), module.CodeBranchesAnswer{Branches: []string{}}
	for page := 1; ; page++ {
		var rows []struct {
			Name string `json:"name"`
		}
		err := gl.get(ctx, fmt.Sprintf("%s/repository/branches?per_page=%d&page=%d", projectPath(q.Repository), rowsAPage, page), &rows)
		if err != nil {
			return module.CodeBranchesAnswer{}, unseen(err, q.CodeQuestion, q.Repository)
		}
		for _, b := range rows {
			if len(a.Branches) == mostBranches {
				a.More = true
				return a, nil
			}
			a.Branches = append(a.Branches, b.Name)
		}
		if len(rows) < rowsAPage {
			return a, nil
		}
	}
}
