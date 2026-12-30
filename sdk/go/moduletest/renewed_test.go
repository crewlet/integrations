package moduletest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	depot = "testdata/depot.yaml"

	// list is a program asking for the shelves, signed with what the engine renews.
	list = `"send":{"method":"GET","url":"https://depot.example.com/v1/shelves","as":"company"}`

	// listed is what it reads of them.
	listed = `{"result":1,"status":200,"headers":{"content-type":"application/json"},"outcome":"yes","body":"{\"shelves\":3,\"by\":\"[withheld]\"}"}`
)

// issuer is the depot at the other end. A refresh token works once there, and brings the next
// one and a token for an hour, which ends the token before it.
type issuer struct {
	rotates http.HandlerFunc                    // who asks for a token is answered by it in place of the depot
	takes   func(r *http.Request) time.Duration // before it answers anybody

	mu    sync.Mutex
	good  []string // the refresh tokens that work
	asked []string // those it was asked with
	lists []string // what each other request was signed with
	token string
}

func (s *issuer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.takes != nil {
		time.Sleep(s.takes(r))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path != "/oauth/rotate" {
		by := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		s.lists = append(s.lists, by)
		if by != s.token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprintf(w, `{"shelves":3,"by":%q}`, by)
		return
	}
	refresh := r.PostFormValue("refresh_token")
	s.asked = append(s.asked, refresh)
	at := slices.Index(s.good, refresh)
	switch {
	case s.rotates != nil:
		s.rotates(w, r)
	case at < 0:
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintf(w, `{"error":"%s was used already"}`, refresh)
	default:
		s.token, s.good[at] = fmt.Sprintf("access-%03d", len(s.asked)), fmt.Sprintf("refresh-%03d", len(s.asked))
		fmt.Fprintf(w, `{"token":%q,"refresh_token":%q,"ends":%q}`, s.token, s.good[at], time.Now().Add(time.Hour).Format(time.RFC3339))
	}
}

// saw holds what the depot saw so far: the refresh tokens, and what the other requests were
// signed with.
func (s *issuer) saw(t *testing.T, asked, lists string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if got := strings.Join(s.asked, " "); got != asked {
		t.Errorf("a token is asked for with %q, want %q", got, asked)
	}
	if got := strings.Join(s.lists, " "); got != lists {
		t.Errorf("the other requests are signed with %q, want %q", got, lists)
	}
}

// atDepot is the engine for the depot's module in file, where a person has pasted pasted-1.
func atDepot(t testing.TB, file string, p moduletest.Program, vendor http.Handler) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, file, p, vendor)
	engine.Given = module.Values{"url": "https://depot.example.com", "client": "cs-12345", "refresh_token": "pasted-1"}
	engine.Agents["ada"] = &moduletest.Agent{Access: module.Access{Level: "manage"}}
	return engine
}

// atWork is a program for the depot that does this for its one tool and plans this for the
// other.
func atWork(shelves module.Tool, move module.Plan) module.Program {
	return module.Program{
		Company: func(context.Context, *module.Run, module.CompanyQuestion) (module.CompanyAnswer, error) {
			return module.CompanyAnswer{}, nil
		},
		Tools: map[string]module.Tool{"shelves": shelves}, Plans: map[string]module.Plan{"move": move},
	}
}

// uses has ada use the tool, whose program reads this for each of its requests.
func uses(t *testing.T, engine *moduletest.Engine, got *[]string, want ...string) {
	t.Helper()
	if _, err := engine.Tool("ada", "shelves", nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*got, want) {
		t.Errorf("the program reads\n%s\nwant\n%s", strings.Join(*got, "\n"), strings.Join(want, "\n"))
	}
}

// WHAT WORKS ONCE IS USED ONCE. The test's vendor is asked for what signs a request, what comes
// signs every request until shortly before its end, and then the next is asked for with what
// came beside it.
func TestWhatWorksOnceIsUsedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, got := &issuer{good: []string{"pasted-1"}}, []string(nil)
		engine := atDepot(t, depot, asks(&got, list, list), s)
		second := strings.Replace(listed, `"result":1`, `"result":2`, 1)
		uses(t, engine, &got, listed, second)
		time.Sleep(57 * time.Minute)
		uses(t, engine, &got, listed, second)
		s.saw(t, "pasted-1", "access-001 access-001 access-001 access-001")
		time.Sleep(2 * time.Minute)
		uses(t, engine, &got, listed, second)
		s.saw(t, "pasted-1 refresh-001", "access-001 access-001 access-001 access-001 access-002 access-002")
	})
}

