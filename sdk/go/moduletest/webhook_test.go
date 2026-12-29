package moduletest_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// THE WEBHOOK OF EACH AGENT'S OWN APP IS THE PROGRAM'S TOO. It is read and set with that
// agent's credential, follows the engine to another address, and has the secret that the
// engine made for this agent. What is kept of it is kept for this agent.
func TestAnAgentsWebhookIsSetAsTheAgent(t *testing.T) {
	const app = "https://api.board.example.com/v1/app/hook"
	type hook struct{ ID, URL, Mark, Secret string }
	var (
		stand   = map[string]hook{}
		changed []string
		asked   []module.WebhookQuestion
	)
	p := boards(nothingMissed, nothingSent)
	p.Webhook = func(_ context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
		asked = append(asked, q)
		as, place := "company", "company.hook_secret"
		if q.Agent != nil {
			as, place = "agent", "agent.app_secret"
		}
		resp, err := run.HTTP(as).Get(app)
		if err != nil {
			return module.WebhookAnswer{}, err
		}
		defer resp.Body.Close()
		var there hook
		if err = json.NewDecoder(resp.Body).Decode(&there); err != nil || there.URL == q.Address && there.Mark == q.Fingerprint {
			return module.WebhookAnswer{}, err
		}
		if q.Test {
			return module.WebhookAnswer{Found: []module.Found{{Kind: module.IngressPending, Title: "It leads elsewhere", Said: "It is set the next time."}}}, nil
		}
		body, err := json.Marshal(map[string]string{"url": q.Address, "mark": q.Fingerprint, "secret": module.Secret(place)})
		if err != nil {
			return module.WebhookAnswer{}, err
		}
		set, err := run.HTTP(as).Post(app, "application/json", strings.NewReader(string(body)))
		if err != nil {
			return module.WebhookAnswer{}, err
		}
		defer set.Body.Close()
		said, err := io.ReadAll(set.Body)
		if !strings.Contains(string(said), `"Secret":"[withheld]"`) {
			t.Errorf("the program reads %s", said)
		}
		return module.WebhookAnswer{Keep: map[string]string{"switched_on": "today"}}, err
	}
	engine := moduletest.New(t, agentsOwn(t, "make: token"), p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.Method == http.MethodPost {
			var set hook
			_ = json.NewDecoder(r.Body).Decode(&set)
			stand[who], changed = set, append(changed, who)
			_ = json.NewEncoder(w).Encode(set)
			return
		}
		shown := stand[who]
		shown.Secret = ""
		_ = json.NewEncoder(w).Encode(shown)
	}))
	engine.Given["key"] = "company-key"
	for _, handle := range []string{"ada", "bob"} {
		engine.Agents[handle] = &moduletest.Agent{Given: module.Values{"token": handle + "s-token"}}
	}
	sees := func(what, handle, address string, test bool, want ...string) module.WebhookAnswer {
		t.Helper()
		changed = nil
		answer, err := engine.Webhook(handle, module.WantKept, address, test)
		if err != nil || !slices.Equal(changed, want) {
			t.Errorf("%s: the webhooks of %q are set, %v, want %q", what, changed, err, want)
		}
		return answer
	}
	if answer := sees("a look", "ada", events+"/ada", true); len(answer.Found) != 1 {
		t.Errorf("a look finds %+v", answer.Found)
	}
	sees("the first time", "ada", events+"/ada", false, "adas-token")
	sees("the next time", "ada", events+"/ada", false)
	sees("another's", "bob", events+"/bob", false, "bobs-token")
	sees("the company's", "", events, false, "company-key")
	sees("once the engine moved", "ada", "https://new.example.com/ada", false, "adas-token")
	before := asked[len(asked)-1]
	engine.Agents["ada"].Given["app_secret"] = "another-one-for-ada"
	sees("with another secret", "ada", "https://new.example.com/ada", false, "adas-token")

	last := asked[len(asked)-1]
	if a := last.Agent; a == nil || a.Handle != "ada" || a.Name != "Ada" || a.Settings["app_secret"] != true || a.Settings.Text("switched_on") != "today" {
		t.Errorf("the program is asked about %+v", a)
	}
	if len(last.Fingerprint) != 12 || last.Fingerprint == before.Fingerprint {
		t.Errorf("another secret has the fingerprint %q, and the first %q", last.Fingerprint, before.Fingerprint)
	}
	if company := asked[4]; company.Agent != nil || company.Address != events || len(company.Fingerprint) != 12 || company.Fingerprint == asked[3].Fingerprint {
		t.Errorf("for the company's the program is asked %+v", company)
	}
	for who, given := range map[string]module.Values{"adas-token": engine.Agents["ada"].Given, "bobs-token": engine.Agents["bob"].Given} {
		if stand[who].Secret == "" || stand[who].Secret != given["app_secret"] || given["switched_on"] != "today" {
			t.Errorf("the vendor has %+v for %s, and the engine %v", stand[who], who, given)
		}
	}
	if stand["company-key"].Secret != engine.Given["hook_secret"] {
		t.Errorf("the vendor has %+v for the company, and the engine %v", stand["company-key"], engine.Given)
	}
}

