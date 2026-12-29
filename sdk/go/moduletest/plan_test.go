package moduletest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	shop = "testdata/shop.yaml"
	api  = "https://api.shop.example.com/v1/"
)

// plans is a program for the shop that plans every call like this.
func plans(plan module.Plan) module.Program {
	tool := func(context.Context, *module.Run, module.ToolQuestion) (any, error) { return "done", nil }
	return module.Program{
		Options: func(context.Context, *module.Run, module.OptionsQuestion) (module.OptionsAnswer, error) {
			return module.OptionsAnswer{}, nil
		},
		Tools: map[string]module.Tool{"look": tool, "archive": tool},
		Plans: map[string]module.Plan{"publish": plan, "illustrate": plan, "buy": plan, "access": plan},
	}
}

// always is a program for the shop that has this plan for every call.
func always(plan module.PlanAnswer) module.Program {
	return plans(func(context.Context, *module.Run, module.PlanQuestion) (module.PlanAnswer, error) { return plan, nil })
}

// opens is the engine for the shop, with an agent who may do everything.
func opens(t testing.TB, p moduletest.Program, vendor http.HandlerFunc) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, shop, p, vendor)
	engine.Given["key"] = "the-shops-key"
	engine.Agents["ada"] = &moduletest.Agent{Access: module.Access{Level: "manage"}, Given: module.Values{"token": "adas-token"}}
	return engine
}

// write is one of a plan's, signed with the shop's key.
func write(does, method, at, body string) module.PlanWrite {
	req, err := http.NewRequest(method, api+at, strings.NewReader(body))
	if err != nil {
		panic(err)
	}
	return module.PlanWrite{To: does, As: "key", Request: req}
}

// release is a plan that the engine takes.
func release() module.PlanAnswer {
	return module.PlanAnswer{
		Class: module.ClassPublic, To: "release version 2.1 of Acme Mail to everyone", Final: true,
		Account: module.PlanAccount{ID: "1234567890", Name: "Acme Mail"}, Target: "versions/8a2f",
		Changes: []module.PlanChange{{About: "Version 2.1", Fields: []module.PlanField{{Name: "state", Before: "Pending release", After: "On sale"}}}},
		Writes:  []module.PlanWrite{write("", "POST", "releases", `{"version":"8a2f"}`)},
	}
}

// A PROGRAM HEARS WHAT THE COMPANY GIVES THE AGENT THAT CALLS, for a tool and for a plan,
// with the definition's first level for an agent that has none. A plan is asked for twice.
func TestACallSaysWhatItsAgentMay(t *testing.T) {
	var heard []module.Caller
	p := plans(func(_ context.Context, _ *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
		heard = append(heard, q.Agent)
		return release(), nil
	})
	p.Tools["look"] = func(_ context.Context, _ *module.Run, q module.ToolQuestion) (any, error) {
		heard = append(heard, q.Agent)
		return "", nil
	}
	engine := opens(t, p, nobody)
	given := module.Access{Level: "manage", Scope: []string{"app-1"}, Grants: []module.Grant{{Permission: "reviews", Scope: []string{"app-2"}}}}
	engine.Agents["ada"].Access = given
	engine.Agents["bo"] = &moduletest.Agent{Given: module.Values{"token": "bos-token"}}
	_, looked := engine.Tool("ada", "look", nil)
	_, planned := engine.Plan("ada", "publish", nil)
	_, first := engine.Tool("bo", "look", nil)
	if err := errors.Join(looked, planned, first); err != nil {
		t.Fatal(err)
	}
	ada := module.Caller{Agent: module.Agent{Handle: "ada", Name: "Ada", Short: "ada-fdee43", Settings: module.Values{"token": true}}, Access: given}
	bo := module.Caller{Agent: module.Agent{Handle: "bo", Name: "Bo", Short: "bo-3d099d", Settings: module.Values{"token": true}}, Access: module.Access{Level: "read"}}
	if want := []module.Caller{ada, ada, ada, bo}; !reflect.DeepEqual(heard, want) {
		t.Errorf("the program hears of\n%+v\nwant\n%+v", heard, want)
	}
}