// WHAT ONE CONNECTION RENEWS IT RENEWS FOR EACH THAT RESTS ON IT: a product that asked for a
// token of its own would end the one that the others sign with.
func TestAProductUsesWhatItsBaseRenews(t *testing.T) {
	file, err := os.ReadFile(depot)
	if err != nil {
		t.Fatal(err)
	}
	at := t.TempDir()
	whole := strings.Replace(string(file), "category: work\n", "category: work\nproducts: [depot_yard]\n", 1)
	const yard = `title: Acme Yard
summary: Parts outside.
category: work
hosts: ["{base.url}"]
auth: {company: {headers: {Authorization: "Bearer {base.access}"}}}
tools: {shelves: {about: List the shelves., by: program, writes: false}}
`
	err = errors.Join(os.WriteFile(at+"/module.yaml", []byte(whole), 0o600), os.Mkdir(at+"/products", 0o700),
		os.WriteFile(at+"/products/depot_yard.yaml", []byte(yard), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		s, got := &issuer{good: []string{"pasted-1"}}, []string(nil)
		engine := atDepot(t, at+"/module.yaml", asks(&got, list), s)
		product := engine.Product("depot_yard")
		product.Agents["ada"] = &moduletest.Agent{}
		uses(t, product, &got, listed)
		uses(t, engine, &got, listed)
		s.saw(t, "pasted-1", "access-001 access-001")

		time.Sleep(59 * time.Minute)
		uses(t, product, &got, listed)
		uses(t, engine, &got, listed)
		s.saw(t, "pasted-1 refresh-001", "access-001 access-001 access-002 access-002")

		time.Sleep(time.Minute)
		s.token = "none" // the depot ended it
		uses(t, product, &got, listed)
		s.saw(t, "pasted-1 refresh-001 refresh-002", "access-001 access-001 access-002 access-002 access-002 access-003")

		s.good, engine.Given["refresh_token"] = nil, "pasted-2"
		uses(t, product, &got, `{"result":1,"status":401,"headers":{"content-type":"application/json"},"outcome":"refused","body":"{\"error\":\"[withheld] was used already\"}"}`)
	})
}

// REQUESTS THAT GO OUT TOGETHER SHARE ONE, since two would take each other's away.
func TestOneRequestFetchesForAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &issuer{good: []string{"pasted-1"}, takes: func(*http.Request) time.Duration { return time.Second }}
		if _, err := atDepot(t, depot, together(t, "", "", ""), s).Tool("ada", "shelves", nil); err != nil {
			t.Fatal(err)
		}
		s.saw(t, "pasted-1", "access-001 access-001 access-001")
	})
}

// ONE THAT WAS REFUSED WHILE ANOTHER CAME IN ITS PLACE goes out with that, and brings no third.
func TestWhatCameMeanwhileIsUsed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &issuer{good: []string{"pasted-1"}}
		engine := atDepot(t, depot, together(t, "", "?slow"), s)
		if _, err := engine.Company(false); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		s.token = "none"
		s.takes = func(r *http.Request) time.Duration {
			if r.URL.RawQuery != "" {
				return 5 * time.Second
			}
			return time.Second
		}
		if _, err := engine.Tool("ada", "shelves", nil); err != nil {
			t.Fatal(err)
		}
		s.saw(t, "pasted-1 refresh-001", "access-001 access-002 access-001 access-002")
	})
}

// together is a program that asks for the shelves once for each of these queries, all at a time,
// and has each answered.
func together(t *testing.T, queries ...string) module.Program {
	return atWork(func(_ context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
		var all sync.WaitGroup
		for _, query := range queries {
			all.Go(func() {
				resp, err := run.HTTP("company").Get("https://depot.example.com/v1/shelves" + query)
				if err != nil {
					t.Error(err)
					return
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					t.Errorf("the depot answers %d", resp.StatusCode)
				}
			})
		}
		all.Wait()
		return "", nil
	}, func(context.Context, *module.Run, module.PlanQuestion) (module.PlanAnswer, error) {
		return release(), nil
	})
}

