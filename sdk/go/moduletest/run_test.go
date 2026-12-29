package moduletest_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// WHAT A REQUEST BRINGS IS KEPT BEFORE THE PROGRAM READS IT, and signs the next request
// of the same run. The program reads an id, and in a secret's place that there was one.
func TestWhatARequestBringsIsKept(t *testing.T) {
	const answer = `{"id":7,"secret":"a-new-session"}`
	brings := func(ctx context.Context, run *module.Run) (string, error) {
		ctx, session := module.Keep(ctx, "company.session", "secret")
		ctx, org := module.Keep(ctx, "company.org", "id")
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.tracker.example.com/v1/sessions", nil)
		if err != nil {
			return "", err
		}
		resp, err := run.HTTP("company").Do(req)
		if err != nil {
			return "", err
		}
		body, err := io.ReadAll(resp.Body)
		return string(body), errors.Join(err, session.Err(), org.Err(), resp.Body.Close())
	}
	for name, c := range map[string]struct {
		status  int
		body    string
		reads   string // what the program has of the answer
		why     string // why not all is kept
		session any    // what is kept
	}{
		"all of it":     {201, answer, `{"id":7,"secret":"[withheld]"}`, "", "a-new-session"},
		"one is absent": {201, `{"secret":"a-new-session"}`, `{"secret":"[withheld]"}`, "the answer has nothing at id, where company.org should be", nil},
		"the vendor says no": {403, answer, answer, `company.session is not kept: the vendor's answer is 403, which is "forbidden"` + "\n" +
			`company.org is not kept: the vendor's answer is 403, which is "forbidden"`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			var read, signed string
			p := does(func(ctx context.Context, run *module.Run) (string, error) {
				said, err := brings(ctx, run)
				if read = said; err != nil {
					return "", err
				}
				resp, err := run.HTTP("session").Get("https://api.tracker.example.com/v1/me")
				if err != nil {
					return "", err
				}
				defer resp.Body.Close()
				later, err := io.ReadAll(resp.Body)
				read += string(later)
				return "", err
			})
			engine := plays(t, p, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					signed = r.Header.Get("X-Session")
					fmt.Fprint(w, " and later a-new-session")
					return
				}
				w.WriteHeader(c.status)
				fmt.Fprint(w, c.body)
			})
			_, err := engine.Company(false)
			if engine.Given["session"] != c.session {
				t.Errorf("the engine keeps %v, want %v", engine.Given["session"], c.session)
			}
			if c.session == nil {
				if err == nil || !strings.HasSuffix(err.Error(), c.why) || signed != "" || read != c.reads {
					t.Errorf("it says %v, want %s; the program reads %s, and the next is signed with %q", err, c.why, read, signed)
				}
				return
			}
			if want := c.reads + " and later [withheld]"; err != nil || read != want || signed != "a-new-session" || engine.Given["org"] != "7" {
				t.Errorf("the program reads %s, %v; the next is signed with %q, and the engine keeps org %v", read, err, signed, engine.Given["org"])
			}
		})
	}
}

// What may not be kept is refused before anything is sent.
func TestWhatIsNotKept(t *testing.T) {
	send := func(keeps string) string {
		return `"send":{"method":"POST","url":"https://api.tracker.example.com/","as":"nobody","keeps":{` + keeps + `}}`
	}
	for keeps, want := range map[string]string{
		`"company.key":"a"`:     `"company.key" is nothing the program brings: write by: program where the definition keeps it`,
		`"company.ticket":"a"`:  `"company.ticket" is nothing the program brings: write by: program where the definition keeps it`,
		`"company.none":"a"`:    `"company.none" is nothing the program brings: write by: program where the definition keeps it`,
		`"session":"a"`:         `"session" is nothing the program brings: write by: program where the definition keeps it`,
		`"company.session":"["`: `"[" is no path: it has a bracket that holds no number`,
	} {
		var got []string
		if _, err := plays(t, asks(&got, send(keeps)), nobody).Company(false); err != nil || !strings.HasPrefix(got[0], `{"result":1,"refused":`) {
			t.Fatalf("%s: %v, %v", keeps, got, err)
		}
		var result struct{ Refused string }
		if err := json.Unmarshal([]byte(got[0]), &result); err != nil || result.Refused != want {
			t.Errorf("%s: it is refused with %q, %v; want %q", keeps, result.Refused, err, want)
		}
	}
	var got []string
	engine := plays(t, asks(&got, send(`"company.session":"a"`)), nobody)
	if _, err := engine.Company(true); err != nil || got[0] != `{"result":1,"refused":"the question \"company\" keeps nothing"}` {
		t.Errorf("a look keeps: %v, %v", got, err)
	}
	if _, err := engine.Tool("ada", "change", map[string]any{"name": "x"}); err != nil || got[0] != `{"result":1,"refused":"the question \"tool\" keeps nothing"}` {
		t.Errorf("a tool keeps: %v, %v", got, err)
	}
}

