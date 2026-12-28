package main

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// aPage is one at the stand-in, in the space with that id.
func (a *atlassian) aPage(id, space, title, storage string) row {
	p := row{
		"id": id, "title": title, "spaceId": space, "status": "current", "version": row{"number": 3},
		"body": row{"storage": row{"value": storage}}, "_links": row{"webui": "/spaces/DOCS/pages/" + id},
	}
	a.pages["pages/"+id] = p
	return p
}

// TestWhatTheCompanyNamedIsLookedFor: a project or a space with a typo in its key is one that
// is left out, and one that the site can't be asked for is none.
func TestWhatTheCompanyNamedIsLookedFor(t *testing.T) {
	a := newAtlassian(t)
	_, jira, wiki := connected(t, a)
	got, err := jira.TrackerProjects("ENG", "EGN", "OPS")
	if err != nil || !slices.Equal(got, []string{"ENG", "OPS"}) {
		t.Errorf("of the projects there are %q, %v", got, err)
	}
	got, err = wiki.Spaces("TS", "DOCS")
	if err != nil || !slices.Equal(got, []string{"DOCS"}) {
		t.Errorf("of the spaces there are %q, %v", got, err)
	}
	a.deny["GET /wiki/api/v2/spaces"] = http.StatusUnauthorized
	if got, err := wiki.Spaces("DOCS"); err == nil || !strings.Contains(refusal(t, err).Said, "refused the administrator's") {
		t.Errorf("with a token that is not taken there are %q, %v", got, err)
	}
}

// TestAnAgentSearchesAsItself, so that it finds no page that its own account can't read. For one
// that has none there, the company's searches the spaces that it named.
func TestAnAgentSearchesAsItself(t *testing.T) {
	a, _, wiki := working(t)
	a.search = nil
	found, err := wiki.SearchPages("ada", `how to "release" (AND deploy) C:\x a* v1.2 don't-stop?`, "docs", "TEAM")
	if err != nil {
		t.Fatal(err)
	}
	same(t, "what is found", found, `[{"id":"7","space":"DOCS","title":"Release \u0026 more","url":"https://acme.atlassian.net/wiki/spaces/DOCS/pages/7","text":"how we release"}]`)
	if _, err := wiki.SearchPages("ada", "deploy"); err != nil {
		t.Fatal(err)
	}
	if _, err := wiki.SearchPages("", "deploy", "DOCS"); err != nil {
		t.Fatal(err)
	}
	if found, err := wiki.SearchPages("ada", `"?"`); err != nil || len(found) > 0 {
		t.Errorf("for no word at all it finds %v, %v", found, err)
	}
	want := []string{
		`Ada (crewlet:ada): space IN ("DOCS","TEAM") AND type = page AND text ~ "how to release and deploy C x a v1.2 don't stop"`,
		`Ada (crewlet:ada): type = page AND text ~ "deploy"`,
		`the company: space IN ("DOCS") AND type = page AND text ~ "deploy"`,
	}
	if !slices.Equal(a.search, want) {
		t.Errorf("it searched for\n%s\nand not\n%s", strings.Join(a.search, "\n"), strings.Join(want, "\n"))
	}

	a.deny["GET /ex/confluence/"+cloudID+"/wiki/rest/api/search"] = http.StatusForbidden
	_, err = wiki.SearchPages("ada", "deploy")
	if no := refusal(t, err); !strings.Contains(no.Said, "it was denied") {
		t.Errorf("it is told %q", no.Said)
	}
}

// TestAPageIsFoundWithAllThatIsSaidOfIt, where Confluence hands over the space and the pages
// above it.
func TestAPageIsFoundWithAllThatIsSaidOfIt(t *testing.T) {
	a, _, wiki := working(t)
	a.found = []row{
		{"content": row{"id": "8", "title": "Deploying", "space": row{"key": "TEAM"}, "ancestors": []row{{"title": "Runbooks"}, {"title": "Web"}}}, "url": "/x/abc"},
		{"user": row{"accountId": "ana"}},
	}
	found, err := wiki.SearchPages("ada", "deploy")
	if err != nil {
		t.Fatal(err)
	}
	same(t, "what is found", found, `[{"id":"8","space":"TEAM","title":"Deploying","url":"https://acme.atlassian.net/wiki/x/abc","above":["Runbooks","Web"]}]`)
}

