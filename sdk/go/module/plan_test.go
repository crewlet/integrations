package module_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

const apps = "https://api.shop.example.com/v1/apps"

// plans is a program that plans the calls of one tool, called t.
func plans(does module.Plan) module.Program {
	return module.Program{Plans: map[string]module.Plan{"t": does}}
}

// writes is a program that plans these requests.
func writes(all ...module.PlanWrite) module.Program {
	return plans(func(context.Context, *module.Run, module.PlanQuestion) (module.PlanAnswer, error) {
		return module.PlanAnswer{Class: module.ClassOperate, To: "tag it", Writes: all}, nil
	})
}

const planned = `{"do":"plan","tool":"t"}`

// A CALL REACHES THE HANDLER WHOLE, AND ITS PLAN THE ENGINE, with each request as one of the
// program's own is written. Nothing is sent meanwhile.
func TestAPlanAndItsRequests(t *testing.T) {
	p := plans(func(ctx context.Context, _ *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
		const want = `t {"version":"2.1"} ada Ada tracker-eu eu`
		if got := fmt.Sprint(q.Tool, " ", string(q.Args), " ", q.Agent.Handle, " ", q.Agent.Name, " ", q.Connection, " ", q.Company.Text("region")); got != want {
			t.Errorf("the handler is asked for %s, want %s", got, want)
		}
		release := request(ctx, "POST", apps+"?notify=true#top", strings.NewReader(`{"to":"<all> & more"}`))
		release.Header.Set("Content-Type", "application/json")
		icon := request(ctx, "PUT", apps+"/icon", strings.NewReader("a\xffb"))
		return module.PlanAnswer{
			Class: module.ClassPublic, To: "release version 2.1 of Acme Mail to everyone", Final: true,
			Account: module.PlanAccount{ID: "1234567890", Name: "Acme Mail"}, Target: "appStoreVersions/8a2f",
			Changes: []module.PlanChange{{
				About: "Version 2.1", To: "release it",
				Fields:  []module.PlanField{{Name: "state", Label: "State", Before: "Pending release", After: "On sale"}, {Name: "note"}},
				Text:    "Faster search",
				AtMost:  4000,
				Answers: module.PlanQuote{Excerpt: "It is slow", Rating: 2, Author: "Bo"},
			}, {About: "The icon"}},
			Notes: []string{"The key may not read the target."}, Judged: map[string]any{"build": "42"}, Each: true,
			Writes: []module.PlanWrite{
				{To: "release it", As: "key", Where: map[string]string{"team": "7"}, Request: release, Answer: map[string]string{"id": "data.id"}},
				{To: "change the icon", As: module.Nobody, Request: icon},
			},
		}, nil
	})
	asks(t, p, `{"do":"plan",`+base+`,"tool":"t","args":{"version":"2.1"},"agent":{"handle":"ada","name":"Ada","settings":{}}}`).ends(
		`{"answer":{"class":"public","to":"release version 2.1 of Acme Mail to everyone","final":true,` +
			`"account":{"id":"1234567890","name":"Acme Mail"},"target":"appStoreVersions/8a2f",` +
			`"changes":[{"about":"Version 2.1","to":"release it","fields":[{"name":"state","label":"State","before":"Pending release","after":"On sale"},` +
			`{"name":"note"}],"text":"Faster search","at_most":4000,"answers":{"excerpt":"It is slow","rating":2,"author":"Bo"}},{"about":"The icon"}],` +
			`"notes":["The key may not read the target."],"judged":{"build":"42"},"each":true,` +
			`"writes":[{"to":"release it","method":"POST","url":"` + apps + `?notify=true","as":"key","where":{"team":"7"},` +
			`"headers":{"Content-Type":"application/json"},"body":["{\"to\":\"<all> & more\"}"],"answer":{"id":"data.id"}},` +
			`{"to":"change the icon","method":"PUT","url":"` + apps + `/icon","as":"nobody","body":[{"bytes":"Yf9i"}]}]}}`)
}

// What a plan leaves out is not in its answer either, and a request without a body or a
// method is written as the program's own would be.
func TestTheLeastOfAPlan(t *testing.T) {
	at, err := url.Parse(apps)
	if err != nil {
		t.Fatal(err)
	}
	asks(t, writes(module.PlanWrite{As: "key", Request: &http.Request{URL: at}}), planned).ends(
		`{"answer":{"class":"operate","to":"tag it","writes":[{"method":"GET","url":"` + apps + `","as":"key"}]}}`)
}

// WHAT A CALL SPENDS LOSES NO DIGIT on its way, and stands there where it is nothing.
func TestThePlanOfACallThatSpends(t *testing.T) {
	for money, want := range map[module.Money]string{
		{Currency: "EUR", Adds: 5_000_000, Daily: 9_007_199_254_740_993, Serves: true}: `{"currency":"EUR","adds":"5000000","daily":"9007199254740993","serves":true,"state":""}`,
		{Currency: "JPY", Adds: -1, State: "PAUSED"}:                                   `{"currency":"JPY","adds":"-1","daily":"0","serves":false,"state":"PAUSED"}`,
	} {
		p := plans(func(context.Context, *module.Run, module.PlanQuestion) (module.PlanAnswer, error) {
			return module.PlanAnswer{Class: module.ClassSpend, To: "raise it", Account: module.PlanAccount{ID: "act_7"}, Money: &money}, nil
		})
		asks(t, p, planned).ends(`{"answer":{"class":"spend","to":"raise it","account":{"id":"act_7"},"money":` + want + `}}`)
	}
}

