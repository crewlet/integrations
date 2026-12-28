package main

import (
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const everything = `<h2>Plan &amp; scope</h2><p>Ask <ac:link><ri:user ri:account-id="557058:ab" /></ac:link> about <strong>all</strong> of <a href="https://example.com/a">it</a>,&nbsp;or <code>run()</code>.</p>` +
	`<ul><li><p>one</p><ol><li><p>first</p></li><li><p>second</p></li></ol></li><li><p>two</p></li></ul>` +
	`<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[if a < b {
	x := "]]]]><![CDATA[>"
}]]></ac:plain-text-body></ac:structured-macro>` +
	`<table><tbody><tr><th><p>Name</p></th><th><p>State</p></th></tr><tr><td><p>a|b</p></td><td><p>done</p></td></tr></tbody></table><blockquote><p>so it is</p></blockquote><hr />`

const inMarkdown = "## Plan & scope\n\nAsk [~accountid:557058:ab] about **all** of [it](https://example.com/a), or `run()`.\n\n" +
	"- one\n  1. first\n  2. second\n- two\n\n```go\nif a < b {\n\tx := \"]]>\"\n}\n```\n\n" +
	"| Name | State |\n| --- | --- |\n| a\\|b | done |\n\n> so it is\n\n---"

// TestAPageAsMarkdown goes there and back again, and says what it can't hold.
func TestAPageAsMarkdown(t *testing.T) {
	got, lost, err := toMarkdown(everything)
	if err != nil || len(lost) > 0 {
		t.Fatalf("it loses %q (%v)", lost, err)
	}
	got = strings.ReplaceAll(got, "\u00a0", " ")
	if got != inMarkdown {
		t.Errorf("it reads\n%s\nand not\n%s", got, inMarkdown)
	}
	kept, err := toStorage(got)
	if err != nil {
		t.Fatal(err)
	}
	again, lost, err := toMarkdown(kept)
	if err != nil || len(lost) > 0 || again != got {
		t.Errorf("written and read again it is\n%s\n(%q, %v), of\n%s", again, lost, err, kept)
	}

	_, lost, err = toMarkdown(`<ac:layout><ac:layout-section><ac:layout-cell><p>x</p><ac:structured-macro ac:name="toc" /><ac:image><ri:attachment ri:filename="a.png" /></ac:image></ac:layout-cell></ac:layout-section></ac:layout>`)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "what is lost", lost, `["the page's layout","the macro toc","a picture"]`)
}

// TestMarkdownThatIsNoPage: HTML in it is left out, since one tag that is not closed has the
// whole page refused, and what looks like the end of a block of code stays in it.
func TestMarkdownThatIsNoPage(t *testing.T) {
	for markdown, want := range map[string]string{
		"a <br> b":              "<p>a  b</p>",
		"<script>x</script>\n":  "",
		"[~accountid:ab] a & b": `<p><ac:link><ri:user ri:account-id="ab" /></ac:link> a &amp; b</p>`,
		"`[~accountid:ab]`":     "<p><code>[~accountid:ab]</code></p>",
		"one  \ntwo":            "<p>one<br />\ntwo</p>",
	} {
		if got, err := toStorage(markdown); err != nil || got != want {
			t.Errorf("%q comes to %q (%v), and not to %q", markdown, got, err, want)
		}
	}
}

func working(t *testing.T) (*atlassian, *moduletest.Engine, *moduletest.Engine) {
	t.Helper()
	a := newAtlassian(t)
	_, jira, wiki := connected(t, a)
	jira.Agents["ada"], wiki.Agents["ada"] = with(productOnly), with(productOnly)
	changed(t, jira, "create")
	changed(t, wiki, "create")
	return a, jira, wiki
}

func uses(t *testing.T, e *moduletest.Engine, tool string, args map[string]any) string {
	t.Helper()
	said, err := e.Tool("ada", tool, args)
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return said
}

