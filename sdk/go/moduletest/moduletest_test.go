package moduletest_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const tracker = "testdata/module.yaml"

// does is a program that does the same for each question.
func does(what func(context.Context, *module.Run) (string, error)) module.Program {
	tool := func(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) { return what(ctx, run) }
	return module.Program{
		Company: func(ctx context.Context, run *module.Run, _ module.CompanyQuestion) (module.CompanyAnswer, error) {
			_, err := what(ctx, run)
			return module.CompanyAnswer{}, err
		},
		Tools: map[string]module.Tool{"look": tool, "change": tool},
	}
}

// plays is the engine for the tracker, with all that has to be given.
func plays(t testing.TB, p moduletest.Program, vendor http.HandlerFunc) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, tracker, p, vendor)
	engine.Given = module.Values{"workspace": "acme", "key": "company-key"}
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
	return engine
}

// nobody is a vendor that no request should come to.
func nobody(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "nothing was to be sent, and this was: "+r.Method+" "+r.URL.String(), http.StatusTeapot)
}

// A tool's call as a module's own test makes one: the vendor has the request signed with
// the agent's token, and the test has what the agent reads.
func TestAToolsCall(t *testing.T) {
	vendor := http.NewServeMux()
	vendor.HandleFunc("GET api.tracker.example.com/v1/people", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer adas-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `[{"name":"Ana Torres"},{"name":"Bo Lind"}]`)
	})
	find := func(_ context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
		var args struct{ Name string }
		if err := json.Unmarshal(q.Args, &args); err != nil {
			return nil, err
		}
		resp, err := run.HTTP("agent").Get("https://api.tracker.example.com/v1/people")
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if module.OutcomeOf(resp) == module.OutcomeRefused {
			return nil, &module.Refused{Said: "The tracker does not take " + q.Agent.Name + "'s token."}
		}
		var people, found []struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&people); err != nil {
			return nil, err
		}
		for _, p := range people {
			if strings.Contains(strings.ToLower(p.Name), args.Name) {
				found = append(found, p)
			}
		}
		return found, nil
	}
	p := does(nil)
	p.Tools["look"] = find
	engine := plays(t, p, vendor.ServeHTTP)

	got, err := engine.Tool("ada", "look", map[string]any{"name": "ana"})
	if want := `[{"name":"Ana Torres"}]`; err != nil || got != want {
		t.Errorf("the agent reads %s, %v; want %s", got, err, want)
	}
	engine.Agents["ada"].Given["token"] = "an-old-token"
	_, err = engine.Tool("ada", "look", nil)
	if refused, is := errors.AsType[*module.Refused](err); !is || refused.Said != "The tracker does not take Ada's token." {
		t.Errorf("with an old token it says %v", err)
	}
}

// WHAT THE PROGRAM IS TOLD OF WHAT WAS GIVEN: no secret, each value in its own type, a
// default where nothing was answered, and nothing of a setting that is not asked.
func TestTheQuestion(t *testing.T) {
	var asked module.CompanyQuestion
	p := does(nil)
	p.Company = func(_ context.Context, _ *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
		asked = q
		return module.CompanyAnswer{}, nil
	}
	for name, c := range map[string]struct {
		given module.Values
		want  string
	}{
		"the least": {module.Values{"workspace": "acme", "key": "company-key", "app_id": "still there from before"},
			`{"closed":false,"key":true,"region":"eu","region.host":"fra","sign_in":"key","workspace":"acme"}`},
		"the most": {module.Values{
			"workspace": "acme", "region": "us", "sign_in": "app", "app_id": "17", "app_key": "an app's key", "own": "http://tracker.example.com:8080",
			"partner": "p1", "closed": true, "teams": []string{"a", "b"}, "org": "7", "session": "a-session",
			"key": "company-key", "ticket": "fetched when one is needed", "grant.id": "so is this", "grant.key": "with this",
		}, `{"app_id":"17","app_key":true,"closed":true,"key":true,"org":"7","own":"http://tracker.example.com:8080","partner":"p1",` +
			`"region":"us","region.host":"iad","session":true,"sign_in":"app","teams":["a","b"],"workspace":"acme"}`},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				engine := plays(t, p, nobody)
				engine.Given = c.given
				if _, err := engine.Company(true); err != nil {
					t.Fatal(err)
				}
				if got, _ := json.Marshal(asked.Company); string(got) != c.want {
					t.Errorf("the program is told\n  %s\nwant\n  %s", got, c.want)
				}
				if asked.Module.Name != "tracker" || asked.Module.Version != "1.2.0" || asked.Connection != "tracker" || !asked.Test ||
					!asked.Now.Equal(time.Now()) || asked.Until.Sub(asked.Now) != time.Minute {
					t.Errorf("the rest of the question is %+v", asked)
				}
			})
		})
	}
}

