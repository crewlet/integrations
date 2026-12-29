package main

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const issuesPath = "/ex/jira/" + cloudID + "/rest/api/2/issue"

// TestAnIssuesFields: only what was given is sent, since Jira refuses a field that is there
// and empty.
func TestAnIssuesFields(t *testing.T) {
	a, jira, _ := working(t)
	a.desk.takes = nil
	made := uses(t, jira, "create_issue", map[string]any{"project": "ENG", "type": "Task", "summary": "Do it"})
	if !strings.Contains(made, siteAt+"/browse/ENG-7") {
		t.Errorf("a new issue answers %s", made)
	}
	uses(t, jira, "update_issue", map[string]any{"issue": "ENG-7", "assignee": "ana", "labels": []string{}})
	same(t, "the two sent", []string{a.bodies["POST "+issuesPath], a.bodies["PUT "+issuesPath+"/ENG-7"]},
		`["{\"fields\":{\"issuetype\":{\"name\":\"Task\"},\"project\":{\"key\":\"ENG\"},\"summary\":\"Do it\"}}","{\"fields\":{\"assignee\":{\"accountId\":\"ana\"},\"labels\":[]}}"]`)
	if _, err := jira.Tool("ada", "update_issue", map[string]any{"issue": "ENG-7"}); !strings.Contains(refusal(t, err).Said, "Nothing was given") {
		t.Errorf("an empty change is told %v", err)
	}
}

type args = map[string]any

// told is what an agent reads of a call that Jira or the module refuses.
func told(t *testing.T, e *moduletest.Engine, tool string, args args) string {
	t.Helper()
	_, err := e.Tool("ada", tool, args)
	return refusal(t, err).Said
}

func holds(t *testing.T, what, text string, all ...string) {
	t.Helper()
	for _, has := range all {
		if !strings.Contains(text, has) {
			t.Errorf("%s reads %q, without %q", what, text, has)
		}
	}
}

// TestAFieldThatSomebodyAdded is given by the name that people see, or by its id, and in the
// words that people see.
func TestAFieldThatSomebodyAdded(t *testing.T) {
	a, jira, _ := working(t)
	uses(t, jira, "update_issue", args{"issue": "ENG-7", "fields": []string{
		"story points=2.5", "Sprint=12", "Severity=high", "Area=Shop > Cart", "Components=API", "Components=Web, old", "customfield_10033=ana", `Impact={"a": 1}`,
	}})
	same(t, "what is sent", a.bodies["PUT "+issuesPath+"/ENG-7"], `"{\"fields\":{\"components\":[{\"id\":\"31\"},{\"id\":\"32\"}],\"customfield_10016\":2.5,\"customfield_10020\":12,`+
		`\"customfield_10030\":{\"id\":\"1\"},\"customfield_10031\":{\"child\":{\"id\":\"51\"},\"id\":\"5\"},\"customfield_10033\":{\"accountId\":\"ana\"},\"customfield_10034\":{\"a\":1}}}"`)
	uses(t, jira, "update_issue", args{"issue": "ENG-7", "fields": []string{"Sprint=", "Components="}})
	same(t, "what empties one", a.bodies["PUT "+issuesPath+"/ENG-7"], `"{\"fields\":{\"components\":[],\"customfield_10020\":null}}"`)

	for given, says := range map[string]string{
		"Severity=Medium": "Severity does not take \"Medium\". It takes one of: High | Low.",
		"Area=Shop > Bin": "one of: Shop > Cart", "Sprint=Sprint 3": "It takes a sprint's id", "Story Points=many": "It takes a number",
		"Team=Blue": "Give the id in place of the name: customfield_10032 or customfield_10033", "Colour=red": "There is no field \"Colour\" here. There are: Area, Components,",
		"Severity": "Write it as name=value",
	} {
		holds(t, given, told(t, jira, "update_issue", args{"issue": "ENG-7", "fields": []string{given}}), says)
	}
	holds(t, "two of one", told(t, jira, "update_issue", args{"issue": "ENG-7", "fields": []string{"Severity=High", "Severity=Low"}}), "takes one value, and here are 2")
}