func nothingMissed(context.Context, *module.Run, module.MissedQuestion) ([]module.Try, error) {
	return nil, nil
}

func nothingSent(context.Context, *module.Run, module.ResendQuestion) (module.ResendAnswer, error) {
	return module.ResendAnswer{}, nil
}

// agentsOwn is the board's definition where the secret of an agent's app comes this way.
func agentsOwn(t *testing.T, brought string) string {
	t.Helper()
	const app = "app_secret: {label: Webhook secret of its app, secret: true, "
	return definedFrom(t, board, app+"by: program}", app+brought+"}")
}

// WHAT THE ENGINE NEVER ASKS IS AN ERROR: about an address that there is not, or that a
// person gives the vendor, and as an agent that can't sign in.
func TestWhichWebhooksTheEngineAsksFor(t *testing.T) {
	const register = "  register: {by: program}\n"
	byHand := func(whose string) string { return register + "  steps: {" + whose + ": [Paste the address.]}\n" }
	for name, c := range map[string]struct {
		agent    string
		old, now string // what is another way in the definition
		want     module.Want
		address  string
		change   func(ada *moduletest.Agent)
		says     string
		unproven bool // whether it is asked, and leaves the proof without its secret
	}{
		"an agent's":                        {agent: "ada"},
		"the company's":                     {},
		"an agent's, the other by a person": {agent: "ada", old: register, now: byHand("company")},
		"an agent's, by a person": {agent: "ada", old: register, now: byHand("agent"),
			says: "webhook.steps has a person give the vendor this address, so the engine does not ask for it"},
		"the company's, by a person": {old: register, now: byHand("company"),
			says: "webhook.steps has a person give the vendor this address, so the engine does not ask for it"},
		"the company's, the other by a person": {old: register, now: byHand("agent")},
		"where only the company has one": {agent: "ada", old: "address: [agent, company]", now: "address: company",
			says: "webhook.address has no agent, so nothing is delivered there"},
		"where only the agents have one": {old: "address: [agent, company]", now: "address: agent",
			says: "webhook.address has no company, so nothing is delivered there"},
		"nobody's of the name": {agent: "bob", says: `there is no agent "bob"`},
		"of an agent that is off": {agent: "ada", change: func(ada *moduletest.Agent) { ada.Off = true },
			says: "the connection is turned off for ada, so nothing is done there as this agent"},
		"of an agent without an account": {agent: "ada", change: func(ada *moduletest.Agent) { delete(ada.Given, "token") },
			says: "ada has no token yet, so nothing is done there as this agent"},
		"of an agent with one of two tokens": {agent: "ada", old: "    app_secret:", now: "    second: {label: Second, secret: true, by: program}\n    app_secret:"},
		"of an app that was made without one": {agent: "ada", change: func(ada *moduletest.Agent) { delete(ada.Given, "app_secret") }, unproven: true,
			says: "the answer says that all is as wanted, and nobody has kept agent.app_secret, which webhook.proof reads, so the engine would refuse every delivery: " +
				"have the request that brings it keep it (module.Keep)"},
		"an agent's to go, and its account too": {agent: "ada", want: module.WantGone,
			says: "the engine has no agent's webhook go whose account the program makes: it goes with that"},
		"an agent's, nowhere": {agent: "ada", address: "-", says: "the engine asks for no webhook without a public address"},
	} {
		p := boards(nothingMissed, nothingSent)
		asked := 0
		p.Webhook = func(context.Context, *module.Run, module.WebhookQuestion) (module.WebhookAnswer, error) {
			asked++
			return module.WebhookAnswer{}, nil
		}
		engine := moduletest.New(t, definedFrom(t, board, c.old, c.now), p, http.HandlerFunc(nobody))
		ada := &moduletest.Agent{Given: module.Values{"token": "adas-token", "app_secret": "adas-hook"}}
		engine.Given["key"], engine.Agents["ada"] = "company-key", ada
		if c.change != nil {
			c.change(ada)
		}
		if c.want == "" {
			c.want = module.WantKept
		}
		address := events
		if c.address == "-" {
			address = ""
		}
		_, err := engine.Webhook(c.agent, c.want, address, false)
		if (err == nil) != (c.says == "") || err != nil && err.Error() != c.says {
			t.Errorf("%s: %v, want %q", name, err, c.says)
		}
		if (asked == 1) != (c.says == "" || c.unproven) {
			t.Errorf("%s: the program is asked %d times", name, asked)
		}
	}
}