// A CALL FROM ITS PLAN TO WHAT CAME OF IT, as a module's own test goes through one. The
// program looks at the vendor each time it plans, and the engine sends what it planned.
func TestACallThatAnAdministratorAllows(t *testing.T) {
	state, sent := "Pending release", 0
	vendor := http.NewServeMux()
	vendor.HandleFunc("GET api.shop.example.com/v1/versions/{number}", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "8a2f", "number": r.PathValue("number"), "state": state})
	})
	vendor.HandleFunc("POST api.shop.example.com/v1/releases", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if got := r.Header.Get("Authorization") + " " + r.Header.Get("Content-Type") + " " + string(body); got != `Bearer the-shops-key application/json {"version":"8a2f"}` {
			t.Errorf("the vendor is sent %s", got)
		}
		state = "On sale"
		sent++
		fmt.Fprint(w, `{"data":{"id":"r-1","by":"nobody the agent should read about"}}`)
	})
	var asked []string
	publish := func(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
		asked = append(asked, fmt.Sprint(q.Tool, " ", string(q.Args), " ", q.Agent.Handle, " ", q.Until.Sub(q.Now)))
		var args struct{ Version string }
		if err := json.Unmarshal(q.Args, &args); err != nil {
			return module.PlanAnswer{}, err
		}
		resp, err := run.HTTP("key").Get(api + "versions/" + args.Version)
		if err != nil {
			return module.PlanAnswer{}, err
		}
		defer resp.Body.Close()
		var version struct{ ID, Number, State string }
		if err := json.NewDecoder(resp.Body).Decode(&version); err != nil {
			return module.PlanAnswer{}, err
		}
		if version.State == "On sale" {
			return module.PlanAnswer{}, &module.Refused{Said: "Version " + version.Number + " is on sale already."}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"releases", strings.NewReader(`{"version":"`+version.ID+`"}`))
		if err != nil {
			return module.PlanAnswer{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		return module.PlanAnswer{
			Class: module.ClassPublic, To: "release version " + version.Number + " to everyone", Final: true,
			Account: module.PlanAccount{ID: "1234567890", Name: "Acme\n Mail"}, Target: "versions/" + version.ID,
			Changes: []module.PlanChange{{About: "Version " + version.Number, Fields: []module.PlanField{{Name: "state", Before: version.State, After: "On sale"}}}},
			Judged:  map[string]int{"builds": 2},
			Writes:  []module.PlanWrite{{As: "key", Request: req, Answer: map[string]string{"id": "data.id"}}},
		}, nil
	}
	engine := opens(t, plans(publish), vendor.ServeHTTP)
	args := map[string]any{"version": "2.1"}

	plan, err := engine.Plan("ada", "publish", args)
	if err != nil {
		t.Fatal(err)
	}
	if want := `publish {"version":"2.1"} ada 1m0s`; len(asked) != 2 || asked[0] != want || asked[1] != want {
		t.Errorf("the program is asked %q, want %q twice", asked, want)
	}
	req := plan.Writes[0].Request
	body, _ := io.ReadAll(req.Body)
	if got := fmt.Sprint(req.Method, " ", req.URL, " ", req.Header, " ", string(body)); got != `POST `+api+`releases map[Content-Type:[application/json]] {"version":"8a2f"}` {
		t.Errorf("the request is given back as %s", got)
	}
	plan.Writes[0].Request = nil
	got, _ := json.Marshal(plan)
	if want := `{"class":"public","to":"release version 2.1 to everyone","final":true,"account":{"id":"1234567890","name":"Acme Mail"},` +
		`"target":"versions/8a2f","changes":[{"about":"Version 2.1","fields":[{"name":"state","before":"Pending release","after":"On sale"}]}],` +
		`"judged":{"builds":2}}`; string(got) != want || plan.Writes[0].As != "key" || plan.Writes[0].Answer["id"] != "data.id" || sent != 0 {
		t.Errorf("after %d requests the plan is\n  %s, %+v\nwant\n  %s", sent, got, plan.Writes, want)
	}

	told, err := engine.Allow("ada", "publish", args)
	if want := (moduletest.Told{To: "release version 2.1 to everyone", Outcome: moduletest.Made, Answer: map[string]string{"id": "r-1"}}); err != nil ||
		len(told) != 1 || !same(told[0], want) || sent != 1 {
		t.Errorf("after %d requests the agent is told %+v, %v; want %+v", sent, told, err, want)
	}

	told, err = engine.Allow("ada", "publish", args)
	if refused, is := errors.AsType[*module.Refused](err); !is || refused.Said != "Version 2.1 is on sale already." || told != nil || sent != 1 {
		t.Errorf("after %d requests a call with nothing to do is %+v, %v", sent, told, err)
	}
}

func same(a, b moduletest.Told) bool {
	return a.To == b.To && a.Outcome == b.Outcome && a.Why == b.Why && maps.Equal(a.Answer, b.Answer)
}

// EVERY LIMIT OF A PLAN, and the last that is within it. Whatever is wrong is said by its
// place in the answer, and nothing is sent.
func TestWhatTheEngineTakesOfAPlan(t *testing.T) {
	const (
		inWords = `, which is no id for the access log: at most 128 letters, digits and "_.:/-", and first a letter or a digit`
		named   = ", and a name is small letters and digits with single underscores between them, a letter first, and at most 40 characters"
		kinds   = ", and one is operate, public, spend or admin"
	)
	change := func(does func(*module.PlanChange)) func(*module.PlanAnswer) {
		return func(p *module.PlanAnswer) { does(&p.Changes[0]) }
	}
	field := func(name string) func(*module.PlanAnswer) {
		return change(func(c *module.PlanChange) { c.Fields[0].Name = name })
	}
	answer := func(name, at string) func(*module.PlanAnswer) {
		return func(p *module.PlanAnswer) { p.Writes[0].Answer = map[string]string{name: at} }
	}
	request := func(does func(*http.Request)) func(*module.PlanAnswer) {
		return func(p *module.PlanAnswer) { does(p.Writes[0].Request) }
	}
	several := func(n int) func(*module.PlanAnswer) {
		return func(p *module.PlanAnswer) {
			p.Writes = nil
			for i := range n {
				p.Writes = append(p.Writes, write(fmt.Sprint("reply to review ", i), "POST", "replies", ""))
			}
		}
	}
	long := func(all int) func(*module.PlanAnswer) { // a text and bytes that are this many together, and far more as JSON
		return func(p *module.PlanAnswer) {
			half := all/2 - len(api+"replies")
			p.Writes = []module.PlanWrite{write("a", "POST", "replies", strings.Repeat("\n", half)), write("b", "POST", "replies", strings.Repeat("\xff", half+all%2))}
		}
	}
	for name, c := range map[string]struct {
		change func(*module.PlanAnswer)
		want   string // what is wrong, and nothing where it is taken
	}{
		"as it is": {func(*module.PlanAnswer) {}, ""},

		"no class":        {func(p *module.PlanAnswer) { p.Class = "" }, `class is ""` + kinds},
		"no such class":   {func(p *module.PlanAnswer) { p.Class = "read" }, `class is "read"` + kinds},
		"no word of it":   {func(p *module.PlanAnswer) { p.To = " " }, "to is empty, and says what is done"},
		"160 characters":  {func(p *module.PlanAnswer) { p.To = strings.Repeat("é", 160) }, ""},
		"161 characters":  {func(p *module.PlanAnswer) { p.To = strings.Repeat("é", 161) }, "to is 161 characters long, and the most is 160"},
		"two lines":       {func(p *module.PlanAnswer) { p.To = "release\nit" }, `to is one line, and "release\nit" has a line break or another control character`},
		"two lines still": {func(p *module.PlanAnswer) { p.To = "release\u2028it" }, `to is one line, and "release\u2028it" has a line break or another control character`},
		"a sentence":      {func(p *module.PlanAnswer) { p.To = "release it." }, `to stands in the middle of a question, and "release it." ends in a full stop or a question mark`},
		"a question":      {func(p *module.PlanAnswer) { p.To = "release it? " }, `to stands in the middle of a question, and "release it? " ends in a full stop or a question mark`},

		"no account":             {func(p *module.PlanAnswer) { p.Account = module.PlanAccount{} }, ""},
		"an account's longest":   {func(p *module.PlanAnswer) { p.Account.ID = "A1_.:/-" + strings.Repeat("a", 121) }, ""},
		"an account too long":    {func(p *module.PlanAnswer) { p.Account.ID = strings.Repeat("a", 129) }, `account.id is "` + strings.Repeat("a", 129) + `"` + inWords},
		"an account without one": {func(p *module.PlanAnswer) { p.Account.ID = "" }, `account.id is ""` + inWords},
		"an account's beginning": {func(p *module.PlanAnswer) { p.Account.ID = "/1" }, `account.id is "/1"` + inWords},
		"no target":              {func(p *module.PlanAnswer) { p.Target = "" }, ""},
		"a target of two words":  {func(p *module.PlanAnswer) { p.Target = "version 8a2f" }, `target is "version 8a2f"` + inWords},

		"nothing to read":          {func(p *module.PlanAnswer) { p.Changes = nil }, "there are no changes, which are what the administrator reads"},
		"nobody to read it":        {func(p *module.PlanAnswer) { p.Class, p.Changes = module.ClassOperate, nil }, ""},
		"ten changes":              {func(p *module.PlanAnswer) { p.Changes = slices.Repeat(p.Changes, 10) }, ""},
		"eleven changes":           {func(p *module.PlanAnswer) { p.Changes = slices.Repeat(p.Changes, 11) }, "there are 11 changes, and the most is 10"},
		"a change of nothing":      {change(func(c *module.PlanChange) { c.About = "\t" }), "changes[0].about is empty, and says of what it is"},
		"a change's own words":     {change(func(c *module.PlanChange) { c.To = "release it" }), ""},
		"a change's own sentence":  {change(func(c *module.PlanChange) { c.To = "Release it." }), `changes[0].to stands in the middle of a question, and "Release it." ends in a full stop or a question mark`},
		"forty fields":             {change(func(c *module.PlanChange) { c.Fields = slices.Repeat(c.Fields, 40) }), ""},
		"one more":                 {change(func(c *module.PlanChange) { c.Fields = slices.Repeat(c.Fields, 41) }), "changes[0] has 41 fields, and the most is 40"},
		"a field's longest name":   {field("a_1_" + strings.Repeat("a", 36)), ""},
		"a field's name too long":  {field(strings.Repeat("a", 41)), `changes[0].fields[0].name is "` + strings.Repeat("a", 41) + `"` + named},
		"a field's name in words":  {field("State"), `changes[0].fields[0].name is "State"` + named},
		"a field called a__b":      {field("a__b"), `changes[0].fields[0].name is "a__b"` + named},
		"a field called a_":        {field("a_"), `changes[0].fields[0].name is "a_"` + named},
		"a field called _a":        {field("_a"), `changes[0].fields[0].name is "_a"` + named},
		"a field called 1a":        {field("1a"), `changes[0].fields[0].name is "1a"` + named},
		"a field without a name":   {field(""), `changes[0].fields[0].name is ""` + named},
		"a text that fits":         {change(func(c *module.PlanChange) { c.Text, c.AtMost = "éééé", 4 }), ""},
		"a text that does not":     {change(func(c *module.PlanChange) { c.Text, c.AtMost = "ééééé", 4 }), "changes[0].text is 5 characters long, and its at_most is 4"},
		"64 KiB of text":           {change(func(c *module.PlanChange) { c.Text = strings.Repeat("é", 32<<10) }), ""},
		"one byte more of text":    {change(func(c *module.PlanChange) { c.Text = strings.Repeat("é", 32<<10) + "a" }), "changes[0].text is 65537 bytes long, and the most is 65536"},
		"a limit that is none":     {change(func(c *module.PlanChange) { c.AtMost = -1 }), "changes[0].text is 0 characters long, and its at_most is -1"},
		"ten notes":                {func(p *module.PlanAnswer) { p.Notes = make([]string, 10) }, ""},
		"eleven notes":             {func(p *module.PlanAnswer) { p.Notes = make([]string, 11) }, "there are 11 notes, and the most is 10"},
		"64 KiB that are judged":   {func(p *module.PlanAnswer) { p.Judged = strings.Repeat("a", 64<<10-2) }, ""},
		"one byte more":            {func(p *module.PlanAnswer) { p.Judged = strings.Repeat("a", 64<<10-1) }, "judged is 65537 bytes long, and the most is 65536"},
		"nothing to send":          {func(p *module.PlanAnswer) { p.Writes = nil }, "there are no writes, which are what the engine sends"},
		"fifty writes":             {several(50), ""},
		"51 writes":                {several(51), "there are 51 writes, and the most is 50"},
		"256 KiB of writes":        {long(256 << 10), ""},
		"one byte more of writes":  {long(256<<10 + 1), "the addresses and bodies of the writes are 262145 bytes long together, and the most is 262144"},
		"one of two without words": {func(p *module.PlanAnswer) { p.Writes = slices.Repeat(p.Writes, 2); p.Writes[0].To = "release it" }, "writes[1].to is empty, and says what is done"},
		"one write's sentence":     {func(p *module.PlanAnswer) { p.Writes[0].To = "Release it." }, `writes[0].to stands in the middle of a question, and "Release it." ends in a full stop or a question mark`},
		"what the agent reads":     {answer("release_id", "data.id"), ""},
		"what it reads, in words":  {answer("Release ID", "data.id"), `a name in writes[0].answer is "Release ID"` + named},
		"no path":                  {answer("id", "data..id"), `writes[0].answer.id: "data..id" is no path: it has a key that needs ["…"] around it`},

		"another's host":         {request(func(r *http.Request) { r.URL.Host, r.Host = "example.com", "" }), "writes[0]: the definition's hosts have no https://example.com"},
		"a method of its own":    {request(func(r *http.Request) { r.Method = "PURGE" }), "writes[0]: a request's method is one of GET, HEAD, POST, PUT, PATCH, DELETE"},
		"a header of the engine": {request(func(r *http.Request) { r.Header.Set("Upgrade", "a") }), "writes[0]: the engine writes the header Upgrade itself"},
		"what signs it":          {request(func(r *http.Request) { r.Header.Set("Authorization", "a") }), `writes[0]: the request writes "Authorization" itself, which "key" adds`},
		"nothing that signs it": {func(p *module.PlanAnswer) { p.Writes[0].As = "admin" },
			`writes[0]: a request goes out as one of the definition's auths (agent, key) or as "nobody", and this one as "admin"`},

		"all that is wrong at once": {func(p *module.PlanAnswer) { p.To, p.Target, p.Writes[0].As = "", "-", "" }, "to is empty, and says what is done\n" + `target is "-"` + inWords +
			"\n" + `writes[0]: a request goes out as one of the definition's auths (agent, key) or as "nobody", and this one as ""`},
	} {
		t.Run(name, func(t *testing.T) {
			plan := release()
			c.change(&plan)
			engine := opens(t, always(plan), nobody)
			got, err := engine.Plan("ada", "publish", nil)
			if c.want == "" {
				if err != nil || len(got.Writes) != len(plan.Writes) || got.Writes[0].Request == nil {
					t.Errorf("the engine does not take it: %v", err)
				}
				return
			}
			if err == nil || err.Error() != "the engine does not take the plan: "+c.want {
				t.Errorf("it says\n  %v\nwant\n  the engine does not take the plan: %s", err, c.want)
			}
		})
	}
}

// WHAT A PLAN CAN'T HOLD is refused of a program in any language, though the library has no
// way to write it.
func TestWhatNoPlanHolds(t *testing.T) {
	const untaken = "the engine does not take the "
	const plan = `{"class":"operate","to":"tag it","writes":[{"method":"POST","url":"` + api + `tags","as":"key"%s}]%s}`
	for name, c := range map[string]struct {
		write, beside string
		begins, ends  string // how the error does. JSON's own words between them differ from one time to the next
	}{
		"nothing more":     {},
		"a body of pieces": {write: `,"body":["a",{"bytes":"/w=="}]`},
		"what to keep":     {write: `,"keeps":{"company.org":"id"}`, begins: untaken + "writes of the answer: ", ends: `: the engine knows no key 0.keeps here`},
		"another agent":    {write: `,"agent":"bob"`, begins: untaken + "writes of the answer: ", ends: `: the engine knows no key 0.agent here`},
		"a secret's place": {write: `,"body":[{"secret":"company.key","in":"json"}]`, begins: untaken + "plan: ", ends: `writes[0]: the question "plan" has no secret to write into a body` + makes},
		"a file of none":   {write: `,"body":[{"file":"args.version"}]`, begins: untaken + "plan: ", ends: `writes[0]: "args.version" is no file of this call, and a body names one by its argument, such as args.picture, or by its place in a list, such as args.shots[0]`},
		"a part of a file": {write: `,"body":[{"file":"args.version","part":7}]`, begins: untaken + "writes of the answer: ", ends: `: the engine knows no key 0.body.0.part here`},
		"a nameless file":  {write: `,"body":[{"file":""}]`, begins: untaken + "writes of the answer: ", ends: `a piece of a body is a text, bytes, a file, a secret or from`},
		"two at once":      {write: `,"body":[{"file":"args.picture","from":"edit.id"}]`, begins: untaken + "writes of the answer: ", ends: `a piece of a body is a text, bytes, a file, a secret or from`},
		"a file as json": {write: `,"body":[{"file":"args.picture","in":"json"}]`, begins: untaken + "writes of the answer: ",
			ends: `a piece of a body says what it is written in where it is a secret, and nowhere else`},
		"another key":      {beside: `,"costs":1`, begins: untaken + "answer: ", ends: `: the engine knows no key costs here`},
		"64 KiB of spaces": {beside: `,"judged":[` + strings.Repeat(" ", 64<<10-2) + `]`},
		"one space more":   {beside: `,"judged":[` + strings.Repeat(" ", 64<<10-1) + `]`, begins: untaken + "plan: ", ends: "judged is 65537 bytes long, and the most is 65536"},
	} {
		t.Run(name, func(t *testing.T) {
			engine := opens(t, script(`{"answer":`+fmt.Sprintf(plan, c.write, c.beside)+`}`), nobody)
			_, err := engine.Plan("ada", "publish", nil)
			if said := fmt.Sprint(err); (err == nil) != (c.ends == "") || err != nil && (!strings.HasPrefix(said, c.begins) || !strings.HasSuffix(said, c.ends)) {
				t.Errorf("it says\n  %v\nwant\n  %s … %s", err, c.begins, c.ends)
			}
		})
	}
}

// What an administrator reads of a plan's words: each in one line, and as much of it as a
// card has room for. The text that is published stands there whole.
func TestTheWordsOfAPlan(t *testing.T) {
	long, text := strings.Repeat("a", 2001), "One line,\nand another. "+strings.Repeat("a", 2001)
	cut := func(n int) string { return strings.Repeat("a", n-1) + "…" }
	plan := release()
	plan.Account.Name, plan.Notes = long, []string{"two\nlines", long}
	plan.Changes = []module.PlanChange{{
		About: long, Text: text, Answers: module.PlanQuote{Excerpt: long, Rating: 2, Author: long},
		Fields: []module.PlanField{{Name: "state", Label: long, Before: long, After: long}},
	}}
	want := release()
	want.Account.Name, want.Notes = cut(200), []string{"two lines", cut(600)}
	want.Changes = []module.PlanChange{{
		About: cut(200), Text: text, Answers: module.PlanQuote{Excerpt: cut(1000), Rating: 2, Author: cut(200)},
		Fields: []module.PlanField{{Name: "state", Label: cut(80), Before: cut(2000), After: cut(2000)}},
	}}
	got, err := opens(t, always(plan), nobody).Plan("ada", "publish", nil)
	if fmt.Sprintf("%+v", got.Changes) != fmt.Sprintf("%+v", want.Changes) || got.Account != want.Account || !slices.Equal(got.Notes, want.Notes) || err != nil {
		t.Errorf("an administrator reads\n  %+v %+v %q, %v\nwant\n  %+v %+v %q", got.Changes, got.Account, got.Notes, err, want.Changes, want.Account, want.Notes)
	}
}

// A PLAN THAT COMES OUT DIFFERENT IS AN ERROR THAT SAYS WHERE, for all of it but the notes.
func TestAPlanThatMoves(t *testing.T) {
	const moved = "the plan came out different when the engine asked again, and then it sends nothing: "
	refused := errors.New("")
	for name, c := range map[string]struct {
		again func(*module.PlanAnswer) error
		want  string
	}{
		"it does not": {func(*module.PlanAnswer) error { return nil }, ""},
		"its notes":   {func(p *module.PlanAnswer) error { p.Notes = []string{"seen 7 times"}; return nil }, ""},
		"a value": {func(p *module.PlanAnswer) error { p.Changes[0].Fields[0].Before = "Rejected"; return nil },
			moved + `changes[0].fields[0].before was "Pending release", and is "Rejected"`},
		"what it rests on": {func(p *module.PlanAnswer) error { p.Judged = map[string]any{"build": 12345678901234567}; return nil },
			moved + `judged.build was 12345678901234568, and is 12345678901234567`},
		"something that is gone": {func(p *module.PlanAnswer) error { p.Target, p.Judged = "", nil; return nil },
			moved + `judged was {"build":12345678901234568}, and is nothing; target was "versions/8a2f", and is nothing`},
		"something that is new": {func(p *module.PlanAnswer) error { p.Each, p.Changes[0].To = true, "release it"; return nil },
			moved + `changes[0].to was nothing, and is "release it"; each was nothing, and is true`},
		"a random word in a long one": {func(p *module.PlanAnswer) error {
			p.Writes[0] = write("", "POST", "releases", strings.Repeat("a", 500)+"é2"+strings.Repeat("b", 500))
			return nil
		}, moved + `writes[0].body[0] was …` + strings.Repeat("a", 19) + `é1` + strings.Repeat("b", 79) + `…, and is …` + strings.Repeat("a", 19) + `é2` + strings.Repeat("b", 79) + `…`},
		"how many": {func(p *module.PlanAnswer) error { p.Changes[0].Fields = nil; return nil },
			moved + `changes[0].fields was [{"after":"On sale","before":"Pending release","name":"state"}], and is nothing`},
		"one more of them": {func(p *module.PlanAnswer) error { p.Writes = slices.Repeat(p.Writes, 2); return nil },
			moved + `writes was …le.com/v1/releases"}], and is …le.com/v1/releases"},{"as":"key","body":["` + strings.Repeat("a", 58) + `…`},
		"it is refused": {func(*module.PlanAnswer) error { return &module.Refused{Said: "It is on sale already."} },
			"the program planned the call, and did not when the engine asked again: It is on sale already."},
		"it fails": {func(*module.PlanAnswer) error { return refused }, "the program planned the call, and did not when the engine asked again: the program failed: "},
	} {
		t.Run(name, func(t *testing.T) {
			times := 0
			engine := opens(t, plans(func(context.Context, *module.Run, module.PlanQuestion) (module.PlanAnswer, error) {
				plan := release()
				plan.Judged = map[string]any{"build": 12345678901234568}
				plan.Writes[0] = write("", "POST", "releases", strings.Repeat("a", 500)+"é1"+strings.Repeat("b", 500))
				if times++; times == 1 {
					return plan, nil
				}
				return plan, c.again(&plan)
			}), nobody)
			told, err := engine.Allow("ada", "publish", nil)
			if c.want == "" {
				if err != nil || times != 2 || len(told) != 1 {
					t.Errorf("asked %d times, it says %+v, %v", times, told, err)
				}
				return
			}
			if err == nil || told != nil || err.Error() != c.want {
				t.Errorf("it says\n  %v, %+v\nwant\n  %s", err, told, c.want)
			}
		})
	}
}

// THE PROGRAM ONLY LOOKS. A request that may change something does not reach the vendor
// while it plans, and one that the definition says only reads does.
func TestAPlanThatWrites(t *testing.T) {
	var reached []string
	vendor := func(_ http.ResponseWriter, r *http.Request) { reached = append(reached, r.Method+" "+r.URL.Path) }
	at := ""
	engine := opens(t, plans(func(_ context.Context, run *module.Run, _ module.PlanQuestion) (module.PlanAnswer, error) {
		resp, err := run.HTTP("key").Post(api+at, "application/json", strings.NewReader("{}"))
		if err != nil {
			return module.PlanAnswer{}, err
		}
		return release(), resp.Body.Close()
	}), vendor)

	at = "releases"
	_, err := engine.Plan("ada", "publish", nil)
	if err == nil || !strings.HasSuffix(err.Error(), `the question "plan" only looks, and this request may change something at the app. A change belongs in a tool that says writes: true, in the writes of a plan, or in a question that asks for one. Only a request that changes nothing there goes under program.reads in the module's definition`) || reached != nil {
		t.Errorf("a write goes to %v, and the program is told %v", reached, err)
	}
	at = "search"
	if _, err := engine.Plan("ada", "publish", nil); err != nil || fmt.Sprint(reached) != "[POST /v1/search POST /v1/search]" {
		t.Errorf("a request that reads goes to %v, %v", reached, err)
	}
}

// WHO HAS A TOOL, AND WHICH CALL IT TAKES: the agent's level has it, or it is refused with
// the level that does. One that asks an administrator is planned, and any other is not.
func TestWhoCanCallATool(t *testing.T) {
	const has = "the engine does not make this call: ada has the level "
	for _, c := range []struct {
		level, tool string
		off         bool
		called      string // what Tool says, nothing where it calls it
		planned     string // what Plan and Allow say
	}{
		{level: "read", tool: "look", planned: `the tool "look" has no asks, so nobody plans it or allows it: Engine.Tool makes the call`},
		{level: "read", tool: "archive", called: has + `"read", and the tool "archive" is there from "operate" on`,
			planned: `the tool "archive" has no asks, so nobody plans it or allows it: Engine.Tool makes the call`},
		{level: "operate", tool: "archive", planned: `the tool "archive" has no asks, so nobody plans it or allows it: Engine.Tool makes the call`},
		{level: "manage", tool: "archive", planned: `the tool "archive" has no asks, so nobody plans it or allows it: Engine.Tool makes the call`},
		// Where nobody said which level it has, that is the first.
		{tool: "look", planned: `the tool "look" has no asks, so nobody plans it or allows it: Engine.Tool makes the call`},
		{tool: "archive", called: has + `"read", and the tool "archive" is there from "operate" on`,
			planned: `the tool "archive" has no asks, so nobody plans it or allows it: Engine.Tool makes the call`},
		{level: "read", tool: "publish", called: asksFirst("publish"), planned: has + `"read", and the tool "publish" is there from "operate" on`},
		{level: "operate", tool: "publish", called: asksFirst("publish")},
		{level: "operate", tool: "buy", called: asksFirst("buy"), planned: has + `"operate", and the tool "buy" is there from "manage" on`},
		{level: "manage", tool: "buy", called: asksFirst("buy")},
		{level: "manage", tool: "buy", off: true, called: asksFirst("buy"), planned: "the connection is turned off for ada, so nothing is done there as this agent"},
		{level: "manage", tool: "close", called: `the tool "close" is a request of the definition's, so the engine does not ask the program for it. ` + tries,
			planned: `the tool "close" is a request of the definition's, so the engine does not ask the program for it. ` + tries},
	} {
		engine := opens(t, always(release()), func(http.ResponseWriter, *http.Request) {})
		engine.Agents["ada"].Level, engine.Agents["ada"].Off = c.level, c.off
		_, calls := engine.Tool("ada", c.tool, nil)
		_, plans := engine.Plan("ada", c.tool, nil)
		_, allows := engine.Allow("ada", c.tool, nil)
		for does, got := range map[string]struct {
			err  error
			want string
		}{"called": {calls, c.called}, "planned": {plans, c.planned}, "allowed": {allows, c.planned}} {
			if fmt.Sprint(got.err) != got.want && (got.err != nil || got.want != "") {
				t.Errorf("%s of the level %q is %s: %v, want %q", c.tool, c.level, does, got.err, got.want)
			}
		}
	}

	engine := opens(t, always(release()), nobody)
	if _, err := engine.Plan("ada", "publish", map[string]any{"reason": "It is ready."}); err == nil ||
		err.Error() != "the engine does not make this call: reason is none of its arguments" {
		t.Errorf("an argument that it has not is %v", err)
	}
}

func asksFirst(tool string) string {
	return `the tool "` + tool + `" has asks, so the program plans it and the engine makes it: Engine.Plan is what it would change, and Engine.Allow has it made`
}

// A CALL THAT COMES TO MORE THAN ITS TOOL ASKS FOR IS REFUSED, with the tool that does ask
// for it where the agent has one. Of two that is the one that asks for less.
func TestACallAboveItsTool(t *testing.T) {
	const above = "the engine does not make this call: it comes to "
	for _, c := range []struct {
		level, tool string
		class       module.Class
		want        string
	}{
		{"operate", "publish", module.ClassOperate, ""},
		{"operate", "publish", module.ClassPublic, ""},
		{"operate", "publish", module.ClassSpend, above + `spend, and the tool "publish" asks for public at the most. ada has no tool for it`},
		{"operate", "publish", module.ClassAdmin, above + `admin, and the tool "publish" asks for public at the most. ada has no tool for it`},
		{"manage", "publish", module.ClassSpend, above + `spend, and the tool "publish" asks for public at the most. The tool for it is "buy"`},
		{"manage", "publish", module.ClassAdmin, above + `admin, and the tool "publish" asks for public at the most. The tool for it is "access"`},
		{"manage", "buy", module.ClassPublic, ""},
		{"manage", "buy", module.ClassSpend, ""},
		{"manage", "buy", module.ClassAdmin, above + `admin, and the tool "buy" asks for spend at the most. The tool for it is "access"`},
		{"manage", "access", module.ClassAdmin, ""},
	} {
		plan := release()
		if plan.Class = c.class; c.class == module.ClassSpend {
			plan = raise(0, 0)
		}
		engine := opens(t, always(plan), nobody)
		engine.Spend["act_7"] = most
		engine.Agents["ada"].Level = c.level
		if _, err := engine.Plan("ada", c.tool, nil); fmt.Sprint(err) != c.want && (err != nil || c.want != "") {
			t.Errorf("%s of the class %s: %v, want %q", c.tool, c.class, err, c.want)
		}
	}
}

// replies is a plan of as many replies to reviews.
func replies(n int, each bool) module.PlanAnswer {
	plan := module.PlanAnswer{Class: module.ClassPublic, To: "answer the reviews", Each: each}
	for i := range n {
		id := fmt.Sprint(i + 1)
		plan.Changes = append(plan.Changes, module.PlanChange{About: "Review " + id, Text: "Thank you."})
		reply := write("reply to review "+id, "POST", "reviews/"+id, "Thank you.")
		reply.Answer = map[string]string{"id": "id"}
		plan.Writes = append(plan.Writes, reply)
	}
	return plan
}

// outcomes are what the agent is told, in short.
func outcomes(all []moduletest.Told) string {
	var short []string
	for _, told := range all {
		said := string(told.Outcome)
		if id, there := told.Answer["id"]; there {
			said += " " + id
		}
		if told.Why != "" {
			said += " (" + told.Why + ")"
		}
		short = append(short, said)
	}
	return strings.Join(short, ", ")
}

// THE FIRST THAT IS NOT MADE STOPS THE REST, unless each stands by itself. What came of
// each is told in the vendor's words, and none is sent a second time.
func TestWritesOfWhichOneFails(t *testing.T) {
	const (
		gone   = "refused (the vendor answered 404 (gone): no_such_review)"
		long   = "refused (the vendor answered 422 (wrong): The reply is too long.)"
		denied = "refused (the vendor answered 401 (refused))"
		barred = "refused (the vendor answered 403 (forbidden))"
		read   = "refused (the vendor answered 500 (gone): no_such_review)"
		down   = "unknown (the vendor answered 503 (down))"
		broken = "unknown (the vendor answered 502 (down): Bad gateway.)"
		busy   = "refused (the vendor answered 429 (busy))"
		broke  = "unknown (the vendor broke off before its answer)"
		large  = "unknown (the vendor's answer is longer than the 8 MiB the engine reads)"
		unsent = "not_sent (one before it was not made)"
		others = "made a5, made a6, made a7, made a8, made a9, made a10"
	)
	for name, c := range map[string]struct {
		writes int
		each   bool
		fourth func(http.ResponseWriter) // the vendor's answer to it
		want   string
		sent   int
	}{
		"ten replies":       {10, true, func(w http.ResponseWriter) { fmt.Fprint(w, `{"id":"a4"}`) }, "made a1, made a2, made a3, made a4, " + others, 10},
		"one of ten fails":  {10, true, func(w http.ResponseWriter) { http.Error(w, `{"error":"no_such_review"}`, http.StatusNotFound) }, "made a1, made a2, made a3, " + gone + ", " + others, 10},
		"one of ten is cut": {10, true, func(http.ResponseWriter) { panic(http.ErrAbortHandler) }, "made a1, made a2, made a3, " + broke + ", " + others, 10},
		"it stops halfway": {6, false, func(w http.ResponseWriter) {
			http.Error(w, `{"error":"x","errors":[{"detail":"The reply is too long."}]}`, http.StatusUnprocessableEntity)
		},
			"made a1, made a2, made a3, " + long + ", " + unsent + ", " + unsent, 4},
		"it breaks off halfway": {6, false, func(http.ResponseWriter) { panic(http.ErrAbortHandler) },
			"made a1, made a2, made a3, " + broke + ", " + unsent + ", " + unsent, 4},
		"it is down":   {5, false, func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) }, "made a1, made a2, made a3, " + down + ", " + unsent, 4},
		"a gateway is": {5, false, func(w http.ResponseWriter) { http.Error(w, `{"error":"Bad gateway."}`, http.StatusBadGateway) }, "made a1, made a2, made a3, " + broken + ", " + unsent, 4},
		"it says more": {5, false, func(w http.ResponseWriter) {
			http.Error(w, `{"error":"no_such_review"}`, http.StatusInternalServerError)
		}, "made a1, made a2, made a3, " + read + ", " + unsent, 4},
		"the key is no good": {5, false, func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) }, "made a1, made a2, made a3, " + denied + ", " + unsent, 4},
		"the key may not":    {5, false, func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) }, "made a1, made a2, made a3, " + barred + ", " + unsent, 4},
		"it is busy":         {5, false, func(w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) }, "made a1, made a2, made a3, " + busy + ", " + unsent, 4},
		"it can't be read":   {4, false, func(w http.ResponseWriter) { _, _ = w.Write(make([]byte, 8<<20+1)) }, "made a1, made a2, made a3, " + large, 4},
		"the last one fails": {4, false, func(w http.ResponseWriter) { http.Error(w, `{"error":"no_such_review"}`, http.StatusNotFound) }, "made a1, made a2, made a3, " + gone, 4},
	} {
		t.Run(name, func(t *testing.T) {
			var sent []string
			engine := opens(t, always(replies(c.writes, c.each)), func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				id := strings.TrimPrefix(r.URL.Path, "/v1/reviews/")
				if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer the-shops-key" || string(body) != "Thank you." {
					t.Errorf("the vendor is sent %s %s %v %q", r.Method, r.URL, r.Header, body)
				}
				if sent = append(sent, id); id == "4" {
					c.fourth(w)
					return
				}
				fmt.Fprintf(w, `{"id":"a%s"}`, id)
			})
			told, err := engine.Allow("ada", "publish", nil)
			if got := outcomes(told); err != nil || got != c.want {
				t.Errorf("the agent is told\n  %s, %v\nwant\n  %s", got, err, c.want)
			}
			if want := "1 2 3 4 5 6 7 8 9 10"; len(sent) != c.sent || !strings.HasPrefix(want, strings.Join(sent, " ")) {
				t.Errorf("sent are %v, and %d were to be", sent, c.sent)
			}
			for i, one := range told {
				if want := fmt.Sprint("reply to review ", i+1); one.To != want {
					t.Errorf("one is told as %q, want %q", one.To, want)
				}
			}
		})
	}
}

