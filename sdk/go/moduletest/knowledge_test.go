package moduletest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	binder    = "testdata/binder.yaml"
	binderAPI = "https://acme.binder.example.com/"
)

// binds is the engine for the binder, with one agent.
func binds(t testing.TB, file string, p moduletest.Program, vendor http.Handler) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, file, p, vendor)
	engine.Given = module.Values{"site": "acme", "key": "the-companys-key"}
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
	return engine
}

// bound is a program with these handlers, and an answer of nothing for each of the others.
func bound(k module.Knowledge) module.Program {
	if k.Search == nil {
		k.Search = has[module.KnowledgeSearchQuestion]([]module.FoundPage{})
	}
	if k.Pages == nil {
		k.Pages = has[module.KnowledgePagesQuestion](module.KnowledgePagesAnswer{})
	}
	if k.Read == nil {
		k.Read = has[module.KnowledgeReadQuestion]([]module.WikiPage{})
	}
	if k.Spaces == nil {
		k.Spaces = has[module.KnowledgeSpacesQuestion]([]string{})
	}
	if k.Write == nil {
		k.Write = has[module.KnowledgeWriteQuestion](module.WrittenPage{ID: "7"})
	}
	if k.Delete == nil {
		k.Delete = func(context.Context, *module.Run, module.KnowledgeDeleteQuestion) error { return nil }
	}
	return module.Program{Knowledge: k}
}

// WHAT IS WRITTEN IN THE COMPANY'S WIKI, as a module's own test goes through it: a search as
// an agent and as the company, then the pages of a space, and what one of them says.
func TestThePagesOfAWiki(t *testing.T) {
	get := func(ctx context.Context, run *module.Run, as, path string, into any) error {
		return asksOf(ctx, run, as, http.MethodGet, binderAPI+path, nil, into)
	}
	p := bound(module.Knowledge{
		Search: func(ctx context.Context, run *module.Run, q module.KnowledgeSearchQuestion) (found []module.FoundPage, err error) {
			as := "company"
			if q.Agent != nil {
				as = "agent"
			}
			at := url.Values{"q": {q.Text}, "in": {strings.Join(q.Within, ",")}, "most": {fmt.Sprint(q.Most)}}
			err = get(ctx, run, as, "search?"+at.Encode(), &found)
			return found, err
		},
		Pages: func(ctx context.Context, run *module.Run, q module.KnowledgePagesQuestion) (all module.KnowledgePagesAnswer, err error) {
			err = get(ctx, run, "company", "spaces/"+q.Space, &all.Pages)
			return all, err
		},
		Read: func(ctx context.Context, run *module.Run, q module.KnowledgeReadQuestion) (all []module.WikiPage, err error) {
			err = get(ctx, run, "company", "pages?ids="+strings.Join(q.IDs, ","), &all)
			return all, err
		},
		Spaces: func(ctx context.Context, run *module.Run, q module.KnowledgeSpacesQuestion) (there []string, err error) {
			err = get(ctx, run, "company", "spaces?keys="+strings.Join(q.Keys, ","), &there)
			return there, err
		},
	})
	var asked []string
	engine := binds(t, binder, p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")+" "+r.URL.RequestURI())
		_ = json.NewEncoder(w).Encode(map[string]any{
			"/search":    []module.FoundPage{{ID: "7", Space: "ENG", Title: " How we\ndeploy ", URL: "http://binder.example.com/7", Text: "Tag it.\nThen wait.", Above: []string{"Run\nbooks"}}},
			"/spaces/TS": []module.ListedPage{{ID: "7", Title: "Deploying", Version: "3"}},
			"/pages":     []module.WikiPage{{ID: "8", Gone: true}, {ID: "7", Space: "TS", Title: "Deploying", Version: "3", Text: "Tag it."}},
			"/spaces":    []string{"eng"},
		}[r.URL.Path])
	}))
	found := []module.FoundPage{{ID: "7", Space: "ENG", Title: "How we deploy", Text: "Tag it.\nThen wait.", Above: []string{"Run books"}}}
	for agent, in := range map[string][]string{"ada": nil, "": {" eng "}} {
		if got, err := engine.SearchPages(agent, "how do we deploy", in...); err != nil || !reflect.DeepEqual(got, found) {
			t.Errorf("as %q it finds\n%+v, %v\nwant\n%+v", agent, got, err, found)
		}
	}
	if got, err := engine.ListPages("ts"); err != nil || !reflect.DeepEqual(got.Pages, []module.ListedPage{{ID: "7", Title: "Deploying", Version: "3"}}) {
		t.Errorf("the space has %+v, %v", got, err)
	}
	if got, err := engine.ReadPages("7", "8"); err != nil || len(got) != 2 || got[0].Text != "Tag it." || !got[1].Gone {
		t.Errorf("the pages are %+v, %v", got, err)
	}
	if got, err := engine.Spaces("Eng", "OPS"); err != nil || !slices.Equal(got, []string{"ENG"}) {
		t.Errorf("there are the spaces %q, %v", got, err)
	}
	slices.Sort(asked)
	want := []string{
		"adas-token /search?in=&most=15&q=how+do+we+deploy",
		"the-companys-key /pages?ids=7,8",
		"the-companys-key /search?in=ENG&most=15&q=how+do+we+deploy",
		"the-companys-key /spaces/TS",
		"the-companys-key /spaces?keys=ENG,OPS",
	}
	if !slices.Equal(asked, want) {
		t.Errorf("the wiki is asked\n%s\nwant\n%s", strings.Join(asked, "\n"), strings.Join(want, "\n"))
	}
}

