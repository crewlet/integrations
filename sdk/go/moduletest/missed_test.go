package moduletest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	board  = "testdata/board.yaml"
	hooks  = "https://api.board.example.com/v1/hooks"
	events = "https://crewlet.example.com/webhooks/board"
)

// hook is one of the board's webhooks, with its log.
type hook struct {
	ID   string     `json:"id"`
	URL  string     `json:"url"`
	Sent []delivery `json:"sent"`
}

type delivery struct {
	ID    string    `json:"id"`
	Event string    `json:"event"`
	At    time.Time `json:"at"`
	Code  int       `json:"code"`
	Asked bool      `json:"asked"`
}

// boards is a program for the board that does nothing, but for what these two do.
func boards(
	missed func(context.Context, *module.Run, module.MissedQuestion) ([]module.Try, error),
	resend func(context.Context, *module.Run, module.ResendQuestion) (module.ResendAnswer, error),
) module.Program {
	p := idle()
	return module.Program{Webhook: p.Webhook, Accounts: p.Accounts, Change: p.Change, Missed: missed, Resend: resend}
}

// boarded is the engine for the board, with ada, whose app brings her events to her.
func boarded(t testing.TB, p moduletest.Program, vendor http.HandlerFunc) (*moduletest.Engine, *moduletest.Agent) {
	t.Helper()
	return boardedAt(t, board, p, vendor)
}

// boardedAt is that engine for a board which file defines.
func boardedAt(t testing.TB, file string, p moduletest.Program, vendor http.HandlerFunc) (*moduletest.Engine, *moduletest.Agent) {
	t.Helper()
	engine := moduletest.New(t, file, p, vendor)
	ada := &moduletest.Agent{Given: module.Values{"token": "adas-token", "app_secret": "adas-hook"}}
	engine.Given["key"], engine.Agents["ada"] = "company-key", ada
	return engine, ada
}

// reads has the board's answer to a request, with the credential of whose address q is about.
func reads(ctx context.Context, run *module.Run, q module.DeliveriesQuestion, method, at string, answer any) error {
	as := "company"
	if q.Agent != nil {
		as = "agent"
	}
	req, err := http.NewRequestWithContext(ctx, method, at, nil)
	if err != nil {
		return err
	}
	resp, err := run.HTTP(as).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: %s", method, at, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(answer)
}

