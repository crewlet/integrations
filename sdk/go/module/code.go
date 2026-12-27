package module

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

// Code answers for the company's code, where the definition has `jobs.code_host`: the app
// is where its repositories are.
//
// THE PROGRAM SAYS HOW THINGS STAND, AND THE ENGINE DECIDES what follows: whose approval
// counts, whether a change may be merged, and what goes on once it is.
//
// Each question is about one agent, whose account says what there is to see. A [*Refused]
// is that this account may not see or do it, or that it is not there for this account. The
// engine asks another agent's then, where any will do. Remedy is what would let this one,
// and stays empty where the account just does not reach the repository: people are told the
// remedy of whoever has one. Any other error is a fault, also where the host asked for fewer
// requests: the engine has seen that itself, and gives the host time.
//
// A repository is its path, as the definition's address has it, such as "acme/web". A
// commit is its whole id, and an account what the definition's events call it.
type Code struct {
	// Change reads how a change stands: a pull request, or whatever the host calls one.
	Change func(ctx context.Context, run *Run, q CodeChangeQuestion) (CodeChangeAnswer, error)

	// Checks reads what a branch requires, and what was reported on a commit.
	Checks func(ctx context.Context, run *Run, q CodeChecksQuestion) (CodeChecksAnswer, error)

	// Contains is whether a commit is in the history of another one, or of a branch.
	Contains func(ctx context.Context, run *Run, q CodeContainsQuestion) (bool, error)

	// Merge merges a change. All the others only look.
	Merge func(ctx context.Context, run *Run, q CodeMergeQuestion) (CodeMergeAnswer, error)

	// Repositories lists every one that the agent's account reaches, 10,000 at the most, also
	// one whose code it may not read.
	Repositories func(ctx context.Context, run *Run, q CodeQuestion) ([]CodeRepository, error)

	// Branches lists those of a repository.
	Branches func(ctx context.Context, run *Run, q CodeBranchesQuestion) (CodeBranchesAnswer, error)

	// THE LAST THREE ARE FOR A CODE HOST WITH `files: true`: the engine reads the deploy and
	// dependency files of each default branch through them, for the atlas. What such a file
	// means is the engine's to say.

	// Commit is the newest commit of a branch, and "" for a branch without any.
	Commit func(ctx context.Context, run *Run, q CodeCommitQuestion) (string, error)

	// Files lists the files of a commit that are asked for, by their names.
	Files func(ctx context.Context, run *Run, q CodeFilesQuestion) (CodeFilesAnswer, error)

	// File reads one of them.
	File func(ctx context.Context, run *Run, q CodeFileQuestion) (CodeFileAnswer, error)
}

// CodeQuestion is what every question about the company's code says.
type CodeQuestion struct {
	Question
	Agent Agent `json:"agent"`
}

// CodeChangeQuestion asks for one change. Reviews and Files are what takes more requests,
// and is not read where they are false.
type CodeChangeQuestion struct {
	CodeQuestion
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	Reviews    bool   `json:"reviews"`
	Files      bool   `json:"files"`
}

// CodeChangeAnswer is a change as it stands now.
type CodeChangeAnswer struct {
	Title string    `json:"title,omitempty"`
	State CodeState `json:"state"`

	// At is when it was merged or closed, and has to be there once it is.
	At time.Time `json:"at,omitzero"`

	// Author is the account that opened it.
	Author string `json:"author,omitempty"`
	Draft  bool   `json:"draft,omitempty"`

	// Head is its newest commit, and Base the branch it goes into. An open one has both.
	Head string `json:"head,omitempty"`
	Base string `json:"base,omitempty"`

	// MergedAs is the commit that Base moved to with it.
	MergedAs string `json:"merged_as,omitempty"`

	Labels []string `json:"labels,omitempty"`

	// Added and Removed are lines.
	Added   int `json:"added,omitempty"`
	Removed int `json:"removed,omitempty"`

	// Merges is whether the host would merge it now, and Why the host's word on that.
	Merges CodeMerging `json:"merges,omitempty"`
	Why    string      `json:"why,omitempty"`

	// WaitsFor are the accounts that were asked for a review and have given none. Reviewed
	// are all that gave one of Head, and Approved those whose latest approves it. None of it
	// is the author's. MergesItself is that the host merges it as soon as it may. All of
	// that is for an open change, and for a question with Reviews.
	WaitsFor     []string `json:"waits_for,omitempty"`
	Reviewed     []string `json:"reviewed,omitempty"`
	Approved     []string `json:"approved,omitempty"`
	MergesItself bool     `json:"merges_itself,omitempty"`

	// Paths are the files it touches, a renamed one by both its names, and Whole is that
	// these are all of them. Both are for a question with Files.
	Paths []string `json:"paths,omitempty"`
	Whole bool     `json:"whole,omitempty"`
}

