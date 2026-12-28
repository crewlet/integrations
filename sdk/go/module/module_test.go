package module_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

const base = `"now":"2026-12-27T06:00:00Z","module":{"name":"tracker","version":"1.2.0"},"connection":"tracker-eu",` +
	`"company":{"region":"eu","region.host":"api.example.com","api_token":true,"projects":["ada","bob"],"strict":false}`

// A handler has all that the question says, and what it returns is the run's last line.
func TestAQuestionAndItsAnswer(t *testing.T) {
	e := asks(t, tool(func(_ context.Context, _ *module.Run, q module.ToolQuestion) (any, error) {
		var args struct {
			Name string `json:"name"`
			Most int    `json:"most"`
		}
		if err := json.Unmarshal(q.Args, &args); err != nil {
			return nil, err
		}
		c := q.Company
		return fmt.Sprintln(q.Now.Format(time.RFC3339), q.Module.Name, q.Module.Version, q.Connection, q.Tool, args.Name, args.Most,
			q.Agent.Handle, q.Agent.Name, q.Agent.Settings.Text("email"), q.Agent.Settings.Has("token"),
			c.Text("region"), c.Text("region.host"), c.Text("api_token") == "", c.On("api_token"), c.Has("api_token"), c.List("projects"),
			c.Has("strict"), c.On("strict"), c.Has("none"), c.On("none"), c.List("none") == nil, c.List("region") == nil), nil
	}), `{"do":"tool",`+base+`,"tool":"t","args":{"name":"Ana <a@example.com>","most":3},`+
		`"agent":{"handle":"ada","name":"Ada","settings":{"email":"ada@example.com","token":true}},"a_later_key":{"is":"passed over"}}`)
	e.ends(`{"answer":{"output":"2026-12-27T06:00:00Z tracker 1.2.0 tracker-eu t Ana <a@example.com> 3 ` +
		`ada Ada ada@example.com true eu api.example.com true true true [ada bob] true false false false true true\n"}}`)
}

// A QUESTION ABOUT A PRODUCT GOES TO THAT PRODUCT'S PROGRAM, and none of the module's own
// answers in its place.
func TestAProductsQuestion(t *testing.T) {
	says := func(who string) module.Program {
		return tool(func(_ context.Context, _ *module.Run, q module.ToolQuestion) (any, error) {
			return fmt.Sprintf("%s for %q, with %v and %v", who, q.Product, q.Company, q.Base), nil
		})
	}
	p := says("the module")
	p.Products = map[string]module.Program{"tracker_mail": says("the mail"), "tracker_forms": {}}
	about := func(what string) string {
		return `{"do":"tool",` + what + `"company":{"domain":"acme.example"},"tool":"t","args":{},"agent":{"handle":"ada","name":"Ada","settings":{}}}`
	}
	for name, c := range map[string]struct{ asked, want string }{
		"the module's own": {about(""), `{"answer":{"output":"the module for \"\", with map[domain:acme.example] and map[]"}}`},
		"a product's": {about(`"product":"tracker_mail","base":{"key":true,"region":"eu"},`),
			`{"answer":{"output":"the mail for \"tracker_mail\", with map[domain:acme.example] and map[key:true region:eu]"}}`},
		"one that has no such tool": {about(`"product":"tracker_forms","base":{},`), `{"failed":"the program has no tool \"t\""}`},
		"one that is none":          {about(`"product":"tracker_fax","base":{},`), `{"failed":"the program has no product \"tracker_fax\""}`},
	} {
		t.Run(name, func(t *testing.T) { asks(t, p, c.asked).ends(c.want) })
	}
}

// What a tool returns reaches the agent as it is: a text as a text, anything else as
// JSON, and nothing as no output at all.
func TestWhatAToolReturns(t *testing.T) {
	for name, c := range map[string]struct {
		output any
		want   string
	}{
		"a text":   {"<b> & \"c\"", `{"answer":{"output":"<b> & \"c\""}}`},
		"a list":   {[]string{"a", "b"}, `{"answer":{"output":["a","b"]}}`},
		"a struct": {struct{ N int }{0}, `{"answer":{"output":{"N":0}}}`},
		"nothing":  {nil, `{"answer":{}}`},
		"no JSON":  {func() {}, `{"failed":"json: unsupported type: func()"}`},
	} {
		t.Run(name, func(t *testing.T) {
			asks(t, tool(func(context.Context, *module.Run, module.ToolQuestion) (any, error) { return c.output, nil }), asked).ends(c.want)
		})
	}
}