// THE ENGINE ASKS NOTHING BEFORE EVERYTHING IS THERE, so a test that forgets something
// says so and does not test what can't be.
func TestWhatIsGivenHasToBeWhole(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*moduletest.Engine)
		want   string
	}{
		"nothing is wrong":     {func(*moduletest.Engine) {}, ""},
		"an answer is missing": {func(e *moduletest.Engine) { delete(e.Given, "key") }, "the engine asks nothing yet: key has no answer"},
		"one is missing that a choice asks for": {func(e *moduletest.Engine) { e.Given["sign_in"] = "app" },
			"the engine asks nothing yet: app_id has no answer\napp_key has no answer"},
		"a name is unknown": {func(e *moduletest.Engine) { e.Given["kye"] = "x" }, "the engine asks nothing yet: kye is no name of the definition's"},
		"a part is unknown": {func(e *moduletest.Engine) { e.Given["grant.kye"], e.Given["ticket.key"] = "x", "y" },
			"the engine asks nothing yet: grant.kye is no name of the definition's\nticket.key is no name of the definition's"},
		"several values are given as one": {func(e *moduletest.Engine) { e.Given["grant"] = "x" },
			"the engine asks nothing yet: grant is several values: give each by its name, such as grant.id"},
		"a choice is none": {func(e *moduletest.Engine) { e.Given["region"] = "ap" }, "the engine asks nothing yet: region is ap, which is none of its options"},
		"a text is none":   {func(e *moduletest.Engine) { e.Given["workspace"] = 7 }, "the engine asks nothing yet: workspace is 7, where a text goes"},
		"a text looks wrong": {func(e *moduletest.Engine) { e.Given["workspace"] = "acme.example/x" },
			`the engine asks nothing yet: workspace is "acme.example/x", and has to be lower-case letters and digits`},
		"one of a list looks wrong": {func(e *moduletest.Engine) { e.Given["teams"] = []string{"a", "B"} },
			`the engine asks nothing yet: teams is "B", and has to be lower-case letters`},
		"an agent has no token":  {func(e *moduletest.Engine) { delete(e.Agents["ada"].Given, "token") }, "the engine does not turn ada on: token has no answer"},
		"there is no such agent": {func(e *moduletest.Engine) { delete(e.Agents, "ada") }, `there is no agent "ada"`},
		"an agent is turned off": {func(e *moduletest.Engine) { e.Agents["ada"].Off = true }, "the connection is turned off for ada, so nothing is done there as this agent"},
	} {
		t.Run(name, func(t *testing.T) {
			engine := plays(t, does(func(context.Context, *module.Run) (string, error) { return "", nil }), nobody)
			c.change(engine)
			_, err := engine.Tool("ada", "look", nil)
			if got := fmt.Sprint(err); got != c.want && (err != nil || c.want != "") {
				t.Errorf("it says %q, want %q", got, c.want)
			}
		})
	}
}

