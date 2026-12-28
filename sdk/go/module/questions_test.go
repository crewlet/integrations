package module_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	ada = `{"handle":"ada","name":"Ada","short":"ada-fdee43","settings":{"team":"shop"},"on":true,"level":"write","scope":["p1"],` +
		`"grants":[{"permission":"dns","scope":["p1"]},{"permission":"logs"}],"account":{"id":"u-1","name":"crewlet-ada","also":["a-1"]},` +
		`"credential":{"id":"t-1","since":"2026-12-01T00:00:00Z"},"applied":{"level":"read"},"tried":"2026-12-26T00:00:00Z",` +
		`"beside":[{"name":"tracker_forms","on":false},{"name":"tracker_mail","on":true}]}`
	bob = `{"handle":"bob","name":"Bob","short":"bob-81b637","settings":{},"on":false}`

	addresses = `"back":"https://crewlet.example.com/trips/tracker-eu","webhook":"https://crewlet.example.com/webhooks/tracker-eu/ada"`
)

// reaches is addresses as a handler has them.
var reaches = module.Addresses{
	Back: "https://crewlet.example.com/trips/tracker-eu", Webhook: "https://crewlet.example.com/webhooks/tracker-eu/ada",
}

// WHAT THE ENGINE KNOWS OF AN AGENT REACHES THE HANDLER WHOLE, and what the handler says
// of each reaches the engine, an agent without an account as well.
func TestTheAgentsAccounts(t *testing.T) {
	p := module.Program{Accounts: func(_ context.Context, _ *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
		for i, want := range []string{ada, bob} {
			if got, err := json.Marshal(q.Agents[i]); err != nil || string(got) != want {
				t.Errorf("the handler has\n  %s, %v\nwant\n  %s", got, err, want)
			}
		}
		if len(q.Agents) != 2 || q.Connection != "tracker-eu" || !q.Company.Has("region") {
			t.Errorf("the question is %+v", q)
		}
		at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
		return module.AccountsAnswer{Agents: map[string]module.Account{"bob": {}, "ada": {
			There: true, On: true, ID: "u-1", Name: "crewlet-ada", Also: []string{"a-1"}, Credential: module.Gone, Ends: at,
			Access:  module.Access{Level: "read", Scope: []string{"p1"}, Grants: []module.Grant{{Permission: "dns"}}},
			Retired: []module.Retired{{Label: "Old", Since: at}, {Label: "Older"}},
		}}}, nil
	}}
	asks(t, p, `{"do":"accounts",`+base+`,"agents":[`+ada+`,`+bob+`]}`).ends(`{"answer":{"agents":{"ada":{"there":true,"on":true,"id":"u-1",` +
		`"name":"crewlet-ada","also":["a-1"],"level":"read","scope":["p1"],"grants":[{"permission":"dns"}],"credential":"gone",` +
		`"ends":"2027-01-02T03:04:05Z","retired":[{"label":"Old","since":"2027-01-02T03:04:05Z"},{"label":"Older"}]},"bob":{"there":false}}}}`)

	refuses := module.Program{Accounts: func(context.Context, *module.Run, module.AccountsQuestion) (module.AccountsAnswer, error) {
		return module.AccountsAnswer{}, &module.Refused{Said: "The key may not list users."}
	}}
	asks(t, refuses, `{"do":"accounts","agents":[]}`).ends(`{"answer":{"refused":{"said":"The key may not list users."}}}`)
}

// ONE AGENT'S TROUBLE IS THAT ONE'S ALONE, and each is read as itself.
func TestEachAgentIsReadAlone(t *testing.T) {
	members := []module.Member{{Agent: module.Agent{Handle: "ada"}}, {Agent: module.Agent{Handle: "bob"}}, {Agent: module.Agent{Handle: "cyd"}}, {Agent: module.Agent{Handle: "eve"}}}
	p := module.Program{Accounts: func(ctx context.Context, run *module.Run, _ module.AccountsQuestion) (module.AccountsAnswer, error) {
		return module.EachAgent(ctx, run, members, func(_ context.Context, run *module.Run, m module.Member) (module.Account, error) {
			switch m.Handle {
			case "ada":
				resp, err := run.HTTP("agent").Get("https://api.example.com/me")
				if err != nil {
					return module.Account{}, err
				}
				return module.Account{There: true, ID: "u-1"}, resp.Body.Close()
			case "bob":
				return module.Account{There: true}, fmt.Errorf("reading it: %w", &module.Refused{Said: "It is locked."})
			case "cyd":
				return module.Account{There: true}, errors.New("the vendor is down")
			}
			return module.Account{}, nil
		}), nil
	}}
	e := asks(t, p, `{"do":"accounts","agents":[]}`)
	e.hears(`{"call":1,"send":{"method":"GET","url":"https://api.example.com/me","as":"agent","agent":"ada"}}`)
	e.says(`{"result":1,"status":200,"outcome":"yes"}`)
	e.ends(`{"answer":{"agents":{"ada":{"there":true,"id":"u-1"},"bob":{"there":false,"refused":{"said":"It is locked."}},` +
		`"cyd":{"there":false,"failed":"the vendor is down"},"eve":{"there":false}}}}`)
}

// Many agents are read eight at a time, and those there was no time for say so.
func TestManyAgents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			mu         sync.Mutex
			most, busy int
			members    []module.Member
		)
		for i := range 20 {
			members = append(members, module.Member{Agent: module.Agent{Handle: fmt.Sprint(i)}})
		}
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		got := module.EachAgent(ctx, &module.Run{}, members, func(context.Context, *module.Run, module.Member) (module.Account, error) {
			mu.Lock()
			busy++
			most = max(most, busy)
			mu.Unlock()
			time.Sleep(time.Minute)
			mu.Lock()
			busy--
			mu.Unlock()
			return module.Account{There: true, ID: "u"}, nil
		})
		read, late := 0, 0
		for _, a := range got.Agents {
			if a.There {
				read++
			}
			if a.Failed == "there was no time left to read it" {
				late++
			}
		}
		if most != 8 || read != 16 || late != 4 {
			t.Errorf("%d are read at once, %d in time and %d not, of %d", most, read, late, len(got.Agents))
		}
	})
}