// WHAT AN AGENT MAY READ IS WHAT ITS OWN ACCOUNT MAY, so a search as one is signed with
// nothing of the company's.
func TestASearchAsAnAgentIsTheAgentsAlone(t *testing.T) {
	p := bound(module.Knowledge{Search: func(ctx context.Context, run *module.Run, _ module.KnowledgeSearchQuestion) ([]module.FoundPage, error) {
		return nil, asksOf(ctx, run, "company", http.MethodGet, binderAPI+"search", nil, new(any))
	}})
	_, err := binds(t, binder, p, http.HandlerFunc(nobody)).SearchPages("ada", "deploy")
	if want := `the question "knowledge_search" is about what this agent may see, and "company" signs with nothing of the agent's`; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("signed as the company it is %v, want %q", err, want)
	}
}

// AN ANSWER THAT SAYS NOTHING, OR HALF, IS NONE: an agent would be told that nobody wrote
// anything down, or lose what it is told about a tool.
func TestWrongAnswersAboutPages(t *testing.T) {
	const untaken = "the engine does not take the answer: "
	long := strings.Repeat("a", 64<<10+1)
	search := func(e *moduletest.Engine) error { _, err := e.SearchPages("ada", "deploy"); return err }
	list := func(e *moduletest.Engine) error { _, err := e.ListPages("TS"); return err }
	read := func(e *moduletest.Engine) error { _, err := e.ReadPages("7", "8"); return err }
	spaces := func(e *moduletest.Engine) error { _, err := e.Spaces("ENG"); return err }
	found := func(all ...module.FoundPage) module.Knowledge {
		return module.Knowledge{Search: has[module.KnowledgeSearchQuestion](all)}
	}
	listed := func(all ...module.ListedPage) module.Knowledge {
		return module.Knowledge{Pages: has[module.KnowledgePagesQuestion](module.KnowledgePagesAnswer{Pages: all})}
	}
	reads := func(all ...module.WikiPage) module.Knowledge {
		return module.Knowledge{Read: has[module.KnowledgeReadQuestion](all)}
	}
	gone, page := module.WikiPage{ID: "8", Gone: true}, module.FoundPage{ID: "7", Title: "Deploying"}
	for name, c := range map[string]struct {
		ask  func(*moduletest.Engine) error
		says module.Knowledge
		want string
	}{
		"more than was asked for": {search, found(slices.Repeat([]module.FoundPage{page}, 16)...), "it has 16 pages, and was asked for 15"},
		"found without an id":     {search, found(module.FoundPage{Title: "Deploying"}), `it has a page whose id is ""`},
		"found without a title":   {search, found(module.FoundPage{ID: "7", Title: " \n"}), "the page 7 has no title"},
		"a whole book":            {search, found(module.FoundPage{ID: "7", Title: "All", Text: long}), "the page 7 has 65537 bytes of text, and the most is 65536: hand over its beginning"},
		"too deep":                {search, found(module.FoundPage{ID: "7", Title: "All", Above: make([]string, 51)}), "the page 7 is under 51 others, and the most is 50"},
		"listed without an id":    {list, listed(module.ListedPage{Title: "Deploying"}), `it lists a page whose id is ""`},
		"listed twice":            {list, listed(module.ListedPage{ID: "7"}, module.ListedPage{ID: "7"}), "it lists the page 7 twice"},
		"a version of two lines":  {list, listed(module.ListedPage{ID: "7", Version: "1\n2"}), `the version of the page 7 is "1\n2"`},
		"more than a space has":   {list, listed(make([]module.ListedPage, 1001)...), "it lists 1001 pages, and the most is 1000: say over"},
		"one of two":              {read, reads(gone), "it leaves out the page 7: say gone where it is there no more"},
		"another page":            {read, reads(gone, module.WikiPage{ID: "9", Space: "TS"}), `it has the page "9", which was not asked for, or is there twice`},
		"one of them twice":       {read, reads(gone, gone), `it has the page "8", which was not asked for, or is there twice`},
		"a page that is nowhere":  {read, reads(gone, module.WikiPage{ID: "7"}), "it does not say in which space the page 7 is"},
		"read, and two versions":  {read, reads(gone, module.WikiPage{ID: "7", Space: "TS", Version: "1\n2"}), `the version of the page 7 is "1\n2"`},
		"more than is asked for":  {read, reads(gone, module.WikiPage{ID: "7", Space: "TS", Text: long}), "the page 7 has 65537 bytes of text, and the most is 65536: say over, and leave the text out"},
		"another space":           {spaces, module.Knowledge{Spaces: has[module.KnowledgeSpacesQuestion]([]string{"WEB"})}, `it names the space "WEB", which is none that was asked about`},
	} {
		if err := c.ask(binds(t, binder, bound(c.says), http.HandlerFunc(nobody))); err == nil || err.Error() != untaken+c.want {
			t.Errorf("%s: %v, want\n%s", name, err, untaken+c.want)
		}
	}
}