func TestWhatTheLookAtTheCompanyFinds(t *testing.T) {
	var tested []bool
	p := module.Program{Company: func(_ context.Context, _ *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
		tested = append(tested, q.Test)
		if !q.Test {
			return module.CompanyAnswer{}, nil
		}
		return module.CompanyAnswer{
			Ends:  time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC),
			Keep:  map[string]string{"org": "acme"},
			Facts: []module.Fact{{Label: "Account", Value: "Acme"}},
			Found: []module.Found{{Kind: module.GrantShort, Title: "No audit log", Said: "The token can't read it.",
				Remedy: "Add audit:read.", URL: "https://example.com/tokens", About: "api_token"}},
		}, nil
	}}
	asks(t, p, `{"do":"company","test":true}`).ends(`{"answer":{"ends":"2027-03-01T00:00:00Z","keep":{"org":"acme"},` +
		`"facts":[{"label":"Account","value":"Acme"}],"found":[{"kind":"grant_short","title":"No audit log",` +
		`"said":"The token can't read it.","remedy":"Add audit:read.","url":"https://example.com/tokens","about":"api_token"}]}}`)
	asks(t, p, `{"do":"company","test":false}`).ends(`{"answer":{}}`)
	if fmt.Sprint(tested) != "[true false]" {
		t.Errorf("the handler was told %v", tested)
	}
}

// A REFUSAL IS AN ANSWER, WHATEVER THE HANDLER WRAPS IT IN, and stands beside what the
// handler returns with it. Every other error is a failure.
func TestHowAHandlerFails(t *testing.T) {
	no := &module.Refused{Said: "The token was taken away.", Remedy: "Make a new one.", URL: "https://example.com/tokens"}
	const said = `{"said":"The token was taken away.","remedy":"Make a new one.","url":"https://example.com/tokens"}`
	refuses := func(answer any, err error) module.Program {
		return tool(func(context.Context, *module.Run, module.ToolQuestion) (any, error) { return answer, err })
	}
	company := module.Program{Company: func(context.Context, *module.Run, module.CompanyQuestion) (module.CompanyAnswer, error) {
		return module.CompanyAnswer{Facts: []module.Fact{{Label: "Account", Value: "Acme"}}}, fmt.Errorf("looking at the token: %w", no)
	}}
	for name, c := range map[string]struct {
		p              module.Program
		question, want string
	}{
		"a refusal":               {refuses(nil, no), asked, `{"answer":{"refused":` + said + `}}`},
		"a refusal and an answer": {company, `{"do":"company"}`, `{"answer":{"facts":[{"label":"Account","value":"Acme"}],"refused":` + said + `}}`},
		"another error":           {refuses("not told", errors.New("no such project")), asked, `{"failed":"no such project"}`},
		"no such tool":            {module.Program{}, `{"do":"tool","tool":"find"}`, `{"failed":"the program has no tool \"find\""}`},
		"no handler":              {module.Program{}, `{"do":"company"}`, `{"failed":"the program has no answer to \"company\""}`},
		"no handler for a file":   {module.Program{}, `{"do":"code_file"}`, `{"failed":"the program has no answer to \"code_file\""}`},
		"no such question":        {refuses("", nil), `{"do":"dance"}`, `{"failed":"the program has no answer to \"dance\""}`},
		"a question in another shape": {refuses("", nil), `{"do":"tool","tool":7}`,
			`{"failed":"reading the question: json: cannot unmarshal number into Go struct field ToolQuestion.tool of type string"}`},
		"an answer past a line": {refuses(strings.Repeat("a", 4<<20), nil), asked,
			`{"failed":"the answer comes to 4194328 bytes, and the engine takes 4 MiB at once"}`},
		"more words than are read": {refuses(nil, errors.New("é"+strings.Repeat("é", 2<<10))), asked,
			`{"failed":"` + strings.Repeat("é", 1<<10) + `"}`},
		"words cut inside a character": {refuses(nil, errors.New("a"+strings.Repeat("é", 2<<10))), asked,
			`{"failed":"a` + strings.Repeat("é", 1<<10-1) + `"}`},
	} {
		t.Run(name, func(t *testing.T) { asks(t, c.p, c.question).ends(c.want) })
	}
}

