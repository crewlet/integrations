package main

import (
	"cmp"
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

// asking is GitHub as the app of the agent sees it whom a question about code is about.
type asking struct {
	api
	who, repository string
}

func askingOf(run *module.Run, q module.CodeQuestion, repository string) asking {
	return asking{api: apiOf(run, q.Question, "agent"), who: q.Agent.Handle, repository: repository}
}

// path is where the API has something of the repository's.
func (a asking) path(of string) string { return "/repos/" + refPath(a.repository) + of }

// no is err as the engine is to hear it: a refusal where another agent's app might get an
// answer, and err itself where anybody's would meet the same. needs is what would let this
// one.
func (a asking) no(err error, what, needs string) error {
	f, ok := errors.AsType[*fault](err)
	if !ok {
		return err
	}
	switch f.outcome {
	case module.OutcomeGone:
		// GitHub says the same of what it hides from an app and of what there is not.
		return &module.Refused{Said: fmt.Sprintf("GitHub does not show the app of %s %s.", a.who, what)}
	case module.OutcomeForbidden:
		return &module.Refused{Said: said("GitHub refuses the app of "+a.who+" "+what, f), Remedy: "Give its app " + needs}
	case module.OutcomeRefused:
		return &module.Refused{Said: said("GitHub gives the app of "+a.who+" no access", f)}
	}
	return err
}

// said is a sentence with GitHub's own words behind it, where it gave any.
func said(sentence string, f *fault) string {
	if words := strings.TrimRight(strings.TrimSpace(f.said), "."); words != "" {
		sentence += ": " + words
	}
	return sentence + "."
}

// The permissions of an app that these questions need, as its page on GitHub names them.
const (
	readsPulls   = "Pull requests (Read-only)"
	readsCode    = "Contents (Read-only)"
	mergesPulls  = "Contents (Read and write), and let the rules of the branch have it merge"
	readsNothing = "a repository to work on"
)

type account struct {
	Login string `json:"login"`
	Type  string `json:"type"` // "User" of a person's
}

// pull is a pull request as GitHub tells of it.
type pull struct {
	Title    string    `json:"title"`
	State    string    `json:"state"`
	Merged   bool      `json:"merged"`
	MergedAt time.Time `json:"merged_at"`
	ClosedAt time.Time `json:"closed_at"`
	MergedAs string    `json:"merge_commit_sha"`
	Draft    bool      `json:"draft"`
	Author   account   `json:"user"`
	Head     struct {
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`

	// Mergeable is nil while GitHub is still working it out, after a push or a first look.
	Mergeable *bool  `json:"mergeable"`
	How       string `json:"mergeable_state"`
	Labels    []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Added    int       `json:"additions"`
	Removed  int       `json:"deletions"`
	WaitsFor []account `json:"requested_reviewers"`
	Teams    []struct {
		Slug string `json:"slug"`
	} `json:"requested_teams"`
	MergesItself *struct{} `json:"auto_merge"`
}

// review is one that was given.
type review struct {
	By     account `json:"user"`
	State  string  `json:"state"`
	Commit string  `json:"commit_id"`
}

// How many pages are read of a listing at the most, and it fails where there are more.
const (
	somePages       = 10  // of a change's reviews, of a commit's reports and of a branch's rules
	repositoryPages = 100 // the 10,000 that the engine takes
)

// change reads how a pull request stands.
//
// EVERY FACT IS ABOUT ONE COMMIT, though they come in several answers: a review counts for
// the commit it was given for, and the merge names the head that was read here.
func change(ctx context.Context, run *module.Run, q module.CodeChangeQuestion) (module.CodeChangeAnswer, error) {
	gh := askingOf(run, q.CodeQuestion, q.Repository)
	at := gh.path("/pulls/" + strconv.Itoa(q.Number))
	var p pull
	var given []review
	var paths []string
	var whole bool
	reads := []func() error{func() error { return gh.get(ctx, at, nil, &p) }}
	if q.Reviews {
		reads = append(reads, func() (err error) {
			given, err = list(ctx, gh.api, at+"/reviews", nil, somePages, itself[review])
			return err
		})
	}
	if q.Files {
		reads = append(reads, func() (err error) {
			paths, whole, err = gh.touched(ctx, at)
			return err
		})
	}
	if err := together(reads...); err != nil {
		return module.CodeChangeAnswer{}, gh.no(err, fmt.Sprintf("%s#%d", q.Repository, q.Number), readsPulls)
	}
	answer := p.stands()
	answer.Paths, answer.Whole = paths, whole
	if q.Reviews && answer.State == module.CodeOpen {
		answer.WaitsFor, answer.MergesItself = p.waitsFor(), p.MergesItself != nil
		answer.Reviewed, answer.Approved = judged(given, p.Head.SHA)
	}
	return answer, nil
}

// stands is what the pull request says by itself.
func (p pull) stands() module.CodeChangeAnswer {
	answer := module.CodeChangeAnswer{
		Title: p.Title, State: module.CodeState(p.State), Author: p.Author.Login, Draft: p.Draft, Head: p.Head.SHA, Base: p.Base.Ref,
		Added: p.Added, Removed: p.Removed, Merges: p.merges(), Why: p.How,
	}
	switch {
	case p.Merged: // GitHub says of it that it is closed, too
		answer.State, answer.At, answer.MergedAs = module.CodeMerged, p.MergedAt, p.MergedAs
	case answer.State == module.CodeClosed:
		answer.At = p.ClosedAt
	}
	for _, l := range p.Labels {
		answer.Labels = append(answer.Labels, l.Name)
	}
	return answer
}

func (p pull) merges() module.CodeMerging {
	switch {
	case p.Mergeable == nil:
		return ""
	case !*p.Mergeable, p.How == "dirty":
		return module.MergesConflict
	case p.How == "blocked", p.How == "behind":
		return module.MergesHeld
	}
	return module.MergesClean
}

// waitsFor are the accounts and teams that were asked for a review and gave none.
func (p pull) waitsFor() []string {
	var out []string
	for _, a := range p.WaitsFor {
		out = append(out, a.Login)
	}
	for _, t := range p.Teams {
		out = append(out, "team:"+t.Slug)
	}
	return out
}

// judged are who reviewed the commit head, and whose latest word approves it.
//
// THE LATEST COUNTS, in the order that GitHub lists them: asking for changes takes an
// approval back, and so does a dismissal. A comment says neither, and leaves it. The engine
// passes over the author's own.
func judged(given []review, head string) (reviewed, approved []string) {
	latest := map[string]review{}
	for _, r := range given {
		who := r.By.Login
		if who == "" { // an account that is gone
			continue
		}
		switch r.State {
		case "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
			latest[who] = r
		}
		if r.Commit == head && r.State != "DISMISSED" && r.State != "PENDING" && !slices.Contains(reviewed, who) {
			reviewed = append(reviewed, who)
		}
	}
	for who, r := range latest {
		if r.State == "APPROVED" && r.Commit == head {
			approved = append(approved, who)
		}
	}
	slices.Sort(approved)
	return reviewed, approved
}

// filePages is how far GitHub lists the files of a pull request: 3000 of them, and it does
// not say that there are more.
const filePages = 30

// touched are the paths of a pull request's files, a renamed one's old one too, and whether
// these are all.
func (a asking) touched(ctx context.Context, at string) (paths []string, whole bool, err error) {
	for number := 1; number <= filePages; number++ {
		var rows []struct {
			Name string `json:"filename"`
			Was  string `json:"previous_filename"`
		}
		if err := a.get(ctx, at+"/files", page(nil, number), &rows); err != nil {
			return nil, false, err
		}
		for _, f := range rows {
			paths = append(paths, f.Name)
			if f.Was != "" {
				paths = append(paths, f.Was)
			}
		}
		if len(rows) < aPage {
			return paths, true, nil
		}
	}
	return paths, false, nil
}

// protected is a branch, with what its own protection requires.
type protected struct {
	Commit struct {
		SHA string `json:"sha"`
	} `json:"commit"`
	Protected  bool `json:"protected"`
	Protection *struct {
		Checks *struct {
			Enforced string   `json:"enforcement_level"`
			Names    []string `json:"contexts"`
			Checks   []struct {
				Name string `json:"context"`
				App  *int64 `json:"app_id"`
			} `json:"checks"`
		} `json:"required_status_checks"`
	} `json:"protection"`
}

// rule is one that a ruleset has for a branch.
type rule struct {
	Type       string `json:"type"`
	Parameters struct {
		Checks []struct {
			Name string `json:"context"`
			App  *int64 `json:"integration_id"`
		} `json:"required_status_checks"`
	} `json:"parameters"`
}

// checks reads what a branch requires, and what was reported on a commit.
func checks(ctx context.Context, run *module.Run, q module.CodeChecksQuestion) (module.CodeChecksAnswer, error) {
	gh := askingOf(run, q.CodeQuestion, q.Repository)
	b, required, said, err := gh.requires(ctx, q.Branch)
	if err != nil {
		return module.CodeChecksAnswer{}, gh.no(err, "the branch "+q.Branch+" of "+q.Repository, readsCode)
	}
	answer := module.CodeChecksAnswer{Required: required, Unsaid: !said}
	if len(required) == 0 && !q.Declared {
		return answer, nil
	}
	commit := cmp.Or(q.Commit, b.Commit.SHA)
	answer.Reports, answer.Unread, err = gh.reports(ctx, commit, required)
	if err != nil {
		return module.CodeChecksAnswer{}, gh.no(err, "the commit "+commit+" of "+q.Repository, readsCode)
	}
	return answer, nil
}

// requires is what a branch requires, from the two places where GitHub has it: the branch's
// own protection, and the rulesets that are for it. A change needs what either of them says.
// said is false where GitHub keeps to itself what the protection is.
func (a asking) requires(ctx context.Context, branch string) (b protected, required []module.CodeRequired, said bool, err error) {
	var rules []rule
	err = together(func() error {
		return a.get(ctx, a.path("/branches/"+url.PathEscape(branch)), nil, &b)
	}, func() (err error) {
		rules, err = list(ctx, a.api, a.path("/rules/branches/"+url.PathEscape(branch)), nil, somePages, itself[rule])
		if came(err, module.OutcomeGone) || planLacks(err) {
			return nil // A GitHub without rulesets, or a plan without them, enforces none.
		}
		return err
	})
	if err != nil {
		return protected{}, nil, false, err
	}
	if b.Protected && b.Protection == nil {
		return b, nil, false, nil
	}
	need := func(name string, app *int64) {
		r := module.CodeRequired{Name: name}
		if app != nil && *app > 0 { // -1 is any app, as none is
			r.By = strconv.FormatInt(*app, 10)
		}
		if name != "" && !slices.Contains(required, r) {
			required = append(required, r)
		}
	}
	if b.Protected && b.Protection.Checks != nil && b.Protection.Checks.Enforced != "off" {
		bound := map[string]bool{}
		for _, c := range b.Protection.Checks.Checks {
			need(c.Name, c.App)
			bound[c.Name] = true
		}
		for _, name := range b.Protection.Checks.Names { // the older spelling of the same list
			if !bound[name] {
				need(name, nil)
			}
		}
	}
	for _, r := range rules {
		if r.Type == "required_status_checks" {
			for _, c := range r.Parameters.Checks {
				need(c.Name, c.App)
			}
		}
	}
	return b, required, true, nil
}

// checkRun is what an app reports of one check.
type checkRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Commit     string `json:"head_sha"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	App        struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
	} `json:"app"`
}

func (r checkRun) result() module.CodeResult {
	switch {
	case r.Status != "completed":
		return module.CodePending
	case r.Conclusion == "success":
		return module.CodePassed
	case r.Conclusion == "neutral", r.Conclusion == "skipped":
		return module.CodeSkipped
	}
	return module.CodeFailed
}

// commitStatus is the older way to report a check, which names nobody's app.
type commitStatus struct {
	Name  string  `json:"context"`
	State string  `json:"state"`
	By    account `json:"creator"`
}

func (s commitStatus) result() module.CodeResult {
	switch s.State {
	case "success":
		return module.CodePassed
	case "pending":
		return module.CodePending
	}
	return module.CodeFailed
}

// reports are what was said of a commit, and what of it this app may not read.
//
// THE OLDER STATUSES ARE READ WHERE ONE COULD COUNT ALONE: they don't say which app they
// are from, so a check that has to come from one app is never met by them.
func (a asking) reports(ctx context.Context, commit string, required []module.CodeRequired) (all []module.CodeReport, unread []module.CodeUnread, err error) {
	at := a.path("/commits/" + url.PathEscape(commit))
	var runs []checkRun
	var statuses []commitStatus
	var noRuns, noStatuses bool
	reads := []func() error{func() (err error) {
		runs, err = list(ctx, a.api, at+"/check-runs", url.Values{"filter": {"latest"}}, somePages,
			func(p struct {
				Runs []checkRun `json:"check_runs"`
			}) []checkRun {
				return p.Runs
			})
		if noRuns = came(err, module.OutcomeForbidden); noRuns {
			return nil
		}
		return err
	}}
	if slices.ContainsFunc(required, func(r module.CodeRequired) bool { return r.By == "" }) {
		reads = append(reads, func() (err error) {
			statuses, err = list(ctx, a.api, at+"/statuses", nil, somePages, itself[commitStatus])
			if noStatuses = came(err, module.OutcomeForbidden); noStatuses {
				return nil
			}
			return err
		})
	}
	if err := together(reads...); err != nil {
		return nil, nil, err
	}
	if noRuns {
		unread = append(unread, module.CodeUnread{Needs: "Checks"})
	}
	if noStatuses {
		unread = append(unread, module.CodeUnread{Needs: "Commit statuses", Unnamed: true})
	}
	// The newest first: GitHub numbers the runs as they come.
	slices.SortFunc(runs, func(a, b checkRun) int { return cmp.Compare(b.ID, a.ID) })
	for _, r := range runs {
		report := module.CodeReport{Name: r.Name, Result: r.result()}
		if r.App.Slug != "" {
			report.By, report.Account = strconv.FormatInt(r.App.ID, 10), botOf(r.App.Slug)
		}
		if r.Commit == commit && counts(report) {
			all = append(all, report)
		}
	}
	for _, s := range statuses { // which GitHub lists so
		if report := (module.CodeReport{Name: s.Name, Account: s.By.Login, Result: s.result()}); counts(report) {
			all = append(all, report)
		}
	}
	return all, unread, nil
}

// counts is whether a report is told. GOOD NEWS HAS TO SAY WHOSE IT IS, since what an agent
// reports of its own work counts for nothing: GitHub leaves out an app or an account that is
// gone.
func counts(r module.CodeReport) bool {
	return r.Name != "" && (r.Account != "" || r.Result == module.CodeFailed || r.Result == module.CodePending)
}

// botOf is the account that an app acts as.
func botOf(slug string) string { return slug + "[bot]" }

// contains is whether a commit is in the history of another, or of a branch.
func contains(ctx context.Context, run *module.Run, q module.CodeContainsQuestion) (bool, error) {
	gh := askingOf(run, q.CodeQuestion, q.Repository)
	commit := q.Commit
	if commit == "" {
		// A NAME WOULD NOT DO in the comparison: GitHub takes a tag of that name before the
		// branch, and whoever may push can make one.
		tip, err := gh.tip(ctx, q.Branch)
		if err != nil || tip == "" {
			return false, gh.no(err, "the branch "+q.Branch+" of "+q.Repository, readsCode)
		}
		commit = tip
	}
	var compared struct {
		Status string `json:"status"`
	}
	// One commit a page: only the status is wanted, and there can be many commits.
	err := gh.get(ctx, gh.path("/compare/"+url.PathEscape(q.Ancestor+"..."+commit)), url.Values{"per_page": {"1"}}, &compared)
	if err != nil {
		return false, gh.no(err, "the commits "+q.Ancestor+" and "+commit+" of "+q.Repository, readsCode)
	}
	switch compared.Status {
	case "ahead", "identical":
		return true, nil
	case "behind", "diverged":
		return false, nil
	}
	return false, fmt.Errorf("GitHub calls the commit %s %q beside %s, which says nothing", commit, compared.Status, q.Ancestor)
}

// merge merges a pull request at the head that somebody approved.
func merge(ctx context.Context, run *module.Run, q module.CodeMergeQuestion) (module.CodeMergeAnswer, error) {
	gh := askingOf(run, q.CodeQuestion, q.Repository)
	var made struct {
		Merged bool   `json:"merged"`
		SHA    string `json:"sha"`
	}
	err := gh.do(ctx, http.MethodPut, gh.path("/pulls/"+strconv.Itoa(q.Number)+"/merge"), nil,
		map[string]string{"sha": q.Head, "merge_method": q.Method}, &made)
	f, no := errors.AsType[*fault](err)
	switch {
	case err == nil && made.Merged:
		return module.CodeMergeAnswer{Commit: made.SHA}, nil
	case err == nil:
		return module.CodeMergeAnswer{NotMade: module.NotMadeHeld}, nil
	case no && f.outcome == module.OutcomeWrong && f.status == http.StatusConflict:
		return module.CodeMergeAnswer{NotMade: module.NotMadeMoved}, nil
	case no && f.outcome == module.OutcomeWrong && (f.status == http.StatusMethodNotAllowed || f.status == http.StatusUnprocessableEntity):
		return module.CodeMergeAnswer{NotMade: module.NotMadeHeld}, nil
	}
	return module.CodeMergeAnswer{}, gh.no(err, fmt.Sprintf("%s#%d", q.Repository, q.Number), mergesPulls)
}

// covered is a repository that an app is installed on.
type covered struct {
	Path     string `json:"full_name"`
	Branch   string `json:"default_branch"`
	Archived bool   `json:"archived"`

	// PushedAt is when any branch last moved.
	PushedAt string `json:"pushed_at"`

	Private    bool   `json:"private"`
	Visibility string `json:"visibility"`
}

// repositories lists what the agent's app is installed on.
func repositories(ctx context.Context, run *module.Run, q module.CodeQuestion) ([]module.CodeRepository, error) {
	gh := askingOf(run, q, "")
	all, err := gh.covered(ctx)
	if err != nil {
		return nil, gh.no(err, "its repositories", readsNothing)
	}
	out := make([]module.CodeRepository, len(all))
	for i, r := range all {
		out[i] = module.CodeRepository{Path: r.Path, Branch: r.Branch, Archived: r.Archived, Stamp: r.PushedAt}
	}
	return out, nil
}

func (a api) covered(ctx context.Context) ([]covered, error) {
	return list(ctx, a, "/installation/repositories", nil, repositoryPages, func(p struct {
		Repositories []covered `json:"repositories"`
	}) []covered {
		return p.Repositories
	})
}

// branchPages is how much of a long list of branches is worth reading: a rule names the few
// that a company releases from.
const branchPages = 3

// branches lists those of a repository.
func branches(ctx context.Context, run *module.Run, q module.CodeBranchesQuestion) (module.CodeBranchesAnswer, error) {
	gh := askingOf(run, q.CodeQuestion, q.Repository)
	type named struct {
		Name string `json:"name"`
	}
	answer := module.CodeBranchesAnswer{Branches: []string{}}
	for number := 1; ; number++ {
		var rows []named
		if err := gh.get(ctx, gh.path("/branches"), page(nil, number), &rows); err != nil {
			return module.CodeBranchesAnswer{}, gh.no(err, "the branches of "+q.Repository, readsCode)
		}
		if number > branchPages {
			answer.More = len(rows) > 0
			return answer, nil
		}
		for _, b := range rows {
			answer.Branches = append(answer.Branches, b.Name)
		}
		if len(rows) < aPage {
			return answer, nil
		}
	}
}
