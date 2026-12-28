package module_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// does is a tool that returns the text it is given back, or fails.
func does(f func(context.Context, *module.Run) (string, error)) module.Program {
	return tool(func(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) { return f(ctx, run) })
}

// A request reaches the engine as the vendor is to have it, less what Go or the engine
// writes by itself: a vendor's package that sets a user agent goes on working.
func TestARequestAsTheEngineReadsIt(t *testing.T) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(&url.URL{Scheme: "https", Host: "api.example.com"}, []*http.Cookie{{Name: "a", Value: "1"}, {Name: "b", Value: "2"}})
	for name, c := range map[string]struct {
		send func(ctx context.Context, run *module.Run) (*http.Response, error)
		want string
	}{
		"a look": {func(_ context.Context, run *module.Run) (*http.Response, error) {
			return run.HTTP("company").Get("https://api.example.com/v1/users?q=a%20b&q=c#top")
		}, `{"method":"GET","url":"https://api.example.com/v1/users?q=a%20b&q=c","as":"company"}`},
		"what it is signed for": {func(_ context.Context, run *module.Run) (*http.Response, error) {
			where := map[string]string{"project": "abc-0001"}
			client := run.HTTPFor("files", where)
			where["project"] = "abc-0002" // for the next one
			return client.Get("https://api.example.com/")
		}, `{"method":"GET","url":"https://api.example.com/","as":"files","where":{"project":"abc-0001"}}`},
		"one agent's own of two": {func(_ context.Context, run *module.Run) (*http.Response, error) {
			ada := run.For("ada")
			run.For("bob")
			return ada.HTTP("agent").Head("https://api.example.com/")
		}, `{"method":"HEAD","url":"https://api.example.com/","as":"agent","agent":"ada"}`},
		"a form": {func(_ context.Context, run *module.Run) (*http.Response, error) {
			return run.HTTP(module.Nobody).PostForm("https://api.example.com/", url.Values{"a": {"<b>"}, "c": {"é"}})
		}, `{"method":"POST","url":"https://api.example.com/","as":"nobody",` +
			`"headers":{"Content-Type":"application/x-www-form-urlencoded"},"body":["a=%3Cb%3E&c=%C3%A9"]}`},
		"text as it is": {func(ctx context.Context, run *module.Run) (*http.Response, error) {
			return run.HTTP("company").Do(request(ctx, "PATCH", "https://api.example.com/", strings.NewReader("{\"a\":\"<é>\"}\n")))
		}, `{"method":"PATCH","url":"https://api.example.com/","as":"company","body":["{\"a\":\"<é>\"}\n"]}`},
		"bytes that are no text": {func(ctx context.Context, run *module.Run) (*http.Response, error) {
			return run.HTTP("company").Do(request(ctx, "PUT", "https://api.example.com/", bytes.NewReader([]byte{0xff, 0, 1})))
		}, `{"method":"PUT","url":"https://api.example.com/","as":"company","body":[{"bytes":"/wAB"}]}`},
		"headers": {func(ctx context.Context, run *module.Run) (*http.Response, error) {
			req := request(ctx, "DELETE", "https://api.example.com/", http.NoBody)
			req.Header = http.Header{"Accept": {"a/b", "c/d"}, "X-Key": {"1"}, "User-Agent": {"sdk/1"}, "Accept-Encoding": {"gzip"},
				"Connection": {"close"}, "Content-Length": {"7"}, "Trailer": {"X"}, "Transfer-Encoding": {"chunked"}, "Host": {"b.example.com"}}
			client := run.HTTP("company")
			client.Jar = jar
			return client.Do(req)
		}, `{"method":"DELETE","url":"https://api.example.com/","as":"company","headers":{"Accept":"a/b, c/d","Cookie":"a=1; b=2","X-Key":"1"}}`},
		"cookies of its own": {func(ctx context.Context, run *module.Run) (*http.Response, error) {
			req := request(ctx, "GET", "https://api.example.com/", nil)
			req.Header["Cookie"] = []string{"a=1", "b=2"}
			return run.HTTP("company").Do(req)
		}, `{"method":"GET","url":"https://api.example.com/","as":"company","headers":{"Cookie":"a=1; b=2"}}`},
		"no method, as net/http has it": {func(_ context.Context, run *module.Run) (*http.Response, error) {
			return run.HTTP("company").Do(&http.Request{URL: &url.URL{Scheme: "https", Host: "api.example.com", Path: "/"}})
		}, `{"method":"GET","url":"https://api.example.com/","as":"company"}`},
		"values to keep": {func(ctx context.Context, run *module.Run) (*http.Response, error) {
			ctx, _ = module.Keep(ctx, "agent.token", "value")
			ctx, _ = module.Keep(ctx, "agent.token", "result.value")
			ctx, _ = module.Keep(ctx, "agent.token_id", "result.id")
			return run.HTTP("company").Do(request(ctx, "POST", "https://api.example.com/", nil))
		}, `{"method":"POST","url":"https://api.example.com/","as":"company","keeps":{"agent.token":"result.value","agent.token_id":"result.id"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			e := asks(t, does(func(ctx context.Context, run *module.Run) (string, error) {
				resp, err := c.send(ctx, run)
				if err != nil {
					return "", err
				}
				return resp.Status, nil
			}), asked)
			e.hears(`{"call":1,"send":` + c.want + `}`)
			e.says(`{"result":1,"status":204,"outcome":"yes"}`)
			e.ends(`{"answer":{"output":"204 No Content"}}`)
		})
	}
}

// What can't be asked for is said without the engine.
func TestARequestThatIsNotSent(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*http.Request)
		want   string
	}{
		"to another host than its address's": {func(r *http.Request) { r.Host = "b.example.com" }, "can't name another one (b.example.com)"},
		"longer than a line": {func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader(strings.Repeat("a", 5<<20))) },
			"this comes to 4194400 bytes, and the engine takes 4 MiB at once"},
		"with a body that breaks off": {func(r *http.Request) { r.Body = io.NopCloser(io.MultiReader(strings.NewReader("a"), broken{})) }, "broke off"},
	} {
		t.Run(name, func(t *testing.T) {
			asks(t, does(func(ctx context.Context, run *module.Run) (string, error) {
				req := request(ctx, "POST", "https://api.example.com/", nil)
				c.change(req)
				_, err := run.HTTP("company").Do(req)
				if err == nil || !strings.HasSuffix(err.Error(), c.want) {
					t.Errorf("it is told %v, want %q", err, c.want)
				}
				return "", nil
			}), asked).ends(`{"answer":{"output":""}}`)
		})
	}
}

type broken struct{}

func (broken) Read([]byte) (int, error) { return 0, errors.New("broke off") }

// What the vendor answered is an ordinary answer of net/http's, with what the definition
// makes of it beside it: also where a client has a timeout, which wraps the body.
func TestAnAnswerAsAProgramReadsIt(t *testing.T) {
	for name, c := range map[string]struct{ method, result, want string }{
		"text": {"GET", `"status":200,"outcome":"yes","headers":{"content-type":"application/json","x-page":"a, b"},"body":"{\"a\":\"é\"}"`,
			`200 OK yes 10 "{\"a\":\"é\"}" application/json "a, b"`},
		"bytes":           {"GET", `"status":200,"outcome":"yes","bytes":"/wAB"`, `200 OK yes 3 "\xff\x00\x01"  ""`},
		"an empty body":   {"GET", `"status":200,"outcome":"yes"`, `200 OK yes 0 ""  ""`},
		"a refusal":       {"POST", `"status":403,"outcome":"forbidden","body":"no"`, `403 Forbidden forbidden 2 "no"  ""`},
		"a redirect":      {"GET", `"status":302,"outcome":"wrong","headers":{"location":"https://b.example.com/"}`, `302 Found wrong 0 ""  ""`},
		"nobody's status": {"GET", `"status":799,"outcome":"wrong"`, `799 wrong 0 ""  ""`},
		"a head":          {"HEAD", `"status":200,"outcome":"yes","headers":{"content-length":"512"}`, `200 OK yes 512 ""  ""`},
	} {
		t.Run(name, func(t *testing.T) {
			e := asks(t, does(func(ctx context.Context, run *module.Run) (string, error) {
				client := run.HTTP("company")
				client.Timeout = time.Minute
				resp, err := client.Do(request(ctx, c.method, "https://api.example.com/a", nil))
				if err != nil {
					return "", err
				}
				body, err := io.ReadAll(resp.Body)
				if err := errors.Join(err, resp.Body.Close()); err != nil {
					return "", err
				}
				if resp.Request.URL.Path != "/a" {
					t.Errorf("it is an answer to %s", resp.Request.URL)
				}
				got := fmt.Sprintf("%s %s %d %q %s %q", resp.Status, module.OutcomeOf(resp), resp.ContentLength, body,
					resp.Header.Get("Content-Type"), resp.Header.Get("X-Page"))
				if got != c.want {
					t.Errorf("the answer is\n  %s\nwant\n  %s", got, c.want)
				}
				return "", nil
			}), asked)
			e.line()
			e.says(`{"result":1,` + c.result + `}`)
			e.ends(`{"answer":{"output":""}}`)
		})
	}
	if module.OutcomeOf(nil) != "" || module.OutcomeOf(&http.Response{}) != "" || module.OutcomeOf(&http.Response{Request: &http.Request{}}) != "" {
		t.Error("an answer of another client's has an outcome")
	}
}

// A PROGRAM CAN TELL WHAT TO DO ABOUT A REQUEST WITHOUT AN ANSWER: ask no more, ask
// again, or look first whether it was done.
func TestARequestWithoutAnAnswer(t *testing.T) {
	for result, want := range map[string]module.CallError{
		`"refused":"the question \"tool\" only looks"`:      {Said: `the question "tool" only looks`, Refused: true},
		`"failed":"api.example.com can't be reached"`:       {Said: "api.example.com can't be reached"},
		`"failed":"the connection broke off","unsure":true`: {Said: "the connection broke off", Unsure: true},
	} {
		e := asks(t, does(func(_ context.Context, run *module.Run) (string, error) {
			_, err := run.HTTP("company").PostForm("https://api.example.com/", nil)
			if got, ok := errors.AsType[*module.CallError](err); !ok || *got != want {
				t.Errorf("it is told %v, want %+v", err, want)
			}
			return "", err
		}), asked)
		e.line()
		e.says(`{"result":1,` + result + `}`)
		if got, want := e.line(), "Post \\\"https://api.example.com/\\\": "; !strings.HasPrefix(got, `{"failed":"`+want) {
			t.Errorf("the run ends with %s, want it to say %s", got, want)
		}
	}
}