// WHAT NOBODY TOOK IS SENT AGAIN, as a module's own test goes through it. Each address has
// the webhooks that lead there, read by whoever it is of, and one that leads elsewhere by
// now is not looked at.
func TestWhatNobodyTookIsSentAgain(t *testing.T) {
	since := time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC)
	at := since.Add(time.Hour)
	stand := map[string][]hook{
		"company-key": {
			{ID: "h-1", URL: events, Sent: []delivery{{"1", "e-1", at, 503, false}, {"2", "e-1", at.Add(time.Hour), 0, true}, {"3", "e-0", since.Add(-time.Hour), 503, false}}},
			{ID: "h-2", URL: events, Sent: []delivery{{"4", "e-2", at, 200, false}}},
			{ID: "h-3", URL: "https://old.example.com/webhooks/board", Sent: []delivery{{"5", "e-3", at, 503, false}}},
		},
		"adas-token": {{ID: "h-4", URL: events + "/ada", Sent: []delivery{{"6", "e-4", at, 502, false}}}},
	}
	var again []string
	vendor := func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.Method == http.MethodPost {
			again = append(again, key+" "+strings.TrimPrefix(r.URL.Path, "/v1/hooks/"))
			fmt.Fprint(w, `{"code":202}`)
			return
		}
		_ = json.NewEncoder(w).Encode(stand[key])
	}
	p := boards(func(ctx context.Context, run *module.Run, q module.MissedQuestion) ([]module.Try, error) {
		if within := q.Until.Sub(q.Now); within != 2*time.Minute {
			t.Errorf("the log is to be read in %s", within)
		}
		var all []hook
		if err := reads(ctx, run, q.DeliveriesQuestion, http.MethodGet, hooks, &all); err != nil {
			return nil, err
		}
		var tries []module.Try
		for _, h := range all {
			for _, d := range h.Sent {
				if h.URL == q.Address && !d.At.Before(q.Since) {
					tries = append(tries, module.Try{Delivery: d.Event, ID: d.ID, Hook: h.ID, At: d.At, Status: d.Code, Again: d.Asked})
				}
			}
		}
		return tries, nil
	}, func(ctx context.Context, run *module.Run, q module.ResendQuestion) (module.ResendAnswer, error) {
		if within := q.Until.Sub(q.Now); within != time.Minute {
			t.Errorf("it is to be sent again in %s", within)
		}
		var sent struct{ Code int }
		err := reads(ctx, run, q.DeliveriesQuestion, http.MethodPost, hooks+"/"+q.Hook+"/"+q.ID, &sent)
		return module.ResendAnswer{Status: new(sent.Code)}, err
	})

	engine, _ := boarded(t, p, vendor)
	for agent, want := range map[string][]module.Try{
		"": {
			{Delivery: "e-1", ID: "1", Hook: "h-1", At: at, Status: 503},
			{Delivery: "e-1", ID: "2", Hook: "h-1", At: at.Add(time.Hour), Again: true},
			{Delivery: "e-2", ID: "4", Hook: "h-2", At: at, Status: 200},
		},
		"ada": {{Delivery: "e-4", ID: "6", Hook: "h-4", At: at, Status: 502}},
	} {
		tries, err := engine.Missed(agent, since)
		if err != nil || !slices.Equal(tries, want) {
			t.Fatalf("%q missed %+v, %v, want %+v", agent, tries, err, want)
		}
		again = nil
		last := tries[len(tries)-1]
		sent, err := engine.Resend(agent, last)
		if err != nil || sent.Status == nil || *sent.Status != http.StatusAccepted {
			t.Errorf("%q: it is sent again with %+v, %v", agent, sent, err)
		}
		if key := map[string]string{"": "company-key", "ada": "adas-token"}[agent]; !slices.Equal(again, []string{key + " " + last.Hook + "/" + last.ID}) {
			t.Errorf("%q: the board was asked for %q, and the last try is %+v", agent, again, last)
		}
	}

	engine.Agents["ada"].Given["token"] = "another"
	if tries, err := engine.Missed("ada", since); err != nil || tries == nil || len(tries) > 0 {
		t.Errorf("a log with nothing in it is %#v, %v", tries, err)
	}
	// A definition that names no address has the company's.
	engine = moduletest.New(t, definedFrom(t, board, "  address: [agent, company]\n", ""), p, http.HandlerFunc(vendor))
	engine.Given["key"] = "company-key"
	if tries, err := engine.Missed("", since); err != nil || len(tries) != 3 {
		t.Errorf("the company missed %+v, %v", tries, err)
	}
}

// WHAT CHANGED AS AN EVENT WAS SENT AGAIN IS TOLD THE NEXT TIME, also where the board refused
// the event after that: of the company's webhook to every question, and of an agent's to
// those that are about the agent.
func TestWhatSendingAgainChangedIsTold(t *testing.T) {
	const today = "2026-12-27T05:00:00Z"
	var (
		refuses error
		told    []string
	)
	p := boards(func(_ context.Context, _ *module.Run, q module.MissedQuestion) ([]module.Try, error) {
		if told = []string{q.Company.Text("switched_on")}; q.Agent != nil {
			told = append(told, q.Agent.Settings.Text("switched_on"))
		}
		return nil, nil
	}, func(context.Context, *module.Run, module.ResendQuestion) (module.ResendAnswer, error) {
		return module.ResendAnswer{Keep: map[string]string{"switched_on": today}}, refuses
	})
	for agent, want := range map[string][]string{"": {today, ""}, "ada": {"", today}} {
		for _, refuses = range []error{nil, &module.Refused{Said: "The event is gone."}} {
			engine, _ := boarded(t, p, nobody)
			sent, err := engine.Resend(agent, module.Try{ID: "1"})
			if sent.Keep["switched_on"] != today || (err == nil) != (refuses == nil) {
				t.Errorf("%q: it is answered %+v, %v", agent, sent, err)
			}
			if _, err = engine.Missed("ada", time.Now()); err != nil || !slices.Equal(told, want) {
				t.Errorf("%q: the next question is told %q, %v, want %q", agent, told, err, want)
			}
		}
	}
}