// WHAT A PROGRAM REMEMBERS IS A CACHE for as long as the company changes nothing, and a
// person who only tries a form neither reads nor changes it.
func TestTheMemory(t *testing.T) {
	var says func(ctx context.Context, run *module.Run) (string, error)
	engine := plays(t, does(func(ctx context.Context, run *module.Run) (string, error) { return says(ctx, run) }), nobody)
	const nothing = -1
	has := func(ctx context.Context, run *module.Run) (int, error) {
		n := nothing
		_, err := run.Recall(ctx, "n", &n)
		return n, err
	}
	see := func(when string, ask func() error, want int, then any) {
		t.Helper()
		says = func(ctx context.Context, run *module.Run) (string, error) {
			if n, err := has(ctx, run); err != nil || n != want {
				t.Errorf("%s it remembers %d, %v; want %d", when, n, err, want)
			}
			return "", run.Remember(ctx, "n", then)
		}
		if err := ask(); err != nil {
			t.Errorf("%s: %v", when, err)
		}
	}
	company := func() error { _, err := engine.Company(false); return err }
	tries := func() error { _, err := engine.Company(true); return err }
	tool := func() error { _, err := engine.Tool("ada", "look", nil); return err }

	see("at first", company, nothing, 1)
	see("in a tool's call", tool, 1, 2)
	see("where a person tries the form", tries, nothing, 3)
	see("after that", company, 2, 4)
	engine.Agents["ada"].Given["token"] = "another"
	see("with another token of an agent's", tool, 4, 5)
	engine.Given["key"] = "another"
	see("with another key of the company's", tool, nothing, 6)
	see("after that", tool, 6, nil)
	see("once it is cleared", tool, nothing, nil)
}

func TestTheMemorysBounds(t *testing.T) {
	var got []string
	write := func(key string, bytes int) string {
		return fmt.Sprintf(`"write":{"key":%q,"value":%q}`, key, strings.Repeat("a", bytes-2))
	}
	refused := func(calls ...string) string {
		t.Helper()
		if _, err := plays(t, asks(&got, calls...), nobody).Tool("ada", "look", nil); err != nil {
			t.Fatal(err)
		}
		for i, result := range got[:len(got)-1] {
			if result != fmt.Sprintf(`{"result":%d}`, i+1) {
				t.Fatalf("write %d of %d is refused: %s", i+1, len(calls), result)
			}
		}
		last := got[len(got)-1]
		return strings.TrimSuffix(strings.TrimPrefix(last, fmt.Sprintf(`{"result":%d`, len(calls))), "}")
	}
	var keys, large []string
	for i := range 256 {
		keys = append(keys, write(fmt.Sprint(i), 2))
	}
	for i := range 16 {
		large = append(large, write(fmt.Sprint(i), 64<<10))
	}
	for name, c := range map[string]struct {
		calls []string
		want  string
	}{
		"no key":                       {[]string{write("", 2)}, `,"refused":"a key has 1 to 200 characters"`},
		"a long key":                   {[]string{write(strings.Repeat("k", 200), 2), write(strings.Repeat("k", 201), 2)}, `,"refused":"a key has 1 to 200 characters"`},
		"no value":                     {[]string{`"write":{"key":"a"}`}, `,"refused":"a write needs a value, or null to clear its key"`},
		"a long value":                 {[]string{write("a", 64<<10), write("a", 64<<10+1)}, `,"refused":"a value has at most 64 KiB"`},
		"all the keys":                 {append(slices.Clone(keys), write("0", 3)), ""},
		"one key too many":             {append(slices.Clone(keys), write("a", 2)), `,"refused":"the connection has 256 keys already, which is the most"`},
		"a key's place is free again":  {append(slices.Clone(keys), `"write":{"key":"0","value":null}`, write("a", 2)), ""},
		"all the bytes":                {append(slices.Clone(large), write("0", 64<<10)), ""},
		"one byte too many":            {append(slices.Clone(large), write("a", 3)), `,"refused":"the connection's values come to more than 1 MiB with this one"`},
		"a value's room is free again": {append(slices.Clone(large), write("0", 2), write("a", 3)), ""},
	} {
		if got := refused(c.calls...); got != c.want {
			t.Errorf("%s: the last is told %q, want %q", name, got, c.want)
		}
	}
}

