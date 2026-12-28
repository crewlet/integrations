package main

import (
	"crypto/sha1" //nolint:gosec // git's own id of a file, which is no signature
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const web = "acme/apps/web" // a project in a group of a group

// Commits of it.
var (
	head  = strings.Repeat("a1", 20)
	older = strings.Repeat("b2", 20)
	made  = strings.Repeat("c3", 20)
	mixed = strings.Repeat("d4", 20) // GitLab's own, of the change and its base
)

// no is an answer that is none, and paged one with the token of the page after it.
type (
	no struct {
		status int
		said   string
	}
	paged struct {
		rows []row
		next string
	}
)

// hosted is a stand-in for GitLab as one agent's account sees it: an answer to each
// request, by its method and its path below the project or the API. A list is cut in pages.
// What was not thought of is a failure of the test.
type hosted struct {
	t     *testing.T
	has   map[string]any
	asked []string
	sent  map[string]string
}

func (h *hosted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if got := r.Header.Get("PRIVATE-TOKEN"); got != "adas-token" {
		h.t.Errorf("%s %s is signed with %q, and not as the agent", r.Method, r.URL, got)
	}
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v4")
	path = strings.TrimPrefix(path, "/projects/acme%2Fapps%2Fweb")
	what := r.Method + " " + path
	h.asked = append(h.asked, what)
	if r.Method != http.MethodGet {
		body, _ := io.ReadAll(r.Body)
		h.sent[what] = string(body)
	}
	answer, there := h.has[what+"?page_token="+r.URL.Query().Get("page_token")]
	if !there {
		answer, there = h.has[what]
	}
	if !there {
		h.t.Errorf("it asked %s, which nobody thought of", what)
		answer = no{http.StatusNotFound, "404 Not Found"}
	}
	switch answer := answer.(type) {
	case no:
		w.WriteHeader(answer.status)
		say(w, row{"message": answer.said})
	case string:
		_, _ = io.WriteString(w, answer)
	case paged:
		if answer.next != "" {
			w.Header().Set("Link", `<https://gitlab.example.com/x?page_token=`+answer.next+`&per_page=100>; rel="next"`)
		}
		say(w, answer.rows)
	case []row:
		(&gitlab{t: h.t}).page(w, r, answer)
	default:
		say(w, answer)
	}
}

// open is a merge request that nothing is wrong with, and merged by GitLab once somebody
// asks for it.
func open(with row) row {
	m := row{
		"iid": 42, "title": "Make the search fast", "state": "opened", "author": row{"username": "bo-lind"}, "draft": false,
		"sha": head, "target_branch": "main", "labels": []string{"search"}, "detailed_merge_status": "mergeable",
		"merged_at": nil, "closed_at": nil, "merge_commit_sha": nil, "squash_commit_sha": nil, "squash_on_merge": false,
		"changes_count": "2", "head_pipeline": nil,
	}
	maps.Copy(m, with)
	return m
}

// hosting is the engine with ada in a GitLab that answers this.
func hosting(t *testing.T, has map[string]any) (*moduletest.Engine, *hosted) {
	t.Helper()
	h := &hosted{t: t, has: has, sent: map[string]string{}}
	engine := connected(t, h)
	engine.Agents["ada"].Given = module.Values{"token": "adas-token"}
	return engine, h
}

const theChange = "GET /merge_requests/42"

func changeOf(t *testing.T, has map[string]any, reviews, files bool) module.CodeChangeAnswer {
	t.Helper()
	engine, _ := hosting(t, has)
	a, err := engine.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 42, Reviews: reviews, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// HOW A CHANGE STANDS IS GITLAB'S WORD, and one that it has not said is left out.
func TestAChangeStandsAsGitLabSays(t *testing.T) {
	const at = "2026-12-27T17:48:01.625Z"
	for name, tc := range map[string]struct {
		with row
		want string
	}{
		"open":         {nil, `"state":"open","at":"0001-01-01T00:00:00Z","author":"bo-lind","head":"HEAD","base":"main","labels":["search"],"merges":"clean"}`},
		"not said yet": {row{"detailed_merge_status": "checking"}, `"labels":["search"]}`},
		"in conflict":  {row{"detailed_merge_status": "conflict"}, `"merges":"conflict","why":"conflict"}`},
		"held":         {row{"detailed_merge_status": "ci_must_pass", "draft": true}, `"merges":"held","why":"ci must pass"}`},
		"being merged": {row{"state": "locked", "detailed_merge_status": "not_open"}, `"state":"open"`},
		"closed":       {row{"state": "closed", "closed_at": at}, `"state":"closed","at":"` + at + `"`},
		"merged":       {row{"state": "merged", "merged_at": at, "merge_commit_sha": made, "squash_commit_sha": older}, `"merged_as":"MADE"`},
		"moved ahead":  {row{"state": "merged", "merged_at": at}, `"merged_as":"HEAD"`},
	} {
		t.Run(name, func(t *testing.T) {
			got := told(t, changeOf(t, map[string]any{theChange: open(tc.with)}, false, false))
			if want := strings.NewReplacer("HEAD", head, "MADE", made).Replace(tc.want); !strings.Contains(strings.ReplaceAll(got, `,"at":"0001-01-01T00:00:00Z"`, ""), strings.ReplaceAll(want, `,"at":"0001-01-01T00:00:00Z"`, "")) {
				t.Errorf("it is\n%s\nwithout\n%s", got, want)
			}
		})
	}
}

// AN APPROVAL OF WHAT WAS THERE BEFORE THE LAST PUSH APPROVES NOTHING. GitLab keeps it,
// and ties none to a commit.
func TestAReviewIsOfTheNewestCommitAlone(t *testing.T) {
	who := func(name, state string) row { return row{"user": row{"username": name}, "state": state} }
	has := map[string]any{
		theChange: open(row{"merge_when_pipeline_succeeds": true}),
		// The base moved after the push, which made another version of the same head.
		theChange + "/versions": []row{
			{"head_commit_sha": head, "created_at": "2026-12-27T12:00:00Z"},
			{"head_commit_sha": head, "created_at": "2026-12-27T10:00:00Z"},
			{"head_commit_sha": older, "created_at": "2026-12-26T10:00:00Z"},
			{"head_commit_sha": head, "created_at": "2026-12-25T10:00:00Z"},
		},
		theChange + "/approvals": row{"approved_by": []row{
			{"user": row{"username": "cyd"}, "approved_at": "2026-12-27T11:00:00Z"},
			{"user": row{"username": "early"}, "approved_at": "2026-12-26T11:00:00Z"},
			{"user": row{"username": "undated"}},
		}},
		theChange + "/reviewers": []row{
			who("ana", "unreviewed"), who("dee", "review_started"), who("cyd", "approved"), who("early", "approved"),
			who("eva", "requested_changes"), who("fay", "reviewed"),
		},
		theChange + "/notes": []row{
			{"author": row{"username": "eva"}, "created_at": "2026-12-27T10:30:00Z"},
			{"author": row{"username": "fay"}, "created_at": "2026-12-26T10:30:00Z"},
		},
	}
	a := changeOf(t, has, true, false)
	same(t, "waits for", a.WaitsFor, `["ana","dee"]`)
	same(t, "reviewed", a.Reviewed, `["cyd","eva"]`)
	same(t, "approved", a.Approved, `["cyd"]`)
	if !a.MergesItself {
		t.Error("it does not say that GitLab merges it by itself")
	}
	has[theChange+"/versions"] = []row{{"head_commit_sha": older, "created_at": "2026-12-26T10:00:00Z"}}
	if a := changeOf(t, has, true, false); len(a.Approved)+len(a.Reviewed) > 0 {
		t.Errorf("GitLab has not said when the head came, and %v approved it", a.Approved)
	}
}

// A LIST THAT GITLAB CUT IS NOT WHOLE.
func TestTheFilesOfAChangeAreWholeOrSaidNotToBe(t *testing.T) {
	has := map[string]any{theChange: open(nil), theChange + "/diffs": []row{
		{"old_path": "a.go", "new_path": "a.go"}, {"old_path": "b.go", "new_path": "c.go"},
	}}
	a := changeOf(t, has, false, true)
	if same(t, "paths", a.Paths, `["a.go","b.go","c.go"]`); !a.Whole {
		t.Error("both files are there, and it does not say so")
	}
	for _, counted := range []string{"3", "2+", "1000+"} {
		has[theChange] = open(row{"changes_count": counted})
		if changeOf(t, has, false, true).Whole {
			t.Errorf("GitLab counted %s files, and two are said to be all", counted)
		}
	}
}

func ran(id int, source, status string) row {
	return row{"id": id, "sha": head, "ref": "search", "status": status, "source": source}
}

// checked is a GitLab whose commit has these pipelines, with what each holds.
func checked(rules row, pipelines ...row) map[string]any {
	return map[string]any{
		"GET ": rules, "GET /pipelines": pipelines, "GET /repository/commits/" + head + "/merge_requests": []row{},
	}
}

func holds(has map[string]any, id int, commit string, jobs, bridges, statuses []row) {
	at := fmt.Sprintf("GET /pipelines/%d", id)
	has[at+"/jobs"], has[at+"/bridges"], has["GET /repository/commits/"+commit+"/statuses"] = jobs, bridges, statuses
}

func checksOf(t *testing.T, has map[string]any, declared bool) module.CodeChecksAnswer {
	t.Helper()
	engine, _ := hosting(t, has)
	a, err := engine.CodeChecks("ada", module.CodeChecksQuestion{Repository: web, Branch: "main", Commit: head, Declared: declared})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// AN AGENT CANNOT TURN A PIPELINE GREEN. GitLab lets a status take the place of a job with
// its name, and passes the pipeline then.
func TestAStatusOverAFailedJobPassesNoPipeline(t *testing.T) {
	has := checked(row{"only_allow_merge_if_pipeline_succeeds": true}, ran(7, "push", "success"))
	jobs := []row{
		{"id": 1, "name": "test", "status": "failed"}, {"id": 2, "name": "lint", "status": "failed", "allow_failure": true},
		{"id": 3, "name": "build", "status": "failed"}, {"id": 5, "name": "build", "status": "success"},
		{"id": 6, "name": "release", "status": "manual", "allow_failure": true},
	}
	statuses := append([]row{{"id": 9, "name": "test", "status": "success", "author": row{"username": "crewlet-ada"}}}, jobs...)
	holds(has, 7, head, jobs, []row{{"id": 4, "name": "deploy", "status": "running"}}, statuses)
	a := checksOf(t, has, false)
	same(t, "required", a.Required, `[{"name":"pipeline","by":"gitlab"}]`)
	same(t, "reports", a.Reports, `[{"name":"pipeline","by":"gitlab","result":"failed"},{"name":"release","by":"gitlab-ci","result":"skipped"},`+
		`{"name":"build","by":"gitlab-ci","result":"passed"},{"name":"deploy","by":"gitlab-ci","result":"pending"},`+
		`{"name":"lint","by":"gitlab-ci","result":"failed"},{"name":"test","by":"gitlab-ci","result":"failed"},`+
		`{"name":"test","by":"crewlet-ada","account":"crewlet-ada","result":"passed"}]`)
}

// A JOB THAT MAY FAIL KEEPS NO PIPELINE BACK, and reads as failed all the same to a rule
// that names it.
func TestAJobThatMayFailKeepsNothingBack(t *testing.T) {
	has := checked(row{"only_allow_merge_if_pipeline_succeeds": true}, ran(7, "push", "success"))
	holds(has, 7, head, []row{{"id": 1, "name": "lint", "status": "failed", "allow_failure": true}}, []row{}, []row{})
	same(t, "reports", checksOf(t, has, false).Reports, `[{"name":"pipeline","by":"gitlab","result":"passed"},{"name":"lint","by":"gitlab-ci","result":"failed"}]`)
}

// A PIPELINE OF STATUSES ALONE is the word of the accounts that set them, so that the
// engine can pass over an agent's.
func TestAPipelineOfStatusesIsWhatTheirAccountsSay(t *testing.T) {
	has := checked(row{"only_allow_merge_if_pipeline_succeeds": true}, ran(7, "external", "success"))
	by := func(id int, name, who, status string) row {
		return row{"id": id, "name": name, "status": status, "author": row{"username": who}}
	}
	holds(has, 7, head, []row{}, []row{}, []row{
		by(4, "tests", "crewlet-ada", "success"), by(3, "tests", "builder", "failed"), by(2, "scan", "scanner", "success"),
	})
	same(t, "reports", checksOf(t, has, false).Reports[:3], `[{"name":"pipeline","by":"gitlab","account":"builder","result":"failed"},`+
		`{"name":"pipeline","by":"gitlab","account":"crewlet-ada","result":"passed"},{"name":"pipeline","by":"gitlab","account":"scanner","result":"passed"}]`)
}

// A PIPELINE FOR A MERGED RESULT RAN ON ANOTHER COMMIT, and only the merge request says
// that it is this one's. It comes first, since GitLab judges the merge by it.
func TestTheMergeRequestsOwnPipelineCounts(t *testing.T) {
	has := checked(row{"only_allow_merge_if_pipeline_succeeds": true}, ran(8, "duo_workflow", "failed"))
	at := "GET /repository/commits/" + head + "/merge_requests"
	has[at] = []row{open(nil), open(row{"iid": 41, "sha": older}), open(row{"iid": 40, "state": "merged"})}
	has[theChange] = open(row{"head_pipeline": row{"id": 9, "sha": mixed, "ref": "refs/merge-requests/42/merge", "status": "success", "source": "merge_request_event"}})
	holds(has, 9, mixed, []row{{"id": 1, "name": "test", "status": "success"}}, []row{}, []row{})
	same(t, "reports", checksOf(t, has, false).Reports, `[{"name":"pipeline","by":"gitlab","result":"passed"},{"name":"test","by":"gitlab-ci","result":"passed"}]`)
}

// WHAT A BRANCH REQUIRES IS SAID, OR SAID TO BE UNKNOWN, and nothing is read that nobody
// asks for.
func TestWhatABranchRequires(t *testing.T) {
	engine, gl := hosting(t, map[string]any{"GET ": row{"only_allow_merge_if_pipeline_succeeds": false}})
	q := module.CodeChecksQuestion{Repository: web, Branch: "main", Commit: head}
	a, err := engine.CodeChecks("ada", q)
	if err != nil || len(a.Required) > 0 || a.Unsaid || len(gl.asked) != 1 {
		t.Errorf("a project without rules says %+v (%v), with %v", a, err, gl.asked)
	}
	if !checksOf(t, map[string]any{"GET ": row{}}, false).Unsaid {
		t.Error("GitLab does not show the settings, and that reads as no rules")
	}
	forbidden := no{http.StatusForbidden, "403 Forbidden"}
	has := map[string]any{"GET ": row{"only_allow_merge_if_pipeline_succeeds": true}, "GET /pipelines": forbidden}
	same(t, "unread", checksOf(t, has, false).Unread, `[{"needs":"the role Reporter in acme/apps/web, or a higher one"}]`)
	has["GET "] = row{"only_allow_merge_if_pipeline_succeeds": true, "builds_access_level": "disabled"}
	if a := checksOf(t, has, false); len(a.Unread) > 0 {
		t.Errorf("a project without CI/CD leaves %v unread", a.Unread)
	}
	skipped := checked(row{"only_allow_merge_if_pipeline_succeeds": true}, ran(7, "push", "skipped"))
	holds(skipped, 7, head, []row{}, []row{}, []row{})
	same(t, "skipped", checksOf(t, skipped, false).Reports, `[{"name":"pipeline","by":"gitlab","result":"failed"}]`)
	skipped["GET "] = row{"only_allow_merge_if_pipeline_succeeds": true, "allow_merge_on_skipped_pipeline": true}
	same(t, "skipped where that will do", checksOf(t, skipped, false).Reports, `[{"name":"pipeline","by":"gitlab","result":"skipped"}]`)
}

func mergeOf(t *testing.T, has map[string]any, method string) (module.CodeMergeAnswer, *hosted, error) {
	t.Helper()
	engine, gl := hosting(t, has)
	a, err := engine.CodeMerge("ada", module.CodeMergeQuestion{Repository: web, Number: 42, Head: head, Method: method})
	return a, gl, err
}

// A MERGE IS OF THE COMMIT THAT WAS DECIDED ON, by the way that was asked for, or it is
// not made.
func TestAMergeIsOfOneCommitAndOneWay(t *testing.T) {
	const put, merge = "PUT /merge_requests/42", "PUT /merge_requests/42/merge"
	done := open(row{"state": "merged", "merge_commit_sha": made, "merged_at": "2026-12-27T17:48:01.625Z"})
	for name, tc := range map[string]struct {
		is     row
		answer any
		want   module.CodeMergeAnswer
	}{
		"merged":           {nil, done, module.CodeMergeAnswer{Commit: made}},
		"moved before":     {row{"sha": older}, nil, module.CodeMergeAnswer{NotMade: module.NotMadeMoved}},
		"moved meanwhile":  {nil, no{409, "SHA does not match HEAD of source branch: " + older}, module.CodeMergeAnswer{NotMade: module.NotMadeMoved}},
		"held by a rule":   {nil, no{405, "405 Method Not Allowed"}, module.CodeMergeAnswer{NotMade: module.NotMadeHeld}},
		"does not merge":   {nil, no{422, "Branch cannot be merged"}, module.CodeMergeAnswer{NotMade: module.NotMadeHeld}},
		"closed meanwhile": {row{"state": "closed", "closed_at": "2026-12-27T17:48:01.625Z"}, nil, module.CodeMergeAnswer{NotMade: module.NotMadeHeld}},
	} {
		t.Run(name, func(t *testing.T) {
			has := map[string]any{theChange: open(tc.is)}
			if tc.answer != nil {
				has[merge] = tc.answer
			}
			a, gl, err := mergeOf(t, has, "merge")
			if err != nil || a != tc.want {
				t.Fatalf("it came to %+v (%v), want %+v", a, err, tc.want)
			}
			if tc.answer != nil {
				same(t, "sent", json.RawMessage(gl.sent[merge]), `{"sha":"`+head+`"}`)
			}
		})
	}
	a, gl, err := mergeOf(t, map[string]any{theChange: open(nil), put: open(row{"squash_on_merge": true}), merge: done}, "squash")
	if err != nil || a.Commit != made {
		t.Fatalf("squashed it came to %+v (%v)", a, err)
	}
	same(t, "the way", json.RawMessage(gl.sent[put]), `{"squash":true}`)

	_, _, err = mergeOf(t, map[string]any{theChange: open(row{"squash_on_merge": true}), put: open(row{"squash_on_merge": true})}, "merge")
	if no := refusal(t, err); !strings.Contains(no.Said, "always squashes") {
		t.Errorf("a project that always squashes is refused with %q", no.Said)
	}
	// It answers as it does to a bad token.
	_, _, err = mergeOf(t, map[string]any{theChange: open(nil), merge: no{401, "401 Unauthorized"}}, "merge")
	if no := refusal(t, err); !strings.Contains(no.Remedy, "may merge into main") {
		t.Errorf("an account that may not merge is told %q", no.Remedy)
	}
}

// WHAT IS NOT IN A HISTORY IS TOLD APART from what the account can't see.
func TestWhatAHistoryHolds(t *testing.T) {
	const base = "GET /repository/merge_base"
	for name, tc := range map[string]struct {
		answer any
		want   bool
		no     bool
	}{
		"in it":              {row{"id": older}, true, false},
		"beside it":          {row{"id": made}, false, false},
		"nothing shared":     {no{404, "404 Merge Base Not Found"}, false, false},
		"no such commit":     {no{400, "Could not find ref: " + older}, false, false},
		"no such repository": {no{404, "404 Project Not Found"}, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			engine, _ := hosting(t, map[string]any{base: tc.answer})
			got, err := engine.CodeContains("ada", module.CodeContainsQuestion{Repository: web, Ancestor: older, Commit: head})
			if got != tc.want || (err != nil) != tc.no {
				t.Errorf("it says %v (%v)", got, err)
			}
		})
	}
	engine, _ := hosting(t, map[string]any{"GET /repository/branches/release%2F2": row{"commit": row{"id": older}}})
	if got, err := engine.CodeContains("ada", module.CodeContainsQuestion{Repository: web, Ancestor: older, Branch: "release/2"}); err != nil || !got {
		t.Errorf("a branch's newest commit is not in it: %v (%v)", got, err)
	}
	engine, _ = hosting(t, map[string]any{base: no{400, "Could not find ref: " + head}})
	if got, err := engine.CodeContains("ada", module.CodeContainsQuestion{Repository: web, Ancestor: older, Commit: head}); err == nil {
		t.Errorf("the history itself is not there, and it says %v", got)
	}
}

// A NO WITH NOTHING TO DO ABOUT IT is one of an account that the project was not given to.
func TestARepositoryOutOfSightHasNoRemedy(t *testing.T) {
	for status, remedy := range map[int]bool{401: true, 403: true, 404: false} {
		engine, _ := hosting(t, map[string]any{theChange: no{status, "no"}})
		_, err := engine.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 42})
		if no := refusal(t, err); (no.Remedy != "") != remedy {
			t.Errorf("a %d is told as %q with %q", status, no.Said, no.Remedy)
		}
	}
	engine, _ := hosting(t, map[string]any{theChange: no{429, "Too many requests"}})
	if _, err := engine.CodeChange("ada", module.CodeChangeQuestion{Repository: web, Number: 42}); err == nil {
		t.Error("a GitLab that asks to wait says how the change stands")
	} else if _, is := err.(*module.Refused); is { //nolint:errorlint // the kit's own
		t.Errorf("a GitLab that asks to wait is told as a no: %v", err)
	}
}