// A step has all that came before it, and says what the engine is to record.
func TestAStepOfAChange(t *testing.T) {
	p := module.Program{Change: func(_ context.Context, _ *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
		if got, err := json.Marshal(q.Agent); err != nil || string(got) != ada || q.Change != "rotate" || q.Step != 1 || q.Steps != 2 ||
			!q.Have.There || q.Have.Credential != module.Good || len(q.Before) != 1 || q.Before[0].Made != "t-2" || q.Addresses != reaches {
			t.Errorf("the handler has %+v, %v", q, err)
		}
		return module.ChangeAnswer{ID: "u-1", Name: "crewlet-ada", Also: []string{"a-1"}, Off: true, Gone: true, Made: "t-3", Dead: []string{"token"},
			Did: "Made another one.", Settles: 90 * time.Second}, nil
	}}
	asks(t, p, `{"do":"change",`+base+`,`+addresses+`,"change":"rotate","step":1,"steps":2,"agent":`+ada+`,"have":{"there":true,"id":"u-1","credential":"good"},`+
		`"before":[{"made":"t-2"}]}`).ends(`{"answer":{"id":"u-1","name":"crewlet-ada","also":["a-1"],"off":true,"gone":true,"made":"t-3",` +
		`"dead":["token"],"did":"Made another one.","settles":"1m30s"}}`)

	for want, says := range map[string]func() (module.ChangeAnswer, error){
		`{"answer":{}}`: func() (module.ChangeAnswer, error) { return module.ChangeAnswer{}, nil },
		`{"answer":{"waits":{"for":"Approve it.","url":"https://example.com/a"}}}`: func() (module.ChangeAnswer, error) {
			return module.ChangeAnswer{Waits: &module.Waits{For: "Approve it.", URL: "https://example.com/a"}}, nil
		},
		`{"answer":{"waits":{"for":"Its app has to be made.","trip":"create"}}}`: func() (module.ChangeAnswer, error) {
			return module.ChangeAnswer{Waits: &module.Waits{For: "Its app has to be made.", Trip: "create"}}, nil
		},
		`{"answer":{"id":"u-1","refused":{"said":"It may have no token."}}}`: func() (module.ChangeAnswer, error) {
			return module.ChangeAnswer{ID: "u-1"}, &module.Refused{Said: "It may have no token."}
		},
	} {
		p := module.Program{Change: func(_ context.Context, _ *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
			if q.Have != nil || q.Before != nil {
				t.Errorf("before a create there is %+v and %+v", q.Have, q.Before)
			}
			return says()
		}}
		asks(t, p, `{"do":"change","change":"create","step":0,"steps":1,"agent":`+bob+`}`).ends(want)
	}
}

// A TRIP'S TWO HANDLERS HAVE ALL OF THEIR QUESTIONS, and nothing stands beside a refusal,
// whatever else a handler returns with it: nobody goes anywhere then.
func TestATripThereAndBack(t *testing.T) {
	has := func(q module.Question, at module.Addresses, trip string, m module.Member) {
		t.Helper()
		if got, err := json.Marshal(m); err != nil || string(got) != ada || q.Connection != "tracker-eu" || at != reaches || trip != "create" {
			t.Errorf("the handler has %+v, %+v, the trip %q and %+v, %v", q, at, trip, m, err)
		}
	}
	const asked = base + `,` + addresses + `,"trip":"create","agent":` + ada
	refused := fmt.Errorf("looking at it: %w", &module.Refused{Said: "Ada has an app already."})
	const said = `{"answer":{"refused":{"said":"Ada has an app already."}}}`
	for want, says := range map[string]func() (module.TripAnswer, error){
		`{"answer":{"open":"https://example.com/install?state=s"}}`: func() (module.TripAnswer, error) {
			return module.TripAnswer{Open: "https://example.com/install?state=s"}, nil
		},
		`{"answer":{"send":{"url":"https://example.com/new?state=s","form":{"manifest":"{\"name\":\"Ada\"}"}}}}`: func() (module.TripAnswer, error) {
			return module.TripAnswer{Send: &module.Form{URL: "https://example.com/new?state=s", Fields: map[string]string{"manifest": `{"name":"Ada"}`}}}, nil
		},
		said: func() (module.TripAnswer, error) { return module.TripAnswer{Open: "https://example.com"}, refused },
		`{"failed":"the vendor is down"}`: func() (module.TripAnswer, error) {
			return module.TripAnswer{Open: "https://example.com"}, errors.New("the vendor is down")
		},
	} {
		p := module.Program{Trip: func(_ context.Context, _ *module.Run, q module.TripQuestion) (module.TripAnswer, error) {
			if has(q.Question, q.Addresses, q.Trip, q.Agent); q.State != "s" {
				t.Errorf("the state is %q", q.State)
			}
			return says()
		}}
		asks(t, p, `{"do":"trip",`+asked+`,"state":"s"}`).ends(want)
	}
	for want, says := range map[string]func() (module.TripBackAnswer, error){
		`{"answer":{}}`:                 func() (module.TripBackAnswer, error) { return module.TripBackAnswer{}, nil },
		`{"answer":{"then":"install"}}`: func() (module.TripBackAnswer, error) { return module.TripBackAnswer{Then: "install"}, nil },
		said:                            func() (module.TripBackAnswer, error) { return module.TripBackAnswer{Then: "install"}, refused },
	} {
		p := module.Program{TripBack: func(_ context.Context, _ *module.Run, q module.TripBackQuestion) (module.TripBackAnswer, error) {
			if has(q.Question, q.Addresses, q.Trip, q.Agent); len(q.Query) != 1 || q.Query["code"] != "c-1" {
				t.Errorf("the query is %v", q.Query)
			}
			return says()
		}}
		asks(t, p, `{"do":"trip_back",`+asked+`,"query":{"code":"c-1"}}`).ends(want)
	}
}