// WHAT A PERSON PASTES ANEW BEGINS ANEW. Another change to what a token is asked for with has
// one fetched with the next, since what was pasted is used up.
func TestWhatIsPastedAnewBeginsAnew(t *testing.T) {
	s, got := &issuer{good: []string{"pasted-1", "pasted-2"}}, []string(nil)
	engine := atDepot(t, depot, asks(&got, list), s)
	uses(t, engine, &got, listed)
	engine.Given["client"] = "cs-54321"
	uses(t, engine, &got, listed)
	s.saw(t, "pasted-1 refresh-001", "access-001 access-002")
	engine.Given["refresh_token"] = "pasted-2"
	uses(t, engine, &got, listed)
	engine.Given["region"] = "north" // which no token is asked for with
	uses(t, engine, &got, listed)
	s.saw(t, "pasted-1 refresh-001 pasted-2", "access-001 access-002 access-003 access-003")
}

// A SECOND USE OF WHAT WAS USED UP IS THE TEST'S ERROR, whatever its vendor would say to it.
func TestWhatWasUsedUpIsNotUsedAgain(t *testing.T) {
	const again = "what stands in {company.refresh_token} was used up already, and works once"
	s, got, log := &issuer{good: []string{"pasted-1", "pasted-2"}}, []string(nil), &faults{TB: t}
	engine := atDepot(log, depot, asks(&got, list), s)
	uses(t, engine, &got, listed)
	engine.Given["refresh_token"] = "pasted-2"
	uses(t, engine, &got, listed)
	if len(log.said) > 0 {
		t.Errorf("before that the test hears %q", log.said)
	}
	engine.Given["refresh_token"] = "pasted-1"
	uses(t, engine, &got, `{"result":1,"refused":"`+again+`"}`)
	if !slices.Equal(log.said, []string{again}) {
		t.Errorf("the test hears %q", log.said)
	}
	s.saw(t, "pasted-1 pasted-2", "access-001 access-002")

	// Where the vendor gives the same out again, it works for good.
	s.rotates = func(w http.ResponseWriter, r *http.Request) {
		s.token = "access-for-" + r.PostFormValue("refresh_token")
		fmt.Fprintf(w, `{"token":%q,"refresh_token":%q}`, s.token, r.PostFormValue("refresh_token"))
	}
	log.said = nil
	for _, pasted := range []string{"pasted-3", "pasted-4", "pasted-3"} {
		engine.Given["refresh_token"] = pasted
		uses(t, engine, &got, listed)
	}
	if len(log.said) > 0 {
		t.Errorf("with one that works for good the test hears %q", log.said)
	}
}

// faults is a test whose errors are looked at.
type faults struct {
	testing.TB
	said []string
}

func (f *faults) Helper()             {}
func (f *faults) Logf(string, ...any) {}
func (f *faults) Errorf(format string, args ...any) {
	f.said = append(f.said, fmt.Sprintf(format, args...))
}