// A PROGRAM THAT BREAKS THE PROTOCOL HAS ITS RUN ENDED, by the engine and here.
func TestAProgramThatBreaksTheProtocol(t *testing.T) {
	const get = `{"method":"GET","url":"https://api.tracker.example.com/","as":"nobody"}`
	send := func(call int) string { return fmt.Sprintf(`{"call":%d,"send":%s}`, call, get) }
	many := func(n int) (lines []string) {
		for call := 1; call <= n; call++ {
			lines = append(lines, send(call))
		}
		return lines
	}
	large := strings.Repeat("a", 3<<20)
	for name, c := range map[string]struct {
		lines []string // written without a look at any result
		want  string   // how the error ends
	}{
		"no JSON":                   {[]string{`hello`}, `"hello": jsontext: invalid character 'h' at start of value. Standard output is the conversation with the engine and has nothing else: what is for people is a log line, or goes to standard error`},
		"no object":                 {[]string{`[]`}, `"[]": it can't be a list`},
		"nothing":                   {[]string{`{}`}, `"{}" says 0 things, and a line says one`},
		"two things":                {[]string{`{"close":1,"log":"a"}`}, `"{\"close\":1,\"log\":\"a\"}" says 2 things, and a line says one`},
		"one twice":                 {[]string{`{"log":"a","log":"b"}`}, `"{\"log\":\"a\",\"log\":\"b\"}": jsontext: duplicate object member name "log". Standard output is the conversation with the engine and has nothing else: what is for people is a log line, or goes to standard error`},
		"what nobody knows":         {[]string{`{"sleep":1}`}, `it says "sleep", which is nothing the engine knows`},
		"a send without a number":   {[]string{`{"send":` + get + `}`}, `: a send, a more, a read and a write have a number, and nothing else has`},
		"a log with one":            {[]string{`{"call":1,"log":"a"}`}, `: a send, a more, a read and a write have a number, and nothing else has`},
		"a level without a log":     {[]string{`{"call":1,"read":"a","level":"info"}`}, `: only a log line has a level`},
		"no level":                  {[]string{`{"log":"a","level":"loud"}`}, `"loud" is no level: a line is debug, info, warn or error`},
		"no number":                 {[]string{`{"call":"1","read":"a"}`}, `"\"1\"": it can't be a text`},
		"a send with a word more":   {[]string{`{"call":1,"send":{"methd":"GET"}}`}, `: the engine knows no key methd here`},
		"a body of something else":  {[]string{`{"call":1,"send":{"method":"POST","body":[{}]}}`}, `a piece of a body is a text, bytes, a file, a secret or from`},
		"bytes as json":             {[]string{`{"call":1,"send":{"method":"POST","body":[{"bytes":"YQ==","in":"json"}]}}`}, `a piece of a body says what it is written in where it is a secret, and nowhere else`},
		"a number twice":            {[]string{send(1), send(1)}, `it used the number 1 again before that call was over`},
		"33 calls":                  {many(33), `it has more than 32 calls open at once`},
		"a line without an end":     {[]string{`{"log":"` + large + large}, `it wrote a line of more than 4 MiB`},
		"lines that come to more":   {[]string{`{"call":1,"write":{"key":"a","value":"` + large + `"}}`, `{"call":2,"write":{"key":"b","value":"` + large + `"}}`}, `its calls without a result come to more than 4 MiB`},
		"more of nothing":           {[]string{`{"call":2,"more":1}`}, `it asked for more of call 1, which has no more to give now`},
		"more before the result":    {[]string{send(1), `{"call":2,"more":1}`}, `it asked for more of call 1, which has no more to give now`},
		"a close of a read":         {[]string{`{"call":1,"read":"a"}`, `{"close":1}`}, `it closed call 1, which is no open request`},
		"a close twice":             {[]string{send(1), `{"close":1}`, `{"close":1}`}, `it closed call 1, which is no open request`},
		"an answer before a result": {[]string{send(1), `{"call":2,"read":"a"}`, `{"answer":{}}`}, `it answered with the results of 2 of its calls unread`},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := program(func(_ context.Context, _ io.Reader, out io.Writer) error {
					_, err := io.WriteString(out, strings.Join(c.lines, "\n")+"\n")
					return err
				})
				_, err := plays(t, p, nobody).Tool("ada", "look", nil)
				if err == nil || !strings.HasPrefix(err.Error(), "the program broke the protocol: ") ||
					!strings.HasSuffix(strings.ReplaceAll(err.Error(), "unable to", "cannot"), c.want) {
					t.Errorf("it is told %.400v, want %s", err, c.want)
				}
			})
		})
	}
}