func TestTheRepositoriesAndBranchesOfAnAgent(t *testing.T) {
	engine, _ := hosting(t, map[string]any{"GET /projects": []row{
		{"id": 11, "path_with_namespace": web, "default_branch": "main", "last_activity_at": "2026-12-27T17:00:00Z"},
		{"id": 12, "path_with_namespace": "acme/old", "default_branch": nil, "archived": true},
	}})
	all, err := engine.CodeRepositories("ada")
	if err != nil {
		t.Fatal(err)
	}
	same(t, "repositories", all, `[{"path":"acme/apps/web","branch":"main"},{"path":"acme/old","archived":true}]`)

	for n, more := range map[int]bool{100: false, 500: false, 501: true} {
		var rows []row
		for i := range n {
			rows = append(rows, row{"name": fmt.Sprintf("b%d", i)})
		}
		engine, _ := hosting(t, map[string]any{"GET /repository/branches": rows})
		a, err := engine.CodeBranches("ada", module.CodeBranchesQuestion{Repository: web})
		if err != nil || len(a.Branches) != min(n, 500) || a.More != more {
			t.Errorf("of %d branches it has %d and more %v (%v)", n, len(a.Branches), a.More, err)
		}
	}
}

// THE FILES ARE THOSE THAT ARE ASKED FOR, from every page of the tree, and no link.
func TestTheFilesOfACommit(t *testing.T) {
	const tree = "GET /repository/tree"
	file := func(path, kind, mode string) row { return row{"id": older, "path": path, "type": kind, "mode": mode} }
	has := map[string]any{
		tree: paged{[]row{file("infra", "tree", "040000"), file("package.json", "blob", "100644"), file("main.go", "blob", "100644")}, "b"},
		tree + "?page_token=b": paged{[]row{
			file("infra/main.tf", "blob", "100755"), file("infra/link.tf", "blob", "120000"), file("sub.tf", "commit", "160000"),
		}, ""},
	}
	q := module.CodeFilesQuestion{Repository: web, Commit: head, Names: []string{"package.json", "*.tf"}}
	engine, _ := hosting(t, has)
	a, err := engine.CodeFiles("ada", q)
	if err != nil || a.Over {
		t.Fatalf("it is over %v (%v)", a.Over, err)
	}
	same(t, "files", a.Files, `[{"path":"package.json","id":"`+older+`"},{"path":"infra/main.tf","id":"`+older+`"}]`)

	has[tree+"?page_token=b"] = paged{nil, "b"} // It never ends.
	engine, gl := hosting(t, has)
	if a, err = engine.CodeFiles("ada", q); err != nil || !a.Over || len(gl.asked) != mostTree {
		t.Errorf("a tree without an end is over %v after %d pages (%v)", a.Over, len(gl.asked), err)
	}
}