// A SPACE THAT CAN'T BE SEEN IS REFUSED, and one without a page is empty: the first keeps
// what the engine has, and the second takes it away. One with too many says that alone.
func TestWhatIsNoListOfPages(t *testing.T) {
	refused := &module.Refused{Said: "The key does not see the space."}
	p := bound(module.Knowledge{
		Search: func(context.Context, *module.Run, module.KnowledgeSearchQuestion) ([]module.FoundPage, error) {
			return nil, refused
		},
		Pages: func(_ context.Context, _ *module.Run, q module.KnowledgePagesQuestion) (module.KnowledgePagesAnswer, error) {
			return map[string]module.KnowledgePagesAnswer{"BIG": {Over: true}}[q.Space], map[string]error{"HR": refused}[q.Space]
		},
		Read: func(context.Context, *module.Run, module.KnowledgeReadQuestion) ([]module.WikiPage, error) {
			return nil, refused
		},
		Spaces: func(context.Context, *module.Run, module.KnowledgeSpacesQuestion) ([]string, error) {
			return nil, refused
		},
	})
	engine := binds(t, binder, p, http.HandlerFunc(nobody))
	if got, err := engine.ListPages("TS"); err != nil || got.Over || len(got.Pages) > 0 {
		t.Errorf("a space without a page: %+v, %v", got, err)
	}
	if got, err := engine.ListPages("BIG"); err != nil || !got.Over {
		t.Errorf("a space with many: %+v, %v", got, err)
	}
	_, search := engine.SearchPages("ada", "deploy")
	_, list := engine.ListPages("HR")
	_, read := engine.ReadPages("7")
	_, spaces := engine.Spaces("HR")
	for name, err := range map[string]error{"search": search, "list": list, "read": read, "spaces": spaces} {
		if err == nil || err.Error() != refused.Said {
			t.Errorf("%s: %v, want %q", name, err, refused.Said)
		}
	}
}

