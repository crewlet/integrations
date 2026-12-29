package moduletest_test

import (
	"context"
	"crypto/sha1" //nolint:gosec // git's own id of a file, which is no signature
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	shelf    = "testdata/shelf.yaml"
	shelfAPI = "https://api.shelf.example.com/v1/"
	web      = "acme/web"
)

// Commits of a repository on the shelf.
var (
	newest  = strings.Repeat("a1", 20)
	older   = strings.Repeat("b2", 20)
	longest = strings.Repeat("c3", 32)
)

// shelved is a program for the shelf with these handlers, and an empty answer where there
// is none.
func shelved(c module.Code) module.Program {
	orEmpty(&c.Change)
	orEmpty(&c.Checks)
	orEmpty(&c.Contains)
	orEmpty(&c.Merge)
	orEmpty(&c.Repositories)
	orEmpty(&c.Branches)
	orEmpty(&c.Commit)
	orEmpty(&c.Files)
	orEmpty(&c.File)
	return module.Program{Code: c, Atlas: map[string]module.AtlasPart{"repositories": nothing}}
}

// idOf is the id that git gives a file with this in it.
func idOf(content string) string {
	return fmt.Sprintf("%x", sha1.Sum(fmt.Appendf(nil, "blob %d\x00%s", len(content), content))) //nolint:gosec // see the import
}

func orEmpty[Q, A any](handler *func(context.Context, *module.Run, Q) (A, error)) {
	if *handler == nil {
		*handler = func(context.Context, *module.Run, Q) (empty A, _ error) { return empty, nil }
	}
}

// has is a handler that answers this, whatever the question.
func has[Q, A any](answer A) func(context.Context, *module.Run, Q) (A, error) {
	return func(context.Context, *module.Run, Q) (A, error) { return answer, nil }
}

// shelves is the engine for the shelf, with one agent.
func shelves(t testing.TB, file string, p moduletest.Program, vendor http.Handler) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, file, p, vendor)
	engine.Given = module.Values{"org": "acme", "key": "the-companys-key"}
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
	return engine
}

// looksUp is a handler that asks the shelf at an address, and has its answer.
func looksUp[Q, A any](at func(Q) string) func(context.Context, *module.Run, Q) (A, error) {
	return func(ctx context.Context, run *module.Run, q Q) (answer A, err error) {
		err = asksOf(ctx, run, "agent", http.MethodGet, shelfAPI+at(q), nil, &answer)
		return answer, err
	}
}