// TestThePagesOfASpace: all of them to the end of the listing, and none that is in the trash.
func TestThePagesOfASpace(t *testing.T) {
	a := newAtlassian(t)
	_, _, wiki := connected(t, a)
	for i := range 5 {
		a.aPage(fmt.Sprint(20+i), "1", fmt.Sprint("Page ", i), "<p>x</p>")
	}
	a.pages["pages/22"]["status"] = "trashed"
	a.aPage("30", "2", "Page 9", "<p>x</p>")
	a.pages["blogposts/31"] = row{"id": "31", "title": "A post", "spaceId": "1", "status": "current", "version": row{"number": 1}}
	got, err := wiki.ListPages("DOCS")
	if err != nil {
		t.Fatal(err)
	}
	same(t, "its pages", got, `{"pages":[{"id":"20","title":"Page 0","version":"3"},{"id":"21","title":"Page 1","version":"3"},{"id":"23","title":"Page 3","version":"3"},{"id":"24","title":"Page 4","version":"3"}]}`)

	a.lots = 999
	if got, err := wiki.ListPages("TEAM"); err != nil || got.Over || len(got.Pages) != 1000 {
		t.Errorf("of 1,000 it lists %d, over %t, %v", len(got.Pages), got.Over, err)
	}
	a.lots = 1000
	if got, err := wiki.ListPages("TEAM"); err != nil || !got.Over {
		t.Errorf("of 1,001 it lists %d, over %t, %v", len(got.Pages), got.Over, err)
	}
	_, err = wiki.ListPages("NONE")
	if no := refusal(t, err); !strings.Contains(no.Said, "there is no space NONE") || !strings.Contains(no.Remedy, "key") {
		t.Errorf("of a space that isn't there it says %+v", no)
	}
}

// TestPagesByTheirTitleAndTheirLabel, whatever else Confluence hands over: one whose title is
// only like it would be written over.
func TestPagesByTheirTitleAndTheirLabel(t *testing.T) {
	a := newAtlassian(t)
	_, _, wiki := connected(t, a)
	a.aPage("20", "1", "Deploying", "")
	a.aPage("21", "1", "Deploying the web", "")
	a.aPage("22", "1", "Alerts", "")
	a.aPage("23", "1", "Old", "")["status"] = "trashed"
	a.labels["21"], a.labels["22"], a.labels["23"] = []string{"skill"}, []string{"skill", "web"}, []string{"skill"}
	ids := func(all []module.ListedPage, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, p := range all {
			ids = append(ids, p.ID)
		}
		return strings.Join(ids, " ")
	}
	if got := ids(wiki.PagesTitled("DOCS", "deploying", "Deploying", "alerts", "Old", "None")); got != "20 22" {
		t.Errorf("by their titles it finds %s", got)
	}
	if got := ids(wiki.PagesLabelled("DOCS", "Skill")); got != "21 22" {
		t.Errorf("by their label it finds %s", got)
	}
	if got := ids(wiki.PagesLabelled("DOCS", "nobody")); got != "" {
		t.Errorf("by a label that is not there it finds %s", got)
	}
}