// THE ACCOUNT A STEP IS ABOUT is the newest that anybody knows of.
func TestTheAccountOfAStep(t *testing.T) {
	recorded := module.Member{Account: &module.Known{ID: "recorded"}}
	found := &module.Account{There: true, ID: "found"}
	for want, q := range map[string]module.ChangeQuestion{
		"made":     {Agent: recorded, Have: found, Before: []module.ChangeAnswer{{ID: "older"}, {ID: "made"}, {Made: "t-1"}}},
		"recorded": {Agent: recorded, Have: found, Before: []module.ChangeAnswer{{Made: "t-1"}}},
		"found":    {Have: found},
		"":         {},
	} {
		if got := q.AccountID(); got != want {
			t.Errorf("the account is %q, want %q", got, want)
		}
	}
}

func TestWhatCanBeGiven(t *testing.T) {
	p := module.Program{Options: func(_ context.Context, _ *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
		if q.Connection == "" {
			return module.OptionsAnswer{}, nil
		}
		return module.OptionsAnswer{
			Levels:     []module.LevelOffer{{Value: "read", Label: "Read", Note: "Sees it.", Administers: true, Closed: &module.Closed{Why: "The plan has none.", Fix: "Buy it.", URL: "https://example.com/plan"}}},
			Scope:      &module.ScopeOffer{Entries: []module.ScopeEntry{{Value: "p1", Label: "Shop", Detail: "shop.example.com", Group: "Live"}}, Open: true, WhyNot: "It has too many."},
			Grants:     []module.GrantOffer{{Value: "dns", Label: "DNS", Group: "Zone", Account: true, Reads: true, InLevel: "read", Closed: &module.Closed{Why: "No."}, Note: "Of every zone.", AtMostHours: 4}},
			GrantScope: []string{"p1"}, Where: "https://example.com/users", VendorAccount: "Acme",
		}, nil
	}}
	asks(t, p, `{"do":"options",`+base+`}`).ends(`{"answer":{"levels":[{"value":"read","label":"Read","note":"Sees it.","administers":true,` +
		`"closed":{"why":"The plan has none.","fix":"Buy it.","url":"https://example.com/plan"}}],"scope":{"entries":[{"value":"p1","label":"Shop",` +
		`"detail":"shop.example.com","group":"Live"}],"open":true,"why_not":"It has too many."},"grants":[{"value":"dns","label":"DNS","group":"Zone",` +
		`"account":true,"reads":true,"in_level":"read","closed":{"why":"No."},"note":"Of every zone.","at_most_hours":4}],"grant_scope":["p1"],` +
		`"where":"https://example.com/users","vendor_account":"Acme"}}`)
	asks(t, p, `{"do":"options"}`).ends(`{"answer":{}}`)
}

// NOTHING THERE IS SAID, for a check and for a part of the atlas alike: an answer that only
// leaves it out would be one nobody can tell from a mistake.
func TestChecksAndTheAtlas(t *testing.T) {
	entry := module.Entry{At: "zones[0]", Kind: "domain", Key: "example.com", Named: true, Says: map[string]string{"name": "Ours"},
		Relates: []module.Relation{{As: "served_by", To: module.Target{Kind: "vendor_account"}}}}
	p := module.Program{
		Checks: map[string]module.Check{"build": {
			Read: func(_ context.Context, _ *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
				if q.Args["id"] == "" {
					return module.CheckAnswer{}, nil
				}
				return module.CheckAnswer{Values: map[string]string{"state": q.Check + " " + q.Args["id"]}, Pending: true}, nil
			},
			Holds: func(_ context.Context, _ *module.Run, q module.HoldsQuestion) (bool, error) {
				return q.Check == "build", nil
			},
		}},
		Atlas: map[string]module.AtlasPart{
			"zones": func(_ context.Context, _ *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
				if q.Part != "zones" {
					t.Errorf("the handler has %+v", q)
				}
				return module.AtlasAnswer{Entries: []module.Entry{entry}}, nil
			},
			"none": func(context.Context, *module.Run, module.AtlasQuestion) (module.AtlasAnswer, error) {
				return module.AtlasAnswer{}, nil
			},
			"less": func(_ context.Context, _ *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
				of := module.Target{Kind: "repository", Key: "github.com/" + q.Agents[0].Handle + "/" + q.Agents[1].Handle}
				return module.AtlasAnswer{Unread: []module.Target{of}, More: true}, nil
			},
			"many": func(context.Context, *module.Run, module.AtlasQuestion) (module.AtlasAnswer, error) {
				return module.AtlasAnswer{More: true}, fmt.Errorf("listing: %w", module.TooMany(5000))
			},
			"broken": func(context.Context, *module.Run, module.AtlasQuestion) (module.AtlasAnswer, error) {
				return module.AtlasAnswer{Entries: []module.Entry{entry}}, errors.New("page 2 is missing")
			},
			"refused": func(context.Context, *module.Run, module.AtlasQuestion) (module.AtlasAnswer, error) {
				return module.AtlasAnswer{}, &module.Refused{Said: "It may not."}
			},
		},
	}
	for question, want := range map[string]string{
		`{"do":"check","check":"build","args":{"id":"7"}}`: `{"answer":{"values":{"state":"build 7"},"pending":true}}`,
		`{"do":"check","check":"build","args":{}}`:         `{"answer":{"values":{}}}`,
		`{"do":"check","check":"test","args":{}}`:          `{"failed":"the program has no check \"test\""}`,
		`{"do":"check_holds","check":"build"}`:             `{"answer":{"holds":true}}`,
		`{"do":"check_holds","check":"test"}`:              `{"failed":"the program can't say whether the check \"test\" may be made"}`,
		`{"do":"atlas","part":"zones"}`: `{"answer":{"entries":[{"at":"zones[0]","kind":"domain","key":"example.com","named":true,"says":{"name":"Ours"},` +
			`"relates":[{"as":"served_by","to":{"kind":"vendor_account"}}]}]}}`,
		`{"do":"atlas","part":"less","agents":[{"handle":"ada","name":"Ada","settings":{}},{"handle":"bo","name":"Bo","settings":{}}]}`: `{"answer":` +
			`{"entries":[],"unread":[{"kind":"repository","key":"github.com/ada/bo"}],"more":true}}`,
		`{"do":"atlas","part":"none"}`:    `{"answer":{"entries":[]}}`,
		`{"do":"atlas","part":"many"}`:    `{"answer":{"over":5000}}`,
		`{"do":"atlas","part":"broken"}`:  `{"failed":"page 2 is missing"}`,
		`{"do":"atlas","part":"refused"}`: `{"answer":{"refused":{"said":"It may not."}}}`,
		`{"do":"atlas","part":"rooms"}`:   `{"failed":"the program has no part \"rooms\" of the atlas"}`,
	} {
		asks(t, p, question).ends(want)
	}
	for _, do := range []string{"webhook", "accounts", "options", "change", "trip", "trip_back"} {
		asks(t, p, `{"do":"`+do+`"}`).ends(`{"failed":"the program has no answer to \"` + do + `\""}`)
	}
}

