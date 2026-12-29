package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

func looksUp(t *testing.T, e *moduletest.Engine, what, event, body, want string) {
	t.Helper()
	got, err := e.Fetch(module.Delivery{Query: map[string]string{"event": event}, Body: json.RawMessage(body)})
	if err != nil {
		t.Errorf("%s: %v", what, err)
		return
	}
	same(t, what, got, want)
}

// TestWhatJirasEventsLeaveOut: who watches the issue, whether its lead has to hear of it, and
// what was changed in words. A company with watching turned off has the rest.
func TestWhatJirasEventsLeaveOut(t *testing.T) {
	a := newAtlassian(t)
	a.watchers["7"] = []string{"ada-1", "ana"}
	_, jira, _ := connected(t, a)
	const issue = `"issue":{"id":"7","key":"ENG-7","fields":{"assignee":{"accountId":"ana"},"project":{"key":"ENG"}}}`
	update := func(by, items string) string {
		return `{"webhookEvent":"jira:issue_updated","user":{"accountId":"` + by + `"},` + issue + `,"changelog":{"items":[` + items + `]}}`
	}
	looksUp(t, jira, "an update", "", update("bo", `{"field":"status","from":"1","fromString":"To do","to":"3","toString":"Done"},{"field":"duedate","from":null,"fromString":null,"to":"2027-01-31"},`+
		`{"field":"description","fromString":"old","toString":"new"},{"field":"Rank"}`),
		`{"watchers":["ada-1","ana"],"project":"ENG","changed":"status: To do → Done\nduedate: none → 2027-01-31\ndescription was changed"}`)
	looksUp(t, jira, "a hand-over", "", update("bo", `{"field":"status","fromString":"To do","toString":"Done"},{"field":"assignee","from":"ana","fromString":"Ana","to":"ada-1","toString":"Ada"},{"field":"description","fromString":"old","toString":"new"}`),
		`{"watchers":["ada-1","ana"],"project":"ENG","changed":"status: To do → Done\nassignee: Ana → Ada\ndescription was changed","given":"Ana → Ada","also":"status: To do → Done; description was changed"}`)
	looksUp(t, jira, "one that is taken from somebody", "", update("bo", `{"field":"assignee","from":"ana","to":null}`), `{"watchers":["ada-1","ana"],"project":"ENG","changed":"assignee: ana → none","given":"ana → none"}`)
	looksUp(t, jira, "the assignee's own", "", update("ana", ``), `{"watchers":["ada-1"],"project":"-"}`)
	looksUp(t, jira, "the assignee's own comment", "", `{"webhookEvent":"comment_created","comment":{"id":"9","updateAuthor":{"accountId":"ana"}},`+issue+`}`, `{"watchers":["ada-1"],"project":"-"}`)
	looksUp(t, jira, "the assignee's own new issue", "", `{"webhookEvent":"jira:issue_created","user":{"accountId":"ana"},`+issue+`}`, `{"project":"-"}`)
	looksUp(t, jira, "one that nobody has", "", `{"webhookEvent":"jira:issue_updated","user":{},"issue":{"id":8,"fields":{"assignee":null,"project":{"key":"OPS"}}}}`, `{"project":"OPS"}`)

	a.deny["GET /rest/api/2/issue/7/watchers"] = http.StatusNotFound
	looksUp(t, jira, "one whose watchers it doesn't show", "", update("bo", ``), `{"project":"ENG"}`)
	a.deny["GET /rest/api/2/issue/7/watchers"] = http.StatusBadGateway
	if got, err := jira.Fetch(module.Delivery{Body: json.RawMessage(update("bo", ``))}); err == nil {
		t.Errorf("an outage is taken for an answer: %s", got)
	}
}