// A LOG THAT LEAVES SOMETHING OUT IS A FAULT, as it is for the engine: a try that says
// nothing of its end would be sent again although it was taken.
func TestALogThatTheEngineDoesNotTake(t *testing.T) {
	const (
		untaken = "the engine does not take the answer: "
		at      = `"at":"2026-12-24T07:00:00Z"`
	)
	since := time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC)
	long := strings.Repeat("x", 257)
	tries := func(one string) string { return `{"tries":[{` + one + `}]}` }
	for name, c := range map[string]struct{ missed, resend, says string }{
		"none":                 {missed: `{}`, says: untaken + "it needs its tries, and an empty list where there are none"},
		"no delivery":          {missed: tries(`"id":"1",` + at + `,"status":0`), says: untaken + "it has a try without its delivery or its own id"},
		"no id":                {missed: tries(`"delivery":"e-1",` + at + `,"status":0`), says: untaken + "it has a try without its delivery or its own id"},
		"a long id":            {missed: tries(`"delivery":"` + long + `","id":"1",` + at + `,"status":0`), says: untaken + "it has a try without its delivery or its own id"},
		"a long webhook":       {missed: tries(`"delivery":"e-1","id":"1","hook":"` + long + `",` + at + `,"status":0`), says: untaken + "it has a try without its delivery or its own id"},
		"no time":              {missed: tries(`"delivery":"e-1","id":"1","status":0`), says: untaken + "it has a try that does not say when it was"},
		"no end":               {missed: tries(`"delivery":"e-1","id":"1",` + at), says: untaken + "it has a try that does not say what it was answered"},
		"an end that is none":  {missed: tries(`"delivery":"e-1","id":"1",` + at + `,"status":-1`), says: untaken + "it has a try that does not say what it was answered"},
		"another word":         {missed: tries(`"delivery":"e-1","id":"1",` + at + `,"status":0,"event":"card.late"`), says: "the engine does not take the answer"},
		"too many":             {missed: `{"tries":[` + strings.TrimSuffix(strings.Repeat(`{"delivery":"e-1","id":"1",`+at+`,"status":0},`, 1001), ",") + `]}`, says: untaken + "it has 1001 tries, and the most is 1000"},
		"older than asked":     {missed: tries(`"delivery":"e-1","id":"1","at":"2026-12-24T06:59:59Z","status":0`), says: "the engine asked for what there was since 2026-12-24T07:00:00Z, and this try is older"},
		"in another zone":      {missed: tries(`"delivery":"e-1","id":"1","at":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `","status":0`), says: "this try is yet to be made by its time"},
		"a refusal":            {missed: `{"refused":{"said":"The key may not read this."}}`, says: "The key may not read this."},
		"sent, and refused":    {resend: `{"refused":{"said":"It is gone."}}`, says: "It is gone."},
		"sent, with an answer": {resend: `{"status":99,"keep":{"switched_on":"today"}}`, says: untaken + "its status is 99"},
		"a no without a word":  {resend: `{"refused":{"said":""},"keep":{"switched_on":"today"}}`, says: untaken + "it refuses without a word about why"},
		"the company's kept":   {resend: `{"keep":{"hook_secret":"today"}}`, says: `the engine keeps no "hook_secret" for the program`},
		"a secret kept":        {resend: `{"keep":{"token":"today"}}`, says: `"token" is a secret, which the engine kept as the request brought it: leave it out of keep`},
		"sent":                 {resend: `{}`},
		"sent, and no answer":  {resend: `{"status":0}`},
	} {
		says := c.missed
		if says == "" {
			says = c.resend
		}
		engine, ada := boarded(t, script(`{"answer":`+says+`}`), nobody)
		_, err := engine.Missed("", since)
		if c.missed == "" {
			var sent module.ResendAnswer
			if sent, err = engine.Resend("ada", module.Try{ID: "1"}); (sent.Status != nil) != strings.Contains(says, `"status":0`) || len(ada.Given) != 2 {
				t.Errorf("%s: it was answered %v, and ada has %v", name, sent.Status, ada.Given)
			}
		}
		if (err == nil) != (c.says == "") || err != nil && !strings.HasPrefix(err.Error(), c.says) {
			t.Errorf("%s: %v, want %q", name, err, c.says)
		}
	}
}

// WHAT THE ENGINE NEVER ASKS IS AN ERROR: about an address that there is not, or at which it
// could take nothing.
func TestWhereTheEngineMissesNothing(t *testing.T) {
	p := boards(
		func(ctx context.Context, run *module.Run, q module.MissedQuestion) ([]module.Try, error) {
			return nil, reads(ctx, run, q.DeliveriesQuestion, http.MethodPost, hooks, nil)
		},
		func(context.Context, *module.Run, module.ResendQuestion) (module.ResendAnswer, error) {
			return module.ResendAnswer{}, nil
		})
	const missing = "the engine has nothing sent again that it could not prove, and "
	for name, c := range map[string]struct {
		agent    string
		old, now string // what is another way in the definition
		change   func(*moduletest.Engine, *moduletest.Agent)
		says     string
	}{
		"nobody of the name": {agent: "bob", says: `there is no agent "bob"`},
		"an agent that is off": {agent: "ada", change: func(_ *moduletest.Engine, ada *moduletest.Agent) { ada.Off = true },
			says: "the connection is turned off for ada, so nothing is done there as this agent"},
		"without its token": {agent: "ada", change: func(_ *moduletest.Engine, ada *moduletest.Agent) { delete(ada.Given, "token") },
			says: "ada has no token yet, so nothing is done there as this agent"},
		"without its secret": {agent: "ada", change: func(_ *moduletest.Engine, ada *moduletest.Agent) { delete(ada.Given, "app_secret") },
			says: missing + "agent.app_secret is not there"},
		"without the company's": {old: "secret: true, make: token", now: "secret: true, by: program", says: missing + "company.hook_secret is not there"},
		"nowhere to be reached": {change: func(e *moduletest.Engine, _ *moduletest.Agent) { e.Addresses.Webhook = "" },
			says: "the engine misses nothing while it has no address that a vendor reaches"},
		"the company's alone": {agent: "ada", old: "address: [agent, company]", now: "address: company",
			says: "webhook.address has no agent, so nothing is delivered there"},
		"nobody's named":    {agent: "ada", old: "  address: [agent, company]\n", says: "webhook.address has no agent, so nothing is delivered there"},
		"the agents' alone": {old: "address: [agent, company]", now: "address: agent", says: "webhook.address has no company, so nothing is delivered there"},
	} {
		engine := moduletest.New(t, definedFrom(t, board, c.old, c.now), p, http.HandlerFunc(nobody))
		ada := &moduletest.Agent{Given: module.Values{"token": "adas-token", "app_secret": "adas-hook"}}
		engine.Given["key"], engine.Agents["ada"] = "company-key", ada
		if c.change != nil {
			c.change(engine, ada)
		}
		_, missed := engine.Missed(c.agent, time.Now())
		_, resent := engine.Resend(c.agent, module.Try{ID: "1"})
		for what, err := range map[string]error{"missed": missed, "resend": resent} {
			if err == nil || err.Error() != c.says {
				t.Errorf("%s, %s: %v, want %s", name, what, err, c.says)
			}
		}
	}

	engine, _ := boarded(t, p, nobody)
	if _, err := engine.Missed("", time.Now()); err == nil || !strings.Contains(err.Error(), `the question "missed" only looks`) {
		t.Errorf("a look that has something sent again ends with %v", err)
	}
	if _, err := racks(t, idle(), http.HandlerFunc(nobody)).Missed("", time.Now()); err == nil ||
		err.Error() != "the definition has no webhook.missed, so the engine does not ask for it" {
		t.Errorf("a definition whose vendor keeps none: %v", err)
	}
}

// THE COMPANY'S WEBHOOK SIGNS WITH THE COMPANY'S SECRET where the agents have others.
func TestTheCompanysWebhookBesideTheAgents(t *testing.T) {
	secret := module.Secret("company.hook_secret")
	var got, mark string
	p := boards(
		func(context.Context, *module.Run, module.MissedQuestion) ([]module.Try, error) { return nil, nil },
		func(context.Context, *module.Run, module.ResendQuestion) (module.ResendAnswer, error) {
			return module.ResendAnswer{}, nil
		})
	p.Webhook = func(_ context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
		mark = q.Fingerprint
		resp, err := run.HTTP("company").Post(hooks, "application/x-www-form-urlencoded", strings.NewReader("secret="+secret))
		if err != nil {
			return module.WebhookAnswer{}, err
		}
		return module.WebhookAnswer{Found: []module.Found{{Kind: module.DeliveriesMissed, Title: "Events are lost", Said: "The board had switched the webhook off."}}},
			resp.Body.Close()
	}
	engine, _ := boarded(t, p, func(_ http.ResponseWriter, r *http.Request) { got = r.FormValue("secret") })
	answer, err := engine.Webhook("", module.WantKept, events, false)
	if err != nil || len(answer.Found) != 1 || got == "" || got != engine.Given["hook_secret"] || len(mark) != 12 {
		t.Errorf("the board is told %q with the fingerprint %q, and the engine has %v: %+v, %v", got, mark, engine.Given["hook_secret"], answer, err)
	}
}

// A LOG WITHOUT ITS TWO HANDLERS would fail only once something was missed. What a person
// does at the vendor, for either address, asks nothing of the program.
func TestADefinitionWithALogAndItsProgram(t *testing.T) {
	full := boards(
		func(context.Context, *module.Run, module.MissedQuestion) ([]module.Try, error) {
			return nil, errors.New("asked")
		},
		func(context.Context, *module.Run, module.ResendQuestion) (module.ResendAnswer, error) {
			return module.ResendAnswer{}, nil
		})
	looks, sends := full, full
	looks.Resend, sends.Missed = nil, nil
	for _, c := range []struct {
		program  module.Program
		old, now string // what is another way in the definition
		want     string
	}{
		{program: full},
		{program: full, old: "  proof:\n", now: "  steps: {agent: [Open the app., Paste the address.]}\n  proof:\n"},
		{program: looks, want: "webhook.missed is by: program, and the program has no Resend"},
		{program: sends, want: "webhook.missed is by: program, and the program has no Missed"},
		{program: full, old: "  missed: {by: program, horizon: 72h, pace: 2s}\n", want: "the program has Missed, and webhook.missed is not by: program\n" +
			"the program has Resend, and webhook.missed is not by: program"},
	} {
		at := definedFrom(t, board, c.old, c.now)
		failed := make(chan string, 1)
		go func() {
			defer close(failed)
			moduletest.New(&fatal{TB: t, said: failed}, at, c.program, nil)
		}()
		if said := strings.TrimPrefix(<-failed, at+": "); said != c.want {
			t.Errorf("it says\n%s\nwant\n%s", said, c.want)
		}
	}
}