func TestAFileAndTheCommitOfABranch(t *testing.T) {
	const content = `{"name":"web"}`
	id := fmt.Sprintf("%x", sha1.Sum(fmt.Appendf(nil, "blob %d\x00%s", len(content), content))) //nolint:gosec // see the import
	has := map[string]any{
		"GET /repository/blobs/" + id + "/raw": content,
		"GET /repository/branches/main":        row{"commit": row{"id": head}},
		"GET /repository/branches/none":        no{404, "404 Branch Not Found"},
		"GET /repository/branches/hidden":      no{404, "404 Project Not Found"},
	}
	engine, _ := hosting(t, has)
	for most, over := range map[int64]bool{int64(len(content)): false, int64(len(content)) - 1: true} {
		a, err := engine.CodeFile("ada", module.CodeFileQuestion{Repository: web, ID: id, Most: most})
		if err != nil || a.Over != over || !over && string(a.Bytes) != content {
			t.Errorf("of %d bytes at the most it has %q, over %v (%v)", most, a.Bytes, a.Over, err)
		}
	}
	for branch, want := range map[string]string{"main": head, "none": ""} {
		if got, err := engine.CodeCommit("ada", module.CodeCommitQuestion{Repository: web, Branch: branch}); err != nil || got != want {
			t.Errorf("%s is at %q (%v), want %q", branch, got, err, want)
		}
	}
	if got, err := engine.CodeCommit("ada", module.CodeCommitQuestion{Repository: web, Branch: "hidden"}); err == nil {
		t.Errorf("a project out of sight has a branch at %q", got)
	}
}