// TestATextThatIsATree: the engine reads nothing of one, so its words and whom it names come
// from here, however deep they stand. One that is markup is there already.
func TestATextThatIsATree(t *testing.T) {
	a := newAtlassian(t)
	_, jira, _ := connected(t, a)
	const tree = `{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"Look, "},{"type":"mention","attrs":{"id":"ada-1","text":"@Ada"}},{"type":"hardBreak"},{"type":"inlineCard","attrs":{"url":"https://example.com/a"}}]},` +
		`{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"mention","attrs":{"id":"bo-1"}},{"type":"text","text":" too "},{"type":"emoji","attrs":{"shortName":":smile:"}}]}]}]}]},` +
		`{"type":"codeBlock","content":[{"type":"text","text":"run()"}]}]}`
	const words = `"text":"Look, [~accountid:ada-1] (Ada)\nhttps://example.com/a\n[~accountid:bo-1] too :smile:\nrun()","mentions":["ada-1","bo-1"]`
	const project = `"project":{"key":"ENG"}`
	looksUp(t, jira, "a comment", "", `{"webhookEvent":"comment_created","comment":{"body":`+tree+`},"issue":{"id":"7","fields":{`+project+`}}}`, `{"project":"ENG",`+words+`}`)
	a.watchers["8"] = []string{"ana"} // whoever filed it, so nobody asks
	looksUp(t, jira, "a new issue", "", `{"webhookEvent":"jira:issue_created","issue":{"id":"8","fields":{`+project+`,"description":`+tree+`}}}`, `{"project":"ENG",`+words+`}`)
	looksUp(t, jira, "markup", "", `{"webhookEvent":"comment_created","comment":{"body":"[~accountid:ada-1] look"},"issue":{"id":"7","fields":{`+project+`,"description":`+tree+`}}}`, `{"project":"ENG"}`)
}

// TestATextHasItsWriterOnlyWhereItIsNew: anybody who may change an issue or a comment may have done
// so by the next event that brings its text. A comment that was deleted is nobody's words any more.
func TestATextHasItsWriterOnlyWhereItIsNew(t *testing.T) {
	jira, err := os.ReadFile("products/atlassian_jira.yaml")
	if err != nil {
		t.Fatal(err)
	}
	isNew := map[string]bool{`{webhookEvent: "jira:issue_created"}`: true, "{webhookEvent: comment_created}": true}
	seen := map[bool]int{}
	for _, event := range strings.Split(string(jira), "\n    - when: ")[1:] {
		if !strings.Contains(event, "\n      text: ") {
			continue
		}
		when, _, _ := strings.Cut(event, "\n")
		named := strings.Contains(event, "\n      writer: ")
		if seen[isNew[when]]++; named != isNew[when] {
			t.Errorf("%s: its text is new: %t, and its writer is named: %t", when, isNew[when], named)
		}
	}
	if seen[true] != len(isNew) || seen[false] == 0 {
		t.Errorf("Jira's events are %d with a new text and %d that bring one again", seen[true], seen[false])
	}
}

// TestWhoeverActedIsNoWatcher: who files an issue watches it from then on. If that made them
// somebody who has it, the lead of its unit would never hear of an issue that is nobody's.
func TestWhoeverActedIsNoWatcher(t *testing.T) {
	a := newAtlassian(t)
	_, jira, _ := connected(t, a)
	const nobodys = `"issue":{"id":"7","key":"ENG-7","fields":{"assignee":null,"project":{"key":"ENG"}}}`
	for who, id := range map[string]string{"an agent": "ada-1", "a person": "ana"} {
		comment := `{"webhookEvent":"comment_created","comment":{"id":"9","updateAuthor":{"accountId":"` + id + `"}},` + nobodys + `}`
		a.watchers["7"] = []string{id}
		looksUp(t, jira, who+" comments", "", comment, `{"project":"ENG"}`)
		looksUp(t, jira, who+" changes it", "", `{"webhookEvent":"jira:issue_updated","user":{"accountId":"`+id+`"},`+nobodys+`}`, `{"project":"ENG"}`)
		a.watchers["7"] = []string{"bo-1", id}
		looksUp(t, jira, who+" comments, and somebody else watches", "", comment, `{"watchers":["bo-1"],"project":"ENG"}`)
	}
}

func saying(id string, version int, text string) row {
	return row{"id": id, "version": row{"number": version}, "body": row{"storage": row{"value": text}}}
}

func names(id string) string { return `<ac:link><ri:user ri:account-id="` + id + `" /></ac:link>` }