// TestWhatAnIssueLacks: Jira names a required field by its id alone. The agent reads its name
// and what it takes, and nothing of one that Jira fills in.
func TestWhatAnIssueLacks(t *testing.T) {
	a, jira, _ := working(t)
	give := args{"project": "ENG", "type": "Task", "summary": "Do it"}
	no := told(t, jira, "create_issue", give)
	holds(t, "a create", no, "customfield_10030: It is required", "These have to be there too: Severity (one of: High | Low).")
	give["fields"] = []string{"Severity=Low"}
	uses(t, jira, "create_issue", give)
	same(t, "the new one", a.bodies["POST "+issuesPath], `"{\"fields\":{\"customfield_10030\":{\"id\":\"2\"},\"issuetype\":{\"name\":\"Task\"},\"project\":{\"key\":\"ENG\"},\"summary\":\"Do it\"}}"`)
	give["type"] = "Story"
	holds(t, "another type", told(t, jira, "create_issue", give), `ENG has no type "Story" for you. It has: Bug, Task.`)

	holds(t, "a move", told(t, jira, "move_issue", args{"issue": "ENG-7", "transition": "41"}), "Resolution (one of: Done)")
	uses(t, jira, "move_issue", args{"issue": "ENG-7", "transition": "41", "fields": []string{"Resolution=Done"}})
	same(t, "the move", a.bodies["POST "+issuesPath+"/ENG-7/transitions"], `"{\"fields\":{\"resolution\":{\"id\":\"9\"}},\"transition\":{\"id\":\"41\"}}"`)

	// What Jira said is told also where nobody can say what is missing.
	a.deny["GET "+issuesPath+"/createmeta"] = http.StatusServiceUnavailable
	delete(give, "fields")
	if no := told(t, jira, "create_issue", give); strings.Contains(no, "there too") || !strings.Contains(no, "customfield_10030") {
		t.Errorf("without the list it reads %q", no)
	}
}

// TestTheFieldsThatThereAre of an issue and of a new one, whose list has two pages.
func TestTheFieldsThatThereAre(t *testing.T) {
	_, jira, _ := working(t)
	for what, give := range map[string]args{"an issue": {"issue": "ENG-7"}, "a new one": {"project": "ENG", "type": "Task"}} {
		all := uses(t, jira, "list_fields", give)
		holds(t, what, all, `"name":"Severity"`, `"required":true`, "one of: High | Low", "Shop > Cart", `"name":"Story Points"`, `"name":"Summary"`)
		if n, needed := strings.Count(all, `"takes"`), strings.Count(all, `"required":true`); n != 12 || needed != 2 {
			t.Errorf("%s has %d fields, %d of them required: %s", what, n, needed, all)
		}
	}
	holds(t, "neither", told(t, jira, "list_fields", args{"project": "ENG"}), "Say which issue")
}

// TestAnIssueAsItIsRead: each field that somebody added stands there by its name, a sprint with
// the id that sets it, and nothing that is empty.
func TestAnIssueAsItIsRead(t *testing.T) {
	a, jira, _ := working(t)
	a.kept["9"] = &file{name: "a.log", kind: "text/plain", on: "ENG-7"}
	a.desk.links = []row{{"type": "70", "in": "ENG-3", "out": "ENG-7"}}
	a.desk.has = row{
		"summary": "Do it", "description": "All of it", "status": row{"name": "Open"}, "issuetype": row{"name": "Task"}, "project": row{"name": "Engineering"},
		"assignee": row{"accountId": "ana", "displayName": "Ana"}, "reporter": nil, "labels": []string{"x"}, "votes": row{"votes": 1}, "resolution": nil,
		"parent": row{"key": "ENG-1", "fields": row{"summary": "The epic", "status": row{"name": "Open"}}}, "components": []row{{"id": "31", "name": "API"}},
		"attachment":        []row{{"id": "9", "filename": "a.log", "mimeType": "text/plain", "size": 3, "created": "2026-12-28"}},
		"customfield_10020": []row{{"id": 12, "name": "Sprint 3", "state": "active", "boardId": 1}}, "customfield_10016": 2.5,
		"customfield_10031": row{"id": "5", "value": "Shop", "child": row{"id": "51", "value": "Cart"}}, "customfield_10019": "0|i0001", "customfield_10040": []row{},
		"customfield_10032": "Blue", "customfield_10033": row{"accountId": "bo", "displayName": "Bo"},
	}
	a.desk.names = map[string]string{"customfield_10020": "Sprint", "customfield_10016": "Story Points", "customfield_10031": "Area", "customfield_10019": "Rank", "customfield_10040": "Flagged", "customfield_10032": "Team", "customfield_10033": "Team", "components": "Components", "votes": "Votes"}
	for id := range a.desk.names {
		if strings.HasPrefix(id, "custom") {
			a.desk.kinds[id] = row{"type": "any", "custom": "com.example:x"}
		}
	}
	a.desk.kinds["customfield_10019"] = row{"type": "any", "custom": "com.pyxis.greenhopper.jira:gh-lexo-rank"}
	got := uses(t, jira, "read_issue", args{"issue": "ENG-7"})
	holds(t, "an issue", got, `"assignee":"Ana [~accountid:ana]"`, `"how":"is blocked by","issue":"ENG-3"`, `"summary":"The epic"`, `"id":"9","name":"a.log"`, siteAt+"/browse/ENG-7",
		`"fields":{"Area":"Shop > Cart","Components":["API"],"Sprint":["Sprint 3 (id 12, active)"],"Story Points":2.5,"Team (customfield_10032)":"Blue","Team (customfield_10033)":"Bo [~accountid:bo]"}`)
	if !strings.HasSuffix(got, `"description":"All of it"}`) || strings.Contains(got, "reporter") {
		t.Errorf("an issue reads %s", got)
	}
	if asked := a.search[len(a.search)-1]; !strings.Contains(asked, "-worklog") {
		t.Errorf("it asked %s", asked)
	}
}