// WHAT THE ENGINE NEVER ASKS FOR, a test hears before its program does.
func TestWhatIsNotAskedAboutPages(t *testing.T) {
	engine := binds(t, binder, bound(module.Knowledge{}), http.HandlerFunc(nobody))
	engine.Agents["bo"] = &moduletest.Agent{Off: true}
	other := lounges(t, lounge, recalls(module.ChatThreadAnswer{}), http.HandlerFunc(nobody))
	searches := func(e *moduletest.Engine, agent, text string) error { _, err := e.SearchPages(agent, text); return err }
	lists := func(e *moduletest.Engine, space string) error { _, err := e.ListPages(space); return err }
	reads := func(e *moduletest.Engine, ids ...string) error { _, err := e.ReadPages(ids...); return err }
	spaces := func(e *moduletest.Engine, keys ...string) error { _, err := e.Spaces(keys...); return err }
	const none = "the definition has no jobs.knowledge, so the engine asks nothing about pages"
	for i, c := range []struct {
		err  error
		want string
	}{
		{searches(engine, "ada", " "), "the engine does not search for nothing"},
		{searches(engine, "ada", strings.Repeat("a", 401)), "these are 401 bytes to look for, and the most is 400"},
		{searches(engine, "", "deploy"), "the engine searches as the company only in the spaces"},
		{searches(engine, "bo", "deploy"), "the connection is turned off for bo"},
		{lists(engine, " "), "the engine lists the pages of one space"},
		{reads(engine), "the engine does not read no page"},
		{reads(engine, make([]string, 21)...), "these are 21 pages, and one question has 20 at the most"},
		{spaces(engine), "the engine does not ask about no space"},
		{spaces(engine, make([]string, 101)...), "these are 101 spaces, and one question has 100 at the most"},
		{searches(other, "ada", "deploy"), none},
		{lists(other, "TS"), none},
		{reads(other, "7"), none},
		{spaces(other, "TS"), none},
	} {
		if c.err == nil || !strings.HasPrefix(c.err.Error(), c.want) {
			t.Errorf("%d: it says %v, want %q", i, c.err, c.want)
		}
	}
}

// A FOLDER ON ITS WAY INTO THE WIKI, as a module's own test goes through it: the page with a
// title is found and changed, another is made under it, and a tool skill without a file is
// found by its label and taken away. All of it is signed as the company.
func TestPagesAreWritten(t *testing.T) {
	sends := func(ctx context.Context, run *module.Run, method, path string, body, into any) error {
		return asksOf(ctx, run, "company", method, binderAPI+path, body, into)
	}
	p := bound(module.Knowledge{
		Pages: func(ctx context.Context, run *module.Run, q module.KnowledgePagesQuestion) (all module.KnowledgePagesAnswer, err error) {
			at := url.Values{"title": {strings.Join(q.Titles, "|")}, "label": {q.Label}}
			err = sends(ctx, run, http.MethodGet, "spaces/"+q.Space+"?"+at.Encode(), nil, &all.Pages)
			return all, err
		},
		Write: func(ctx context.Context, run *module.Run, q module.KnowledgeWriteQuestion) (page module.WrittenPage, err error) {
			method, path := http.MethodPost, "spaces/"+q.Space+"/"+q.Under
			if q.ID != "" {
				method, path = http.MethodPut, "pages/"+q.ID+"/"+q.Version
			}
			err = sends(ctx, run, method, path, map[string]any{"title": q.Title, "text": q.Text, "labels": q.Labels}, &page)
			return page, err
		},
		Delete: func(ctx context.Context, run *module.Run, q module.KnowledgeDeleteQuestion) error {
			return sends(ctx, run, http.MethodDelete, "pages/"+q.ID, nil, new(any))
		},
	})
	var asked []string
	engine := binds(t, binder, p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked = append(asked, strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")+" "+r.Method+" "+r.URL.RequestURI()+" "+string(body)))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"GET /spaces/ENG": []module.ListedPage{{ID: "7", Title: "RUNBOOKS", Version: "3"}}, "GET /spaces/TS": []module.ListedPage{{ID: "9", Title: "The old way"}},
			"PUT /pages/7/3":     module.WrittenPage{ID: "7", Version: "4", URL: "https://acme.binder.example.com/ENG/7", Labels: []string{"Ops"}},
			"POST /spaces/ENG/7": module.WrittenPage{ID: "8", URL: "http://binder.example.com/8"},
		}[r.Method+" "+r.URL.Path])
	}))
	there, err := engine.PagesTitled("eng", "Runbooks")
	if err != nil || len(there) != 1 {
		t.Fatalf("there are %+v, %v", there, err)
	}
	above, err := engine.WritePage(module.KnowledgeWriteQuestion{ID: there[0].ID, Version: there[0].Version, Title: "Runbooks", Text: "All.", Labels: []string{"ops"}})
	if want := (module.WrittenPage{ID: "7", Version: "4", URL: "https://acme.binder.example.com/ENG/7", Labels: []string{"Ops"}}); err != nil || !reflect.DeepEqual(above, want) {
		t.Errorf("it is written as %+v, %v", above, err)
	}
	if page, err := engine.WritePage(module.KnowledgeWriteQuestion{Space: "eng", Under: above.ID, Title: "Rollback", Text: "Undo it."}); err != nil || page.ID != "8" || page.URL != "" {
		t.Errorf("a new one is %+v, %v", page, err)
	}
	old, err := engine.PagesLabelled("TS", "crewlet-skill")
	if err != nil || len(old) != 1 {
		t.Fatalf("with the label are %+v, %v", old, err)
	}
	if err := engine.DeletePage(old[0].ID); err != nil {
		t.Error(err)
	}
	want := []string{
		"the-companys-key GET /spaces/ENG?label=&title=Runbooks",
		`the-companys-key PUT /pages/7/3 {"labels":["ops"],"text":"All.","title":"Runbooks"}`,
		`the-companys-key POST /spaces/ENG/7 {"labels":null,"text":"Undo it.","title":"Rollback"}`,
		"the-companys-key GET /spaces/TS?label=crewlet-skill&title=",
		"the-companys-key DELETE /pages/9",
	}
	if !slices.Equal(asked, want) {
		t.Errorf("the wiki is asked\n%s\nwant\n%s", strings.Join(asked, "\n"), strings.Join(want, "\n"))
	}
}