// What crosses with a result, or comes after it, is no mistake.
func TestWhatIsNoBreak(t *testing.T) {
	const get = `{"method":"GET","url":"https://api.tracker.example.com/","as":"nobody"}`
	long := func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, strings.Repeat("a", 64<<10+1)) }
	large := `{"call":1,"write":{"key":"a","value":"` + strings.Repeat("a", 3<<20) + `"}}`
	var full []string
	for call := range 32 {
		full = append(full, fmt.Sprintf(`{"call":%d,"send":%s}`, call, get))
	}
	for name, lines := range map[string][]string{
		"a close of what is over":     {`{"call":1,"read":"a"}`, `{"close":1}`, `{"close":7}`, `{"answer":{}}`},
		"a number again":              {`{"call":1,"read":"a"}`, `{"call":1,"read":"a"}`, `{"answer":{}}`},
		"an answer with more to read": {`{"call":1,"send":` + get + `}`, `{"answer":{}}`},
		"an answer after a close":     {`{"call":1,"send":` + get + `}`, `{"close":1}`, `{"answer":{}}`},
		"one that is read to its end": {`{"call":1,"send":` + get + `}`, `{"call":2,"more":1}`, `{"close":1}`, `{"call":1,"read":"a"}`, `{"answer":{}}`},
		"large lines, one by one":     {large, large, `{"answer":{}}`},
		"more with every place taken": append(full, `{"call":33,"more":7}`, `{"answer":{}}`),
	} {
		if _, err := plays(t, script(lines...), long).Tool("ada", "look", nil); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A request that was given up needs no look at what came of it.
	p := program(func(_ context.Context, _ io.Reader, out io.Writer) error {
		_, err := fmt.Fprintf(out, `{"call":1,"send":%s}`+"\n"+`{"close":1}`+"\n"+`{"answer":{"output":"b"}}`+"\n", get)
		return err
	})
	if got, err := plays(t, p, long).Tool("ada", "look", nil); err != nil || got != "b" {
		t.Errorf("an answer that waits for no closed request is %q, %v", got, err)
	}
}

