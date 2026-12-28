package moduletest_test

import (
	"context"
	"encoding/json"
	"fmt"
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