// An agent's call reaches the program only in the definition's own words.
func TestAToolsArguments(t *testing.T) {
	var args string
	look := func(_ context.Context, _ *module.Run, q module.ToolQuestion) (any, error) {
		args = string(q.Args)
		return nil, nil
	}
	p := does(nil)
	p.Tools["look"], p.Tools["change"] = look, look
	engine := plays(t, p, nobody)
	for _, c := range []struct {
		tool string
		args map[string]any
		want string // what the program reads, or why it is not asked
	}{
		{"look", nil, `{}`},
		{"look", map[string]any{"name": "a", "state": "open", "most": 3, "all": true, "teams": []string{"x"}},
			`{"all":true,"most":3,"name":"a","state":"open","teams":["x"]}`},
		{"look", map[string]any{"state": "gone"}, "the engine does not make this call: state is gone, which the definition does not take"},
		{"look", map[string]any{"most": "3"}, "the engine does not make this call: most is 3, which the definition does not take"},
		{"look", map[string]any{"teams": []any{1}}, "the engine does not make this call: teams is [1], which the definition does not take"},
		{"look", map[string]any{"title": "a"}, "the engine does not make this call: title is none of its arguments"},
		{"change", nil, "the engine does not make this call: name is missing"},
		{"open", map[string]any{"id": "7"}, `the tool "open" is a request of the definition's, so the engine does not ask the program for it. ` + tries},
		{"gone", nil, `the definition has no tool "gone"`},
	} {
		args = ""
		if _, err := engine.Tool("ada", c.tool, c.args); err != nil {
			args = err.Error()
		} else {
			var plain map[string]any
			if json.Unmarshal([]byte(args), &plain) == nil {
				sorted, _ := json.Marshal(plain)
				args = string(sorted)
			}
		}
		if args != c.want {
			t.Errorf("%s with %v: %s, want %s", c.tool, c.args, args, c.want)
		}
	}
}

// What an agent reads of a tool's answer.
func TestWhatAnAgentReads(t *testing.T) {
	var answer any
	p := does(nil)
	p.Tools["look"] = func(context.Context, *module.Run, module.ToolQuestion) (any, error) { return answer, nil }
	engine := plays(t, p, nobody)
	for _, c := range []struct {
		answer any
		want   string
	}{
		{"words", "words"},
		{nil, ""},
		{map[string]any{"a": "<b>"}, `{"a":"<b>"}`},
		{strings.Repeat("é", 24_001), strings.Repeat("é", 24_000)},
	} {
		answer = c.answer
		if got, err := engine.Tool("ada", "look", nil); err != nil || got != c.want {
			t.Errorf("of %.40v the agent reads %.40q (%d bytes), %v", c.answer, got, len(got), err)
		}
	}
}