// CodeState is where a change has come to.
type CodeState string

// The states of a change.
const (
	CodeOpen   CodeState = "open"
	CodeMerged CodeState = "merged"
	CodeClosed CodeState = "closed" // without a merge
)

// CodeMerging is whether the host would merge a change. The empty one is that it has not
// said, as while it is still working that out.
type CodeMerging string

// What a host says of a change that somebody wants to merge.
const (
	MergesClean    CodeMerging = "clean"
	MergesConflict CodeMerging = "conflict" // its base has changed the same lines
	MergesHeld     CodeMerging = "held"     // a rule of its base is in the way
)

// CodeChecksQuestion asks what Branch requires of a change before it is merged there, and
// what was reported on Commit. Without a Commit it is the branch's newest.
type CodeChecksQuestion struct {
	CodeQuestion
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Commit     string `json:"commit,omitempty"`

	// Declared is that the company requires checks of its own, so the reports are wanted
	// even where the branch requires nothing. Without either, leave them out.
	Declared bool `json:"declared"`
}

// CodeChecksAnswer is what a branch requires, and what was reported.
type CodeChecksAnswer struct {
	Required []CodeRequired `json:"required,omitempty"`

	// Unsaid is that the account can't read what the branch requires. THAT IS NOT NONE,
	// which Required without anything in it says.
	Unsaid bool `json:"unsaid,omitempty"`

	// Reports are all there are, the newest first: where one reporter said two things of
	// one check, the first counts.
	Reports []CodeReport `json:"reports,omitempty"`

	// Unread are the kinds of report that the account may not read.
	Unread []CodeUnread `json:"unread,omitempty"`
}

// CodeRequired is a check that a branch requires.
type CodeRequired struct {
	Name string `json:"name"`

	// By is the id of the one who has to report it, for a host that ties a check to one,
	// and empty where anybody may.
	By string `json:"by,omitempty"`
}

// CodeReport is one report of a check.
type CodeReport struct {
	Name string `json:"name"`

	// By is who reported it, the same id as in [CodeRequired], and empty where the host
	// does not say.
	By string `json:"by,omitempty"`

	// Account is the account behind the report. WHAT AN AGENT REPORTS COUNTS FOR NOTHING,
	// and the engine tells an agent by this alone. So it is empty only for a report that no
	// account can make, such as that of the host's own pipeline.
	Account string `json:"account,omitempty"`

	Result CodeResult `json:"result"`
}

// CodeResult is what a report says.
type CodeResult string

// The results of a check.
const (
	CodePassed  CodeResult = "passed"
	CodeFailed  CodeResult = "failed"
	CodePending CodeResult = "pending"
	CodeSkipped CodeResult = "skipped" // it did not run, and the host lets that stand
)

// CodeUnread is a kind of report that an account may not read. Needs is the permission it
// would take, as the host's people know it. Unnamed is that such a report has no By.
type CodeUnread struct {
	Needs   string `json:"needs"`
	Unnamed bool   `json:"unnamed,omitempty"`
}

// CodeContainsQuestion asks whether Ancestor is in the history of Commit, or of the newest
// commit of Branch. One of the two is there.
type CodeContainsQuestion struct {
	CodeQuestion
	Repository string `json:"repository"`
	Ancestor   string `json:"ancestor"`
	Commit     string `json:"commit,omitempty"`
	Branch     string `json:"branch,omitempty"`
}

// CodeMergeQuestion has a change merged as the agent, by Method, a "merge" or a "squash".
//
// THE CHANGE IS MERGED AT HEAD OR NOT AT ALL, since that commit is what somebody approved:
// have the host itself compare it, where it can.
type CodeMergeQuestion struct {
	CodeQuestion
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	Head       string `json:"head"`
	Method     string `json:"method"`
}

// CodeMergeAnswer is the commit that the change's base moved to, or why it was not merged.
type CodeMergeAnswer struct {
	Commit  string      `json:"commit,omitempty"`
	NotMade CodeNotMade `json:"not_made,omitempty"`
}

// CodeNotMade is why the host did not merge a change that the agent may merge.
type CodeNotMade string

// Why a merge was not made.
const (
	NotMadeMoved CodeNotMade = "moved" // the change has a newer commit
	NotMadeHeld  CodeNotMade = "held"  // it has a conflict, or a rule of its base is in the way
)

