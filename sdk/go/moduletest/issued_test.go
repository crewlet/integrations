package moduletest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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

const cloudFile = "testdata/cloud.yaml"

// cloud is the one at the other end. It gives a token to whoever asks as its definition says,
// each by whose it is and a number: provisioner-001.
type cloud struct {
	says map[string]http.HandlerFunc // what is asked for, and who answers that in its place

	mu    sync.Mutex
	asked []string // what it was asked for, and what that was signed with
	dead  []string // the tokens that it takes no more
	nth   map[string]int
}

func (c *cloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	by := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if by == "" && r.PostFormValue("subject_token") != "" {
		by = "the key at " + r.PostFormValue("audience")
	}
	what := strings.TrimSuffix(r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], ":token")
	if r.URL.Host == "sts.cloud.example.com" {
		what = "federated"
	}
	c.asked = append(c.asked, what+" as "+by)
	w.Header().Set("Content-Type", "application/json")
	switch says := c.says[what]; {
	case says != nil:
		says(w, r)
	case by == "", slices.Contains(c.dead, by):
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"no such token"}}`)
	case what == "machines":
		fmt.Fprintf(w, `{"machines":3,"by":%q}`, by)
	default:
		if c.nth == nil {
			c.nth = map[string]int{}
		}
		c.nth[what]++
		token := fmt.Sprintf("%s-%03d", what, c.nth[what])
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": token, "token": token, "ends": time.Now().Add(time.Hour)})
	}
}

// saw holds what the cloud was asked for since the last time.
func (c *cloud) saw(t *testing.T, want ...string) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !slices.Equal(c.asked, want) {
		t.Errorf("the cloud is asked for\n%s\nwant\n%s", strings.Join(c.asked, "\n"), strings.Join(want, "\n"))
	}
	c.asked = nil
}

// answers is somebody who says this.
func answers(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}
}

// machines asks for the cloud's machines, and is what the program has of that.
func machines(ctx context.Context, run *module.Run, as string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.cloud.example.com/v1/machines", nil)
	if err != nil {
		return err.Error()
	}
	resp, err := run.HTTP(as).Do(req)
	if err != nil {
		if no, is := errors.AsType[*module.CallError](err); is {
			return no.Error()
		}
		return err.Error()
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("%d %s %s", resp.StatusCode, module.OutcomeOf(resp), body)
}

// atCloud is the engine for the cloud's module in file, whose program asks for the machines in
// each question, as the company for that and as the agent for one of an agent's. got is what
// came of each. A change settles after what settles says.
func atCloud(t testing.TB, file string, vendor http.Handler, got *[]string, settles time.Duration) *moduletest.Engine {
	t.Helper()
	var mu sync.Mutex // several agents are looked at side by side
	notes := func(what string) {
		mu.Lock()
		defer mu.Unlock()
		*got = append(*got, what)
	}
	engine := moduletest.New(t, file, module.Program{
		Company: func(ctx context.Context, run *module.Run, _ module.CompanyQuestion) (module.CompanyAnswer, error) {
			notes(machines(ctx, run, "company"))
			return module.CompanyAnswer{}, nil
		},
		Accounts: func(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
			return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, m module.Member) (module.Account, error) {
				notes(machines(ctx, run, "agent"))
				return module.Account{There: true, On: true, ID: "u-" + m.Handle}, nil
			}), nil
		},
		Change: func(ctx context.Context, run *module.Run, _ module.ChangeQuestion) (module.ChangeAnswer, error) {
			notes(machines(ctx, run, "agent"))
			return module.ChangeAnswer{Settles: settles}, nil
		},
		Trip: func(context.Context, *module.Run, module.TripQuestion) (module.TripAnswer, error) {
			return module.TripAnswer{}, nil
		},
		TripBack: func(ctx context.Context, run *module.Run, _ module.TripBackQuestion) (module.TripBackAnswer, error) {
			notes(machines(ctx, run, "agent"))
			return module.TripBackAnswer{}, nil
		},
		Webhook: func(ctx context.Context, run *module.Run, _ module.WebhookQuestion) (module.WebhookAnswer, error) {
			notes(machines(ctx, run, "agent"))
			return module.WebhookAnswer{}, nil
		},
		Tools: map[string]module.Tool{"machines": func(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
			notes(machines(ctx, run, "agent"))
			return "", nil
		}},
	}, vendor)
	engine.Given["provider"] = "providers/1"
	engine.Agents["ada"] = &moduletest.Agent{Account: &module.Known{ID: "u-ada"}, Given: module.Values{"account_id": "ada"}}
	engine.Agents["bob"] = &moduletest.Agent{Account: &module.Known{ID: "u-bob"}, Given: module.Values{"account_id": "bob"}}
	return engine
}

// hears has the engine ask something, and holds what the program read in it.
func hears(t *testing.T, got *[]string, ask func() error, want ...string) {
	t.Helper()
	*got = nil
	if err := ask(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*got, want) {
		t.Errorf("the program reads\n%s\nwant\n%s", strings.Join(*got, "\n"), strings.Join(want, "\n"))
	}
}

func company(engine *moduletest.Engine) func() error {
	return func() error { _, err := engine.Company(false); return err }
}

func calls(engine *moduletest.Engine, agent string) func() error {
	return func() error { _, err := engine.Tool(agent, "machines", nil); return err }
}

func accounts(engine *moduletest.Engine) func() error {
	return func() error { _, err := engine.Accounts(); return err }
}

const (
	three = `200 yes {"machines":3,"by":"[withheld]"}`

	// noProvider is what the cloud says where the company has named another provider than its
	// own, and unknown what a program reads of that.
	noProvider = `{"error":"invalid_target","error_description":"no such provider"}`
	unknown    = "401 refused " + noProvider
)

// A FETCH THAT THE VENDOR REFUSES IS THE PROGRAM'S 401, and one whose no the definition does not
// know is a failure. A module that lacks the rule so fails its own test, which plays the
// vendor's answer, and not the company that has pasted a wrong name.
func TestARefusedFetchNeedsTheDefinitionsWord(t *testing.T) {
	const rule = "  refused: {status: 400, when: {error: [invalid_target]}}\n"
	for name, c := range map[string]struct{ old, want string }{
		"with the rule":    {"", unknown},
		"without the rule": {rule, "{company.provisioner} is not fetched: {company.federated} is not fetched: the vendor answered 400 (wrong): no such provider"},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			s := &cloud{says: map[string]http.HandlerFunc{"federated": answers(400, noProvider)}}
			engine := atCloud(t, definedFrom(t, cloudFile, c.old, ""), s, &got, 0)
			hears(t, &got, company(engine), c.want)
			s.saw(t, "federated as the key at providers/1")
		})
	}
}

// WHAT IS FETCHED IS HELD, for each agent its own and for all of them what theirs is fetched
// with, until shortly before its end.
func TestAFetchedValueIsHeld(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []string
		s := &cloud{}
		engine := atCloud(t, cloudFile, s, &got, 0)
		hears(t, &got, calls(engine, "ada"), three)
		s.saw(t, "federated as the key at providers/1", "provisioner as federated-001", "ada as provisioner-001", "machines as ada-001")
		hears(t, &got, calls(engine, "ada"), three)
		hears(t, &got, calls(engine, "bob"), three)
		hears(t, &got, company(engine), three)
		s.saw(t, "machines as ada-001", "bob as provisioner-001", "machines as bob-001", "machines as provisioner-001")

		time.Sleep(58*time.Minute - time.Second)
		hears(t, &got, calls(engine, "ada"), three)
		s.saw(t, "machines as ada-001")
		time.Sleep(time.Second)
		hears(t, &got, calls(engine, "ada"), three)
		s.saw(t, "federated as the key at providers/1", "provisioner as federated-002", "ada as provisioner-002", "machines as ada-002")
	})
}

// ANOTHER ANSWER OF A PERSON'S HAS ALL FETCHED ANEW that was fetched with it, however far down.
// What nothing was fetched with changes nothing.
func TestAnotherAnswerFetchesAnew(t *testing.T) {
	var got []string
	s := &cloud{}
	engine := atCloud(t, cloudFile, s, &got, 0)
	hears(t, &got, calls(engine, "ada"), three)
	s.saw(t, "federated as the key at providers/1", "provisioner as federated-001", "ada as provisioner-001", "machines as ada-001")
	engine.Given["note"] = "something else"
	hears(t, &got, calls(engine, "ada"), three)
	s.saw(t, "machines as ada-001")
	engine.Given["provider"] = "providers/2"
	hears(t, &got, calls(engine, "ada"), three)
	s.saw(t, "federated as the key at providers/2", "provisioner as federated-002", "ada as provisioner-002", "machines as ada-002")
	engine.Agents["ada"].Given["account_id"] = "ada-2"
	hears(t, &got, calls(engine, "ada"), three)
	s.saw(t, "ada-2 as provisioner-002", "machines as ada-2-001")
}

// WHAT A TEST GIVES IS USED AS IT IS, an agent's own and what one is fetched with too.
func TestAGivenCredentialIsNotFetched(t *testing.T) {
	var got []string
	s := &cloud{}
	engine := atCloud(t, cloudFile, s, &got, 0)
	engine.Given["federated"], engine.Agents["ada"].Given["token"] = "the-tests-own", "a-token-of-ada"
	hears(t, &got, calls(engine, "ada"), three)
	hears(t, &got, calls(engine, "bob"), three)
	s.saw(t, "machines as a-token-of-ada", "provisioner as the-tests-own", "bob as provisioner-001", "machines as bob-001")
	engine.Given["provisioner"] = "another-of-the-tests"
	hears(t, &got, company(engine), three)
	s.saw(t, "machines as another-of-the-tests")
}

// ONE THAT THE VENDOR TAKES NO MORE IS FETCHED ANEW AT ONCE, whichever of them it is, and the
// request goes out once more. Once is all.
func TestARefusedCredentialIsFetchedAnew(t *testing.T) {
	var got []string
	s := &cloud{}
	engine := atCloud(t, cloudFile, s, &got, 0)
	hears(t, &got, calls(engine, "ada"), three)
	s.asked, s.dead = nil, []string{"ada-001", "provisioner-001", "federated-001"}
	hears(t, &got, calls(engine, "ada"), three)
	s.saw(t, "machines as ada-001", "ada as provisioner-001", "provisioner as federated-001", "federated as the key at providers/1",
		"provisioner as federated-002", "ada as provisioner-002", "machines as ada-002")

	s.says = map[string]http.HandlerFunc{"machines": answers(401, `{}`)}
	hears(t, &got, calls(engine, "ada"), "401 refused {}")
	s.saw(t, "machines as ada-002", "ada as provisioner-002", "machines as ada-003")
	hears(t, &got, calls(engine, "bob"), "401 refused {}") // which was fetched for this very request
	s.saw(t, "bob as provisioner-002", "machines as bob-001", "bob as provisioner-002", "machines as bob-002")

	s.dead, s.says = []string{"provisioner-002"}, map[string]http.HandlerFunc{"provisioner": answers(401, `{}`)}
	hears(t, &got, company(engine), "401 refused {}")
	s.saw(t, "machines as provisioner-002", "provisioner as federated-002", "federated as the key at providers/1", "provisioner as federated-003")
}

// A NO IS FOR THE ONE THAT WAS SENT. Where another came in its place meanwhile the request goes
// out with that, and brings no third.
func TestALateNoTakesNothingAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []string
		s := &cloud{}
		engine := atCloud(t, cloudFile, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch { // so both have asked before the first is answered
			case strings.HasSuffix(r.URL.Path, "/ada:token"):
				time.Sleep(5 * time.Second)
			case strings.HasSuffix(r.URL.Path, "/bob:token"):
				time.Sleep(time.Second)
			}
			s.ServeHTTP(w, r)
		}), &got, 0)
		hears(t, &got, company(engine), three)
		s.asked, s.dead = nil, []string{"provisioner-001"}
		hears(t, &got, accounts(engine), three, three)
		s.saw(t, "bob as provisioner-001", "provisioner as federated-001", "bob as provisioner-002", "machines as bob-001",
			"ada as provisioner-001", "ada as provisioner-002", "machines as ada-001")
	})
}

// A NO ANSWERS THE REST OF THE QUESTION, so ten requests with a dead key are one fetch, and
// the next question asks again. A vendor that is down is asked by each request.
func TestANoAnswersTheRestOfTheQuestion(t *testing.T) {
	for name, c := range map[string]struct {
		says http.HandlerFunc
		want string
		asks int
	}{
		"refused":              {answers(400, noProvider), unknown, 1},
		"no word of its own":   {answers(422, `{"error_description":"what?"}`), "{company.provisioner} is not fetched: {company.federated} is not fetched: the vendor answered 422 (wrong): what?", 1},
		"nothing in its yes":   {answers(200, `{}`), "{company.provisioner} is not fetched: {company.federated} is not fetched: the answer has nothing at access_token", 1},
		"down":                 {answers(503, `{"error_description":"later"}`), "{company.provisioner} is not fetched: {company.federated} is not fetched: the vendor answered 503 (down): later", 3},
		"too many at one time": {answers(429, `{"error_description":"slowly"}`), "{company.provisioner} is not fetched: {company.federated} is not fetched: the vendor answered 429 (busy): slowly", 3},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			s := &cloud{says: map[string]http.HandlerFunc{"federated": c.says}}
			engine := atCloud(t, cloudFile, s, &got, 0)
			engine.Agents["cyd"] = &moduletest.Agent{Account: &module.Known{ID: "u-cyd"}, Given: module.Values{"account_id": "cyd"}}
			for range 2 {
				got = nil
				if err := accounts(engine)(); err != nil {
					t.Fatal(err)
				}
				if len(got) != 3 || slices.ContainsFunc(got, func(one string) bool { return !strings.HasSuffix(one, c.want) }) {
					t.Errorf("three agents read\n%s\nwant for each\n%s", strings.Join(got, "\n"), c.want)
				}
				s.saw(t, slices.Repeat([]string{"federated as the key at providers/1"}, c.asks)...)
			}
		})
	}
}

// WHAT A REQUEST HAS BROUGHT SINCE IS ASKED FOR ANEW, as when a change makes the account that the
// agent's token is for.
func TestANoIsForWhatWasAskedWith(t *testing.T) {
	var got []string
	s := &cloud{says: map[string]http.HandlerFunc{"ada": answers(404, `{}`)}}
	engine := moduletest.New(t, cloudFile, module.Program{
		Company: func(context.Context, *module.Run, module.CompanyQuestion) (module.CompanyAnswer, error) {
			return module.CompanyAnswer{}, nil
		},
		Accounts: func(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
			return module.AccountsAnswer{Agents: map[string]module.Account{"ada": {There: true, On: true, ID: "u-ada"}}}, nil
		},
		Change: func(ctx context.Context, run *module.Run, _ module.ChangeQuestion) (module.ChangeAnswer, error) {
			got = append(got, machines(ctx, run, "agent"))
			ctx, kept := module.Keep(ctx, "agent.account_id", "token")
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.cloud.example.com/v1/accounts/new", nil)
			if err != nil {
				return module.ChangeAnswer{}, err
			}
			resp, err := run.HTTP("provisioner").Do(req)
			if err != nil {
				return module.ChangeAnswer{}, err
			}
			resp.Body.Close()
			got = append(got, machines(ctx, run, "agent"))
			return module.ChangeAnswer{}, kept.Err()
		},
		Trip: func(context.Context, *module.Run, module.TripQuestion) (module.TripAnswer, error) {
			return module.TripAnswer{}, nil
		},
		TripBack: func(context.Context, *module.Run, module.TripBackQuestion) (module.TripBackAnswer, error) {
			return module.TripBackAnswer{}, nil
		},
		Webhook: func(context.Context, *module.Run, module.WebhookQuestion) (module.WebhookAnswer, error) {
			return module.WebhookAnswer{}, nil
		},
		Tools: map[string]module.Tool{"machines": func(context.Context, *module.Run, module.ToolQuestion) (any, error) { return "", nil }},
	}, s)
	engine.Given["provider"] = "providers/1"
	engine.Agents["ada"] = &moduletest.Agent{Account: &module.Known{ID: "u-ada"}, Given: module.Values{"account_id": "ada"}}
	hears(t, &got, func() error { _, err := engine.Change("ada", "disable"); return err }, "401 refused {}", three)
	s.saw(t, "federated as the key at providers/1", "provisioner as federated-001", "ada as provisioner-001",
		"new as provisioner-001", "new-001 as provisioner-001", "machines as new-001-001")
}

// WHAT A PROGRAM READS OF A NO is the vendor's own answer without a secret in it. A page is no
// vendor's word, whatever its status, and an answer longer than a no is none to read.
func TestWhatIsReadOfANo(t *testing.T) {
	const notFetched = "{company.provisioner} is not fetched: the vendor answered "
	long := `{"error":{"message":"no"},"more":"` + strings.Repeat("x", 64<<10) + `"}`
	for name, c := range map[string]struct {
		says http.HandlerFunc
		want string
	}{
		"its own words":         {answers(403, `{"error":{"message":"federated-001 may not"}}`), `401 refused {"error":{"message":"[withheld] may not"}}`},
		"not there":             {answers(404, `{"error":{"message":"no such account"}}`), `401 refused {"error":{"message":"no such account"}}`},
		"a long one":            {answers(403, long), "401 refused "},
		"a page":                {answers(403, "\n<!DOCTYPE html><html><title>Sign in</title></html>"), notFetched + "403 (forbidden)"},
		"a page without a type": {answers(404, "<HTML>Not here</HTML>"), notFetched + "404 (gone)"},
		"a page by its type": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, "Sign in first")
		}, notFetched + "401 (refused)"},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			s := &cloud{says: map[string]http.HandlerFunc{"provisioner": c.says}}
			if err := company(atCloud(t, cloudFile, s, &got, 0))(); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(c.want, notFetched) && len(got) == 1 { // what a page says of itself comes after it
				got[0] = got[0][:min(len(got[0]), len(c.want))]
			}
			if len(got) != 1 || got[0] != c.want {
				t.Errorf("the program reads\n%.300q\nwant\n%s", got, c.want)
			}
		})
	}
}

// WHAT A FETCH LACKS IS SAID, and nothing is sent.
func TestAFetchThatLacksSomething(t *testing.T) {
	var got []string
	s := &cloud{}
	engine := atCloud(t, cloudFile, s, &got, 0)
	delete(engine.Agents["ada"].Given, "account_id")
	hears(t, &got, calls(engine, "ada"), "{agent.account_id} has no value yet, and nothing is fetched without it")
	engine = atCloud(t, definedFrom(t, cloudFile, `{lifetime: 3600s}
        value: token
        expires: ends
  access:`, `{lifetime: 3600s}
        parts: {id: token}
        lasts: 1h
  access:`), s, &got, 0)
	hears(t, &got, calls(engine, "ada"), `{agent.token} has no value yet, and "agent" can't sign without it`)
}