// A PAGE THAT WAS NOT WRITTEN SAYS WHICH IT IS: saved by somebody else, or refused. A page
// that the engine did not ask for is none of its own.
func TestWhatIsNoWrittenPage(t *testing.T) {
	is := module.KnowledgeWriteQuestion{ID: "7", Version: "3", Title: "Deploying", Text: "Tag it."}
	writes := func(q module.KnowledgeWriteQuestion, page module.WrittenPage, says error) error {
		p := bound(module.Knowledge{Write: func(context.Context, *module.Run, module.KnowledgeWriteQuestion) (module.WrittenPage, error) {
			return page, says
		}})
		_, err := binds(t, binder, p, http.HandlerFunc(nobody)).WritePage(q)
		return err
	}
	if err := writes(is, module.WrittenPage{ID: "7"}, fmt.Errorf("version 4: %w", module.ErrPageMoved)); !errors.Is(err, module.ErrPageMoved) {
		t.Errorf("a page that somebody saved is %v", err)
	}
	locked := &module.Refused{Said: "The page is locked."}
	deletes := binds(t, binder, bound(module.Knowledge{Delete: func(context.Context, *module.Run, module.KnowledgeDeleteQuestion) error { return locked }}), http.HandlerFunc(nobody))
	for what, err := range map[string]error{"written": writes(is, module.WrittenPage{ID: "7"}, locked), "deleted": deletes.DeletePage("7")} {
		if err == nil || err.Error() != locked.Said {
			t.Errorf("a page that can't be %s is %v", what, err)
		}
	}
	const untaken = "the engine does not take the answer: "
	made := module.KnowledgeWriteQuestion{Space: "ENG", Title: "Deploying", Text: "Tag it.", Labels: []string{"ops"}}
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"without an id":          {writes(made, module.WrittenPage{}, nil), `the id of the page is ""`},
		"another page":           {writes(is, module.WrittenPage{ID: "8"}, nil), "it has written the page 8, and was asked for 7"},
		"a version of two lines": {writes(is, module.WrittenPage{ID: "7", Version: "1\n2"}, nil), `the version of the page 7 is "1\n2"`},
		"a label of its own":     {writes(made, module.WrittenPage{ID: "7", Labels: []string{"urgent"}}, nil), `the page has the label "urgent", which was not asked for`},
		"a new one that moved":   {writes(made, module.WrittenPage{}, module.ErrPageMoved), `not_made is "moved"`},
	} {
		if c.err == nil || !strings.HasPrefix(c.err.Error(), untaken+c.want) {
			t.Errorf("%s: %v, want\n%s", name, c.err, untaken+c.want)
		}
	}
	titles := func(title string) error {
		p := bound(module.Knowledge{Pages: has[module.KnowledgePagesQuestion](module.KnowledgePagesAnswer{Pages: []module.ListedPage{{ID: "7", Title: title}}})})
		_, err := binds(t, binder, p, http.HandlerFunc(nobody)).PagesTitled("ENG", "Deploying")
		return err
	}
	if err := titles("Deploying twice"); err == nil || !strings.Contains(err.Error(), "it would be written over") {
		t.Errorf("a page whose title is only like it is taken: %v", err)
	}
	if err := titles(" DEPLOYING "); err != nil {
		t.Errorf("a title in another case is %v", err)
	}
	over := bound(module.Knowledge{Pages: has[module.KnowledgePagesQuestion](module.KnowledgePagesAnswer{Over: true})})
	if _, err := binds(t, binder, over, http.HandlerFunc(nobody)).PagesLabelled("TS", "crewlet-skill"); err == nil || !strings.HasPrefix(err.Error(), "the engine publishes nothing") {
		t.Errorf("more pages than a list holds are none of them: %v", err)
	}
}