// AN ANSWER THE ENGINE WOULD NOT TAKE IS AN ERROR HERE TOO, and one it takes is what a
// person reads of it.
func TestAnAnswerAboutTheCompany(t *testing.T) {
	var answer module.CompanyAnswer
	p := does(nil)
	p.Company = func(context.Context, *module.Run, module.CompanyQuestion) (module.CompanyAnswer, error) {
		return answer, nil
	}
	engine := plays(t, p, nobody)
	found := func(change func(*module.Found)) module.CompanyAnswer {
		f := module.Found{Kind: module.GrantShort, Title: "A title", Said: "A sentence."}
		change(&f)
		return module.CompanyAnswer{Found: []module.Found{f}}
	}
	for want, given := range map[string]module.CompanyAnswer{
		`the engine keeps no "workspace" for the program: write by: program where the definition keeps it`: {Keep: map[string]string{"workspace": "x"}},
		`"session" is a secret, which the engine kept as the request brought it: leave it out of keep`:     {Keep: map[string]string{"session": "x"}},
		`"org" is no id or name to keep: ""`:                 {Keep: map[string]string{"org": ""}},
		`"org" is no id or name to keep: "two\nlines"`:       {Keep: map[string]string{"org": "two\nlines"}},
		"the engine takes 8 facts, and these are 9":          {Facts: make([]module.Fact, 9)},
		"the engine takes 20 things found, and these are 21": {Found: make([]module.Found, 21)},
		`"bad" is no kind of thing that this answer finds: it finds ["approval_required" "grant_short" "grant_excess" "level_unavailable" "registration_orphaned" "coverage_partial"]`:             found(func(f *module.Found) { f.Kind = "bad" }),
		`"ingress_pending" is no kind of thing that this answer finds: it finds ["approval_required" "grant_short" "grant_excess" "level_unavailable" "registration_orphaned" "coverage_partial"]`: found(func(f *module.Found) { f.Kind = module.IngressPending }),
		`it finds something about "org", which is no setting of the company's`:                 found(func(f *module.Found) { f.About = "org" }),
		"the grant_short that it finds (found[0]) needs a title and said, a sentence about it": found(func(f *module.Found) { f.Said = " " }),
	} {
		answer = given
		if _, err := engine.Company(false); err == nil || err.Error() != want {
			t.Errorf("it says %v, want %s", err, want)
		}
	}
	if org, there := engine.Given["org"]; there {
		t.Errorf("an answer that is not taken keeps %v", org)
	}

	answer = found(func(f *module.Found) {
		f.Title, f.Said, f.URL, f.About = strings.Repeat("t", 81), "two\n lines", "http://tracker.example.com", "key"
	})
	answer.Facts, answer.Keep = []module.Fact{{Label: "Organization", Value: "Acme"}}, map[string]string{"org": "7"}
	if _, err := engine.Company(true); err != nil || engine.Given["org"] != nil {
		t.Errorf("a look keeps %v, %v", engine.Given["org"], err)
	}
	got, err := engine.Company(false)
	want := module.Found{Kind: module.GrantShort, Title: strings.Repeat("t", 79) + "…", Said: "two lines", About: "key"}
	if err != nil || len(got.Found) != 1 || got.Found[0] != want || len(got.Facts) != 1 || got.Facts[0].Value != "Acme" || engine.Given["org"] != "7" {
		t.Errorf("a person reads %+v, %v, and kept is %v", got, err, engine.Given["org"])
	}
}

// Why a question has no answer.
func TestHowARunEnds(t *testing.T) {
	fails := func(err error) module.Program {
		return does(func(context.Context, *module.Run) (string, error) { return "", err })
	}
	stops := func(why error) moduletest.Program {
		return program(func(context.Context, io.Reader, io.Writer) error { return why })
	}
	for name, c := range map[string]struct {
		program moduletest.Program
		want    string // how the error ends
	}{
		"it fails":                  {fails(errors.New("the zone is gone")), "the program failed: the zone is gone"},
		"it refuses":                {fails(&module.Refused{Said: "Give it a key."}), "Give it a key."},
		"it refuses without a word": {fails(&module.Refused{Said: " "}), "the engine does not take the answer: it refuses without a word about why"},
		"it stops":                  {stops(errors.New("exit status 2")), "the program ended without an answer: exit status 2"},
		"it stops well":             {stops(nil), "the program ended without an answer: it wrote nothing more"},
		"it answers something else": {script(`{"answer":{"ouptut":"x"}}`), `: the engine knows no key ouptut here`},
	} {
		engine := plays(t, c.program, nobody)
		_, asTool := engine.Tool("ada", "look", nil)
		_, asCompany := engine.Company(false)
		for question, err := range map[string]error{"tool": asTool, "company": asCompany} {
			if err == nil || !strings.HasSuffix(err.Error(), c.want) {
				t.Errorf("%s, asked for %s: %v, want %s", name, question, err, c.want)
			}
		}
	}
	synctest.Test(t, func(t *testing.T) {
		began := time.Now()
		never := program(func(_ context.Context, in io.Reader, _ io.Writer) error {
			_, err := io.Copy(io.Discard, in)
			return err
		})
		_, err := plays(t, never, nobody).Tool("ada", "look", nil)
		if took := time.Since(began); err == nil || err.Error() != "the program has no answer after 1m0s" || took != time.Minute {
			t.Errorf("a program that never answers is %v after %s", err, took)
		}
	})
}