// THE COMPANY'S CODE, as a module's own test goes through it: the program asks its vendor as
// the agent, and the test has what the engine would.
func TestTheCompanysCode(t *testing.T) {
	p := module.Program{Atlas: map[string]module.AtlasPart{"repositories": nothing}, Code: module.Code{
		Change: looksUp[module.CodeChangeQuestion, module.CodeChangeAnswer](func(q module.CodeChangeQuestion) string {
			return fmt.Sprintf("%s/proposals/%d?reviews=%t&files=%t", q.Repository, q.Number, q.Reviews, q.Files)
		}),
		Checks: looksUp[module.CodeChecksQuestion, module.CodeChecksAnswer](func(q module.CodeChecksQuestion) string {
			return fmt.Sprintf("%s/checks?branch=%s&commit=%s&declared=%t", q.Repository, q.Branch, q.Commit, q.Declared)
		}),
		Contains: looksUp[module.CodeContainsQuestion, bool](func(q module.CodeContainsQuestion) string {
			return fmt.Sprintf("%s/holds?ancestor=%s&commit=%s&branch=%s", q.Repository, q.Ancestor, q.Commit, q.Branch)
		}),
		Merge: func(ctx context.Context, run *module.Run, q module.CodeMergeQuestion) (answer module.CodeMergeAnswer, err error) {
			err = asksOf(ctx, run, "agent", http.MethodPost, fmt.Sprintf("%s%s/proposals/%d/merge", shelfAPI, q.Repository, q.Number),
				map[string]string{"head": q.Head, "how": q.Method}, &answer)
			return answer, err
		},
		Repositories: looksUp[module.CodeQuestion, []module.CodeRepository](func(q module.CodeQuestion) string { return "repositories?as=" + q.Agent.Handle }),
		Branches:     looksUp[module.CodeBranchesQuestion, module.CodeBranchesAnswer](func(q module.CodeBranchesQuestion) string { return q.Repository + "/branches" }),
		Commit:       looksUp[module.CodeCommitQuestion, string](func(q module.CodeCommitQuestion) string { return q.Repository + "/branches/" + q.Branch }),
		Files: looksUp[module.CodeFilesQuestion, module.CodeFilesAnswer](func(q module.CodeFilesQuestion) string {
			return fmt.Sprintf("%s/files?at=%s&names=%s", q.Repository, q.Commit, strings.Join(q.Names, ","))
		}),
		File: looksUp[module.CodeFileQuestion, module.CodeFileAnswer](func(q module.CodeFileQuestion) string {
			return fmt.Sprintf("%s/files/%s?most=%d", q.Repository, q.ID, q.Most)
		}),
	}}
	const list = "module web\n"
	size := int64(len(list))
	var had string
	engine := shelves(t, shelf, p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		had = r.Header.Get("Authorization") + " " + r.Method + " " + strings.TrimPrefix(r.URL.String(), shelfAPI) + string(body)
		answer := map[string]any{
			"/v1/acme/web/proposals/42":        map[string]any{"title": "Make it fast", "state": "merged", "at": "2026-12-26T10:00:00Z", "author": "bo", "merged_as": older},
			"/v1/acme/web/checks":              map[string]any{"required": []any{map[string]any{"name": "build", "by": "app-7"}}, "reports": []any{map[string]any{"name": "build", "result": "passed"}}},
			"/v1/acme/web/holds":               true,
			"/v1/acme/web/proposals/42/merge":  map[string]any{"commit": older},
			"/v1/repositories":                 []any{map[string]any{"path": web, "branch": "main", "stamp": "7"}},
			"/v1/acme/web/branches":            map[string]any{"branches": []string{"main"}, "more": true},
			"/v1/acme/web/branches/main":       newest,
			"/v1/acme/web/files":               map[string]any{"files": []any{map[string]any{"path": "go.mod", "id": idOf(list), "size": size}, map[string]any{"path": "eu/Main.TF", "id": older}}},
			"/v1/acme/web/files/" + idOf(list): map[string]any{"bytes": []byte(list)},
		}[r.URL.Path]
		_ = json.NewEncoder(w).Encode(answer)
	}))
	is := func(got any, err error, asked string, want any) {
		t.Helper()
		if err != nil || !reflect.DeepEqual(got, want) || had != "Bearer adas-token "+asked {
			t.Errorf("the vendor has\n  %s\nand the engine\n  %+v, %v\nwant\n  %s\n  %+v", had, got, err, asked, want)
		}
	}

	change, err := engine.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 42, Reviews: true})
	is(change, err, "GET acme/web/proposals/42?reviews=true&files=false", module.CodeChangeAnswer{
		Title: "Make it fast", State: module.CodeMerged, At: time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC), Author: "bo", MergedAs: older})
	checks, err := engine.CodeChecks("ada", module.CodeChecksQuestion{Repository: web, Branch: "main", Commit: newest, Declared: true})
	is(checks, err, "GET acme/web/checks?branch=main&commit="+newest+"&declared=true", module.CodeChecksAnswer{
		Required: []module.CodeRequired{{Name: "build", By: "app-7"}}, Reports: []module.CodeReport{{Name: "build", Result: module.CodePassed}}})
	_, err = engine.CodeChecks("ada", module.CodeChecksQuestion{Repository: web, Branch: "main"})
	is(nil, err, "GET acme/web/checks?branch=main&commit=&declared=false", nil)
	held, err := engine.CodeContains("ada", module.CodeContainsQuestion{Repository: web, Ancestor: older, Branch: "main"})
	is(held, err, "GET acme/web/holds?ancestor="+older+"&commit=&branch=main", true)
	held, err = engine.CodeContains("ada", module.CodeContainsQuestion{Repository: web, Ancestor: older, Commit: newest})
	is(held, err, "GET acme/web/holds?ancestor="+older+"&commit="+newest+"&branch=", true)
	merged, err := engine.CodeMerge("ada", module.CodeMergeQuestion{Repository: web, Number: 42, Head: newest, Method: "squash"})
	is(merged, err, `POST acme/web/proposals/42/merge{"head":"`+newest+`","how":"squash"}`, module.CodeMergeAnswer{Commit: older})
	repositories, err := engine.CodeRepositories("ada")
	is(repositories, err, "GET repositories?as=ada", []module.CodeRepository{{Path: web, Branch: "main", Stamp: "7"}})
	branches, err := engine.CodeBranches("ada", module.CodeBranchesQuestion{Repository: web})
	is(branches, err, "GET acme/web/branches", module.CodeBranchesAnswer{Branches: []string{"main"}, More: true})
	commit, err := engine.CodeCommit("ada", module.CodeCommitQuestion{Repository: web, Branch: "main"})
	is(commit, err, "GET acme/web/branches/main", newest)
	files, err := engine.CodeFiles("ada", module.CodeFilesQuestion{Repository: web, Commit: newest, Names: []string{"go.mod", "*.tf"}})
	is(files, err, "GET acme/web/files?at="+newest+"&names=go.mod,*.tf", module.CodeFilesAnswer{
		Files: []module.CodeFile{{Path: "go.mod", ID: idOf(list), Size: &size}, {Path: "eu/Main.TF", ID: older}}})
	file, err := engine.CodeFile("ada", module.CodeFileQuestion{Repository: web, ID: idOf(list), Most: 64})
	is(file, err, "GET acme/web/files/"+idOf(list)+"?most=64", module.CodeFileAnswer{Bytes: []byte(list)})
}