// NOTHING IS PUBLISHED WITH AN AGENT'S ACCOUNT: a program that has only theirs reads the tool
// skills as before, and is asked for no more.
func TestNothingIsPublishedAsTheAgents(t *testing.T) {
	engine := binds(t, definedFrom(t, binder, "  protocol: 1\n", "  protocol: 1\n  looks_as: agents\n"), bound(module.Knowledge{}), http.HandlerFunc(nobody))
	if _, err := engine.ListPages("TS"); err != nil {
		t.Errorf("the pages of a space are %v", err)
	}
	_, titled := engine.PagesTitled("ENG", "Deploying")
	_, labelled := engine.PagesLabelled("TS", "crewlet-skill")
	_, written := engine.WritePage(module.KnowledgeWriteQuestion{Space: "ENG", Title: "Deploying"})
	for name, err := range map[string]error{"titled": titled, "labelled": labelled, "written": written, "deleted": engine.DeletePage("7")} {
		if err == nil || !strings.HasPrefix(err.Error(), "the program looks as the agents, so the engine publishes nothing there") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// WHAT IS NEVER PUBLISHED, a test hears before its program does.
func TestWhatIsNotPublished(t *testing.T) {
	engine := binds(t, binder, bound(module.Knowledge{}), http.HandlerFunc(nobody))
	other := lounges(t, lounge, recalls(module.ChatThreadAnswer{}), http.HandlerFunc(nobody))
	writes := func(e *moduletest.Engine, q module.KnowledgeWriteQuestion) error {
		_, err := e.WritePage(q)
		return err
	}
	titled := func(e *moduletest.Engine, titles ...string) error {
		_, err := e.PagesTitled("ENG", titles...)
		return err
	}
	labelled := func(e *moduletest.Engine, label string) error { _, err := e.PagesLabelled("ENG", label); return err }
	const none = "the definition has no jobs.knowledge, so the engine asks nothing about pages"
	for i, c := range []struct {
		err  error
		want string
	}{
		{writes(engine, module.KnowledgeWriteQuestion{Space: "ENG", Title: " "}), "the engine has no page written without a title"},
		{writes(engine, module.KnowledgeWriteQuestion{Title: "A"}), "the engine names the space of a new page, or the id"},
		{writes(engine, module.KnowledgeWriteQuestion{Space: "ENG", ID: "7", Title: "A"}), "the engine names the space of a new page, or the id"},
		{writes(engine, module.KnowledgeWriteQuestion{ID: "7", Under: "8", Title: "A"}), "the engine has no page moved"},
		{writes(engine, module.KnowledgeWriteQuestion{ID: "7", Title: "A", Text: strings.Repeat("a", 512<<10+1)}), "these are 524289 bytes, and a page has 524288 at the most"},
		{writes(engine, module.KnowledgeWriteQuestion{ID: "7", Title: "A", Labels: make([]string, 21)}), "these are 21 labels, and a page is given 20 at the most"},
		{titled(engine), "the engine does not look for no title"},
		{titled(engine, make([]string, 51)...), "these are 51 titles, and one question has 50 at the most"},
		{labelled(engine, " "), "the engine does not look for no label"},
		{engine.DeletePage(""), "the engine does not delete no page"},
		{writes(other, module.KnowledgeWriteQuestion{Space: "ENG", Title: "A"}), none},
		{titled(other, "A"), none},
		{labelled(other, "a"), none},
		{other.DeletePage("7"), none},
	} {
		if c.err == nil || !strings.HasPrefix(c.err.Error(), c.want) {
			t.Errorf("%d: it says %v, want %q", i, c.err, c.want)
		}
	}
}