// THE ENGINE TAKES TWO MINUTES FOR ALL OF THEM. Nobody knows what came of the one that was
// on its way by then, and the rest are not sent.
func TestWritesThatTakeTooLong(t *testing.T) {
	const (
		over = "the 2m0s that the engine takes for all of them were over"
		late = "unknown (" + over + " before its answer)"
	)
	for each, want := range map[bool]string{
		true:  "made a, " + late + ", not_sent (" + over + ")",
		false: "made a, " + late + ", not_sent (one before it was not made)",
	} {
		synctest.Test(t, func(t *testing.T) {
			sent := 0
			engine := opens(t, always(replies(3, each)), func(w http.ResponseWriter, _ *http.Request) {
				sent++
				time.Sleep(70 * time.Second)
				fmt.Fprint(w, `{"id":"a"}`)
			})
			told, err := engine.Allow("ada", "publish", nil)
			if got := outcomes(told); err != nil || got != want || sent != 2 {
				t.Errorf("each by itself %v, sent %d: the agent is told\n  %s, %v\nwant\n  %s", each, sent, got, err, want)
			}
		})
	}
}

// WHAT SIGNS A WRITE HAS TO BE THERE, as it is planned and as it is sent.
func TestAPlanThatNothingSigns(t *testing.T) {
	plan := replies(2, false)
	plan.Writes[1].As = "agent"
	var signed []string
	engine := opens(t, always(plan), func(w http.ResponseWriter, r *http.Request) {
		signed = append(signed, r.Header.Get("Authorization"))
		fmt.Fprint(w, `{"id":"a"}`)
	})
	if told, err := engine.Allow("ada", "publish", nil); err != nil || outcomes(told) != "made a, made a" || fmt.Sprint(signed) != "[Bearer the-shops-key Bearer adas-token]" {
		t.Errorf("the agent is told %+v, %v, and the vendor reads %v", told, err, signed)
	}

	engine = opens(t, plans(func(context.Context, *module.Run, module.PlanQuestion) (module.PlanAnswer, error) {
		delete(engine.Agents["ada"].Given, "token") // it is taken away while the program plans
		return plan, nil
	}), nobody)
	if _, err := engine.Plan("ada", "publish", nil); err == nil ||
		err.Error() != `the engine does not take the plan: writes[1]: {agent.token} has no value yet, and "agent" can't sign without it` {
		t.Errorf("without the agent's token the plan is %v", err)
	}

	engine = opens(t, always(plan), nil)
	engine = opens(t, always(plan), func(w http.ResponseWriter, _ *http.Request) {
		delete(engine.Agents["ada"].Given, "token") // it is taken away while the first is made
		fmt.Fprint(w, `{"id":"a"}`)
	})
	if told, err := engine.Allow("ada", "publish", nil); err != nil || outcomes(told) != `made a, not_sent ({agent.token} has no value yet, and "agent" can't sign without it)` {
		t.Errorf("with a token that goes meanwhile the agent is told %s, %v", outcomes(told), err)
	}
}