// What begins a run is an engine's line or nothing: a program started by hand says so
// and writes nothing to its standard output.
func TestWhatIsNoEngine(t *testing.T) {
	for in, want := range map[string]string{
		"":                                    "reading the question: EOF",
		"hello\n":                             "reading the question: invalid character 'h' looking for beginning of value",
		`{"protocol":2,"question":{}}` + "\n": "the question is in protocol 2, and this program speaks 1",
		`{"protocol":1,"question":[]}` + "\n": "reading the question: json: cannot unmarshal array",
	} {
		var out bytes.Buffer
		err := module.Program{}.Answer(t.Context(), strings.NewReader(in), &out)
		if err == nil || !strings.HasPrefix(err.Error(), want) || out.Len() > 0 {
			t.Errorf("%q: the error is %v and the program wrote %q; want %q", in, err, out.String(), want)
		}
	}
}

// A HANDLER STOPS BEFORE THE ENGINE DOES, so that what it has by then still arrives. Its
// context says so, and a request made without that context ends with it too.
func TestAHandlerHasTimeToAnswer(t *testing.T) {
	for _, c := range []struct{ engine, handler time.Duration }{
		{10 * time.Second, 9 * time.Second},
		{time.Minute, 55 * time.Second},
		{5 * time.Minute, 5*time.Minute - 5*time.Second},
	} {
		synctest.Test(t, func(t *testing.T) {
			began := time.Now()
			e := asks(t, tool(func(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
				_, err := run.HTTP("company").Get("https://api.example.com/slow")
				if took := time.Since(began); took != c.handler || !errors.Is(err, context.DeadlineExceeded) || ctx.Err() == nil {
					t.Errorf("of %s the handler had %s, and its request ended with %v", c.engine, took, err)
				}
				return "nine of ten", nil
			}), fmt.Sprintf(`{"do":"tool","tool":"t","until":%q}`, began.Add(c.engine).UTC().Format(time.RFC3339Nano)))
			e.hears(get(1, "https://api.example.com/slow"), `{"close":1}`)
			e.ends(`{"answer":{"output":"nine of ten"}}`)
		})
	}
}

// AN ANSWER WITH A REQUEST ON ITS WAY IS A FAILURE that says what to do, since nobody
// would look at what came of it. One that was given up is another matter.
func TestAHandlerWaitsForItsRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const sent, waits = 32, 1 // for a place
		late := make(chan error, sent+waits)
		e := asks(t, tool(func(_ context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
			for range sent + waits {
				go func() {
					_, err := run.HTTP("company").Get("https://api.example.com/")
					late <- err
				}()
			}
			time.Sleep(time.Second)
			return "done", nil
		}), asked)
		for call := 1; call <= sent; call++ {
			e.hears(get(call, "https://api.example.com/"))
		}
		e.ends(`{"failed":"the handler returned while 33 of its requests had no answer yet: wait for each, or end its context, ` +
			`so that nothing is done that nobody looks at"}`)
		for range sent + waits {
			if err := <-late; err == nil || !strings.Contains(err.Error(), "the program has given its answer already") {
				t.Errorf("a goroutine that was left behind is told %v", err)
			}
		}
	})

	ctx, cancel := context.WithCancel(t.Context())
	e := asks(t, tool(func(_ context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
		_, err := run.HTTP("company").Do(request(ctx, http.MethodGet, "https://api.example.com/", nil))
		return errors.Is(err, context.Canceled), nil
	}), asked)
	e.hears(get(1, "https://api.example.com/"))
	cancel()
	e.hears(`{"close":1}`)
	e.ends(`{"answer":{"output":true}}`)
}

// A run whose engine is gone ends, whatever it waits for.
func TestTheEngineGoes(t *testing.T) {
	e := asks(t, tool(func(_ context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
		resp, err := run.HTTP("company").Get("https://api.example.com/1")
		if err != nil {
			return nil, err
		}
		_, err = io.ReadAll(resp.Body)
		return nil, err
	}), asked)
	e.hears(get(1, "https://api.example.com/1"))
	e.says(`{"result":1,"status":200,"outcome":"yes","body":"a","more":true}`)
	e.hears(`{"call":2,"more":1}`)
	_ = e.in.Close()
	if err := <-e.ended; err == nil || err.Error() != "the engine has ended the run: EOF" {
		t.Errorf("the program ended with %v", err)
	}
}