// WHAT THE ENGINE WOULD NOT TAKE FAILS A TEST, by a sentence that says why.
func TestAnAnswerAboutCodeThatIsNotTaken(t *testing.T) {
	many := func(n int) []string { return slices.Repeat([]string{"a"}, n) }
	change := func(alter func(*module.CodeChangeAnswer)) moduletest.Program {
		answer := module.CodeChangeAnswer{State: module.CodeOpen, Head: newest, Base: "main"}
		alter(&answer)
		return shelved(module.Code{Change: has[module.CodeChangeQuestion](answer)})
	}
	checks := func(answer module.CodeChecksAnswer) moduletest.Program {
		return shelved(module.Code{Checks: has[module.CodeChecksQuestion](answer)})
	}
	merge := func(answer module.CodeMergeAnswer) moduletest.Program {
		return shelved(module.Code{Merge: has[module.CodeMergeQuestion](answer)})
	}
	lists := func(all ...module.CodeRepository) moduletest.Program {
		return shelved(module.Code{Repositories: has[module.CodeQuestion](all)})
	}
	branches := func(all ...string) moduletest.Program {
		return shelved(module.Code{Branches: has[module.CodeBranchesQuestion](module.CodeBranchesAnswer{Branches: all})})
	}
	commit := func(id string) moduletest.Program {
		return shelved(module.Code{Commit: has[module.CodeCommitQuestion](id)})
	}
	files := func(all ...module.CodeFile) moduletest.Program {
		return shelved(module.Code{Files: has[module.CodeFilesQuestion](module.CodeFilesAnswer{Files: all})})
	}
	file := func(answer module.CodeFileAnswer) moduletest.Program {
		return shelved(module.Code{File: has[module.CodeFileQuestion](answer)})
	}
	less := int64(-1)
	const (
		noCommit = "it needs the whole id of the branch's newest commit, or an empty one for a branch without any"
		noFile   = "it needs the file's bytes, or over for a file with more than were asked for, and one of them alone"
	)
	asked := map[string]func(*moduletest.Engine) error{
		"change": func(e *moduletest.Engine) error {
			_, err := e.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 42})
			return err
		},
		"checks": func(e *moduletest.Engine) error {
			_, err := e.CodeChecks("ada", module.CodeChecksQuestion{Repository: web, Branch: "main"})
			return err
		},
		"contains": func(e *moduletest.Engine) error {
			_, err := e.CodeContains("ada", module.CodeContainsQuestion{Repository: web, Ancestor: older, Branch: "main"})
			return err
		},
		"merge": func(e *moduletest.Engine) error {
			_, err := e.CodeMerge("ada", module.CodeMergeQuestion{Repository: web, Number: 42, Head: newest, Method: "merge"})
			return err
		},
		"repositories": func(e *moduletest.Engine) error {
			_, err := e.CodeRepositories("ada")
			return err
		},
		"branches": func(e *moduletest.Engine) error {
			_, err := e.CodeBranches("ada", module.CodeBranchesQuestion{Repository: web})
			return err
		},
		"commit": func(e *moduletest.Engine) error {
			_, err := e.CodeCommit("ada", module.CodeCommitQuestion{Repository: web, Branch: "main"})
			return err
		},
		"files": func(e *moduletest.Engine) error {
			_, err := e.CodeFiles("ada", module.CodeFilesQuestion{Repository: web, Commit: newest, Names: []string{"go.mod"}})
			return err
		},
		"file": func(e *moduletest.Engine) error {
			_, err := e.CodeFile("ada", module.CodeFileQuestion{Repository: web, ID: idOf("x"), Most: 4})
			return err
		},
	}
	for _, c := range []struct {
		about, want string
		program     moduletest.Program
	}{
		{"change", "", change(func(*module.CodeChangeAnswer) {})},
		{"change", "", change(func(a *module.CodeChangeAnswer) { a.Head, a.MergedAs = longest, longest })},
		{"change", `the change is "", and one is open, merged or closed`, change(func(a *module.CodeChangeAnswer) { a.State = "" })},
		{"change", `the change merges "maybe", and that is clean, conflict or held`, change(func(a *module.CodeChangeAnswer) { a.Merges = "maybe" })},
		{"change", `"a1a1a1a" or "" is no whole commit`, change(func(a *module.CodeChangeAnswer) { a.Head = newest[:7] })},
		{"change", `"` + newest + `" or "` + newest + `a1" is no whole commit`, change(func(a *module.CodeChangeAnswer) { a.MergedAs = newest + "a1" })},
		{"change", "the change is open, and head or base is missing", change(func(a *module.CodeChangeAnswer) { a.Head = "" })},
		{"change", "the change is open, and head or base is missing", change(func(a *module.CodeChangeAnswer) { a.Base = "" })},
		{"change", "the change is merged, and at does not say since when", change(func(a *module.CodeChangeAnswer) { a.State = module.CodeMerged })},
		{"change", "the change is closed, and at does not say since when", change(func(a *module.CodeChangeAnswer) { a.State = module.CodeClosed })},
		{"change", "the change has fewer than no lines", change(func(a *module.CodeChangeAnswer) { a.Added = -1 })},
		{"change", "the change has fewer than no lines", change(func(a *module.CodeChangeAnswer) { a.Removed = -1 })},
		{"change", "", change(func(a *module.CodeChangeAnswer) {
			a.Author, a.WaitsFor, a.Reviewed, a.Approved = "bo", many(333), many(333), many(333)
		})},
		{"change", "the change names 1001 accounts, and the most is 1000", change(func(a *module.CodeChangeAnswer) {
			a.Author, a.WaitsFor, a.Reviewed, a.Approved = "bo", many(333), many(333), many(334)
		})},
		{"change", "the change names an account that is no id", change(func(a *module.CodeChangeAnswer) { a.WaitsFor = []string{""} })},
		{"change", "the change names an account that is no id", change(func(a *module.CodeChangeAnswer) { a.Author = "a\nb" })},
		{"change", "the change has 501 labels, and the most is 500", change(func(a *module.CodeChangeAnswer) { a.Labels = many(501) })},
		{"change", "a label or the base of the change is no name", change(func(a *module.CodeChangeAnswer) { a.Labels = []string{""} })},
		{"change", "a label or the base of the change is no name", change(func(a *module.CodeChangeAnswer) { a.Base = strings.Repeat("a", 1001) })},
		{"change", `the engine knows no key mergeable here`, script(`{"answer":{"state":"closed","mergeable":true}}`)},
		{"checks", "", checks(module.CodeChecksAnswer{Unsaid: true})},
		{"checks", `a report of "build" says "green", and one is passed, failed, pending or skipped`,
			checks(module.CodeChecksAnswer{Reports: []module.CodeReport{{Name: "build", Result: "green"}}})},
		{"checks", "it has 5001 checks and reports, and the most is 5000", checks(module.CodeChecksAnswer{
			Required: slices.Repeat([]module.CodeRequired{{Name: "build"}}, 1), Reports: slices.Repeat([]module.CodeReport{{Name: "build", Result: module.CodePassed}}, 5000)})},
		{"checks", "it has a check without a name", checks(module.CodeChecksAnswer{Required: make([]module.CodeRequired, 1)})},
		{"checks", "it has a check without a name", checks(module.CodeChecksAnswer{Reports: []module.CodeReport{{Result: module.CodeFailed}}})},
		{"checks", "it leaves reports unread, and does not say what the account would need for them", checks(module.CodeChecksAnswer{Unread: []module.CodeUnread{{Needs: " \n"}}})},
		{"contains", "it does not say whether the commit is in there", script(`{"answer":{}}`)},
		{"merge", "", merge(module.CodeMergeAnswer{NotMade: module.NotMadeMoved})},
		{"merge", `the merge was not made since it is "busy", and that is moved or held`, merge(module.CodeMergeAnswer{NotMade: "busy"})},
		{"merge", "it needs the commit that the base moved to, or why the merge was not made, and one of them alone", merge(module.CodeMergeAnswer{})},
		{"merge", "it needs the commit that the base moved to, or why the merge was not made, and one of them alone",
			merge(module.CodeMergeAnswer{Commit: older, NotMade: module.NotMadeHeld})},
		{"merge", `the base moved to "main", which is no whole commit`, merge(module.CodeMergeAnswer{Commit: "main"})},
		{"repositories", "it lists 10001 repositories, and the most is 10000", lists(slices.Repeat([]module.CodeRepository{{Path: web}}, 10_001)...)},
		{"repositories", `"web" is no repository's path, which is its owner's name and its own`, lists(module.CodeRepository{Path: "web"})},
		{"repositories", `"acme/.." is no repository's path, which is its owner's name and its own`, lists(module.CodeRepository{Path: "acme/.."})},
		{"repositories", `"acme/shop/web" has 3 parts, and the definition's address has two: write {repository} there where they are in groups`,
			lists(module.CodeRepository{Path: web}, module.CodeRepository{Path: "acme/shop/web"})},
		{"repositories", `the default branch of acme/web is "` + strings.Repeat("b", 120) + `", which is no name`,
			lists(module.CodeRepository{Path: web, Branch: strings.Repeat("b", 1001)})},
		{"repositories", "the stamp of acme/web has 1001 bytes, and the most is 1000", lists(module.CodeRepository{Path: web, Stamp: strings.Repeat("7", 1001)})},
		{"branches", "", branches(many(500)...)},
		{"branches", "it lists 501 branches, and the most is 500: list those, and say that there are more", branches(many(501)...)},
		{"branches", "it lists a branch that has no name", branches("main", "")},
		{"commit", "", commit("")},
		{"commit", "", commit(longest)},
		{"commit", noCommit, commit(newest[:7])},
		{"commit", noCommit, script(`{"answer":{}}`)},
		{"files", "", files()},
		{"files", "", files(slices.Repeat([]module.CodeFile{{Path: "go.mod", ID: newest}}, 10_000)...)},
		{"files", "it lists 10001 files, and the most is 10000: list the first, and say over", files(slices.Repeat([]module.CodeFile{{Path: "go.mod", ID: newest}}, 10_001)...)},
		{"files", "it lists a file without a path", files(module.CodeFile{ID: newest})},
		{"files", `the id of "go.mod" is "a1a1a1a", which is no whole one`, files(module.CodeFile{Path: "go.mod", ID: newest[:7]})},
		{"files", `"go.mod" has fewer than no bytes`, files(module.CodeFile{Path: "go.mod", ID: newest, Size: &less})},
		{"file", "", file(module.CodeFileAnswer{Bytes: []byte("x")})},
		{"file", "", file(module.CodeFileAnswer{Over: true})},
		{"file", "it has other bytes than those that git gives the id " + idOf("x"), file(module.CodeFileAnswer{Bytes: []byte("x\r")})},
		{"file", "it has other bytes than those that git gives the id " + idOf("x"), file(module.CodeFileAnswer{})},
		{"file", noFile, script(`{"answer":{}}`)},
		{"file", noFile, script(`{"answer":{"bytes":"eA==","over":true}}`)},
	} {
		err := asked[c.about](shelves(t, shelf, c.program, http.HandlerFunc(nobody)))
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.HasPrefix(err.Error(), "the engine does not take the answer: ") || !strings.HasSuffix(err.Error(), c.want)) {
			t.Errorf("the engine says\n  %v\nto %s, want\n  %s", err, c.about, c.want)
		}
	}
}

