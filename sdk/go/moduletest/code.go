package moduletest

import (
	"crypto/sha1" //nolint:gosec // git's own id of a file, which is no signature
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// The most that an answer about code has. What is over it is not taken, since the engine
// never cuts a list that could end before the check that failed.
const (
	maxAccounts     = 1000
	maxReports      = 5000
	maxRepositories = 10_000
	maxPaths        = 10_000 // which is cut, and then not whole
	maxFiles        = 10_000
	maxCodeName     = 1000 // a label's, a check's, a branch's and a stamp's, in bytes
)

// The words of an answer about code.
var (
	codeStates  = []module.CodeState{module.CodeOpen, module.CodeMerged, module.CodeClosed}
	codeMerges  = []module.CodeMerging{module.MergesClean, module.MergesConflict, module.MergesHeld}
	codeResults = []module.CodeResult{module.CodePassed, module.CodeFailed, module.CodePending, module.CodeSkipped}
	codeMethods = []string{"merge", "squash"}
	codeNotMade = []module.CodeNotMade{module.NotMadeMoved, module.NotMadeHeld}
)

// jobs are the parts of the engine that a definition has its app answer for.
type jobs struct {
	Chat     *chat
	CodeHost *codeHost `yaml:"code_host"`
	Tracker  *tracker

	Knowledge *wiki
}

// codeHost is an app that has the company's code.
type codeHost struct {
	By           string
	Repositories template
	Files        bool
}

// inGroups is whether a repository's path may have more than two parts.
func (h *codeHost) inGroups() bool {
	return slices.ContainsFunc(h.Repositories, func(p part) bool { return p.place == "repository" })
}

// takes is an error where no repository there can have this path.
func (h *codeHost) takes(path string) error {
	parts := strings.Split(path, "/")
	no := slices.ContainsFunc(parts, func(p string) bool {
		return !isName(p) || strings.Contains(p, `\`) || slices.Contains([]string{".", "..", "-"}, p)
	})
	switch {
	case no, len(parts) < 2:
		return fmt.Errorf("%q is no repository's path, which is its owner's name and its own", path)
	case len(parts) > 2 && !h.inGroups():
		return fmt.Errorf("%q has %d parts, and the definition's address has two: write {repository} there where they are in groups", path, len(parts))
	}
	return nil
}

// CodeChange asks how a change stands, as this agent sees it. The kit gives the question
// the agent, and all that every question says.
func (e *Engine) CodeChange(agent string, q module.CodeChangeQuestion) (module.CodeChangeAnswer, error) {
	e.t.Helper()
	return code(e, "code_change", agent, q.Repository, map[string]any{"number": q.Number, "reviews": q.Reviews, "files": q.Files}, e.takesChange)
}

// CodeChecks asks what a branch requires, and what was reported on a commit.
func (e *Engine) CodeChecks(agent string, q module.CodeChecksQuestion) (module.CodeChecksAnswer, error) {
	e.t.Helper()
	asks := map[string]any{"branch": q.Branch, "declared": q.Declared}
	if q.Commit != "" {
		asks["commit"] = q.Commit
	}
	return code(e, "code_checks", agent, q.Repository, asks, e.takesChecks)
}

// CodeContains asks whether a commit, or a branch, has another commit in its history.
func (e *Engine) CodeContains(agent string, q module.CodeContainsQuestion) (bool, error) {
	e.t.Helper()
	asks := map[string]any{"ancestor": q.Ancestor}
	switch {
	case (q.Commit == "") == (q.Branch == ""):
		return false, errors.New("the engine asks this of a commit or of a branch, and not of both or neither")
	case q.Commit != "":
		asks["commit"] = q.Commit
	default:
		asks["branch"] = q.Branch
	}
	type contains struct {
		Contains *bool `json:"contains"`
	}
	answer, err := code(e, "code_contains", agent, q.Repository, asks, func(c *contains) error {
		if c.Contains == nil {
			return errors.New("it does not say whether the commit is in there")
		}
		return nil
	})
	return err == nil && *answer.Contains, err
}

// CodeMerge has a change merged at q.Head, as this agent. NOTHING BUT THE AGENT'S OWN
// CREDENTIAL MAY CHANGE ANYTHING in that run, as under the engine.
func (e *Engine) CodeMerge(agent string, q module.CodeMergeQuestion) (module.CodeMergeAnswer, error) {
	e.t.Helper()
	switch {
	case !isCommit(q.Head):
		return module.CodeMergeAnswer{}, fmt.Errorf("the engine has a change merged at a whole commit, and %q is none", q.Head)
	case !slices.Contains(codeMethods, q.Method):
		return module.CodeMergeAnswer{}, fmt.Errorf("the engine has a change merged by a merge or a squash, and not by %q", q.Method)
	}
	return code(e, "code_merge", agent, q.Repository, map[string]any{"number": q.Number, "head": q.Head, "method": q.Method}, takesMerge)
}

// CodeRepositories asks for all that this agent's account reaches.
func (e *Engine) CodeRepositories(agent string) ([]module.CodeRepository, error) {
	e.t.Helper()
	type repositories struct {
		Repositories []module.CodeRepository `json:"repositories"`
	}
	answer, err := code(e, "code_repositories", agent, "", map[string]any{}, func(r *repositories) error {
		if len(r.Repositories) > maxRepositories {
			return fmt.Errorf("it lists %d repositories, and the most is %d", len(r.Repositories), maxRepositories)
		}
		for _, one := range r.Repositories {
			if err := e.def.Jobs.CodeHost.takes(one.Path); err != nil {
				return err
			}
			if one.Branch != "" && !isCodeName(one.Branch) {
				return fmt.Errorf("the default branch of %s is %.120q, which is no name", one.Path, one.Branch)
			}
			if len(one.Stamp) > maxCodeName {
				return fmt.Errorf("the stamp of %s has %d bytes, and the most is %d", one.Path, len(one.Stamp), maxCodeName)
			}
		}
		return nil
	})
	return answer.Repositories, err
}

// CodeBranches asks for a repository's branches.
func (e *Engine) CodeBranches(agent string, q module.CodeBranchesQuestion) (module.CodeBranchesAnswer, error) {
	e.t.Helper()
	return code(e, "code_branches", agent, q.Repository, map[string]any{}, func(b *module.CodeBranchesAnswer) error {
		switch {
		case len(b.Branches) > maxOf:
			return fmt.Errorf("it lists %d branches, and the most is %d: list those, and say that there are more", len(b.Branches), maxOf)
		case !areCodeNames(b.Branches):
			return errors.New("it lists a branch that has no name")
		}
		return nil
	})
}

// CodeCommit asks which commit a branch is at, and has "" for a branch without any.
func (e *Engine) CodeCommit(agent string, q module.CodeCommitQuestion) (string, error) {
	e.t.Helper()
	type commit struct {
		Commit *string `json:"commit"`
	}
	answer, err := code(e, "code_commit", agent, q.Repository, map[string]any{"branch": q.Branch}, func(c *commit) error {
		if c.Commit == nil || *c.Commit != "" && !isCommit(*c.Commit) {
			return errors.New("it needs the whole id of the branch's newest commit, or an empty one for a branch without any")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return strings.ToLower(*answer.Commit), nil
}

// CodeFiles asks for the files of a commit. The engine says in each question which names it
// wants, and has more of them with every release, so the test says some.
func (e *Engine) CodeFiles(agent string, q module.CodeFilesQuestion) (module.CodeFilesAnswer, error) {
	e.t.Helper()
	switch {
	case !isCommit(q.Commit):
		return module.CodeFilesAnswer{}, fmt.Errorf("the engine asks for the files of a whole commit, and %q is none", q.Commit)
	case len(q.Names) == 0:
		return module.CodeFilesAnswer{}, errors.New("the engine always says which names it wants, such as package.json and *.tf")
	}
	return code(e, "code_files", agent, q.Repository, map[string]any{"commit": q.Commit, "names": q.Names}, func(f *module.CodeFilesAnswer) error {
		if len(f.Files) > maxFiles {
			return fmt.Errorf("it lists %d files, and the most is %d: list the first, and say over", len(f.Files), maxFiles)
		}
		unasked := 0
		for i := range f.Files {
			one := &f.Files[i]
			switch {
			case one.Path == "":
				return errors.New("it lists a file without a path")
			case !isCommit(one.ID):
				return fmt.Errorf("the id of %.120q is %.120q, which is no whole one", one.Path, one.ID)
			case one.Size != nil && *one.Size < 0:
				return fmt.Errorf("%.120q has fewer than no bytes", one.Path)
			case !q.Wants(one.Path):
				unasked++
			}
			one.ID = strings.ToLower(one.ID)
		}
		if unasked > 0 {
			e.t.Logf("the engine passes over %d files of a name it did not ask for: leave them out, or a large repository does not fit in an answer", unasked)
		}
		return nil
	})
}

// CodeFile reads the file with this id. THE ENGINE TAKES NO OTHER BYTES than those that git
// gives the id to, so one that the host wrote anew is refused.
func (e *Engine) CodeFile(agent string, q module.CodeFileQuestion) (module.CodeFileAnswer, error) {
	e.t.Helper()
	switch {
	case !isCommit(q.ID):
		return module.CodeFileAnswer{}, fmt.Errorf("the engine asks for a file by its whole id, and %q is none", q.ID)
	case q.Most <= 0:
		return module.CodeFileAnswer{}, errors.New("the engine always says how many bytes it reads at the most, such as 65536")
	}
	type file struct {
		Bytes *[]byte `json:"bytes"`
		Over  bool    `json:"over"`
	}
	answer, err := code(e, "code_file", agent, q.Repository, map[string]any{"id": q.ID, "most": q.Most}, func(f *file) error {
		switch {
		case (f.Bytes == nil) != f.Over:
			return errors.New("it needs the file's bytes, or over for a file with more than were asked for, and one of them alone")
		case f.Over:
			return nil
		case int64(len(*f.Bytes)) > q.Most:
			e.t.Logf("the engine reads none of a file with more than the %d bytes it asked for: say over", q.Most)
			f.Over = true
		case !strings.EqualFold(q.ID, gitID(*f.Bytes, len(q.ID))):
			return fmt.Errorf("it has other bytes than those that git gives the id %s", q.ID)
		}
		return nil
	})
	if err != nil || answer.Over {
		return module.CodeFileAnswer{Over: answer.Over}, err
	}
	return module.CodeFileAnswer{Bytes: *answer.Bytes}, nil
}

// gitID is the id that git gives a file with these bytes, of so many digits.
func gitID(raw []byte, digits int) string {
	kept := fmt.Appendf(nil, "blob %d\x00%s", len(raw), raw)
	if digits == 2*sha256.Size {
		return fmt.Sprintf("%x", sha256.Sum256(kept))
	}
	return fmt.Sprintf("%x", sha1.Sum(kept)) //nolint:gosec // see the import
}

// code asks a question about the company's code as one agent. takes holds the answer to
// what the engine takes, and leaves of its words what a person reads.
func code[A any](e *Engine, do, agent, repository string, asks map[string]any, takes func(*A) error) (A, error) {
	e.t.Helper()
	var none A
	h := e.def.Jobs.CodeHost
	switch {
	case h == nil:
		return none, errors.New("the definition has no jobs.code_host, so the engine asks nothing about code")
	case !h.Files && slices.Contains([]string{"code_commit", "code_files", "code_file"}, do):
		return none, errors.New("the definition's jobs.code_host does not say files: true, so the engine asks for none")
	}
	if _, err := e.turnedOn(agent); err != nil {
		return none, err
	}
	if do != "code_repositories" {
		if err := h.takes(repository); err != nil {
			return none, fmt.Errorf("the engine does not ask: %w", err)
		}
		asks["repository"] = repository
	}
	about, err := e.about(agent)
	if err != nil {
		return none, err
	}
	asks["agent"] = about
	r := &run{Engine: e, do: do, about: []string{agent}, writes: do == "code_merge", own: true, within: time.Minute, memory: &e.memory}
	var answer struct {
		Said    A               `json:",embed"`
		Refused *module.Refused `json:"refused"`
	}
	if err = r.ask(asks, &answer); err != nil {
		return none, err
	}
	if answer.Refused != nil {
		return none, e.refused(answer.Refused)
	}
	if err = takes(&answer.Said); err != nil {
		return none, fmt.Errorf("the engine does not take the answer: %w", err)
	}
	return answer.Said, nil
}

func (e *Engine) takesChange(c *module.CodeChangeAnswer) error {
	accounts := slices.Concat(c.WaitsFor, c.Reviewed, c.Approved)
	if c.Author != "" {
		accounts = append(accounts, c.Author)
	}
	switch {
	case !slices.Contains(codeStates, c.State):
		return fmt.Errorf("the change is %q, and one is open, merged or closed", c.State)
	case c.Merges != "" && !slices.Contains(codeMerges, c.Merges):
		return fmt.Errorf("the change merges %q, and that is clean, conflict or held", c.Merges)
	case c.Head != "" && !isCommit(c.Head), c.MergedAs != "" && !isCommit(c.MergedAs):
		return fmt.Errorf("%q or %q is no whole commit", c.Head, c.MergedAs)
	case c.State == module.CodeOpen && (c.Head == "" || c.Base == ""):
		return errors.New("the change is open, and head or base is missing")
	case c.State != module.CodeOpen && c.At.IsZero():
		return fmt.Errorf("the change is %s, and at does not say since when", c.State)
	case c.Added < 0, c.Removed < 0:
		return errors.New("the change has fewer than no lines")
	case len(accounts) > maxAccounts:
		return fmt.Errorf("the change names %d accounts, and the most is %d", len(accounts), maxAccounts)
	case !areNames(accounts):
		return errors.New("the change names an account that is no id")
	case len(c.Labels) > maxOf:
		return fmt.Errorf("the change has %d labels, and the most is %d", len(c.Labels), maxOf)
	case !areCodeNames(c.Labels), c.Base != "" && !isCodeName(c.Base):
		return errors.New("a label or the base of the change is no name")
	}
	c.Head, c.MergedAs = strings.ToLower(c.Head), strings.ToLower(c.MergedAs)
	for _, all := range []*[]string{&c.Reviewed, &c.Approved} {
		before := len(*all)
		if *all = slices.DeleteFunc(*all, func(who string) bool { return strings.EqualFold(who, c.Author) }); len(*all) < before {
			e.t.Logf("the engine passes over the review by %s, whose change it is", c.Author)
		}
	}
	if len(c.Paths) > maxPaths {
		e.t.Logf("the engine reads %d of the %d paths, so they are not whole", maxPaths, len(c.Paths))
		c.Paths, c.Whole = c.Paths[:maxPaths], false
	}
	c.Title, c.Why = e.shown(c.Title, maxSaid), e.shown(c.Why, maxFact)
	return nil
}

func (e *Engine) takesChecks(c *module.CodeChecksAnswer) error {
	names := make([]string, 0, len(c.Required)+len(c.Reports))
	for _, one := range c.Required {
		names = append(names, one.Name)
	}
	for _, one := range c.Reports {
		if !slices.Contains(codeResults, one.Result) {
			return fmt.Errorf("a report of %.120q says %q, and one is passed, failed, pending or skipped", one.Name, one.Result)
		}
		names = append(names, one.Name)
	}
	switch {
	case len(names) > maxReports:
		return fmt.Errorf("it has %d checks and reports, and the most is %d", len(names), maxReports)
	case !areCodeNames(names):
		return errors.New("it has a check without a name")
	}
	for i := range c.Unread {
		if c.Unread[i].Needs = e.shown(c.Unread[i].Needs, maxFact); c.Unread[i].Needs == "" {
			return errors.New("it leaves reports unread, and does not say what the account would need for them")
		}
	}
	return nil
}

func takesMerge(c *module.CodeMergeAnswer) error {
	switch {
	case c.NotMade != "" && !slices.Contains(codeNotMade, c.NotMade):
		return fmt.Errorf("the merge was not made since it is %q, and that is moved or held", c.NotMade)
	case (c.Commit == "") == (c.NotMade == ""):
		return errors.New("it needs the commit that the base moved to, or why the merge was not made, and one of them alone")
	case c.Commit != "" && !isCommit(c.Commit):
		return fmt.Errorf("the base moved to %q, which is no whole commit", c.Commit)
	}
	c.Commit = strings.ToLower(c.Commit)
	return nil
}

// isCommit is whether this is the whole id of a commit, or of a file, by SHA-1 or by SHA-256.
func isCommit(id string) bool {
	raw, err := hex.DecodeString(id)
	return err == nil && (len(raw) == 20 || len(raw) == 32)
}

// isCodeName is whether this can be the name of a label, a check or a branch. The engine
// compares them, so it changes none.
func isCodeName(name string) bool { return name != "" && len(name) <= maxCodeName }

func areCodeNames(all []string) bool {
	return !slices.ContainsFunc(all, func(name string) bool { return !isCodeName(name) })
}