// TestALink stands the way that the agent said, whichever end it is, and is read back.
func TestALink(t *testing.T) {
	a, jira, _ := working(t)
	for how, want := range map[string]string{"blocks": "ENG-7 blocks ENG-9.", "Is blocked by": "ENG-7 is blocked by ENG-9."} {
		a.desk.links = nil
		if got := uses(t, jira, "link_issues", args{"issue": "ENG-7", "how": how, "other": "ENG-9"}); got != want {
			t.Errorf("%s: it answers %q, not %q", how, got, want)
		}
	}
	holds(t, "no such link", told(t, jira, "link_issues", args{"issue": "ENG-7", "how": "eats", "other": "ENG-9"}), `no link "eats". It has: blocks, is blocked by, relates to.`)
}

// TestACommentOfItsOwn is written anew, and nobody else's is.
func TestACommentOfItsOwn(t *testing.T) {
	a, jira, _ := working(t)
	ada := a.accounts[len(a.accounts)-1].ID
	a.desk.comments = map[string]row{"1": {"id": "1", "author": row{"accountId": ada}}, "2": {"id": "2", "author": row{"accountId": "ana"}}}
	uses(t, jira, "edit_comment", args{"issue": "ENG-7", "comment": "1", "text": "better"})
	holds(t, "a person's", told(t, jira, "edit_comment", args{"issue": "ENG-7", "comment": "2", "text": "worse"}), "not yours")
	if sent := a.bodies["PUT "+issuesPath+"/ENG-7/comment/1"]; sent != `{"body":"better"}` || slices.Contains(a.wrote, "PUT "+issuesPath+"/ENG-7/comment/2") {
		t.Errorf("it wrote %s and %q", sent, a.wrote)
	}
}

// TestANoForWantOfAPermission names the role that the agent has, and who can change it. One for
// another reason does not.
func TestANoForWantOfAPermission(t *testing.T) {
	a, jira, wiki := working(t)
	jira.Agents["ada"].Level = aRole + "10101"
	const how = "An administrator can choose another role for you in Crewlet."
	holds(t, "what it can't see", told(t, jira, "read_issue", args{"issue": "ENG-99"}), "you do not have permission", "Your role there is Developers. "+how)
	a.deny["DELETE /ex/confluence/"] = http.StatusForbidden
	holds(t, "a page", told(t, wiki, "trash_page", args{"page": "7"}), "Your role there is Product access only. "+how)
	a.deny["GET /rest/api/3/role"] = http.StatusServiceUnavailable
	if no := told(t, jira, "read_issue", args{"issue": "ENG-99"}); strings.Contains(no, "Your role") || !strings.Contains(no, how) {
		t.Errorf("where nobody knows the role it reads %q", no)
	}
	if no := told(t, jira, "read_file", args{"attachment": "none"}); strings.Contains(no, "role") {
		t.Errorf("what is not there reads %q", no)
	}
}

// TestProjects: only what an agent needs of each, and how to read on.
func TestProjects(t *testing.T) {
	a, jira, _ := working(t)
	got := uses(t, jira, "list_projects", args{"query": "eng", "from": 0})
	holds(t, "the projects", got, `"projects":[{"key":"ENG","name":"Engineering"}]`, "Say from: 1 for the next")
	if asked := a.search[len(a.search)-1]; !strings.Contains(asked, "query=eng") {
		t.Errorf("it asked %s", asked)
	}
}