// The pieces of a long answer come one at a time, and only to a program that has read what
// came before. Text stays text: no character is cut in two.
func TestALongAnswerInPieces(t *testing.T) {
	const get = `{"call":1,"send":{"method":"GET","url":"https://api.tracker.example.com/","as":"nobody"}}`
	long := func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "a"+strings.Repeat("é", 80<<10)) }
	var pieces []string
	p := program(func(_ context.Context, in io.Reader, out io.Writer) error {
		from := bufio.NewReader(in)
		_, _ = from.ReadString('\n')
		for _, line := range []string{get, `{"call":2,"more":1}`, `{"call":2,"more":1}`} {
			fmt.Fprintln(out, line)
			result, err := from.ReadString('\n')
			if err != nil {
				return err
			}
			pieces = append(pieces, result)
		}
		_, err := fmt.Fprintln(out, `{"answer":{}}`)
		return err
	})
	if _, err := plays(t, p, long).Tool("ada", "look", nil); err != nil {
		t.Fatal(err)
	}
	whole := ""
	for i, piece := range pieces {
		var r struct {
			Body string
			More bool
		}
		if err := json.Unmarshal([]byte(piece), &r); err != nil || r.Body == "" || r.More != (i < 2) || len(r.Body) > 64<<10 {
			t.Errorf("piece %d is %d bytes of text, more: %v, %v", i+1, len(r.Body), r.More, err)
		}
		whole += r.Body
	}
	if whole != "a"+strings.Repeat("é", 80<<10) {
		t.Errorf("the pieces come to %d bytes of another answer", len(whole))
	}

	for name, reads := range map[string]int{"before its result was read": 0, "while a piece is on its way": 1} {
		synctest.Test(t, func(t *testing.T) {
			p := program(func(_ context.Context, in io.Reader, out io.Writer) error {
				from := bufio.NewReader(in)
				_, _ = from.ReadString('\n')
				fmt.Fprintln(out, get)
				for range reads {
					_, _ = from.ReadString('\n')
				}
				time.Sleep(time.Second) // the answer is there, read or not
				_, err := fmt.Fprint(out, `{"call":2,"more":1}`+"\n"+`{"call":3,"more":1}`+"\n")
				return err
			})
			_, err := plays(t, p, long).Tool("ada", "look", nil)
			if want := "it asked for more of call 1, which has no more to give now"; err == nil || !strings.HasSuffix(err.Error(), want) {
				t.Errorf("more %s: %v, want %s", name, err, want)
			}
		})
	}
}

// AN ANSWER TAKES ITS ROOM UNTIL IT IS READ TO ITS END OR CLOSED, so a program that leaves
// large ones open is refused the next.
func TestTheRoomForAnswers(t *testing.T) {
	const get = `"send":{"method":"POST","url":"https://api.tracker.example.com/","as":"nobody"}`
	eight := func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, 8<<20)) }
	begins := func(results []string) (all []string) {
		for _, r := range results {
			all = append(all, r[:min(len(r), 24)])
		}
		return all
	}
	var got []string
	engine := plays(t, asks(&got, get, get, get, get, get), eight)
	if _, err := engine.Tool("ada", "change", map[string]any{"name": "x"}); err != nil {
		t.Fatal(err)
	}
	const full = `"failed":"the answers that this run has not read to their end come to more than 32 MiB: read each, or close it","unsure":true}`
	if last := got[4]; last != `{"result":5,`+full {
		t.Errorf("of five answers of 8 MiB it is told %q, and %.200s", begins(got), last)
	}
	p := program(func(ctx context.Context, in io.Reader, out io.Writer) error {
		return asks(&got, get, get, get, get+"}\n"+`{"close":1`, get)(ctx, in, out)
	})
	if _, err := plays(t, p, eight).Tool("ada", "change", map[string]any{"name": "x"}); err != nil {
		t.Fatal(err)
	}
	if last := got[4]; !strings.HasPrefix(last, `{"result":5,"status":200,`) {
		t.Errorf("with one closed the fifth is told %.200s", last)
	}
}

// A run asks for so many things and no more, so that one that asks for ever ends.
func TestARunThatAsksForEver(t *testing.T) {
	asked := 0
	p := does(func(ctx context.Context, run *module.Run) (string, error) {
		for {
			if _, err := run.Recall(ctx, "a", new(int)); err != nil {
				return "", err
			}
			asked++
		}
	})
	_, err := plays(t, p, nobody).Tool("ada", "look", nil)
	if err == nil || !strings.HasSuffix(err.Error(), "this run has asked for 10000 things, and that is the most") || asked != 10_000 {
		t.Errorf("after %d it is told %v", asked, err)
	}
}