// WHETHER A CREDENTIAL WAS KEPT IS THERE TO BE ASKED, also where a vendor's package has
// the answer to itself. A look made with the same context changes nothing about it.
func TestWhatIsKept(t *testing.T) {
	const both = "agent.token is not kept: "
	for name, c := range map[string]struct {
		results []string
		want    string
	}{
		"nothing was asked":  {nil, both + "no request was made with its context"},
		"kept":               {[]string{`"status":200,"outcome":"yes"`}, ""},
		"it could not be":    {[]string{`"status":200,"outcome":"yes","unkept":"the engine could not seal agent.token"`}, both + "the engine could not seal agent.token"},
		"the vendor said no": {[]string{`"status":403,"outcome":"forbidden"`}, both + `the vendor's answer is 403, which is "forbidden"`},
		"it was not sent":    {[]string{`"refused":"no such host"`}, both + "no such host"},
		"a look before it":   {[]string{`"status":200,"outcome":"yes","unkept":"there is nothing at id"`, `"status":200,"outcome":"yes"`}, ""},
		"a look after it":    {[]string{`"status":200,"outcome":"yes"`, `"status":200,"outcome":"yes","unkept":"there is nothing at id"`}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := asks(t, does(func(ctx context.Context, run *module.Run) (string, error) {
				ctx, token := module.Keep(ctx, "agent.token", "secret")
				ctx, id := module.Keep(ctx, "agent.id", "id")
				for range c.results {
					if resp, err := run.HTTP("company").Do(request(ctx, "POST", "https://api.example.com/", nil)); err == nil {
						_ = resp.Body.Close()
					}
				}
				said := func(err error) string {
					if err == nil {
						return ""
					}
					return err.Error()
				}
				if got := strings.ReplaceAll(said(id.Err()), "agent.id", "agent.token"); got != said(token.Err()) {
					t.Errorf("of two values one is told %q and the other %q", got, said(token.Err()))
				}
				return said(token.Err()), nil
			}), asked)
			for i, result := range c.results {
				e.line()
				e.says(fmt.Sprintf(`{"result":%d,%s}`, i+1, result))
			}
			if got, want := e.line(), fmt.Sprintf(`{"answer":{"output":%q}}`, c.want); got != want {
				t.Errorf("the program writes\n  %s\nwant\n  %s", got, want)
			}
		})
	}
}