// A DEFINITION AND ITS PROGRAM HAVE TO AGREE on what the program does: a name that is
// spelled two ways would fail only once an agent calls it. So does one that this kit
// can't play.
func TestADefinitionAndItsProgram(t *testing.T) {
	other := does(nil)
	other.Tools["lok"] = other.Tools["look"]
	delete(other.Tools, "look")
	bare := does(nil)
	bare.Company = nil
	for name, c := range map[string]struct {
		program  moduletest.Program
		old, now string // what is another way in the definition
		want     string
	}{
		"they agree":           {does(nil), "", "", ""},
		"another's program":    {program(nil), "", "", ""},
		"a name of two":        {other, "", "", "the program has Tools[\"lok\"], and tools.lok is not by: program\ntools.look is by: program, and the program has no Tools[\"look\"]"},
		"no look at a company": {bare, "", "", "company.check is by: program, and the program has no Company"},
		"nobody asks for one":  {does(nil), "  check: {by: program}\n", "", "the program has Company, and company.check is not by: program"},
		"another does a tool":  {does(nil), "    by: program\n    writes: true\n", "    get: https://api.tracker.example.com/\n", "the program has Tools[\"change\"], and tools.change is not by: program"},
		"no program":           {does(nil), "\nprogram:", "\nprogramme:", "it has no program"},
		"a later protocol":     {does(nil), "protocol: 1", "protocol: 2", "program.protocol is 2, and this kit plays 1"},
		"a brace too many":     {does(nil), "Bearer {jwt}", "Bearer {jwt}}", `line 87: "Bearer {jwt}}" closes a brace it did not open`},
		"a brace too few":      {does(nil), "Bearer {jwt}", "Bearer {jwt", `line 87: "Bearer {jwt" has a brace that holds no place`},
		"no path":              {does(nil), "header.X-Reason", "header.", `line 102: "header." is no path: it names no header`},
	} {
		t.Run(name, func(t *testing.T) {
			at := definedAs(t, c.old, c.now)
			failed := make(chan string, 1)
			go func() {
				defer close(failed)
				moduletest.New(&fatal{TB: t, said: failed}, at, c.program, nil)
			}()
			if said := strings.TrimPrefix(<-failed, at+": "); said != c.want {
				t.Errorf("it says\n%s\nwant\n%s", said, c.want)
			}
		})
	}
}

// definedAs is the tracker's definition with one part of it another way.
func definedAs(t *testing.T, old, now string) string {
	t.Helper()
	return definedFrom(t, tracker, old, now)
}

func definedFrom(t *testing.T, file, old, now string) string {
	t.Helper()
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if old != "" && strings.Count(string(text), old) != 1 {
		t.Fatalf("the definition has %q %d times", old, strings.Count(string(text), old))
	}
	at := filepath.Join(t.TempDir(), "module.yaml")
	if err := os.WriteFile(at, []byte(strings.Replace(string(text), old, now, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	return at
}

// fatal is a test that a kit ends.
type fatal struct {
	testing.TB
	said chan<- string
}

func (f *fatal) Helper() {}
func (f *fatal) Fatalf(format string, args ...any) {
	f.said <- fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// program is one that does what it likes with its two pipes.
type program func(ctx context.Context, in io.Reader, out io.Writer) error

func (p program) Answer(ctx context.Context, in io.Reader, out io.Writer) error {
	return p(ctx, in, out)
}

// script is a program that writes these lines, and reads the result of each that asks
// for something before it writes the next.
func script(lines ...string) program {
	return func(_ context.Context, in io.Reader, out io.Writer) error {
		from := bufio.NewReader(in)
		if _, err := from.ReadString('\n'); err != nil {
			return err
		}
		for _, line := range lines {
			if _, err := io.WriteString(out, line+"\n"); err != nil {
				return err
			}
			if strings.HasPrefix(line, `{"call"`) {
				if _, err := from.ReadString('\n'); err != nil {
					return err
				}
			}
		}
		return nil
	}
}