// TestAPageIsNeverOverwrittenUnseen: not a newer version, and not what Markdown can't show.
func TestAPageIsNeverOverwrittenUnseen(t *testing.T) {
	a, _, wiki := working(t)
	a.pages["pages/7"] = row{"id": "7", "title": "Release", "version": row{"number": 3}, "body": row{"storage": row{"value": `<p>how</p><ac:structured-macro ac:name="toc" />`}}, "_links": row{"webui": "/spaces/DOCS/pages/7"}}
	read := uses(t, wiki, "read_page", map[string]any{"page": "7"})
	for _, has := range []string{"# Release", "version: 3", "how", "the macro toc", siteAt + "/wiki/spaces/DOCS/pages/7"} {
		if !strings.Contains(read, has) {
			t.Errorf("the page reads %q, without %q", read, has)
		}
	}
	update := func(version int, drop bool) error {
		_, err := wiki.Tool("ada", "update_page", map[string]any{"page": "7", "version": version, "text": "new", "drop": drop})
		return err
	}
	if no := refusal(t, update(2, true)); !strings.Contains(no.Said, "version 3 by now") {
		t.Errorf("an older version is told %+v", no)
	}
	if no := refusal(t, update(3, false)); !strings.Contains(no.Said, "the macro toc") {
		t.Errorf("a macro is told %+v", no)
	}
	uses(t, wiki, "add_to_page", map[string]any{"page": "7", "text": "and **more**"})
	same(t, "the page with more", a.pages["pages/7"]["body"], `{"storage":{"representation":"storage","value":"\u003cp\u003ehow\u003c/p\u003e\u003cac:structured-macro ac:name=\"toc\" /\u003e\u003cp\u003eand \u003cstrong\u003emore\u003c/strong\u003e\u003c/p\u003e"}}`)
	if err := update(4, true); err != nil {
		t.Fatal(err)
	}
	same(t, "the page anew", []any{a.pages["pages/7"]["title"], a.pages["pages/7"]["version"], a.pages["pages/7"]["body"]}, `["Release",{"number":5},{"storage":{"representation":"storage","value":"\u003cp\u003enew\u003c/p\u003e"}}]`)
}

// TestAConversationOnAPage: a comment, and a reply to one of either kind.
func TestAConversationOnAPage(t *testing.T) {
	a, _, wiki := working(t)
	made := uses(t, wiki, "create_page", map[string]any{"space": "DOCS", "title": "Notes", "text": "hello"})
	if !strings.Contains(made, siteAt+"/wiki/spaces/DOCS/pages/") {
		t.Errorf("a new page answers %s", made)
	}
	var id string
	for _, p := range a.pages {
		id = p["id"].(string)
	}
	a.comments["inline-comments"] = []row{{"id": "in-1", "on": id, "body": row{"storage": row{"value": "<p>why this?</p>"}}, "properties": row{"inlineOriginalSelection": "hello"}}}
	uses(t, wiki, "comment", map[string]any{"page": id, "text": "[~accountid:ana] look"})
	uses(t, wiki, "comment", map[string]any{"page": id, "text": "because", "reply_to": "in-1"})
	said := uses(t, wiki, "read_comments", map[string]any{"page": id})
	for _, has := range []string{"[~accountid:ana] look", `"on":"hello"`, `"text":"because"`} {
		if !strings.Contains(strings.ReplaceAll(said, `": `, `":`), has) {
			t.Errorf("the comments read %s, without %s", said, has)
		}
	}
	found := uses(t, wiki, "search", map[string]any{"cql": "text ~ release"})
	if !strings.Contains(found, "more") || strings.Contains(found, "@@@") {
		t.Errorf("a search answers %s", found)
	}
}

// TestAnIssuesFields: only what was given is sent, since Jira refuses a field that is there
// and empty.
func TestAnIssuesFields(t *testing.T) {
	a, jira, _ := working(t)
	made := uses(t, jira, "create_issue", map[string]any{"project": "ENG", "type": "Task", "summary": "Do it"})
	if !strings.Contains(made, siteAt+"/browse/ENG-7") {
		t.Errorf("a new issue answers %s", made)
	}
	uses(t, jira, "update_issue", map[string]any{"issue": "ENG-7", "assignee": "ana", "labels": []string{}})
	at := "/ex/jira/" + cloudID + "/rest/api/2/issue"
	same(t, "the two sent", []string{a.bodies["POST "+at], a.bodies["PUT "+at+"/ENG-7"]},
		`["{\"fields\":{\"issuetype\":{\"name\":\"Task\"},\"project\":{\"key\":\"ENG\"},\"summary\":\"Do it\"}}","{\"fields\":{\"assignee\":{\"accountId\":\"ana\"},\"labels\":[]}}"]`)
	if _, err := jira.Tool("ada", "update_issue", map[string]any{"issue": "ENG-7"}); !strings.Contains(refusal(t, err).Said, "Nothing was given") {
		t.Errorf("an empty change is told %v", err)
	}
}