// Every name of the vendor's has a key of its own, and no two share one.
func TestASegmentOfAKey(t *testing.T) {
	for name, want := range map[string]string{
		"": "", "main-DB_1.2+3": "main-DB_1.2+3", "a b/c": "a~20b~2fc", "a~20b": "a~7e20b", "é:": "~c3~a9~3a",
	} {
		if got := module.KeySegment(name); got != want {
			t.Errorf("%q is %q, want %q", name, got, want)
		}
	}
}

// THE ENGINE WRITES THE SECRET WHERE THE PROGRAM LEFT ITS MARK, in the spelling of the body
// around it, and the program never has more than the mark.
func TestASecretInABody(t *testing.T) {
	const hooks = "https://api.example.com/hooks"
	mark := module.Secret("company.hook_secret")
	inside, err := json.Marshal(map[string]string{"X-Token": mark})
	if err != nil {
		t.Fatal(err)
	}
	outside, err := json.Marshal(map[string]string{"headers": string(inside), "url": "https://example.com/w"})
	if err != nil {
		t.Fatal(err)
	}
	const told = `{"secret":"company.hook_secret","in":"json"}`
	for name, c := range map[string]struct {
		kind string
		body []byte
		want string // of the request's body
	}{
		"in a form": {"application/x-www-form-urlencoded; charset=utf-8", []byte(url.Values{"secret": {mark}, "url": {"https://example.com/w"}}.Encode()),
			`["secret=",{"secret":"company.hook_secret","in":"form"},"&url=https%3A%2F%2Fexample.com%2Fw"]`},
		"in JSON":         {"application/json", []byte(`{"secret":"` + mark + `","url":"a"}`), `["{\"secret\":\"",` + told + `,"\",\"url\":\"a\"}"]`},
		"in JSON in JSON": {"application/json", outside, `["{\"headers\":\"{\\\"X-Token\\\":\\\"",` + told + `,"\\\"}\",\"url\":\"https://example.com/w\"}"]`},
		"twice":           {"", []byte(mark + mark), `[` + told + `,` + told + `]`},
		"beside bytes":    {"", slices.Concat([]byte{0xff}, []byte(mark), []byte{0xfe}), `[{"bytes":"/w=="},` + told + `,{"bytes":"/g=="}]`},
		"a word like it":  {"", []byte("secret-AAAA-6162-"), `["secret-AAAA-6162-"]`},
	} {
		t.Run(name, func(t *testing.T) {
			e := asks(t, does(func(_ context.Context, run *module.Run) (string, error) {
				resp, err := run.HTTP("company").Post(hooks, c.kind, bytes.NewReader(c.body))
				if err != nil {
					return "", err
				}
				return "", resp.Body.Close()
			}), asked)
			headers := `"headers":{"Content-Type":"` + c.kind + `"},`
			if c.kind == "" {
				headers = `"headers":{"Content-Type":""},`
			}
			e.hears(`{"call":1,"send":{"method":"POST","url":"` + hooks + `","as":"company",` + headers + `"body":` + c.want + `}}`)
			e.says(`{"result":1,"status":200,"outcome":"yes"}`)
			e.ends(`{"answer":{"output":""}}`)
		})
	}

	for name, does := range map[string]func(*http.Client) (*http.Response, error){
		"in an address": func(c *http.Client) (*http.Response, error) { return c.Get(hooks + "?secret=" + mark) },
		"in a header": func(c *http.Client) (*http.Response, error) {
			req := request(t.Context(), http.MethodPost, hooks, nil)
			req.Header.Set("X-Token", mark)
			return c.Do(req)
		},
	} {
		asks(t, tool(func(_ context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
			_, err := does(run.HTTP("company"))
			if err == nil || !strings.Contains(err.Error(), "a Secret stands in the body of a request alone") {
				t.Errorf("%s: %v", name, err)
			}
			return nil, nil
		}), asked).ends(`{"answer":{}}`)
	}
	const plain = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-"
	if other := module.Secret("company.other"); other == mark || strings.Trim(other, plain) != "" {
		t.Errorf("another's mark is %q", other)
	}
}