// NOBODY'S WORD ON THEIR OWN CHANGE IS A REVIEW OF IT, a commit has one spelling, and a list
// of files that was cut is not whole.
func TestHowAChangeIsRead(t *testing.T) {
	log := &logged{TB: t}
	engine := shelves(log, shelf, shelved(module.Code{Change: has[module.CodeChangeQuestion](module.CodeChangeAnswer{
		Title: "Make it\n fast", State: module.CodeOpen, Head: strings.ToUpper(newest), MergedAs: strings.ToUpper(older), Base: "Main", Author: "Bo-Lind",
		Why: strings.Repeat("w", 201), WaitsFor: []string{"bo-lind"}, Reviewed: []string{"cyd", "bo-lind"}, Approved: []string{"BO-LIND"},
		Paths: slices.Repeat([]string{"a.go"}, 10_001), Whole: true,
	})}), http.HandlerFunc(nobody))
	got, err := engine.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 42, Reviews: true, Files: true})
	files := len(got.Paths)
	got.Paths = nil
	if want := (module.CodeChangeAnswer{Title: "Make it fast", State: module.CodeOpen, Head: newest, MergedAs: older, Base: "Main", Author: "Bo-Lind",
		Why: strings.Repeat("w", 199) + "…", WaitsFor: []string{"bo-lind"}, Reviewed: []string{"cyd"}, Approved: []string{}}); err != nil || files != 10_000 || !reflect.DeepEqual(got, want) {
		t.Errorf("the engine reads\n  %+v, with %d files, %v\nwant\n  %+v", got, files, err, want)
	}
	for _, want := range []string{
		"the engine passes over the review by Bo-Lind, whose change it is",
		"the engine reads 10000 of the 10001 paths, so they are not whole",
	} {
		if !slices.Contains(log.lines, want) {
			t.Errorf("the log has %q, and not %q", log.lines, want)
		}
	}
	engine = shelves(t, shelf, shelved(module.Code{Merge: has[module.CodeMergeQuestion](module.CodeMergeAnswer{Commit: strings.ToUpper(older)})}), http.HandlerFunc(nobody))
	if merged, err := engine.CodeMerge("ada", module.CodeMergeQuestion{Repository: web, Number: 42, Head: newest, Method: "merge"}); err != nil || merged.Commit != older {
		t.Errorf("the base moved to %+v, %v", merged, err)
	}
}