// THE FORM'S TEST FETCHES what uses nothing up, so somebody hears of a wrong name before it is
// saved.
func TestTheFormsTestFetches(t *testing.T) {
	var got []string
	s := &cloud{says: map[string]http.HandlerFunc{"federated": answers(400, noProvider)}}
	engine := atCloud(t, cloudFile, s, &got, 0)
	hears(t, &got, func() error { _, err := engine.Company(true); return err }, unknown)
}

// WHAT A PRODUCT IS FETCHED WITH IS ITS BASE'S, which fetches that once for all of them. A no to
// that is read by the base's definition, and one to the product's own by the product's.
func TestAProductFetchesWithWhatItsBaseFetches(t *testing.T) {
	file, err := os.ReadFile(cloudFile)
	if err != nil {
		t.Fatal(err)
	}
	const disks = `title: Acme Disks
summary: Somebody else's disks.
category: cloud
hosts: [api.cloud.example.com]
company:
  settings: {reader: {kind: text, label: Reader}}
  keeps:
    token:
      secret: true
      issued: {post: "https://api.cloud.example.com/v1/accounts/{company.reader}:token", as: provisioner, value: token, expires: ends}
  check: {by: program}
auth:
  provisioner: {headers: {Authorization: "Bearer {base.provisioner}"}}
  company: {headers: {Authorization: "Bearer {company.token}"}}
`
	at := t.TempDir()
	err = errors.Join(os.WriteFile(at+"/module.yaml", []byte(strings.Replace(string(file), "category: cloud\n", "category: cloud\nproducts: [cloud_disks]\n", 1)), 0o600),
		os.Mkdir(at+"/products", 0o700), os.WriteFile(at+"/products/cloud_disks.yaml", []byte(disks), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	const list = `"send":{"method":"GET","url":"https://api.cloud.example.com/v1/machines","as":"company"}`
	const listed = `{"result":1,"status":200,"headers":{"content-type":"application/json"},"outcome":"yes","body":"{\"machines\":3,\"by\":\"[withheld]\"}"}`
	s := &cloud{}
	base := moduletest.New(t, at+"/module.yaml", asks(&got, list), s)
	base.Given["provider"] = "providers/1"
	product := base.Product("cloud_disks")
	product.Given["reader"] = "reader"
	hears(t, &got, company(product), listed)
	hears(t, &got, company(base), listed)
	hears(t, &got, company(product), listed)
	s.saw(t, "federated as the key at providers/1", "provisioner as federated-001", "reader as provisioner-001",
		"machines as reader-001", "machines as provisioner-001", "machines as reader-001")

	base.Given["provider"] = "providers/2"
	hears(t, &got, company(product), listed)
	s.saw(t, "federated as the key at providers/2", "provisioner as federated-002", "reader as provisioner-002", "machines as reader-002")

	base.Given["provider"] = "providers/3"
	s.says = map[string]http.HandlerFunc{"federated": answers(400, noProvider)}
	hears(t, &got, company(product), `{"result":1,"status":401,"headers":{"content-type":"application/json"},"outcome":"refused","body":"{\"error\":\"invalid_target\",\"error_description\":\"no such provider\"}"}`)
	s.asked = nil
	twice := moduletest.New(t, at+"/module.yaml", asks(&got, list, list), s) // one fetch says it for both
	twice.Given["provider"] = "providers/3"
	twice.Product("cloud_disks").Given["reader"] = "reader"
	if err := company(twice.Product("cloud_disks"))(); err != nil {
		t.Fatal(err)
	}
	s.saw(t, "federated as the key at providers/3")

	s.says = map[string]http.HandlerFunc{"reader": answers(400, noProvider)}
	hears(t, &got, company(product), `{"result":1,"failed":"{company.token} is not fetched: the vendor answered 400 (wrong)"}`)
}

// A NO THAT IS NONE YET IS A FAILURE in each question whose answer the engine keeps: the vendor
// is still at work on a change, or nobody has said which account is the agent's. In a tool's
// call it is a no like any other.
func TestANoThatIsNoneYet(t *testing.T) {
	const (
		no    = `{"error":{"message":"no such account"}}`
		clear = "401 refused " + no
		early = "{agent.token} is not fetched: the vendor answered 404 (gone): no such account (the agent may not be set up there yet)"
	)
	synctest.Test(t, func(t *testing.T) {
		var got []string
		s := &cloud{says: map[string]http.HandlerFunc{"ada": answers(404, no)}}
		engine := atCloud(t, cloudFile, s, &got, 2*time.Minute)
		delete(engine.Agents, "bob")
		hears(t, &got, accounts(engine), clear)

		change := func() error { _, err := engine.Change("ada", "remove"); return err } // which looks first, and has two steps
		hears(t, &got, change, clear, clear, clear)
		hears(t, &got, change, early, early, early) // two minutes more
		hears(t, &got, accounts(engine), early)
		hears(t, &got, func() error { _, err := engine.TripBack("ada", "approve", nil); return err }, early)
		hook := func(want module.Want) func() error {
			return func() error {
				_, err := engine.Webhook("ada", want, "https://crewlet.example.com/hook", false)
				return err
			}
		}
		hears(t, &got, hook(module.WantKept), early)
		hears(t, &got, calls(engine, "ada"), clear)
		time.Sleep(2*time.Minute - time.Second)
		hears(t, &got, accounts(engine), early)
		time.Sleep(time.Second)
		hears(t, &got, accounts(engine), clear)

		engine.Agents["ada"].Account = nil
		engine.Agents["ada"].Tried = time.Now() // so that the engine looks
		hears(t, &got, accounts(engine), early)
	})

	// What is the company's own is refused for good, whoever the question is about.
	var got []string
	s := &cloud{says: map[string]http.HandlerFunc{"provisioner": answers(403, no)}}
	engine := moduletest.New(t, cloudFile, asks(&got, `"send":{"method":"GET","url":"https://api.cloud.example.com/v1/machines","as":"provisioner","agent":"ada"}`), s)
	engine.Given["provider"] = "providers/1"
	engine.Agents["ada"] = &moduletest.Agent{Tried: time.Now(), Given: module.Values{"account_id": "ada"}}
	hears(t, &got, accounts(engine), `{"result":1,"status":401,"headers":{"content-type":"application/json"},"outcome":"refused","body":"{\"error\":{\"message\":\"no such account\"}}"}`)
}

// AN AGENT'S TOKEN IS ASKED FOR WITH WHAT THE AGENT WAS GIVEN, and with no more than its account
// had when it was last looked at. What an agent was not given is never left to the vendor.
func TestATokenIsForWhatTheAgentHas(t *testing.T) {
	const file = "testdata/hub.yaml"
	wants := module.Access{Permissions: held{"contents": module.Write, "issues": module.Read}, Scope: []string{"acme/web", "acme/app"}}
	has := func(p held, scope ...string) *module.Access { return &module.Access{Permissions: p, Scope: scope} }
	for name, c := range map[string]struct {
		old, now string
		wants    module.Access
		has      *module.Access // what a look has found, nil for no look
		asks     string         // for what
		reads    string         // where nothing is asked for
		raised   string         // for what, once a change of its permissions is done
	}{
		"all that is wanted": {wants: wants,
			asks: `{"permissions":{"contents":"write","issues":"read","metadata":"read"},"repositories":["web","app"]}`},
		"a scope of everything": {wants: module.Access{Permissions: wants.Permissions},
			asks: `{"permissions":{"contents":"write","issues":"read","metadata":"read"}}`},
		"an account that has less": {wants: wants, has: has(held{"contents": module.Read}, "acme/app"),
			asks:   `{"permissions":{"contents":"read","metadata":"read"},"repositories":["app"]}`,
			raised: `{"permissions":{"contents":"write","issues":"read","metadata":"read"},"repositories":["app"]}`},
		"an account that has more": {wants: wants, has: has(held{"contents": module.Write, "issues": module.Write}, "acme/app", "acme/web", "acme/tv"),
			asks: `{"permissions":{"contents":"write","issues":"read","metadata":"read"},"repositories":["web","app"]}`},
		"an account that reaches all": {wants: wants, has: has(wants.Permissions),
			asks: `{"permissions":{"contents":"write","issues":"read","metadata":"read"},"repositories":["web","app"]}`},
		"an account that has none of its scope yet": {wants: wants, has: has(wants.Permissions, "acme/tv"),
			reads: "{agent.permissions} has no value yet, and nothing is fetched without it"},
		"no permission": {old: "    always: {metadata: read}\n",
			reads: "{agent.permissions} has no value yet, and nothing is fetched without it"},
		"no scope, which it needs": {old: "      one: repository\n", now: "      one: repository\n      required: true\n", wants: module.Access{Permissions: wants.Permissions},
			reads: "{agent.scope.repo} has no value yet, and nothing is fetched without it"},
		"the whole of each": {old: `"{agent.scope.repo}"`, now: `"{agent.scope}"`, wants: wants,
			asks: `{"permissions":{"contents":"write","issues":"read","metadata":"read"},"repositories":["acme/web","acme/app"]}`},
	} {
		t.Run(name, func(t *testing.T) {
			var asked, got string
			p := module.Program{
				Company: func(context.Context, *module.Run, module.CompanyQuestion) (module.CompanyAnswer, error) {
					return module.CompanyAnswer{}, nil
				},
				Options: func(context.Context, *module.Run, module.OptionsQuestion) (module.OptionsAnswer, error) {
					return module.OptionsAnswer{}, nil
				},
				Accounts: func(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
					return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, _ module.Member) (module.Account, error) {
						req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.hub.example.com/v1/files/a", nil)
						if err != nil {
							return module.Account{}, err
						}
						if resp, err := run.HTTP("agent").Do(req); err != nil {
							got = err.Error()
						} else {
							resp.Body.Close()
						}
						if c.has == nil {
							return module.Account{There: true, On: true, ID: "app-ada", Access: module.Access{Permissions: held{}}}, nil
						}
						return module.Account{There: true, On: true, ID: "app-ada", Access: *c.has}, nil
					}), nil
				},
				Change: func(context.Context, *module.Run, module.ChangeQuestion) (module.ChangeAnswer, error) {
					return module.ChangeAnswer{}, nil
				},
			}
			engine := moduletest.New(t, definedFrom(t, file, c.old, c.now), p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/tokens" {
					body, _ := io.ReadAll(r.Body)
					asked = string(body)
					fmt.Fprint(w, `{"token":"token-of-ada","ends":3600}`)
				}
			}))
			engine.Given["key"] = "owner-key"
			ada := &moduletest.Agent{Access: c.wants, Account: &module.Known{ID: "app-ada"}, Given: module.Values{"key": "app-key"}}
			engine.Agents["ada"] = ada
			if _, err := engine.Accounts(); err != nil {
				t.Fatal(err)
			}
			if c.has != nil { // the first look was asked for with what is wanted
				first := asked
				asked, got = "", ""
				if _, err := engine.Accounts(); err != nil {
					t.Fatal(err)
				}
				if asked == "" && got == "" { // for no less, so what is held goes out
					asked = first
				}
			}
			if asked != c.asks || !strings.HasSuffix(got, c.reads) || (got == "") != (c.reads == "") {
				t.Errorf("the token is asked for with\n%s\nwant\n%s\nand the program reads %q, want %q", asked, c.asks, got, c.reads)
			}
			if c.raised == "" {
				return
			}
			if _, err := engine.Change("ada", "level"); err != nil {
				t.Fatal(err)
			}
			if _, err := engine.Accounts(); err != nil || asked != c.raised {
				t.Errorf("after the change it is asked for with\n%s\nwant\n%s, %v", asked, c.raised, err)
			}
		})
	}
}

// WHAT IS NO REQUEST IS SAID as the definition is read.
func TestADefinitionOfAFetchWithoutAnAddress(t *testing.T) {
	at := definedFrom(t, cloudFile, "        post: https://sts.cloud.example.com/v1/token\n", "")
	failed := make(chan string, 1)
	go func() {
		defer close(failed)
		moduletest.New(&fatal{TB: t, said: failed}, at, asks(nil), nil)
	}()
	const want = "line 23: a request that fetches a value needs an address under its method"
	if said := strings.TrimPrefix(<-failed, at+": "); said != want {
		t.Errorf("it says\n%s\nwant\n%s", said, want)
	}
}