func TestTheWebhook(t *testing.T) {
	var got []string
	p := module.Program{Webhook: func(_ context.Context, _ *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
		who := "the company's"
		if q.Agent != nil {
			who = q.Agent.Name + "'s, of " + q.Agent.Settings.Text("team")
		}
		got = append(got, fmt.Sprintf("%s %s at %q, a test: %t", who, q.Want, q.Address, q.Test))
		if q.Want == module.WantGone || q.Agent != nil {
			return module.WebhookAnswer{}, nil
		}
		return module.WebhookAnswer{Keep: map[string]string{"hook": "w-1"}, Found: []module.Found{{Kind: module.IngressPending, Title: "Not proved", Said: "Nothing came yet."}}}, nil
	}}
	asks(t, p, `{"do":"webhook",`+base+`,"want":"kept","address":"https://example.com/w","test":true}`).ends(
		`{"answer":{"keep":{"hook":"w-1"},"found":[{"kind":"ingress_pending","title":"Not proved","said":"Nothing came yet."}]}}`)
	asks(t, p, `{"do":"webhook","want":"gone","address":"","test":false}`).ends(`{"answer":{}}`)
	asks(t, p, `{"do":"webhook","want":"kept","address":"https://example.com/w/ada","test":false,`+
		`"agent":{"handle":"ada","name":"Ada","settings":{"team":"shop"}}}`).ends(`{"answer":{}}`)
	if want := []string{`the company's kept at "https://example.com/w", a test: true`, `the company's gone at "", a test: false`,
		`Ada's, of shop kept at "https://example.com/w/ada", a test: false`}; !slices.Equal(got, want) {
		t.Errorf("the handler is asked for %q, want %q", got, want)
	}
}