// TestAFileAtAtlassian goes there as it is without anybody being asked, and is read as text a
// part at a time. Of any other the agent reads how to fetch it.
func TestAFileAtAtlassian(t *testing.T) {
	a, jira, wiki := working(t)
	a.pages["pages/7"] = row{"id": "7", "title": "Release", "version": row{"number": 3}}
	long := strings.Repeat("é", mostShown) + "the end"
	for _, p := range []struct {
		at      *moduletest.Engine
		on, key string
		word    string
	}{{jira, "issue", "ENG-7", "JIRA"}, {wiki, "page", "7", "CONFLUENCE"}} {
		clear(a.kept)
		give := args{p.on: p.key, "file": moduletest.File{Name: "a.log", Type: "text/plain", Bytes: []byte(long)}}
		plan, err := p.at.Plan("ada", "attach", give)
		if err != nil || plan.Class != module.ClassOperate || !strings.HasPrefix(plan.To, "attach a.log to ") {
			t.Fatalf("%s: it plans %+v (%v)", p.word, plan, err)
		}
		all, err := p.at.Allow("ada", "attach", give)
		if err != nil || len(all) != 1 || all[0].Outcome != moduletest.Made || len(a.kept) != 1 {
			t.Fatalf("%s: it came to %+v (%v), and %d are kept", p.word, all, err, len(a.kept))
		}
		var id string
		for id = range a.kept {
		}
		first := uses(t, p.at, "read_file", args{"attachment": id})
		holds(t, "its first part", first, "a.log (text/plain, 40007 bytes), characters 1 to 20000 of 20007. Say from: 20000 for the next")
		if rest := uses(t, p.at, "read_file", args{"attachment": id, "from": mostShown}); !strings.HasSuffix(rest, "---\n\nthe end") {
			t.Errorf("the rest reads %q", rest)
		}
		fetch := "curl -fsSL -u \"$" + p.word + "_USERNAME:$" + p.word + "_API_TOKEN\" -o attachment \"$" + p.word + "_URL/rest/api/"
		for why, f := range map[string]*file{
			"it is no text":              {name: "a.png", kind: "image/png", on: "7", content: []byte("pixels")},
			"it is larger than 8 MiB":    {name: "b.log", kind: "text/plain", on: "7", size: mostRead + 1},
			"bytes): it is no text":      {name: "c", kind: "image/png", on: "7"},
			"can't be shown here: it is": {name: "d", kind: "application/octet-stream", on: "7", content: []byte{'a', 0}},
		} {
			a.kept[id] = f
			why = strings.TrimPrefix(why, "bytes): ")
			holds(t, f.name, uses(t, p.at, "read_file", args{"attachment": id}), why, fetch, "A person can open it at "+siteAt)
		}
	}
	a.kept["att1"] = &file{name: "plan.csv", kind: "text/csv", on: "7", content: []byte("a,b")}
	holds(t, "a page's files", uses(t, wiki, "list_files", args{"page": "7"}), `"id":"att1","name":"plan.csv","type":"text/csv","size":3`)
}

// TestAPageIsPutElsewhere: under another, in the trash, and under labels.
func TestAPageIsPutElsewhere(t *testing.T) {
	a, _, wiki := working(t)
	for _, id := range []string{"7", "8"} {
		a.pages["pages/"+id] = row{"id": id, "title": "Page " + id, "version": row{"number": 1}, "body": row{"storage": row{"value": "<p>x</p>"}}}
	}
	uses(t, wiki, "move_page", args{"page": "7", "under": "8"})
	if a.pages["pages/7"]["parentId"] != "8" {
		t.Errorf("the page is at %v", a.pages["pages/7"])
	}
	a.labels["7"] = []string{"old"}
	got := uses(t, wiki, "label_page", args{"page": "7", "add": []string{"howto", "ops"}, "remove": []string{"old", "never-there"}})
	holds(t, "the labels", got, `"labels":["howto","ops"]`)
	holds(t, "the page", uses(t, wiki, "read_page", args{"page": "7"}), "\nlabels: howto, ops\n")
	holds(t, "no label", told(t, wiki, "label_page", args{"page": "7"}), "Nothing was given")
	uses(t, wiki, "trash_page", args{"page": "7"})
	if at := "DELETE /ex/confluence/" + cloudID + "/wiki/api/v2/pages/7"; a.pages["pages/7"]["status"] != "trashed" || !slices.Contains(a.wrote, at) {
		t.Errorf("the page is %v, after %q", a.pages["pages/7"], a.wrote)
	}
}