// TestWhatPagesSay: as Markdown, with the head of a tool skill as it was written.
func TestWhatPagesSay(t *testing.T) {
	a := newAtlassian(t)
	_, _, wiki := connected(t, a)
	const head = "---\nname: deploy\ntrigger: |\n  * all\n---"
	storage, err := toStorage("```yaml\n" + head + "\n```\n\nTag the **release**.")
	if err != nil {
		t.Fatal(err)
	}
	a.aPage("20", "1", "Deploying", storage)
	a.aPage("21", "2", "Long", "<p>"+strings.Repeat("a", 70000)+"</p>")
	a.aPage("22", "1", "Old", "<p>x</p>")["status"] = "trashed"
	a.aPage("23", "9", "Of a space that went", "<p>x</p>")
	got, err := wiki.ReadPages("22", "20", "21", "23", "24")
	if err != nil {
		t.Fatal(err)
	}
	want := []module.WikiPage{
		{ID: "22", Gone: true},
		{ID: "20", Space: "DOCS", Title: "Deploying", Version: "3", Text: "```yaml\n" + head + "\n```\n\nTag the **release**."},
		{ID: "21", Space: "TEAM", Title: "Long", Version: "3", Over: true},
		{ID: "23", Gone: true}, {ID: "24", Gone: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("they say\n%+v\nand not\n%+v", got, want)
	}
}

// TestAPageIsPublished: made once, written over as it was read, and taken away.
func TestAPageIsPublished(t *testing.T) {
	a := newAtlassian(t)
	_, _, wiki := connected(t, a)
	a.refuses = "not one"
	made, err := wiki.WritePage(module.KnowledgeWriteQuestion{Space: "DOCS", Under: "7", Title: "Deploying", Text: "Tag it.", Labels: []string{"skill", "not one", "web"}})
	if err != nil {
		t.Fatal(err)
	}
	same(t, "what is made", made, fmt.Sprintf(`{"id":%q,"version":"1","url":"https://acme.atlassian.net/wiki/spaces/DOCS/pages/%s","labels":["skill","web"]}`, made.ID, made.ID))
	p := a.pages["pages/"+made.ID]
	if p["spaceId"] != "1" || p["parentId"] != "7" || !strings.Contains(fmt.Sprint(p["body"]), "<p>Tag it.</p>") {
		t.Errorf("Confluence has %v", p)
	}

	again := module.KnowledgeWriteQuestion{ID: made.ID, Version: made.Version, Title: "Deploying it", Text: "Tag it twice."}
	is, err := wiki.WritePage(again)
	if err != nil || is.ID != made.ID || is.Version != "2" || p["title"] != "Deploying it" {
		t.Errorf("written again it is %+v, %v: %v", is, err, p)
	}
	if _, err := wiki.WritePage(again); !errors.Is(err, module.ErrPageMoved) || !strings.Contains(fmt.Sprint(p["body"]), "twice") {
		t.Errorf("over a version that is no more: %v", err)
	}
	a.deny["PUT /wiki/api/v2/pages/"] = http.StatusForbidden
	again.Version = "2"
	_, err = wiki.WritePage(again)
	if no := refusal(t, err); !strings.Contains(no.Said, "it was denied") {
		t.Errorf("where nobody saved it since, it is told %q", no.Said)
	}
	_, err = wiki.WritePage(module.KnowledgeWriteQuestion{Space: "NONE", Title: "x", Text: "x"})
	if no := refusal(t, err); !strings.Contains(no.Said, "there is no space NONE") {
		t.Errorf("in a space that isn't there it says %+v", no)
	}

	for _, id := range []string{made.ID, "404"} {
		if err := wiki.DeletePage(id); err != nil {
			t.Errorf("deleting %s: %v", id, err)
		}
	}
	if p["status"] != "trashed" {
		t.Errorf("deleted, it is %v", p["status"])
	}
	a.deny["DELETE /wiki/api/v2/pages/"] = http.StatusForbidden
	refusal(t, wiki.DeletePage(made.ID))
	a.deny["PUT /wiki/api/v2/pages/"] = http.StatusNotFound
	delete(a.pages, "pages/"+made.ID)
	if _, err := wiki.WritePage(again); !errors.Is(err, module.ErrPageMoved) {
		t.Errorf("over a page that is gone: %v", err)
	}
}