// What an agent reads of the vendor's answer is what the plan lists, and no secret. An
// object or a whole list is nothing: the plan has to say what of it the agent reads.
func TestWhatAnAgentReadsOfAWrite(t *testing.T) {
	plan := release()
	plan.Class, plan.Changes = module.ClassOperate, nil
	plan.Writes[0].Answer = map[string]string{
		"id": "data.id", "number": "data.number", "live": "data.live", "app": "data.app.name", "first": "items[0].id",
		"ids": "items[].id", "tags": "data.tags[]", "only": "one[].id", "at": "header.Location", "seen": "data.seen",
		"object": "data.app", "list": "data.tags", "objects": "items[]", "none": "data.none", "null": "data.null", "header": "header.X-None", "empty": "none[].id",
	}
	engine := opens(t, always(plan), func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://shop.example.com/r-1")
		fmt.Fprint(w, `{"data":{"id":"r-1","number":12345678901234567890,"live":true,"app":{"name":"A & B","id":7},"tags":["a","b"],"null":null,
			"seen":"Bearer the-shops-key"},"items":[{"id":"1"},{"id":null},{"id":2}],"one":[{"id":7}],"none":[]}`)
	})
	told, err := engine.Allow("ada", "publish", nil)
	want := moduletest.Told{To: "release version 2.1 of Acme Mail to everyone", Outcome: moduletest.Made, Answer: map[string]string{
		"id": "r-1", "number": "12345678901234567890", "live": "true", "app": "A & B", "first": "1",
		"ids": `["1","2"]`, "tags": `["a","b"]`, "only": "7", "at": "https://shop.example.com/r-1", "seen": "Bearer [withheld]",
	}}
	if err != nil || len(told) != 1 || !same(told[0], want) {
		t.Errorf("the agent reads\n  %+v, %v\nwant\n  %+v", told, err, want)
	}
}