// A FILE IS READ WHOLE OR NOT AT ALL, one without bytes too, by either of the ids that git
// can give it. What nobody asked for is passed over.
func TestHowAFileIsRead(t *testing.T) {
	log := &logged{TB: t}
	reads := func(q module.CodeFileQuestion, content string) (module.CodeFileAnswer, error) {
		q.Repository = web
		p := shelved(module.Code{File: has[module.CodeFileQuestion](module.CodeFileAnswer{Bytes: []byte(content)})})
		return shelves(log, shelf, p, http.HandlerFunc(nobody)).CodeFile("ada", q)
	}
	for _, id := range []string{idOf(""), strings.ToUpper(idOf("")), fmt.Sprintf("%x", sha256.Sum256([]byte("blob 0\x00")))} {
		if got, err := reads(module.CodeFileQuestion{ID: id, Most: 4}, ""); err != nil || got.Over || got.Bytes == nil || len(got.Bytes) != 0 {
			t.Errorf("an empty file with the id %s is %+v, %v", id, got, err)
		}
	}
	for content, over := range map[string]bool{"four": false, "fives": true} {
		got, err := reads(module.CodeFileQuestion{ID: idOf(content), Most: 4}, content)
		if err != nil || got.Over != over || (got.Bytes == nil) != over {
			t.Errorf("%q of four bytes at the most is %+v, %v", content, got, err)
		}
	}
	p := shelved(module.Code{Files: has[module.CodeFilesQuestion](module.CodeFilesAnswer{Over: true,
		Files: []module.CodeFile{{Path: "go.mod", ID: strings.ToUpper(newest)}, {Path: "main.go", ID: older}}})})
	files, err := shelves(log, shelf, p, http.HandlerFunc(nobody)).CodeFiles("ada", module.CodeFilesQuestion{Repository: web, Commit: newest, Names: []string{"GO.mod"}})
	if err != nil || !files.Over || len(files.Files) != 2 || files.Files[0].ID != newest {
		t.Errorf("the files are %+v, %v", files, err)
	}
	for _, want := range []string{
		"the engine reads none of a file with more than the 4 bytes it asked for: say over",
		"the engine passes over 1 files of a name it did not ask for: leave them out, or a large repository does not fit in an answer",
	} {
		if !slices.Contains(log.lines, want) {
			t.Errorf("the log has %q, and not %q", log.lines, want)
		}
	}
}