// TestWhatConfluencesEventsLeaveOut: the words and whom they name. An update has only what is
// new, in words and in names, or each save would wake the same ones again.
func TestWhatConfluencesEventsLeaveOut(t *testing.T) {
	a := newAtlassian(t)
	_, _, wiki := connected(t, a)
	const page = `{"page":{"id":7,"version":2,"spaceKey":"DOCS"},"userAccountId":"ana"}`
	a.versions["pages/7@1"] = saying("7", 1, `<p>Plan</p><p>`+names("ada-1")+` owns it</p>`)
	a.versions["pages/7@2"] = saying("7", 2, `<p>Plan</p><p>`+names("ada-1")+` owns it</p><ul><li>`+names("bo-1")+` and `+names("ada-1")+` and `+names("bo-1")+` test</li></ul>`)
	looksUp(t, wiki, "a change", "page_updated", page, `{"text":"- [~accountid:bo-1] and [~accountid:ada-1] and [~accountid:bo-1] test","mentions":["bo-1"]}`)
	delete(a.versions, "pages/7@1")
	looksUp(t, wiki, "a change of a version that is gone", "page_updated", page,
		`{"text":"Plan\n\n[~accountid:ada-1] owns it\n\n- [~accountid:bo-1] and [~accountid:ada-1] and [~accountid:bo-1] test","mentions":["ada-1","bo-1"]}`)
	looksUp(t, wiki, "a new page", "page_created", page,
		`{"text":"Plan\n\n[~accountid:ada-1] owns it\n\n- [~accountid:bo-1] and [~accountid:ada-1] and [~accountid:bo-1] test","mentions":["ada-1","bo-1"]}`)

	a.versions["blogposts/8@1"] = saying("8", 1, strings.Repeat("word ", 3000))
	got, err := wiki.Fetch(module.Delivery{Query: map[string]string{"event": "blog_created"}, Body: json.RawMessage(`{"blog":{"id":8,"version":1}}`)})
	if err != nil || len(got) > mostTold+100 || !strings.Contains(string(got), "…") {
		t.Errorf("a long post comes as %d bytes (%v)", len(got), err)
	}

	const reply = `{"comment":{"id":21,"parent":{"id":20,"contentType":"comment"}}}`
	inline := saying("21", 2, `<p>Hello</p><p>`+names("ada-1")+` and `+names("bo-1")+`: why?</p>`)
	inline["pageId"], inline["properties"] = "7", row{"inlineOriginalSelection": "owns it"}
	a.comments["inline-comments"] = []row{inline}
	a.versions["inline-comments/21@1"] = saying("21", 1, `<p>Hello</p><p>`+names("ada-1")+`: why?</p>`)
	looksUp(t, wiki, "a comment on words", "comment_created", reply, `{"text":"Hello\n\n[~accountid:ada-1] and [~accountid:bo-1]: why?","mentions":["ada-1","bo-1"],"page":"7","on":"owns it"}`)
	looksUp(t, wiki, "a comment that was changed", "comment_updated", reply, `{"text":"Hello\n\n[~accountid:ada-1] and [~accountid:bo-1]: why?","mentions":["bo-1"],"page":"7","on":"owns it"}`)
	delete(inline, "properties")
	looksUp(t, wiki, "a comment on words that are not said", "comment_created", reply, `{"text":"Hello\n\n[~accountid:ada-1] and [~accountid:bo-1]: why?","mentions":["ada-1","bo-1"],"page":"7","somewhere":true}`)
	a.comments["inline-comments"], a.comments["footer-comments"] = nil, []row{inline}
	looksUp(t, wiki, "a comment on the whole page", "comment_created", reply, `{"text":"Hello\n\n[~accountid:ada-1] and [~accountid:bo-1]: why?","mentions":["ada-1","bo-1"],"page":"7"}`)
	a.comments["inline-comments"], a.comments["footer-comments"] = []row{inline}, nil

	_, err = wiki.Fetch(module.Delivery{Query: map[string]string{"event": "comment_created"}, Body: json.RawMessage(`{"comment":{"id":99,"parent":{"id":7,"contentType":"page"}}}`)})
	if no := refusal(t, err); !strings.Contains(no.Said, "no such comment") {
		t.Errorf("a comment that is gone is told %+v", no)
	}
	a.deny["GET /wiki/api/v2/footer-comments/21"] = http.StatusBadGateway
	if got, err := wiki.Fetch(module.Delivery{Query: map[string]string{"event": "comment_created"}, Body: json.RawMessage(reply)}); err == nil {
		t.Errorf("an outage is taken for an answer: %s", got)
	}
}