// NOTHING OF A PLAN STANDS BESIDE A REFUSAL, and a tool that is planned nowhere is an error.
func TestACallThatIsNotPlanned(t *testing.T) {
	half := module.PlanAnswer{Class: module.ClassPublic, To: "release it", Notes: []string{"a"}}
	fails := func(err error) module.Program {
		return plans(func(context.Context, *module.Run, module.PlanQuestion) (module.PlanAnswer, error) { return half, err })
	}
	none := func(context.Context, *module.Run, module.ToolQuestion) (any, error) { return "made", nil }
	for name, c := range map[string]struct {
		p    module.Program
		want string
	}{
		"there is nothing to do": {fails(fmt.Errorf("looking at it: %w", &module.Refused{Said: "It is on sale already."})),
			`{"answer":{"refused":{"said":"It is on sale already."}}}`},
		"it fails":             {fails(errors.New("no such app")), `{"failed":"no such app"}`},
		"nothing plans it":     {module.Program{}, `{"failed":"the program has no plan for the tool \"t\""}`},
		"it is made elsewhere": {tool(none), `{"failed":"the program has no plan for the tool \"t\""}`},
		"its plan is nil":      {plans(nil), `{"failed":"the program has no plan for the tool \"t\""}`},
	} {
		t.Run(name, func(t *testing.T) { asks(t, c.p, planned).ends(c.want) })
	}
}

// A REQUEST'S BODY IS THERE EVERY TIME: for one that stands in two writes, and for one that
// has been read before.
func TestARequestThatIsPlannedTwice(t *testing.T) {
	again := request(t.Context(), "POST", apps, strings.NewReader("again"))
	read := request(t.Context(), "POST", apps, strings.NewReader("read"))
	if _, err := io.ReadAll(read.Body); err != nil {
		t.Fatal(err)
	}
	once := request(t.Context(), "POST", apps, io.MultiReader(strings.NewReader("on"), strings.NewReader("ce")))
	const write = `{"method":"POST","url":"` + apps + `","as":"key","body":["%s"]}`
	asks(t, writes(module.PlanWrite{As: "key", Request: again}, module.PlanWrite{As: "key", Request: again},
		module.PlanWrite{As: "key", Request: read}, module.PlanWrite{As: "key", Request: once}), planned).ends(
		`{"answer":{"class":"operate","to":"tag it","writes":[` + strings.Join([]string{
			fmt.Sprintf(write, "again"), fmt.Sprintf(write, "again"), fmt.Sprintf(write, "read"), fmt.Sprintf(write, "once"),
		}, ",") + `]}}`)
}

// What a request of the program's own can do and one of a plan can't is said, and not lost.
func TestARequestThatIsNoPlans(t *testing.T) {
	post := func(change func(*http.Request)) *http.Request {
		req := request(t.Context(), "POST", apps, strings.NewReader("a"))
		change(req)
		return req
	}
	for name, c := range map[string]struct {
		req  *http.Request
		want string
	}{
		"there is none":     {nil, "it has no Request, or one without an address"},
		"it has no address": {&http.Request{Method: "POST"}, "it has no Request, or one without an address"},
		"it keeps something": {func() *http.Request {
			ctx, _ := module.Keep(t.Context(), "company.org", "id")
			return request(ctx, "POST", apps, nil)
		}(), "its Request is to keep what the answer brings, and the engine keeps nothing for a plan"},
		"it holds a secret": {request(t.Context(), "POST", apps, strings.NewReader("a"+module.Secret("company.hook_secret"))),
			"its Request holds a Secret, and the engine writes none into a plan"},
		"it has a file in its address": {request(t.Context(), "POST", apps+"?a="+module.FileBytes("args.picture"), nil),
			"a FileBytes stands in the body of a request alone, and this one has it in its address or in a header"},
		"it goes to another host than its address's": {post(func(r *http.Request) { r.Host = "b.example.com" }),
			"a request goes to the host of its address, and can't name another one (b.example.com)"},
		"its body breaks off":       {post(func(r *http.Request) { r.Body, r.GetBody = io.NopCloser(broken{}), nil }), "broke off"},
		"its body is there no more": {post(func(r *http.Request) { r.GetBody = func() (io.ReadCloser, error) { return nil, errors.New("closed") } }), "closed"},
	} {
		t.Run(name, func(t *testing.T) {
			fine := module.PlanWrite{As: "key", Request: post(func(*http.Request) {})}
			asks(t, writes(fine, module.PlanWrite{As: "key", Request: c.req}), planned).ends(`{"failed":"write 2 of the plan: ` + c.want + `"}`)
		})
	}
}