// A MERGE IS THE AGENT'S OWN: nothing else signs a request that may change something. What
// only looks changes nothing, whoever signs it.
func TestAMergeIsTheAgentsOwn(t *testing.T) {
	const (
		sent    = `{"result":1,"status":200,"outcome":"yes"}`
		foreign = `{"result":1,"refused":"the question \"code_merge\" changes things in the name of its agent alone, and \"company\" signs with nothing of an agent's"}`
		looks   = `{"result":1,"refused":"the question \"code_change\" only looks, and this request may change something at the app. A change belongs in a tool that says writes: true, in the writes of a plan, or in a question that asks for one. Only a request that changes nothing there goes under program.reads in the module's definition"}`
	)
	for _, c := range []struct{ request, merge, change string }{
		{`"method":"POST","url":"` + shelfAPI + `merges","as":"agent"`, sent, looks},
		{`"method":"POST","url":"` + shelfAPI + `merges","as":"company"`, foreign, looks},
		{`"method":"POST","url":"` + shelfAPI + `merges","as":"nobody"`, strings.Replace(foreign, "company", "nobody", 1), looks},
		{`"method":"GET","url":"` + shelfAPI + `merges","as":"company"`, sent, sent},
		{`"method":"POST","url":"` + shelfAPI + `search","as":"company"`, sent, sent},
	} {
		var got []string
		engine := shelves(t, shelf, asks(&got, `"send":{`+c.request+`}`), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		_, _ = engine.CodeMerge("ada", module.CodeMergeQuestion{Repository: web, Number: 42, Head: newest, Method: "merge"})
		if !slices.Equal(got, []string{c.merge}) {
			t.Errorf("%s: a merge has\n  %s\nwant\n  %s", c.request, got, c.merge)
		}
		_, _ = engine.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 42})
		if !slices.Equal(got, []string{c.change}) {
			t.Errorf("%s: a look has\n  %s\nwant\n  %s", c.request, got, c.change)
		}
	}
}