// WHAT A VENDOR IS SLOW WITH IS GIVEN UP where the program's context says so, and the
// vendor's handler hears of it.
func TestASlowVendor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var gone time.Duration
		began := time.Now()
		p := does(func(ctx context.Context, run *module.Run) (string, error) {
			ctx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.tracker.example.com/", nil)
			if err != nil {
				return "", err
			}
			_, err = run.HTTP("agent").Do(req)
			time.Sleep(time.Second)
			return "given up", map[bool]error{false: err}[errors.Is(err, context.DeadlineExceeded)]
		})
		engine := plays(t, p, func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
			gone = time.Since(began)
		})
		if got, err := engine.Tool("ada", "look", nil); err != nil || got != "given up" || gone != time.Second {
			t.Errorf("it says %q, %v; the vendor was told after %s", got, err, gone)
		}
	})
}

// What an author sees of a run: the program's log, and what the engine refused it.
func TestWhatTheTestsLogHas(t *testing.T) {
	log := &logged{TB: t}
	p := does(func(ctx context.Context, run *module.Run) (string, error) {
		run.Log().Warn("nobody has a team", "zone", "a")
		_, err := run.HTTP("agent").Get("https://example.com/")
		return "", map[bool]error{false: err}[err != nil]
	})
	engine := moduletest.New(log, tracker, p, http.HandlerFunc(nobody))
	engine.Given = module.Values{"workspace": "acme", "key": "company-key"}
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
	if _, err := engine.Tool("ada", "look", nil); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`the program logs (warn): nobody has a team zone=a`,
		`the engine refuses GET https://example.com/: the definition's hosts have no https://example.com`,
	}
	if !slices.Equal(log.lines, want) {
		t.Errorf("the log has\n  %s\nwant\n  %s", strings.Join(log.lines, "\n  "), strings.Join(want, "\n  "))
	}

	log.lines = nil
	p = does(func(_ context.Context, run *module.Run) (string, error) {
		for i := range 300 {
			run.Log().Info(fmt.Sprint(i) + strings.Repeat("é", 2<<10))
		}
		return "", nil
	})
	engine = moduletest.New(log, tracker, p, http.HandlerFunc(nobody))
	engine.Given = module.Values{"workspace": "acme", "key": "company-key"}
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
	if _, err := engine.Tool("ada", "look", nil); err != nil {
		t.Fatal(err)
	}
	if n := len(log.lines); n != 201 || log.lines[200] != "the program logs more than 200 lines, and the engine leaves out the rest" ||
		log.lines[0] != "the program logs (info): 0"+strings.Repeat("é", 1<<10-1) {
		t.Errorf("of 300 long lines the log has %d, the last %q", n, log.lines[n-1])
	}
}

// The engine reads 2 KiB of a program's words, whoever wrote the program.
func TestAProgramsWordsAreCut(t *testing.T) {
	log := &logged{TB: t}
	long := strings.Repeat("é", 2<<10)
	engine := moduletest.New(log, tracker, script(`{"log":"`+long+`"}`, `{"failed":"a`+long+`"}`), http.HandlerFunc(nobody))
	engine.Given = module.Values{"workspace": "acme", "key": "company-key"}
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
	_, err := engine.Tool("ada", "look", nil)
	if want := "the program logs (info): " + long[:2<<10]; len(log.lines) != 1 || log.lines[0] != want {
		t.Errorf("the log has %.80q, want %.80q", log.lines, want)
	}
	if want := "the program failed: a" + long[:2<<10-2]; err == nil || err.Error() != want {
		t.Errorf("it is told %.80v (%d bytes), want %.80s (%d)", err, len(fmt.Sprint(err)), want, len(want))
	}
}

// logged is a test whose log is looked at.
type logged struct {
	testing.TB
	lines []string
}

func (l *logged) Helper() {}
func (l *logged) Logf(format string, args ...any) {
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}