// WHAT PROVES THE EVENTS MAY BE MISSING where the answer says what is in the way, by what
// it finds or by a refusal: then somebody knows that no event arrives.
func TestAWebhookWithoutItsProofSaysWhy(t *testing.T) {
	found := []module.Found{{Kind: module.IngressBlocked, Title: "No events arrive", Said: "The app is turned off."}}
	for name, c := range map[string]struct {
		answer  module.WebhookAnswer
		refused error
		want    string
	}{
		"found":   {answer: module.WebhookAnswer{Found: found}},
		"refused": {refused: &module.Refused{Said: "The app is gone."}, want: "The app is gone."},
	} {
		p := boards(nothingMissed, nothingSent)
		p.Webhook = func(context.Context, *module.Run, module.WebhookQuestion) (module.WebhookAnswer, error) {
			return c.answer, c.refused
		}
		engine := moduletest.New(t, "testdata/board.yaml", p, http.HandlerFunc(nobody))
		engine.Given["key"], engine.Agents["ada"] = "company-key", &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
		if _, err := engine.Webhook("ada", module.WantKept, events, false); (err == nil) != (c.want == "") || err != nil && err.Error() != c.want {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// AN AGENT'S WEBHOOK GOES WITH THE AGENT WHERE A PERSON MADE ITS ACCOUNT: the program is asked for
// it while the agent's secrets are there to sign with, whether the agent is off by then or has left
// the company, which leaves none of its other answers.
func TestAnAgentsWebhookGoesWithTheAgent(t *testing.T) {
	const pasted, made = `  settings:
    bot: {kind: text, label: Bot}
    token: {kind: secret, label: Token}
  keeps:
    app_secret: {label: Webhook secret of its app, secret: true, make: token}
`, `  keeps:
    token: {label: Token, secret: true, by: program}
    app_secret: {label: Webhook secret of its app, secret: true, by: program}
`
	byHand := definedFrom(t, definedFrom(t, board, made, pasted), "  access:\n    by: program\n", "")
	for name, c := range map[string]struct {
		ada     *moduletest.Agent
		address string
		refuses error
		says    string
		knows   module.Values // what the program is told that was given for her
	}{
		"as she is on": {ada: &moduletest.Agent{Given: module.Values{"bot": "B7", "token": "adas-token", "switched_on": "today"}}, address: events + "/ada",
			knows: module.Values{"bot": "B7", "token": true, "app_secret": true, "switched_on": "today"}},
		"turned off": {ada: &moduletest.Agent{Off: true, Given: module.Values{"bot": "B7", "token": "adas-token"}}, address: events + "/ada",
			knows: module.Values{"bot": "B7", "token": true, "app_secret": true}},
		"left the company": {ada: &moduletest.Agent{Off: true, Given: module.Values{"token": "adas-token"}}, address: events + "/ada",
			knows: module.Values{"token": true, "app_secret": true}},
		"no public address any more": {ada: &moduletest.Agent{Off: true, Given: module.Values{"token": "adas-token"}},
			knows: module.Values{"token": true, "app_secret": true}},
		"refused": {ada: &moduletest.Agent{Off: true, Given: module.Values{"token": "adas-token"}}, address: events + "/ada",
			refuses: &module.Refused{Said: "It is locked."}, says: "It is locked.", knows: module.Values{"token": true, "app_secret": true}},
		"without her token": {ada: &moduletest.Agent{Off: true, Given: module.Values{"bot": "B7"}}, address: events + "/ada",
			says: "the engine asks for nothing as ada any more: token has no answer"},
		"given what nobody can give": {ada: &moduletest.Agent{Off: true, Given: module.Values{"token": "adas-token", "colour": "red"}}, address: events + "/ada",
			says: "the engine asks for nothing as ada any more: colour is no name of the definition's"},
	} {
		var asked []module.WebhookQuestion
		signed := ""
		p := boards(nothingMissed, nothingSent)
		p.Accounts, p.Change = nil, nil
		p.Webhook = func(ctx context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
			asked = append(asked, q)
			req, err := http.NewRequestWithContext(ctx, http.MethodDelete, hooks+"/7", nil)
			if err != nil {
				return module.WebhookAnswer{}, err
			}
			resp, err := run.HTTP("agent").Do(req)
			if err != nil {
				return module.WebhookAnswer{}, err
			}
			_ = resp.Body.Close()
			return module.WebhookAnswer{}, c.refuses
		}
		engine := moduletest.New(t, byHand, p, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			signed = r.Method + " " + r.URL.Path + " " + r.Header.Get("Authorization")
		}))
		engine.Given["key"], engine.Agents["ada"] = "company-key", c.ada
		_, err := engine.Webhook("ada", module.WantGone, c.address, false)
		if (err == nil) != (c.says == "") || err != nil && err.Error() != c.says {
			t.Errorf("%s: %v, want %q", name, err, c.says)
		}
		if c.knows == nil {
			if asked != nil || signed != "" {
				t.Errorf("%s: the program is asked %+v, and the vendor %q", name, asked, signed)
			}
			continue
		}
		if len(asked) != 1 || asked[0].Want != module.WantGone || asked[0].Address != c.address || asked[0].Test || asked[0].Fingerprint != "" ||
			asked[0].Agent == nil || asked[0].Agent.Handle != "ada" || !maps.Equal(asked[0].Agent.Settings, c.knows) {
			t.Errorf("%s: the program is asked %+v", name, asked)
		}
		if signed != "DELETE /v1/hooks/7 Bearer adas-token" {
			t.Errorf("%s: the vendor got %q", name, signed)
		}
	}
}

// WHAT IS SAID AT AN AGENT'S ADDRESS IS OF THAT AGENT: its own ids, no setting of the
// company's, and no secret but the one that the engine made for its app.
func TestWhatIsSaidOfAnAgentsWebhook(t *testing.T) {
	var (
		answer  module.WebhookAnswer
		refuses error
		tells   string // the place of the secret that a request has in its body, if any
	)
	p := boards(nothingMissed, nothingSent)
	p.Webhook = func(_ context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
		if tells != "" {
			resp, err := run.HTTP("agent").Post(hooks, "application/x-www-form-urlencoded", strings.NewReader("secret="+module.Secret(tells)))
			if err != nil {
				return module.WebhookAnswer{}, err
			}
			_ = resp.Body.Close()
		}
		if q.Fingerprint != "" != (tells != "") {
			return module.WebhookAnswer{}, fmt.Errorf("the fingerprint is %q", q.Fingerprint)
		}
		return answer, refuses
	}
	found := func(about string) []module.Found {
		return []module.Found{{Kind: module.DeliveriesMissed, Title: "Events are lost", Said: "It was off.", About: about}}
	}
	for name, c := range map[string]struct {
		brought string // how the secret of its app comes
		tells   string
		answer  module.WebhookAnswer
		refuses error
		says    string
	}{
		"found":       {answer: module.WebhookAnswer{Found: found("")}},
		"about a key": {answer: module.WebhookAnswer{Found: found("key")}, says: "the engine does not take the answer: it finds something about a setting of the company's, and was asked about an agent's address: leave about out"},
		"a secret":    {answer: module.WebhookAnswer{Keep: map[string]string{"token": "x"}}, says: `"token" is a secret, which the engine kept as the request brought it: leave it out of keep`},
		"a name of the company's": {answer: module.WebhookAnswer{Keep: map[string]string{"hook_secret": "x"}},
			says: `the engine keeps no "hook_secret" for the program: write by: program where the definition keeps it`},
		"refused":                         {answer: module.WebhookAnswer{Keep: map[string]string{"switched_on": "today"}}, refuses: &module.Refused{Said: "The app is suspended."}, says: "The app is suspended."},
		"the secret that the engine made": {brought: "make: token", tells: "agent.app_secret"},
		"the company's secret": {brought: "make: token", tells: "company.hook_secret",
			says: `"company.hook_secret" is written into no body: only agent.app_secret is, which the engine made for the vendor`},
		"a secret that the program brought": {tells: "agent.app_secret", says: `the question "webhook" has no secret to write into a body` + makes},
	} {
		if c.brought == "" {
			c.brought = "by: program"
		}
		engine := moduletest.New(t, agentsOwn(t, c.brought), p, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		ada := &moduletest.Agent{Given: module.Values{"token": "adas-token", "app_secret": "adas-hook"}}
		engine.Given["key"], engine.Agents["ada"] = "company-key", ada
		answer, refuses, tells = c.answer, c.refuses, c.tells
		got, err := engine.Webhook("ada", module.WantKept, events+"/ada", false)
		if (err == nil) != (c.says == "") || err != nil && !strings.HasSuffix(err.Error(), c.says) {
			t.Errorf("%s: %v, want %q", name, err, c.says)
		}
		if err == nil && len(got.Found) != len(c.answer.Found) {
			t.Errorf("%s: it finds %+v", name, got.Found)
		}
		if kept := c.answer.Keep["switched_on"]; ada.Given.Text("switched_on") != kept || engine.Given["switched_on"] != nil {
			t.Errorf("%s: kept is %v for ada and %v for the company, want %q for ada", name, ada.Given["switched_on"], engine.Given["switched_on"], kept)
		}
	}
}