// WHAT THE ENGINE NEVER ASKS, a test is told of before the program has it.
func TestAQuestionAboutCodeThatIsNotAsked(t *testing.T) {
	never := shelved(module.Code{})
	never.Code.Contains = func(context.Context, *module.Run, module.CodeContainsQuestion) (bool, error) {
		t.Error("the program is asked")
		return false, nil
	}
	never.Code.Commit = func(context.Context, *module.Run, module.CodeCommitQuestion) (string, error) {
		t.Error("the program is asked for a commit")
		return "", nil
	}
	never.Code.Files = func(context.Context, *module.Run, module.CodeFilesQuestion) (module.CodeFilesAnswer, error) {
		t.Error("the program is asked for files")
		return module.CodeFilesAnswer{}, nil
	}
	never.Code.File = func(context.Context, *module.Run, module.CodeFileQuestion) (module.CodeFileAnswer, error) {
		t.Error("the program is asked for a file")
		return module.CodeFileAnswer{}, nil
	}
	commit := func(e *moduletest.Engine) error {
		_, err := e.CodeCommit("ada", module.CodeCommitQuestion{Repository: web, Branch: "main"})
		return err
	}
	files := func(q module.CodeFilesQuestion) func(*moduletest.Engine) error {
		q.Repository = web
		return func(e *moduletest.Engine) error { _, err := e.CodeFiles("ada", q); return err }
	}
	file := func(q module.CodeFileQuestion) func(*moduletest.Engine) error {
		q.Repository = web
		return func(e *moduletest.Engine) error { _, err := e.CodeFile("ada", q); return err }
	}
	contains := func(agent string, q module.CodeContainsQuestion) func(*moduletest.Engine) error {
		return func(e *moduletest.Engine) error { _, err := e.CodeContains(agent, q); return err }
	}
	merge := func(q module.CodeMergeQuestion) func(*moduletest.Engine) error {
		return func(e *moduletest.Engine) error { _, err := e.CodeMerge("ada", q); return err }
	}
	of := module.CodeContainsQuestion{Repository: web, Ancestor: older, Branch: "main"}
	for want, ask := range map[string]func(*moduletest.Engine) error{
		`there is no agent "bob"`: contains("bob", of),
		"the connection is turned off for ada, so nothing is done there as this agent": func(e *moduletest.Engine) error {
			e.Agents["ada"].Off = true
			return contains("ada", of)(e)
		},
		"the engine does not turn ada on: token has no answer": func(e *moduletest.Engine) error {
			e.Agents["ada"].Given = nil
			return contains("ada", of)(e)
		},
		`the engine does not ask: "acme" is no repository's path, which is its owner's name and its own`: contains("ada", module.CodeContainsQuestion{Repository: "acme", Ancestor: older, Branch: "main"}),
		"the engine asks this of a commit or of a branch, and not of both or neither":                    contains("ada", module.CodeContainsQuestion{Repository: web, Ancestor: older}),
		"the engine asks this of a commit or of a branch, and not of both or neither ":                   contains("ada", module.CodeContainsQuestion{Repository: web, Ancestor: older, Commit: newest, Branch: "main"}),
		`the engine has a change merged at a whole commit, and "a1a1a1a" is none`:                        merge(module.CodeMergeQuestion{Repository: web, Number: 42, Head: newest[:7], Method: "merge"}),
		`the engine has a change merged by a merge or a squash, and not by "rebase"`:                     merge(module.CodeMergeQuestion{Repository: web, Number: 42, Head: newest, Method: "rebase"}),
		`the engine asks for the files of a whole commit, and "main" is none`:                            files(module.CodeFilesQuestion{Commit: "main", Names: []string{"go.mod"}}),
		"the engine always says which names it wants, such as package.json and *.tf":                     files(module.CodeFilesQuestion{Commit: newest}),
		`the engine asks for a file by its whole id, and "a1a1a1a" is none`:                              file(module.CodeFileQuestion{ID: newest[:7], Most: 1}),
		"the engine always says how many bytes it reads at the most, such as 65536":                      file(module.CodeFileQuestion{ID: newest}),
	} {
		if err := ask(shelves(t, shelf, never, http.HandlerFunc(nobody))); err == nil || err.Error() != strings.TrimSpace(want) {
			t.Errorf("a test is told\n  %v\nwant\n  %s", err, want)
		}
	}
	if _, err := plays(t, does(nil), nobody).CodeRepositories("ada"); err == nil || err.Error() != "the definition has no jobs.code_host, so the engine asks nothing about code" {
		t.Errorf("a definition without a code host: %v", err)
	}
	quiet := definedFrom(t, shelf, "    files: true\n", "")
	never.Code.Commit, never.Code.Files, never.Code.File = nil, nil, nil
	for _, ask := range []func(*moduletest.Engine) error{commit, files(module.CodeFilesQuestion{Commit: newest, Names: []string{"go.mod"}}), file(module.CodeFileQuestion{ID: newest, Most: 1})} {
		if err := ask(shelves(t, quiet, never, http.HandlerFunc(nobody))); err == nil || err.Error() != "the definition's jobs.code_host does not say files: true, so the engine asks for none" {
			t.Errorf("a definition without files: %v", err)
		}
	}
	if _, err := shelves(t, quiet, never, http.HandlerFunc(nobody)).CodeRepositories("ada"); err != nil {
		t.Errorf("a definition without files has no repositories: %v", err)
	}
}