// A DEFINITION AND ITS PROGRAM HAVE TO AGREE on which tools are planned, and a level or a
// class that is none would fail only once an agent calls the tool.
func TestTheToolsThatAsk(t *testing.T) {
	tool := func(context.Context, *module.Run, module.ToolQuestion) (any, error) { return nil, nil }
	plan := func(context.Context, *module.Run, module.PlanQuestion) (module.PlanAnswer, error) {
		return release(), nil
	}
	other := func(change func(module.Program)) module.Program {
		p := plans(plan)
		change(p)
		return p
	}
	for name, c := range map[string]struct {
		program  moduletest.Program
		old, now string
		want     string
	}{
		"they agree": {program: plans(plan)},
		"no plan": {program: other(func(p module.Program) { delete(p.Plans, "publish") }),
			want: `tools.publish is by: program, and the program has no Plans["publish"]`},
		"no tool": {program: other(func(p module.Program) { p.Tools["look"] = nil }),
			want: `tools.look is by: program, and the program has no Tools["look"]`},
		"a tool for a plan": {program: other(func(p module.Program) { p.Tools["publish"] = tool; delete(p.Plans, "publish") }),
			want: "tools.publish has asks, so the program plans it: its handler stands in Plans, and not in Tools"},
		"both of a tool that asks": {program: other(func(p module.Program) { p.Tools["publish"] = tool }),
			want: "tools.publish has asks, so the program plans it: its handler stands in Plans, and not in Tools"},
		"a plan for a tool": {program: other(func(p module.Program) { p.Plans["look"] = plan; delete(p.Tools, "look") }),
			want: "tools.look has no asks, so the program makes the call itself: its handler stands in Tools, and not in Plans"},
		"a name of two": {program: other(func(p module.Program) { p.Plans["by"] = plan; delete(p.Plans, "buy") }),
			want: `tools.buy is by: program, and the program has no Plans["buy"]` + "\n" + `the program has Plans["by"], and tools.by is not by: program`},
		"a plan of the engine's": {program: other(func(p module.Program) { p.Plans["close"] = plan }),
			want: `the program has Plans["close"], and tools.close is not by: program`},
		"nobody lists the accounts": {program: module.Program{Tools: plans(plan).Tools, Plans: plans(plan).Plans},
			want: "what agent.access or spend has to choose from is by: program, and the program has no Options"},
		"nobody is asked for it": {program: plans(plan), old: "asks: {for: public}", now: "asks: {for: operate}",
			want: `tools.publish asks for "operate", and somebody is asked for what is public, spend or admin`},
		"no such class": {program: plans(plan), old: "asks: {for: public}", now: "asks: {for: pubic}",
			want: `tools.publish asks for "pubic", and somebody is asked for what is public, spend or admin`},
		"a request that spends": {program: plans(plan), old: "asks: {for: admin, to: close", now: "asks: {for: spend, to: close",
			want: "tools.close asks for spend, and only a program can say what a call adds to a day: it needs by: program"},
		"accounts that nobody named": {program: plans(plan), old: "\nspend:\n", now: "\nx-spend:\n",
			want: "tools.buy asks for spend, and the definition has no spend, which says of what accounts the company limits that"},
		"no such level": {program: plans(plan), old: "asks: {for: public}\n    from: operate", now: "asks: {for: public}\n    from: write",
			want: `tools.publish is from "write", and agent.access.levels has no such level`},
		"a file that no plan sends": {program: plans(plan), old: "    asks:\n      for: public\n", now: "    writes: true\n",
			want: "tools.illustrate takes a file, and only what a program plans can send one: it needs by: program and asks"},
		"a file that a request sends": {program: plans(plan), old: "    by: program\n    asks:\n      for: public\n",
			now:  "    post: https://api.shop.example.com/v1/pictures\n    asks: {for: admin, to: show it}\n",
			want: "tools.illustrate takes a file, and only what a program plans can send one: it needs by: program and asks"},
		"a list of files that no plan sends": {program: plans(plan), old: "tools:\n",
			now:  "tools:\n  hang:\n    about: Hang them up.\n    args: {shots: {about: What to hang up., kind: files}}\n    by: program\n    writes: true\n",
			want: "tools.hang takes a file, and only what a program plans can send one: it needs by: program and asks"},
		"an empty tool": {program: plans(plan), old: "tools:\n", now: "tools:\n  nothing:\n", want: "tools.nothing says nothing"},
		"no path to the vendor's words": {program: plans(plan), old: "says: [\"errors[0].detail\", error]", now: "says: errors[0",
			want: `line 40: "errors[0" is no path: it has a bracket that holds no number`},
	} {
		t.Run(name, func(t *testing.T) {
			at := definedFrom(t, shop, c.old, c.now)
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