// CodeRepository is one that an account reaches.
type CodeRepository struct {
	Path string `json:"path"`

	// Branch is its default one.
	Branch   string `json:"branch,omitempty"`
	Archived bool   `json:"archived,omitempty"`

	// Stamp is any text that is another one once Branch may have moved, such as the time of
	// the last push. With the stamp it had when its files were read, the repository is not
	// asked about again. Leave it out where the host's list says nothing of the kind.
	Stamp string `json:"stamp,omitempty"`
}

// CodeBranchesQuestion asks for a repository's branches.
type CodeBranchesQuestion struct {
	CodeQuestion
	Repository string `json:"repository"`
}

// CodeBranchesAnswer has 500 of them at the most, and More is that there are others.
type CodeBranchesAnswer struct {
	Branches []string `json:"branches"`
	More     bool     `json:"more,omitempty"`
}

// CodeCommitQuestion asks which commit a branch is at.
type CodeCommitQuestion struct {
	CodeQuestion
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
}

// CodeFilesQuestion asks for the files that Commit has, wherever they are, whose name is one
// of Names: each a pattern of [path.Match] for the last part of a path, whatever its case.
type CodeFilesQuestion struct {
	CodeQuestion
	Repository string   `json:"repository"`
	Commit     string   `json:"commit"`
	Names      []string `json:"names"`
}

// Wants reports whether the file at this path is asked for. Leave out one that is not: an
// answer has no room for every file of a large repository.
func (q CodeFilesQuestion) Wants(file string) bool {
	name := strings.ToLower(path.Base(file))
	return slices.ContainsFunc(q.Names, func(like string) bool {
		fits, err := path.Match(strings.ToLower(like), name)
		return err == nil && fits
	})
}

// CodeFilesAnswer has regular files alone: no directory, no submodule and no symbolic link,
// whose content is a path.
type CodeFilesAnswer struct {
	Files []CodeFile `json:"files"`

	// Over is that these are not all of them: the host does not list the whole tree, or
	// there are more than 10,000. The engine then reads none.
	Over bool `json:"over,omitempty"`
}

// CodeFile is a file by its path, and by the id that git gives its bytes.
type CodeFile struct {
	Path string `json:"path"`
	ID   string `json:"id"`

	// Size is in bytes, and nil where the host's list does not say it.
	Size *int64 `json:"size,omitempty"`
}

// CodeFileQuestion asks for the bytes of the file with this id, if they are no more than Most.
type CodeFileQuestion struct {
	CodeQuestion
	Repository string `json:"repository"`
	ID         string `json:"id"`
	Most       int64  `json:"most"`
}

// CodeFileAnswer is the file's bytes just as git has them, or Over for a file with more than
// were asked for. A file may have none.
type CodeFileAnswer struct {
	Bytes []byte
	Over  bool
}

// ask has the handler for a question about the company's code answer it.
func (c *Code) ask(ctx context.Context, run *Run, do string, question json.RawMessage) ([]byte, error) {
	switch do {
	case "code_change":
		return ask(ctx, run, do, question, c.Change)
	case "code_checks":
		return ask(ctx, run, do, question, c.Checks)
	case "code_contains":
		return ask(ctx, run, do, question, under("contains", c.Contains))
	case "code_merge":
		return ask(ctx, run, do, question, c.Merge)
	case "code_repositories":
		return ask(ctx, run, do, question, under("repositories", c.Repositories))
	case "code_branches":
		return ask(ctx, run, do, question, c.Branches)
	case "code_commit":
		return ask(ctx, run, do, question, under("commit", c.Commit))
	case "code_files":
		return ask(ctx, run, do, question, c.Files)
	case "code_file":
		return ask(ctx, run, do, question, bytesOrOver(c.File))
	}
	return nil, fmt.Errorf("the program has no answer to %q", do)
}

// under is a handler with its one value under a name, as an answer has it.
func under[Q, A any](name string, handler func(context.Context, *Run, Q) (A, error)) func(context.Context, *Run, Q) (map[string]A, error) {
	if handler == nil {
		return nil
	}
	return func(ctx context.Context, run *Run, q Q) (map[string]A, error) {
		answer, err := handler(ctx, run, q)
		return map[string]A{name: answer}, err
	}
}

// bytesOrOver is a handler with the one or the other in its answer. A file without bytes is
// said to have none, since an answer that says neither is no answer.
func bytesOrOver(handler func(context.Context, *Run, CodeFileQuestion) (CodeFileAnswer, error)) func(context.Context, *Run, CodeFileQuestion) (map[string]any, error) {
	if handler == nil {
		return nil
	}
	return func(ctx context.Context, run *Run, q CodeFileQuestion) (map[string]any, error) {
		answer, err := handler(ctx, run, q)
		if answer.Over {
			return map[string]any{"over": true}, err
		}
		return map[string]any{"bytes": append([]byte{}, answer.Bytes...)}, err
	}
}