// Where repositories are in groups, a path has as many parts as those have.
func TestARepositoryInGroups(t *testing.T) {
	grouped := definedFrom(t, shelf, "example.com/{owner}/{name}\"", "example.com/{repository}\"")
	engine := shelves(t, grouped, shelved(module.Code{Contains: has[module.CodeContainsQuestion](true)}), http.HandlerFunc(nobody))
	for path, is := range map[string]bool{"acme/shop/web": true, web: true, "web": false, "acme//web": false, "acme/-/web": false, `acme/a\b`: false} {
		if held, err := engine.CodeContains("ada", module.CodeContainsQuestion{Repository: path, Ancestor: older, Branch: "main"}); held != is || (err == nil) != is {
			t.Errorf("%s: %v, %v, and it is a repository: %v", path, held, err, is)
		}
	}
}

// A refusal is told as one, whatever else the program said with it.
func TestARefusalAboutCode(t *testing.T) {
	engine := shelves(t, shelf, shelved(module.Code{Change: func(context.Context, *module.Run, module.CodeChangeQuestion) (module.CodeChangeAnswer, error) {
		return module.CodeChangeAnswer{State: "unsure"}, &module.Refused{Said: "The app does not reach this repository.", Remedy: "Install it there."}
	}}), http.HandlerFunc(nobody))
	got, err := engine.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 42})
	if no, is := errors.AsType[*module.Refused](err); !is || no.Remedy != "Install it there." || !reflect.DeepEqual(got, module.CodeChangeAnswer{}) {
		t.Errorf("a refusal is %+v, %v", got, err)
	}
}