// WHAT THE VENDOR TRIED IS SAID TRY BY TRY, one that came to no answer as well. A log with
// nothing in it is said to have none, since an answer without a list is no answer.
func TestWhatWasMissed(t *testing.T) {
	const (
		theCompanys = `"address":"https://crewlet.example.com/webhooks/tracker-eu"`
		adas        = `"address":"https://crewlet.example.com/webhooks/tracker-eu/ada","agent":{"handle":"ada","name":"Ada","settings":{"team":"shop"}}`
	)
	var (
		got   []string
		tries []module.Try
		sent  module.ResendAnswer
		err   error
	)
	about := func(q module.DeliveriesQuestion) string {
		who := "the company"
		if q.Agent != nil {
			who = q.Agent.Name + " of " + q.Agent.Settings.Text("team")
		}
		return who + " at " + q.Address
	}
	p := module.Program{
		Missed: func(_ context.Context, _ *module.Run, q module.MissedQuestion) ([]module.Try, error) {
			got = append(got, about(q.DeliveriesQuestion)+" since "+q.Since.Format(time.DateOnly))
			return tries, err
		},
		Resend: func(_ context.Context, _ *module.Run, q module.ResendQuestion) (module.ResendAnswer, error) {
			got = append(got, about(q.DeliveriesQuestion)+" by "+q.ID+" of "+q.Hook)
			return sent, err
		},
	}
	missed, resend := `{"do":"missed",`+base+`,"since":"2026-12-24T06:00:00Z",`, `{"do":"resend",`+base+`,"id":"t-2",`
	asks(t, p, missed+theCompanys+`}`).ends(`{"answer":{"tries":[]}}`)
	at := time.Date(2026, 12, 25, 3, 4, 5, 0, time.UTC)
	tries = []module.Try{{Delivery: "e-1", ID: "t-1", At: at}, {Delivery: "e-1", ID: "t-2", Hook: "h-1", At: at, Status: 503, Again: true}}
	asks(t, p, missed+adas+`}`).ends(`{"answer":{"tries":[{"delivery":"e-1","id":"t-1","at":"2026-12-25T03:04:05Z","status":0},` +
		`{"delivery":"e-1","id":"t-2","hook":"h-1","at":"2026-12-25T03:04:05Z","status":503,"again":true}]}}`)
	asks(t, p, resend+theCompanys+`}`).ends(`{"answer":{}}`)
	sent.Status, sent.Keep = new(0), map[string]string{"switched_on": "2026-12-25T03:04:05Z"}
	asks(t, p, resend+adas+`,"hook":"h-1"}`).ends(`{"answer":{"status":0,"keep":{"switched_on":"2026-12-25T03:04:05Z"}}}`)
	if want := []string{
		"the company at https://crewlet.example.com/webhooks/tracker-eu since 2026-12-24",
		"Ada of shop at https://crewlet.example.com/webhooks/tracker-eu/ada since 2026-12-24",
		"the company at https://crewlet.example.com/webhooks/tracker-eu by t-2 of ",
		"Ada of shop at https://crewlet.example.com/webhooks/tracker-eu/ada by t-2 of h-1",
	}; !slices.Equal(got, want) {
		t.Errorf("the handlers are asked about\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	err = &module.Refused{Said: "The key may not read this."}
	sent.Status, tries = nil, nil
	asks(t, p, missed+theCompanys+`}`).ends(`{"answer":{"tries":[],"refused":{"said":"The key may not read this."}}}`)
	asks(t, p, resend+theCompanys+`}`).ends(`{"answer":{"keep":{"switched_on":"2026-12-25T03:04:05Z"},"refused":{"said":"The key may not read this."}}}`)
	asks(t, module.Program{}, missed+theCompanys+`}`).ends(`{"failed":"the program has no answer to \"missed\""}`)
}

// WHAT AN EVENT LEAVES OUT: the delivery reaches the handler whole, and what was fetched is
// written as the engine reads it, with nothing beside a refusal.
func TestTheQuestionAboutAnEvent(t *testing.T) {
	const question = `{"do":"fetch",` + base + `,"event":3,"delivery":{"headers":{"X-Event":"comment"},"query":{"site":"acme"},"body":{"id":12345678901234567890}}}`
	fetched, refused := map[string]any{"text": "Look."}, error(nil)
	p := module.Program{Fetch: func(_ context.Context, _ *module.Run, q module.FetchQuestion) (module.FetchAnswer, error) {
		if d := q.Delivery; q.Event != 3 || q.Connection != "tracker-eu" || d.Headers["X-Event"] != "comment" || d.Query["site"] != "acme" ||
			string(d.Body) != `{"id":12345678901234567890}` {
			t.Errorf("the handler has %+v", q)
		}
		return module.FetchAnswer{Fetched: fetched}, refused
	}}
	asks(t, p, question).ends(`{"answer":{"fetched":{"text":"Look."}}}`)
	refused = &module.Refused{Said: "The comment is gone."}
	asks(t, p, question).ends(`{"answer":{"refused":{"said":"The comment is gone."}}}`)
	asks(t, module.Program{}, question).ends(`{"failed":"the program has no answer to \"fetch\""}`)
}

// A THREAD OF THE COMPANY'S CHAT: the question reaches the handler whole, and what the
// handler says is written as the engine reads it, with nothing beside a refusal.
func TestTheQuestionAboutAThread(t *testing.T) {
	const question = `{"do":"chat_thread",` + base + `,"agent":{"handle":"ada","name":"Ada","settings":{"team":"shop"}},"channel":"C-1","thread":"2.0","most":100}`
	p := module.Program{ChatThread: func(_ context.Context, _ *module.Run, q module.ChatThreadQuestion) (module.ChatThreadAnswer, error) {
		if q.Agent.Handle != "ada" || q.Agent.Settings.Text("team") != "shop" || q.Connection != "tracker-eu" || !q.Company.Has("region") ||
			q.Channel != "C-1" || q.Thread != "2.0" || q.Most != 100 {
			t.Errorf("the handler has %+v", q)
		}
		return module.ChatThreadAnswer{Older: 7, Short: true, Messages: []module.ChatMessage{
			{ID: "2.0", By: "u-7", Text: "The build is red.", Files: []string{"log.txt"}}, {ID: "2.4", Name: "Deploy bot"},
		}}, nil
	}}
	asks(t, p, question).ends(`{"answer":{"messages":[{"id":"2.0","by":"u-7","text":"The build is red.","files":["log.txt"]},` +
		`{"id":"2.4","name":"Deploy bot"}],"older":7,"short":true}}`)

	refuses := module.Program{ChatThread: func(context.Context, *module.Run, module.ChatThreadQuestion) (module.ChatThreadAnswer, error) {
		return module.ChatThreadAnswer{Older: 7}, &module.Refused{Said: "Ada is not in this channel."}
	}}
	asks(t, refuses, question).ends(`{"answer":{"refused":{"said":"Ada is not in this channel."}}}`)
	asks(t, module.Program{}, question).ends(`{"failed":"the program has no answer to \"chat_thread\""}`)
}

// THE PROJECTS OF THE COMPANY'S TRACKER: the question reaches the handler whole. One that
// finds none of them says so in an empty list, which is no missing answer.
func TestTheQuestionAboutProjects(t *testing.T) {
	const question = `{"do":"tracker_projects",` + base + `,"keys":["ENG","OPS"],"agents":[{"handle":"ada"}]}`
	var there []string
	var refused error
	p := module.Program{TrackerProjects: func(_ context.Context, _ *module.Run, q module.ProjectsQuestion) ([]string, error) {
		if !slices.Equal(q.Keys, []string{"ENG", "OPS"}) || len(q.Agents) != 1 || q.Connection != "tracker-eu" {
			t.Errorf("the handler has %+v", q)
		}
		return there, refused
	}}
	asks(t, p, question).ends(`{"answer":{"projects":[]}}`)
	there = []string{"ENG"}
	asks(t, p, question).ends(`{"answer":{"projects":["ENG"]}}`)
	refused = &module.Refused{Said: "The key may not list projects."}
	asks(t, p, question).ends(`{"answer":{"refused":{"said":"The key may not list projects."}}}`)
	asks(t, module.Program{}, question).ends(`{"failed":"the program has no answer to \"tracker_projects\""}`)
}

// THE COMPANY'S PAGES: each question reaches its handler whole, one that finds nothing says so
// in an empty list, which is no missing answer, and nothing stands beside a refusal.
func TestTheQuestionsAboutPages(t *testing.T) {
	const looks = base + `,"agents":[{"handle":"ada"}]`
	refused := &module.Refused{Said: "The key does not see it."}
	is := func(got []any, want string) {
		t.Helper()
		if fmt.Sprint(got) != want {
			t.Errorf("the handler has %v, want %s", got, want)
		}
	}
	none := module.Program{Knowledge: module.Knowledge{
		Search: func(_ context.Context, _ *module.Run, q module.KnowledgeSearchQuestion) ([]module.FoundPage, error) {
			is([]any{q.Connection, q.Agent.Handle, len(q.Agents), q.Text, q.Within, q.Most}, "[tracker-eu ada 0 deploy [ENG] 15]")
			return nil, nil
		},
		Pages: func(_ context.Context, _ *module.Run, q module.KnowledgePagesQuestion) (module.KnowledgePagesAnswer, error) {
			is([]any{q.Connection, len(q.Agents), q.Space}, "[tracker-eu 1 TS]")
			return module.KnowledgePagesAnswer{}, nil
		},
		Read: func(_ context.Context, _ *module.Run, q module.KnowledgeReadQuestion) ([]module.WikiPage, error) {
			is([]any{q.Connection, len(q.Agents), q.IDs, q.Most}, "[tracker-eu 1 [7 8] 65536]")
			return nil, nil
		},
		Spaces: func(_ context.Context, _ *module.Run, q module.KnowledgeSpacesQuestion) ([]string, error) {
			is([]any{q.Connection, len(q.Agents), q.Keys}, "[tracker-eu 1 [ENG OPS]]")
			return nil, nil
		},
	}}
	some := module.Program{Knowledge: module.Knowledge{
		Search: func(context.Context, *module.Run, module.KnowledgeSearchQuestion) ([]module.FoundPage, error) {
			return []module.FoundPage{{ID: "7", Space: "ENG", Title: "Deploying", URL: "https://wiki.example.com/7", Text: "Tag it.", Above: []string{"Runbooks"}}}, nil
		},
		Pages: func(context.Context, *module.Run, module.KnowledgePagesQuestion) (module.KnowledgePagesAnswer, error) {
			return module.KnowledgePagesAnswer{Pages: []module.ListedPage{{ID: "7", Title: "Deploying", Version: "3"}}}, nil
		},
		Read: func(context.Context, *module.Run, module.KnowledgeReadQuestion) ([]module.WikiPage, error) {
			return []module.WikiPage{{ID: "7", Space: "TS", Title: "Deploying", Version: "3", Text: "Tag it."}, {ID: "8", Gone: true}, {ID: "9", Space: "TS", Over: true}}, nil
		},
		Spaces: func(context.Context, *module.Run, module.KnowledgeSpacesQuestion) ([]string, error) {
			return []string{"ENG"}, nil
		},
	}}
	no := module.Program{Knowledge: module.Knowledge{
		Search: func(context.Context, *module.Run, module.KnowledgeSearchQuestion) ([]module.FoundPage, error) {
			return []module.FoundPage{{ID: "7"}}, refused
		},
		Pages: func(context.Context, *module.Run, module.KnowledgePagesQuestion) (module.KnowledgePagesAnswer, error) {
			return module.KnowledgePagesAnswer{Over: true}, refused
		},
		Read: func(context.Context, *module.Run, module.KnowledgeReadQuestion) ([]module.WikiPage, error) {
			return []module.WikiPage{{ID: "7"}}, refused
		},
		Spaces: func(context.Context, *module.Run, module.KnowledgeSpacesQuestion) ([]string, error) {
			return []string{"ENG"}, refused
		},
	}}
	for do, c := range map[string]struct{ question, none, some string }{
		"knowledge_search": {base + `,"agent":{"handle":"ada"},"text":"deploy","within":["ENG"],"most":15`, `{"pages":[]}`,
			`{"pages":[{"id":"7","space":"ENG","title":"Deploying","url":"https://wiki.example.com/7","text":"Tag it.","above":["Runbooks"]}]}`},
		"knowledge_pages": {looks + `,"space":"TS"`, `{"pages":[]}`, `{"pages":[{"id":"7","title":"Deploying","version":"3"}]}`},
		"knowledge_read": {looks + `,"ids":["7","8"],"most":65536`, `{"pages":[]}`,
			`{"pages":[{"id":"7","space":"TS","title":"Deploying","version":"3","text":"Tag it."},{"id":"8","gone":true},{"id":"9","space":"TS","over":true}]}`},
		"knowledge_spaces": {looks + `,"keys":["ENG","OPS"]`, `{"spaces":[]}`, `{"spaces":["ENG"]}`},
	} {
		question := `{"do":"` + do + `",` + c.question + `}`
		asks(t, none, question).ends(`{"answer":` + c.none + `}`)
		asks(t, some, question).ends(`{"answer":` + c.some + `}`)
		asks(t, no, question).ends(`{"answer":{"refused":{"said":"The key does not see it."}}}`)
		asks(t, module.Program{}, question).ends(`{"failed":"the program has no answer to \"` + do + `\""}`)
	}
	over := module.Program{Knowledge: module.Knowledge{Pages: func(context.Context, *module.Run, module.KnowledgePagesQuestion) (module.KnowledgePagesAnswer, error) {
		return module.KnowledgePagesAnswer{Pages: []module.ListedPage{{ID: "7"}}, Over: true}, nil
	}}}
	asks(t, over, `{"do":"knowledge_pages",`+looks+`,"space":"TS"}`).ends(`{"answer":{"over":true}}`)
}

// PAGES THAT ARE WRITTEN: a page that somebody saved since is said as the engine reads it, a
// page taken away says nothing, and a refusal stands alone.
func TestTheQuestionsThatWritePages(t *testing.T) {
	refused := &module.Refused{Said: "The page is locked."}
	program := func(page module.WrittenPage, says error) module.Program {
		return module.Program{Knowledge: module.Knowledge{
			Write: func(_ context.Context, _ *module.Run, q module.KnowledgeWriteQuestion) (module.WrittenPage, error) {
				got := fmt.Sprint(q.Connection, " ", q.ID, " ", q.Version, " ", q.Space, " ", q.Under, " ", q.Title, " ", q.Text, " ", q.Labels)
				if want := "tracker-eu 7 3 ENG 5 Deploying Tag it. [ops]"; got != want {
					t.Errorf("the handler has %s, want %s", got, want)
				}
				return page, says
			},
			Delete: func(_ context.Context, _ *module.Run, q module.KnowledgeDeleteQuestion) error {
				if q.ID != "7" {
					t.Errorf("the handler is to delete %q", q.ID)
				}
				return says
			},
			Pages: func(_ context.Context, _ *module.Run, q module.KnowledgePagesQuestion) (module.KnowledgePagesAnswer, error) {
				if got := fmt.Sprint(q.Titles, q.Label); got != "[Deploying]ops" {
					t.Errorf("the handler looks for %s", got)
				}
				return module.KnowledgePagesAnswer{}, says
			},
		}}
	}
	write := `{"do":"knowledge_write",` + base + `,"id":"7","version":"3","space":"ENG","under":"5","title":"Deploying","text":"Tag it.","labels":["ops"]}`
	remove := `{"do":"knowledge_delete",` + base + `,"id":"7"}`
	done := module.WrittenPage{ID: "7", Version: "4", URL: "https://wiki.example.com/7", Labels: []string{"ops"}}
	asks(t, program(done, nil), write).ends(`{"answer":{"id":"7","version":"4","url":"https://wiki.example.com/7","labels":["ops"]}}`)
	asks(t, program(done, fmt.Errorf("version 4: %w", module.ErrPageMoved)), write).ends(`{"answer":{"not_made":"moved"}}`)
	asks(t, program(done, refused), write).ends(`{"answer":{"refused":{"said":"The page is locked."}}}`)
	asks(t, program(done, nil), remove).ends(`{"answer":{}}`)
	asks(t, program(done, refused), remove).ends(`{"answer":{"refused":{"said":"The page is locked."}}}`)
	asks(t, program(done, nil), `{"do":"knowledge_pages",`+base+`,"space":"ENG","titles":["Deploying"],"label":"ops"}`).ends(`{"answer":{"pages":[]}}`)
	for do, question := range map[string]string{"knowledge_write": write, "knowledge_delete": remove} {
		asks(t, module.Program{}, question).ends(`{"failed":"the program has no answer to \"` + do + `\""}`)
	}
}

// THE COMPANY'S CODE: each question reaches its handler whole, and what the handler says of
// it is written as the engine reads it. A change that is not closed says no time.
func TestTheQuestionsAboutCode(t *testing.T) {
	const (
		about = base + `,"agent":{"handle":"ada","name":"Ada","short":"ada-fdee43","settings":{"team":"shop"}}`
		web   = about + `,"repository":"acme/web"`
	)
	asked := func(q module.CodeQuestion, what, want string) {
		t.Helper()
		if q.Agent.Handle != "ada" || q.Agent.Settings.Text("team") != "shop" || q.Connection != "tracker-eu" || !q.Company.Has("region") || what != want {
			t.Errorf("the handler has %s of %+v, want %s", what, q, want)
		}
	}
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	p := module.Program{Code: module.Code{
		Change: func(_ context.Context, _ *module.Run, q module.CodeChangeQuestion) (module.CodeChangeAnswer, error) {
			asked(q.CodeQuestion, fmt.Sprint(q.Repository, q.Number, q.Reviews, q.Files), "acme/web42 true false")
			return module.CodeChangeAnswer{
				Title: "Make it fast", State: module.CodeMerged, At: at, Author: "bo", Draft: true, Head: "a1", Base: "main", MergedAs: "b2", Labels: []string{"search"},
				Added: 3, Removed: 1, Merges: module.MergesHeld, Why: "A review is missing", WaitsFor: []string{"ana"}, Reviewed: []string{"cyd"},
				Approved: []string{"cyd"}, MergesItself: true, Paths: []string{"a.go"}, Whole: true,
			}, nil
		},
		Checks: func(_ context.Context, _ *module.Run, q module.CodeChecksQuestion) (module.CodeChecksAnswer, error) {
			asked(q.CodeQuestion, fmt.Sprint(q.Repository, q.Branch, q.Commit, q.Declared), "acme/webmaina1true")
			return module.CodeChecksAnswer{
				Required: []module.CodeRequired{{Name: "build", By: "app-7"}, {Name: "docs"}}, Unsaid: true,
				Reports: []module.CodeReport{{Name: "build", By: "app-7", Account: "builder", Result: module.CodeSkipped}, {Name: "docs", Result: module.CodePending}},
				Unread:  []module.CodeUnread{{Needs: "Statuses: read", Unnamed: true}},
			}, nil
		},
		Contains: func(_ context.Context, _ *module.Run, q module.CodeContainsQuestion) (bool, error) {
			asked(q.CodeQuestion, fmt.Sprint(q.Repository, q.Ancestor, q.Commit, q.Branch), "acme/webb2a1main")
			return false, nil
		},
		Merge: func(_ context.Context, _ *module.Run, q module.CodeMergeQuestion) (module.CodeMergeAnswer, error) {
			asked(q.CodeQuestion, fmt.Sprint(q.Repository, q.Number, q.Head, q.Method), "acme/web42a1squash")
			return module.CodeMergeAnswer{NotMade: module.NotMadeMoved}, nil
		},
		Repositories: func(_ context.Context, _ *module.Run, q module.CodeQuestion) ([]module.CodeRepository, error) {
			asked(q, "", "")
			return []module.CodeRepository{{Path: "acme/web", Branch: "main"}, {Path: "acme/old", Archived: true}}, nil
		},
		Branches: func(_ context.Context, _ *module.Run, q module.CodeBranchesQuestion) (module.CodeBranchesAnswer, error) {
			asked(q.CodeQuestion, q.Repository, "acme/web")
			return module.CodeBranchesAnswer{Branches: []string{"main"}, More: true}, nil
		},
	}}
	for question, answer := range map[string]string{
		`"do":"code_change",` + web + `,"number":42,"reviews":true,"files":false`: `{"title":"Make it fast","state":"merged","at":"2026-12-26T10:00:00Z","author":"bo",` +
			`"draft":true,"head":"a1","base":"main","merged_as":"b2","labels":["search"],"added":3,"removed":1,"merges":"held","why":"A review is missing",` +
			`"waits_for":["ana"],"reviewed":["cyd"],"approved":["cyd"],"merges_itself":true,"paths":["a.go"],"whole":true}`,
		`"do":"code_checks",` + web + `,"branch":"main","commit":"a1","declared":true`: `{"required":[{"name":"build","by":"app-7"},{"name":"docs"}],"unsaid":true,` +
			`"reports":[{"name":"build","by":"app-7","account":"builder","result":"skipped"},{"name":"docs","result":"pending"}],` +
			`"unread":[{"needs":"Statuses: read","unnamed":true}]}`,
		`"do":"code_contains",` + web + `,"ancestor":"b2","commit":"a1","branch":"main"`: `{"contains":false}`,
		`"do":"code_merge",` + web + `,"number":42,"head":"a1","method":"squash"`:        `{"not_made":"moved"}`,
		`"do":"code_repositories",` + about:                                              `{"repositories":[{"path":"acme/web","branch":"main"},{"path":"acme/old","archived":true}]}`,
		`"do":"code_branches",` + web:                                                    `{"branches":["main"],"more":true}`,
	} {
		asks(t, p, `{`+question+`}`).ends(`{"answer":` + answer + `}`)
	}

	open := module.Program{Code: module.Code{
		Change: func(context.Context, *module.Run, module.CodeChangeQuestion) (module.CodeChangeAnswer, error) {
			return module.CodeChangeAnswer{State: module.CodeOpen}, nil
		},
		Contains: func(context.Context, *module.Run, module.CodeContainsQuestion) (bool, error) {
			return false, &module.Refused{Said: "The app does not reach it."}
		},
	}}
	asks(t, open, `{"do":"code_change"}`).ends(`{"answer":{"state":"open"}}`)
	asks(t, open, `{"do":"code_contains"}`).ends(`{"answer":{"contains":false,"refused":{"said":"The app does not reach it."}}}`)
	for _, do := range []string{"code_repositories", "code_merge", "code_rename"} {
		asks(t, open, `{"do":"`+do+`"}`).ends(`{"failed":"the program has no answer to \"` + do + `\""}`)
	}
}