// ONE THE VENDOR DOES NOT TAKE ANY MORE IS RENEWED, and the request goes out once more. One that
// has only come goes out once more as it is: it was refused for a reason that another would not
// change.
func TestARefusedValueIsRenewed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const refused = `{"result":1,"status":401,"headers":{"content-type":"application/json"},"outcome":"refused"}`
		s, got := &issuer{good: []string{"pasted-1"}}, []string(nil)
		engine := atDepot(t, depot, asks(&got, list), s)
		uses(t, engine, &got, listed)
		s.token = "none"
		uses(t, engine, &got, refused)
		s.saw(t, "pasted-1", "access-001 access-001 access-001")
		time.Sleep(30 * time.Second)
		uses(t, engine, &got, listed)
		s.saw(t, "pasted-1 refresh-001", "access-001 access-001 access-001 access-001 access-002")

		// Once is all, whatever the vendor says to the next.
		s.rotates = func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"token":"access-of-nobody","refresh_token":"refresh-of-nobody","ends":"30"}`)
		}
		time.Sleep(time.Hour)
		s.lists = nil
		uses(t, engine, &got, refused)
		s.saw(t, "pasted-1 refresh-001 refresh-002", "access-of-nobody access-of-nobody")
	})
}

// WHERE NOTHING IS FETCHED THE REQUEST IS NOT SENT. The program reads a vendor's clear no as one
// to its own request, with the vendor's words, and is told of anything else.
func TestWhatIsNotFetched(t *testing.T) {
	const notFetched = "{company.access} is not fetched: "
	says := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			fmt.Fprint(w, body)
		}
	}
	for name, c := range map[string]struct {
		rotates    http.HandlerFunc
		reads, why string
	}{
		"a refresh token that is no good": {
			reads: `{"result":1,"status":401,"headers":{"content-type":"application/json"},"outcome":"refused","body":"{\"error\":\"[withheld] was used already\"}"}`,
			why:   notFetched + "the vendor answered 401 (refused): [withheld] was used already",
		},
		"an app that may not": {
			rotates: says(403, `{"error":"this app is suspended"}`),
			reads:   `{"result":1,"status":401,"headers":{"content-type":"application/json"},"outcome":"refused","body":"{\"error\":\"this app is suspended\"}"}`,
			why:     notFetched + "the vendor answered 403 (forbidden): this app is suspended",
		},
		"an app that is gone": {
			rotates: says(400, `{"error":"no_such_client"}`),
			reads:   `{"result":1,"status":401,"headers":{"content-type":"application/json"},"outcome":"refused","body":"{\"error\":\"no_such_client\"}"}`,
			why:     notFetched + "the vendor answered 400 (gone): no_such_client",
		},
		"a vendor that is down": {
			rotates: says(503, `{"error":"later"}`),
			reads:   `{"result":1,"failed":"` + notFetched + `the vendor answered 503 (down): later"}`,
			why:     notFetched + "the vendor answered 503 (down): later",
		},
		"one that breaks off": {
			rotates: func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
			reads:   `{"result":1,"failed":"` + notFetched + `the vendor broke off before its answer"}`,
			why:     notFetched + "the vendor broke off before its answer",
		},
		"no token": {
			rotates: says(200, `{"refresh_token":"refresh-001"}`),
			reads:   `{"result":1,"failed":"` + notFetched + `the answer has nothing at token"}`,
			why:     notFetched + "the answer has nothing at token",
		},
		"no next one": {
			rotates: says(200, `{"token":"access-001"}`),
			reads:   `{"result":1,"failed":"` + notFetched + `the answer has nothing at refresh_token, where the next {company.refresh_token} should be"}`,
			why:     notFetched + "the answer has nothing at refresh_token, where the next {company.refresh_token} should be",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, got := &issuer{rotates: c.rotates}, []string(nil)
			engine := atDepot(t, depot, asks(&got, list), s)
			uses(t, engine, &got, c.reads)
			if _, err := engine.Company(false); err == nil || err.Error() != c.why {
				t.Errorf("the pass after a save says\n%v\nwant\n%s", err, c.why)
			}
			s.saw(t, "pasted-1 pasted-1", "")
		})
	}
}

// NO TEST OF THE FORM USES IT UP, so there is none. The pass after the save tries what a person
// pasted, whatever the program's own check asks.
func TestOnlyWhatIsSavedIsUsedUp(t *testing.T) {
	s, got := &issuer{good: []string{"pasted-1"}}, []string(nil)
	engine := atDepot(t, depot, asks(&got), s)
	const none = "the engine does not ask this: the form has no test, which would use up what works once"
	if _, err := engine.Company(true); err == nil || err.Error() != none {
		t.Errorf("a test of the form says %v, want %s", err, none)
	}
	s.saw(t, "", "")
	for range 2 {
		if _, err := engine.Company(false); err != nil {
			t.Error(err)
		}
	}
	s.saw(t, "pasted-1", "")

	delete(engine.Given, "refresh_token")
	const unanswered = "the engine asks nothing yet: refresh_token has no answer"
	if _, err := engine.Company(false); err == nil || err.Error() != unanswered {
		t.Errorf("with nothing pasted it says %v, want %s", err, unanswered)
	}
	engine = atDepot(t, definedFrom(t, depot, "hint: Shown once.", "optional: true"), asks(&got, list), s)
	delete(engine.Given, "refresh_token")
	uses(t, engine, &got, `{"result":1,"refused":"{company.refresh_token} has no value yet, and nothing is fetched without it"}`)
}

// WHAT A TEST GIVES IS USED AS IT IS, as for any value that a request of the definition's
// brings.
func TestAGivenValueIsNotFetched(t *testing.T) {
	s, got := &issuer{token: "a-token-of-the-tests"}, []string(nil)
	engine := atDepot(t, depot, asks(&got, list), s)
	engine.Given["access"] = "a-token-of-the-tests"
	uses(t, engine, &got, listed)
	if _, err := engine.Company(false); err != nil {
		t.Error(err)
	}
	s.saw(t, "", "a-token-of-the-tests a-token-of-the-tests")
}

// A PLAN THAT NOBODY ALLOWED USES NOTHING UP. What signs its request is fetched as the request
// goes out.
func TestAPlanUsesNothingUp(t *testing.T) {
	s := &issuer{good: []string{"pasted-1"}}
	tool := func(context.Context, *module.Run, module.ToolQuestion) (any, error) { return "done", nil }
	engine := atDepot(t, depot, atWork(tool, func(ctx context.Context, _ *module.Run, _ module.PlanQuestion) (module.PlanAnswer, error) {
		plan := release()
		req, err := http.NewRequestWithContext(ctx, "POST", "https://depot.example.com/v1/moves", strings.NewReader(`{}`))
		plan.Writes = []module.PlanWrite{{As: "company", Request: req}}
		return plan, err
	}), s)
	part := map[string]any{"part": "p-1"}
	if _, err := engine.Plan("ada", "move", part); err != nil {
		t.Fatal(err)
	}
	s.saw(t, "", "")
	told, err := engine.Allow("ada", "move", part)
	if err != nil || told[0].Outcome != moduletest.Made {
		t.Errorf("it is told %+v, %v", told, err)
	}
	s.saw(t, "pasted-1", "access-001")
}

// THE VENDOR HAS THE REQUEST THAT THE DEFINITION WRITES, signed as it says, and the value is
// read as it says.
func TestTheRequestIsTheDefinitions(t *testing.T) {
	const form = `        form: {refresh_token: "{company.refresh_token}"}`
	const heads = "Accept: application/json Content-Type: "
	for name, c := range map[string]struct{ old, now, want string }{
		"a form": {want: "POST https://depot.example.com/oauth/rotate " + heads + "application/x-www-form-urlencoded X-Client: cs-12345 refresh_token=pasted-1"},
		"a form that its auth adds to": {`client: {headers: {X-Client: "{company.client}"}}`, `client: {form: {secret: "{company.client}"}}`,
			"POST https://depot.example.com/oauth/rotate " + heads + "application/x-www-form-urlencoded refresh_token=pasted-1&secret=cs-12345"},
		"JSON": {form, `        json: {with: {token: "{company.refresh_token}", kind: refresh}, of: ["{company.region}", "all of {company.url}"], branches: "{company.branches}", region: "{company.region}", days: 30, keep: true}`,
			"POST https://depot.example.com/oauth/rotate " + heads + `application/json X-Client: cs-12345 ` +
				`{"branches":["north","south"],"days":30,"keep":true,"of":["all of https://depot.example.com"],"with":{"kind":"refresh","token":"pasted-1"}}`},
		"a text": {form, `        text: "rotate {company.refresh_token}"`,
			"POST https://depot.example.com/oauth/rotate " + heads + "text/plain; charset=utf-8 X-Client: cs-12345 rotate pasted-1"},
		"headers and a query": {form, `        headers: {X-Refresh: "{company.refresh_token}", X-Region: "{company.region}", Accept: "text/csv"}` + "\n" +
			`        query: {branch: "{company.branches}", region: "{company.region}", days: "30"}`,
			"POST https://depot.example.com/oauth/rotate?branch=north&branch=south&days=30 Accept: text/csv X-Client: cs-12345 X-Refresh: pasted-1"},
		"nobody's": {"        as: client\n", "        as: nobody\n",
			"POST https://depot.example.com/oauth/rotate " + heads + "application/x-www-form-urlencoded refresh_token=pasted-1"},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			var sent string
			engine := atDepot(t, definedFrom(t, depot, c.old, c.now), asks(&got, list), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/oauth/rotate" {
					fmt.Fprintf(w, "%t", r.Header.Get("Authorization") == "Bearer access-001")
					return
				}
				if asker := r.UserAgent(); asker != "crewlet-engine" {
					t.Errorf("the asker is %q", asker)
				}
				r.Header.Del("User-Agent")
				body, _ := io.ReadAll(r.Body)
				sent = r.Method + " " + r.URL.String()
				for _, name := range slices.Sorted(maps.Keys(r.Header)) {
					sent += " " + name + ": " + r.Header.Get(name)
				}
				if len(body) > 0 {
					sent += " " + string(body)
				}
				fmt.Fprint(w, `{"token":"access-001","refresh_token":"refresh-001"}`)
			}))
			engine.Given["branches"] = []string{"north", "south"}
			uses(t, engine, &got, `{"result":1,"status":200,"headers":{"content-type":"text/plain; charset=utf-8"},"outcome":"yes","body":"true"}`)
			if sent != c.want {
				t.Errorf("the vendor is sent\n%s\nwant\n%s", sent, c.want)
			}
		})
	}
}

// ONE THAT IS SEVERAL VALUES is fetched and kept as one.
func TestAFetchedValueInParts(t *testing.T) {
	file := definedFrom(t, depot, "        value: token\n", "        parts: {id: key.id, secret: key.secret}\n")
	file = definedFrom(t, file, "Bearer {company.access}", "{company.access.id}:{company.access.secret}")
	var got []string
	engine := atDepot(t, file, asks(&got, list), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/rotate" {
			fmt.Fprint(w, `{"key":{"id":"key-0001","secret":"its-secret"},"refresh_token":"refresh-001"}`)
			return
		}
		fmt.Fprintf(w, "%t", r.Header.Get("Authorization") == "key-0001:its-secret")
	}))
	uses(t, engine, &got, `{"result":1,"status":200,"headers":{"content-type":"text/plain; charset=utf-8"},"outcome":"yes","body":"true"}`)
}

// A VALUE'S END IS READ AS THE ENGINE READS IT, and another is fetched two minutes before, or
// after three quarters of a life that is shorter than eight.
func TestWhenAnotherIsFetched(t *testing.T) {
	const hour = time.Hour - 2*time.Minute
	for name, c := range map[string]struct {
		ends  func(now time.Time) any
		lasts string // of the definition's
		after time.Duration
	}{
		"in so many seconds":           {ends: func(time.Time) any { return 3600 }, after: hour},
		"in so many, as a text":        {ends: func(time.Time) any { return "3600" }, after: hour},
		"at a second since 1970":       {ends: func(now time.Time) any { return now.Add(time.Hour).Unix() }, after: hour},
		"at a thousandth of one":       {ends: func(now time.Time) any { return now.Add(time.Hour).UnixMilli() }, after: hour},
		"at a date and time":           {ends: func(now time.Time) any { return now.Add(time.Hour).UTC().Format("2006-01-02 15:04:05 UTC") }, after: hour},
		"soon":                         {ends: func(time.Time) any { return 60 }, after: 45 * time.Second},
		"by the definition":            {lasts: "20m", after: 18 * time.Minute},
		"by the answer first":          {ends: func(time.Time) any { return 3600 }, lasts: "20m", after: hour},
		"by neither":                   {after: 45 * time.Second},
		"by words that name no moment": {ends: func(time.Time) any { return "soon" }, after: 45 * time.Second},
		"at a moment that is over":     {ends: func(now time.Time) any { return now.Add(-time.Hour).Unix() }, after: 45 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(3 * 365 * 24 * time.Hour) // a bubble begins in 2000, a moment of which is no moment since 1970
				old, now := "", ""
				if c.lasts != "" {
					old, now = "        expires: ends\n", "        expires: ends\n        lasts: "+c.lasts+"\n"
				}
				s, got := &issuer{}, []string(nil)
				s.rotates = func(w http.ResponseWriter, _ *http.Request) {
					s.token = fmt.Sprintf("access-%03d", len(s.asked))
					answer := map[string]any{"token": s.token, "refresh_token": fmt.Sprintf("refresh-%03d", len(s.asked))}
					if c.ends != nil {
						answer["ends"] = c.ends(time.Now())
					}
					_ = json.NewEncoder(w).Encode(answer)
				}
				engine := atDepot(t, definedFrom(t, depot, old, now), asks(&got, list), s)
				uses(t, engine, &got, listed)
				time.Sleep(c.after - time.Second)
				uses(t, engine, &got, listed)
				s.saw(t, "pasted-1", "access-001 access-001")
				time.Sleep(time.Second)
				uses(t, engine, &got, listed)
				s.saw(t, "pasted-1 refresh-001", "access-001 access-001 access-002")
			})
		})
	}
}

// WHAT HAS ONLY COME GOES OUT, however soon it ends.
func TestWhatEndsAtOnceIsUsedOnce(t *testing.T) {
	s, got := &issuer{}, []string(nil)
	s.rotates = func(w http.ResponseWriter, _ *http.Request) {
		if len(s.asked) > 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		s.token = fmt.Sprintf("access-%03d", len(s.asked))
		fmt.Fprintf(w, `{"token":%q,"refresh_token":"refresh-%03d","ends":0.000000001}`, s.token, len(s.asked))
	}
	uses(t, atDepot(t, depot, asks(&got, list, list), s), &got, listed, strings.Replace(listed, `"result":1`, `"result":2`, 1))
	s.saw(t, "pasted-1 refresh-001", "access-001 access-002")
}

// A DEFINITION THAT NOBODY CAN PLAY IS SAID, and hangs nothing.
func TestADefinitionOfWhatWorksOnce(t *testing.T) {
	for name, c := range map[string]struct{ old, now, want string }{
		"two at once":    {"next: {refresh_token: refresh_token}", "next: {refresh_token: a, client: b}", "line 25: next names one setting, which the request uses up"},
		"none at all":    {"next: {refresh_token: refresh_token}", "next: {}", "line 25: next names one setting, which the request uses up"},
		"another word":   {"        value: token\n", "        values: token\n", `line 28: "values" is nothing of a request that fetches a value`},
		"no path":        {"expires: ends", "expires: header.", `line 29: "header." is no path: it names no header`},
		"no such length": {"expires: ends", "lasts: soon", "yaml: unmarshal errors:\n  line 29: cannot unmarshal !!str `soon` into time.Duration"},
	} {
		t.Run(name, func(t *testing.T) {
			at := definedFrom(t, depot, c.old, c.now)
			failed := make(chan string, 1)
			go func() {
				defer close(failed)
				moduletest.New(&fatal{TB: t, said: failed}, at, asks(nil), nil)
			}()
			if said := strings.TrimPrefix(<-failed, at+": "); said != c.want {
				t.Errorf("it says\n%s\nwant\n%s", said, c.want)
			}
		})
	}

	// Without `as` it goes out as the company, which signs with what is to be fetched.
	var got []string
	engine := atDepot(t, definedFrom(t, depot, "        as: client\n", ""), asks(&got, list), http.HandlerFunc(nobody))
	uses(t, engine, &got, `{"result":1,"failed":"{company.access} is not fetched: {company.access} is fetched with itself"}`)
}

// ONE THAT IS FETCHED WITH ANOTHER has that fetched first, and stays as the other is renewed.
func TestAValueThatIsFetchedWithAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		file := definedFrom(t, depot, "    access:\n", `    app:
      secret: true
      issued: {post: "{company.url}/oauth/app", as: client, form: {of: "{company.app_token}"}, value: token, lasts: 20m, next: {app_token: next}}
    access:
`)
		file = definedFrom(t, file, "        as: client\n        form", "        as: app\n        form")
		file = definedFrom(t, file, "auth:\n", "auth:\n  app: {headers: {X-App: \"{company.app}\"}}\n")
		file = definedFrom(t, file, "    region:", "    app_token: {kind: secret, label: App token}\n    region:")
		var got, asked []string
		engine := atDepot(t, file, asks(&got, list), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch body, _ := io.ReadAll(r.Body); r.URL.Path {
			case "/oauth/app":
				form, _ := url.ParseQuery(string(body))
				asked = append(asked, form.Get("of"))
				fmt.Fprintf(w, `{"token":"app-%03d","next":"next-%03d"}`, len(asked), len(asked))
			case "/oauth/rotate":
				asked = append(asked, "rotate as "+r.Header.Get("X-App"))
				fmt.Fprint(w, `{"token":"access-001","refresh_token":"refresh-001","ends":3600}`)
			default:
				fmt.Fprint(w, "ok")
			}
		}))
		engine.Given["app_token"] = "app-pasted"
		const ok = `{"result":1,"status":200,"headers":{"content-type":"text/plain; charset=utf-8"},"outcome":"yes","body":"ok"}`
		uses(t, engine, &got, ok)
		time.Sleep(30 * time.Minute)
		uses(t, engine, &got, ok)
		if want := []string{"app-pasted", "rotate as app-001"}; !slices.Equal(asked, want) {
			t.Errorf("while it lasts the vendor is asked for %q, want %q", asked, want)
		}
		time.Sleep(time.Hour)
		uses(t, engine, &got, ok)
		if want := []string{"app-pasted", "rotate as app-001", "next-001", "rotate as app-003"}; !slices.Equal(asked, want) {
			t.Errorf("after its end the vendor is asked for %q, want %q", asked, want)
		}
	})
}
