package moduletest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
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
	rack  = "testdata/rack.yaml"
	users = "https://api.rack.example.com/v1/users"
)

// idle is a program with a handler for all that the rack's has, none of which does
// anything.
func idle() module.Program {
	return module.Program{
		Webhook: func(context.Context, *module.Run, module.WebhookQuestion) (module.WebhookAnswer, error) {
			return module.WebhookAnswer{}, nil
		},
		Accounts: func(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
			return module.EachAgent(ctx, run, q.Agents, func(context.Context, *module.Run, module.Member) (module.Account, error) {
				return module.Account{}, nil
			}), nil
		},
		Options: func(context.Context, *module.Run, module.OptionsQuestion) (module.OptionsAnswer, error) {
			return module.OptionsAnswer{}, nil
		},
		Change: func(context.Context, *module.Run, module.ChangeQuestion) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{}, nil
		},
		Checks: map[string]module.Check{"build": {
			Read: func(context.Context, *module.Run, module.CheckQuestion) (module.CheckAnswer, error) {
				return module.CheckAnswer{}, nil
			},
			Holds: func(context.Context, *module.Run, module.HoldsQuestion) (bool, error) { return true, nil },
		}},
		Atlas: map[string]module.AtlasPart{"servers": nothing, "names": nothing},
	}
}

func nothing(context.Context, *module.Run, module.AtlasQuestion) (module.AtlasAnswer, error) {
	return module.AtlasAnswer{}, nil
}

// tells is a part of the atlas with these entries.
func tells(all ...module.Entry) module.AtlasPart {
	return func(context.Context, *module.Run, module.AtlasQuestion) (module.AtlasAnswer, error) {
		return module.AtlasAnswer{Entries: all}, nil
	}
}

// racks is the engine for the rack, with what has to be given.
func racks(t testing.TB, p moduletest.Program, vendor http.Handler) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, rack, p, vendor)
	engine.Given["key"] = "company-key"
	return engine
}

// staff is a vendor that has users, each with its tokens.
type staff struct {
	mu    sync.Mutex
	users map[string]*user
	made  int
	asked []string // each request that may change something
}

type user struct {
	ID     string            `json:"id"`
	Name   string            `json:"name"`
	Level  string            `json:"level"`
	On     bool              `json:"on"`
	Tokens map[string]string `json:"-"` // each token's id, by the token
}

func (s *staff) id(of string) string {
	s.made++
	return fmt.Sprintf("%s-%d", of, s.made)
}

func (s *staff) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method != http.MethodGet {
		s.asked = append(s.asked, r.Method+" "+r.URL.Path)
	}
	signed := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/"), "/")
	if parts[0] == "me" {
		for _, u := range s.users {
			if _, is := u.Tokens[signed]; is && u.On {
				if r.Method == http.MethodDelete { // one of its own tokens
					s.asked[len(s.asked)-1] += " with " + signed
					maps.DeleteFunc(u.Tokens, func(_, id string) bool { return id == parts[2] })
				}
				_ = json.NewEncoder(w).Encode(u)
				return
			}
		}
	}
	if signed != "company-key" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var u *user
	if len(parts) > 1 {
		if u = s.users[parts[1]]; u == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
	}
	switch r.Method + fmt.Sprint(len(parts)) {
	case "POST1":
		u = &user{ID: s.id("u"), On: true, Tokens: map[string]string{}}
		_ = json.NewDecoder(r.Body).Decode(u)
		s.users[u.ID] = u
	case "PATCH2":
		_ = json.NewDecoder(r.Body).Decode(u)
	case "DELETE2":
		delete(s.users, u.ID)
	case "POST3":
		id := s.id("t")
		u.Tokens["the-token-"+id] = id
		fmt.Fprintf(w, `{"id":%q,"token":%q}`, id, "the-token-"+id)
		return
	case "DELETE4":
		for token, id := range u.Tokens {
			if id == parts[3] {
				delete(u.Tokens, token)
			}
		}
	}
	_ = json.NewEncoder(w).Encode(u)
}

// asks makes one request of the vendor, and reads the answer into into.
func asksOf(ctx context.Context, run *module.Run, as, method, url string, body, into any) error {
	text, err := json.Marshal(body)
	if err != nil {
		return err
	}
	var sent io.Reader = strings.NewReader(string(text))
	if body == nil {
		sent = nil
	}
	req, err := http.NewRequestWithContext(ctx, method, url, sent)
	if err != nil {
		return err
	}
	resp, err := run.HTTP(as).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch module.OutcomeOf(resp) {
	case module.OutcomeYes:
		return json.NewDecoder(resp.Body).Decode(into)
	case module.OutcomeRefused, module.OutcomeForbidden:
		return &module.Refused{Said: "The rack does not take the key.", Remedy: "Make another one."}
	case module.OutcomeGone:
		return errGone
	}
	return errors.New("the rack says " + resp.Status)
}

var errGone = errors.New("there is no such user")

// keepsAccounts is a program that sees to the rack's users. told is what it was asked,
// and what it read of a token that it made.
func keepsAccounts(told *[]string) module.Program {
	p := idle()
	p.Accounts = func(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
		return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, m module.Member) (module.Account, error) {
			if m.Account == nil {
				return module.Account{}, nil
			}
			var u, me user
			if err := asksOf(ctx, run, "company", http.MethodGet, users+"/"+m.Account.ID, nil, &u); errors.Is(err, errGone) {
				return module.Account{}, nil
			} else if err != nil {
				return module.Account{}, err
			}
			seen := module.Account{There: true, On: u.On, ID: u.ID, Name: u.Name, Access: module.Access{Level: u.Level}, Credential: module.Gone}
			if m.Credential != nil && asksOf(ctx, run, "agent", http.MethodGet, "https://api.rack.example.com/v1/me", nil, &me) == nil {
				seen.Credential = module.Good
			}
			return seen, nil
		}), nil
	}
	p.Change = func(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
		var made struct{ ID, Token string }
		mints := func(ctx context.Context, id string) (module.ChangeAnswer, error) {
			ctx, kept := module.Keep(ctx, "agent.token", "token")
			err := errors.Join(asksOf(ctx, run, "company", http.MethodPost, users+"/"+id+"/tokens", map[string]string{}, &made), kept.Err())
			*told = append(*told, "it reads "+made.Token)
			return module.ChangeAnswer{Made: made.ID}, err
		}
		credential := "none"
		if q.Agent.Credential != nil {
			credential = q.Agent.Credential.ID
		}
		*told = append(*told, fmt.Sprintf("%s %d/%d %s at %s, account %q, credential %s", q.Change, q.Step+1, q.Steps, q.Agent.Handle, q.Agent.Level, q.AccountID(), credential))
		var u user
		at := users + "/" + q.AccountID()
		switch fmt.Sprint(q.Change, q.Step) {
		case "create0":
			err := asksOf(ctx, run, "company", http.MethodPost, users, map[string]string{"name": "crewlet-" + q.Agent.Handle, "level": q.Agent.Level}, &u)
			return module.ChangeAnswer{ID: u.ID, Name: u.Name}, err
		case "create1", "enable1", "rotate0", "mint0":
			return mints(ctx, q.AccountID())
		case "enable0", "disable0":
			return module.ChangeAnswer{Off: q.Change == "disable"}, asksOf(ctx, run, "company", http.MethodPatch, at, map[string]bool{"on": q.Change == "enable"}, &u)
		case "level0":
			return module.ChangeAnswer{}, asksOf(ctx, run, "company", http.MethodPatch, at, map[string]string{"level": q.Agent.Level}, &u)
		case "rotate1":
			return module.ChangeAnswer{}, asksOf(ctx, run, "agent", http.MethodDelete, "https://api.rack.example.com/v1/me/tokens/"+q.Agent.Credential.ID, nil, &u)
		case "revoke0":
			return module.ChangeAnswer{}, asksOf(ctx, run, "company", http.MethodDelete, at+"/tokens/"+q.Agent.Credential.ID, nil, &u)
		case "remove0":
			return module.ChangeAnswer{Gone: true}, asksOf(ctx, run, "company", http.MethodDelete, at, nil, &u)
		}
		return module.ChangeAnswer{}, errors.New("nothing does that")
	}
	return p
}

// AN AGENT'S ACCOUNT FROM ITS FIRST DAY TO ITS LAST, as a module's own test goes through
// it: each change is made in the definition's steps, and the engine's record is what the
// next one begins with.
func TestAnAgentsAccount(t *testing.T) {
	var told []string
	vendor := &staff{users: map[string]*user{}}
	engine := racks(t, keepsAccounts(&told), vendor)
	ada := &moduletest.Agent{}
	engine.Agents["ada"] = ada
	change := func(change string, want ...string) {
		t.Helper()
		told = nil
		if did, err := engine.Change("ada", change); err != nil || !slices.Equal(told, want) {
			t.Fatalf("%s comes to %+v, %v, and the program is told\n%s\nwant\n%s", change, did, err, strings.Join(told, "\n"), strings.Join(want, "\n"))
		}
	}
	has := func(want module.Account) {
		t.Helper()
		got, err := engine.Accounts()
		if err != nil || fmt.Sprint(got["ada"]) != fmt.Sprint(want) {
			t.Fatalf("ada has %+v, %v, want %+v", got["ada"], err, want)
		}
	}
	has(module.Account{})

	change("create", `create 1/2 ada at read, account "", credential none`, `create 2/2 ada at read, account "u-1", credential none`, "it reads [withheld]")
	if ada.Account == nil || ada.Account.ID != "u-1" || ada.Account.Name != "crewlet-ada" || ada.Given["token"] != "the-token-t-2" ||
		ada.Credential == nil || ada.Credential.ID != "t-2" || ada.Credential.Since.IsZero() || ada.Applied.Level != "read" || !ada.Tried.IsZero() {
		t.Fatalf("the engine has %+v on record", ada)
	}
	works := module.Account{There: true, On: true, ID: "u-1", Name: "crewlet-ada", Access: module.Access{Level: "read"}, Credential: module.Good}
	has(works)

	ada.Level = "write"
	change("level", `level 1/1 ada at write, account "u-1", credential t-2`)
	works.Level = "write"
	has(works)

	change("rotate", `rotate 1/2 ada at write, account "u-1", credential t-2`, "it reads [withheld]", `rotate 2/2 ada at write, account "u-1", credential t-2`)
	if has(works); ada.Given["token"] != "the-token-t-3" || len(vendor.users["u-1"].Tokens) != 1 || ada.Applied.Level != "write" {
		t.Fatalf("after a rotation the engine has %+v, and the account the tokens %v", ada, vendor.users["u-1"].Tokens)
	}

	ada.Off = true
	change("disable", `disable 1/1 ada at write, account "u-1", credential t-3`)
	change("revoke", `revoke 1/1 ada at write, account "u-1", credential t-3`)
	if works.On, works.Credential = false, module.Gone; ada.Given.Has("token") || ada.Credential != nil {
		t.Fatalf("what is dead stays on record: %+v", ada)
	}
	has(works)
	change("remove", `remove 1/1 ada at write, account "u-1", credential none`)
	if ada.Account != nil || len(vendor.users) != 0 {
		t.Fatalf("the engine has %+v on record, and the vendor %v", ada, vendor.users)
	}
	if got, err := engine.Accounts(); err != nil || len(got) != 0 {
		t.Errorf("one who left and has no account is asked about: %v, %v", got, err)
	}
	if want := []string{"POST /v1/users", "POST /v1/users/u-1/tokens", "PATCH /v1/users/u-1", "POST /v1/users/u-1/tokens",
		"DELETE /v1/me/tokens/t-2 with the-token-t-3", "PATCH /v1/users/u-1", "DELETE /v1/users/u-1/tokens/t-3", "DELETE /v1/users/u-1"}; !slices.Equal(vendor.asked, want) {
		t.Errorf("the vendor was asked\n%s", strings.Join(vendor.asked, "\n"))
	}
}

// THE ENGINE ASKS ABOUT AN AGENT WHO HAS SOMETHING TO BE LOOKED AFTER, one who left
// included, and nobody else.
func TestWhomTheEngineAsksAbout(t *testing.T) {
	tried := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	agents := func() map[string]*moduletest.Agent {
		return map[string]*moduletest.Agent{
			"on": {}, "off": {Off: true}, "left": {Off: true, Account: &module.Known{ID: "u-1"}}, "tried": {Off: true, Tried: tried},
			"wrong": {Off: true, Given: module.Values{"nothing": "x"}},
		}
	}
	for name, c := range map[string]struct {
		definition func(*testing.T) string
		given      map[string]module.Values
		want       string
	}{
		"the program makes the accounts": {func(*testing.T) string { return rack }, nil, "left on tried"},
		"a person makes the accounts": {func(t *testing.T) string { return definedAs(t, "\nagent:\n", "\nagent:\n  check: {by: program}\n") },
			map[string]module.Values{"off": {"token": "a-token"}, "left": {"token": "a-token"}}, ""},
		"a person has made one": {func(t *testing.T) string { return definedAs(t, "\nagent:\n", "\nagent:\n  check: {by: program}\n") },
			map[string]module.Values{"on": {"token": "a-token"}}, "on"},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []string
			p := idle()
			at := c.definition(t)
			if at != rack {
				p = does(nil)
			}
			p.Accounts = func(_ context.Context, _ *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
				all := map[string]module.Account{}
				for _, m := range q.Agents {
					asked = append(asked, m.Handle)
					all[m.Handle] = module.Account{}
				}
				return module.AccountsAnswer{Agents: all}, nil
			}
			engine := moduletest.New(t, at, p, http.HandlerFunc(nobody))
			engine.Given = module.Values{"key": "company-key"}
			if at != rack {
				engine.Given["workspace"] = "acme"
			}
			engine.Agents = agents()
			for handle, given := range c.given {
				engine.Agents[handle].Given = given
			}
			got, err := engine.Accounts()
			if err != nil || strings.Join(asked, " ") != c.want || len(got) != len(asked) {
				t.Errorf("it asks about %q, and has %v, %v", asked, got, err)
			}
		})
	}
	if _, err := plays(t, does(nil), nobody).Accounts(); err == nil || err.Error() != "neither agent.access nor agent.check is by: program, so the engine asks for no accounts" {
		t.Errorf("a definition whose program has nothing to do with accounts: %v", err)
	}
}

// ONE AGENT'S TROUBLE IS THAT ONE'S ALONE: the others have what the program read.
func TestAnAccountTheEngineDoesNotTake(t *testing.T) {
	names := func(n int) []string { return slices.Repeat([]string{"a"}, n) }
	with := func(change func(*module.Account)) module.Account {
		a := module.Account{There: true, On: true, ID: "u-1", Name: "Ada"}
		change(&a)
		return a
	}
	const answered = "the program answered with an account that "
	for want, given := range map[string]module.Account{
		answered + "has no id": with(func(a *module.Account) { a.ID = "" }),
		answered + "has more than 8 other ids, or one that is no id":                         with(func(a *module.Account) { a.Also = names(9) }),
		answered + `has a credential that is "old", and one is good or gone`:                 with(func(a *module.Account) { a.Credential = "old" }),
		answered + "has more than 20 credentials that are in use no longer":                  with(func(a *module.Account) { a.Retired = make([]module.Retired, 21) }),
		answered + "has a credential that is in use no longer, and that has no label":        with(func(a *module.Account) { a.Retired = make([]module.Retired, 1) }),
		answered + `has the level "root", and the definition has no such level`:              with(func(a *module.Account) { a.Level = "root" }),
		answered + "has a scope of 501 and 0 grants, and the engine keeps 500 and 100":       with(func(a *module.Account) { a.Scope = names(501) }),
		answered + "has a scope of 0 and 101 grants, and the engine keeps 500 and 100":       with(func(a *module.Account) { a.Grants = make([]module.Grant, 101) }),
		answered + "has something in its scope that is no name":                              with(func(a *module.Account) { a.Scope = []string{"a\nb"} }),
		answered + "has a grant without the permission's name, or with a scope that is none": with(func(a *module.Account) { a.Grants = make([]module.Grant, 1) }),
		answered + "is u-2, and the one it made is u-1":                                      with(func(a *module.Account) { a.ID = "u-2" }),
		answered + "is refused without a word about why":                                     {Refused: &module.Refused{}},
		"the vendor was down": {Failed: "the vendor\nwas down", ID: "u-1"},
		"":                    {Refused: &module.Refused{Said: "It is locked."}, ID: "u-1"},
	} {
		p := idle()
		p.Accounts = func(context.Context, *module.Run, module.AccountsQuestion) (module.AccountsAnswer, error) {
			return module.AccountsAnswer{Agents: map[string]module.Account{"ada": given, "bob": with(func(a *module.Account) { a.ID = "u-7" }), "eve": {}}}, nil
		}
		engine := racks(t, p, http.HandlerFunc(nobody))
		engine.Agents = map[string]*moduletest.Agent{"ada": {Account: &module.Known{ID: "u-1"}}, "bob": {}, "cyd": {}}
		all, err := engine.Accounts()
		if ada := all["ada"]; err != nil || ada.Failed != want || (want == "") != (ada.Refused != nil && ada.Refused.Said == "It is locked.") || ada.ID != "" {
			t.Errorf("ada has %+v, %v, want %s", ada, err, want)
		}
		if all["bob"].ID != "u-7" || all["cyd"].Failed != "the program said nothing about its account" || len(all) != 3 {
			t.Errorf("the others have %+v", all)
		}
	}
}

// AN AGENT'S OWN SIGNS AND IS KEPT FOR THAT AGENT ALONE, and in a question about several a
// request says whose it is.
func TestWhatIsAnAgentsOwn(t *testing.T) {
	var said []string
	p := idle()
	p.Accounts = func(_ context.Context, run *module.Run, _ module.AccountsQuestion) (module.AccountsAnswer, error) {
		said = nil
		for _, as := range []*module.Run{run, run.For("ada"), run.For("bob"), run.For("cyd")} {
			said = append(said, says(as.HTTP("agent").Get(users)))
		}
		return module.AccountsAnswer{}, nil
	}
	p.Webhook = func(ctx context.Context, run *module.Run, _ module.WebhookQuestion) (module.WebhookAnswer, error) {
		said = []string{says(run.HTTP("agent").Get(users)), says(run.For("ada").HTTP("agent").Get(users))}
		ctx, _ = module.Keep(ctx, "agent.token_id", "id")
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, users, nil)
		if err == nil {
			said = append(said, says(run.HTTP("company").Do(req)))
		}
		return module.WebhookAnswer{}, err
	}
	engine := racks(t, p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, strings.ReplaceAll(r.Header.Get("Authorization"), "-", " "))
	}))
	engine.Agents = map[string]*moduletest.Agent{
		"ada": {Given: module.Values{"token": "adas-token"}}, "bob": {Given: module.Values{"token": "bobs-token"}}, "cyd": {Off: true},
	}
	if _, err := engine.Accounts(); err != nil {
		t.Fatal(err)
	}
	const nobodys = `"agent" signs with an agent's own, and the request names no agent`
	want := []string{nobodys, "Bearer adas token", "Bearer bobs token", `the question is not about an agent "cyd"`}
	if !slices.Equal(said, want) {
		t.Errorf("of several agents the program has %q, want %q", said, want)
	}
	if _, err := engine.Webhook("", module.WantKept, "https://example.com/w", false); err != nil {
		t.Fatal(err)
	}
	want = []string{nobodys, `the question is not about an agent "ada"`, `"agent.token_id" is an agent's own, and the request names no agent`}
	if !slices.Equal(said, want) {
		t.Errorf("of the company the program has %q, want %q", said, want)
	}
}

// says is what a vendor answers, or why it was not asked.
func says(resp *http.Response, err error) string {
	if refused, is := errors.AsType[*module.CallError](err); is {
		return refused.Said
	}
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	text, _ := io.ReadAll(resp.Body)
	return string(text)
}

// A CHANGE THAT THE ENGINE WOULD NOT ASK FOR IS AN ERROR, and the program hears nothing.
func TestAChangeNobodyAsksFor(t *testing.T) {
	rackAs := func(old, now string) func(*testing.T) string {
		return func(t *testing.T) string { return definedFrom(t, rack, old, now) }
	}
	as := func(*testing.T) string { return rack }
	for name, c := range map[string]struct {
		definition func(*testing.T) string
		change     string
		has        module.Account
		ada        *moduletest.Agent
		want       string
	}{
		"another word for it": {as, "delete", module.Account{}, nil, `"delete" is no change: one is create, enable, level, scope, grants, mint, disable, revoke, remove, rotate, retire`},
		"a second account":    {as, "create", module.Account{There: true, ID: "u-1"}, nil, "the engine makes no second account, and ada has u-1"},
		"no account":          {as, "level", module.Account{}, nil, "the engine has nothing to change: ada has no account"},
		"nobody":              {as, "bob's", module.Account{}, nil, `"bob's" is no change: one is create, enable, level, scope, grants, mint, disable, revoke, remove, rotate, retire`},
		"one it can't read":   {as, "level", module.Account{Failed: "it is down"}, nil, "the engine changes nothing for ada, whose account it can't read: it is down"},
		"one that is refused": {as, "level", module.Account{Refused: &module.Refused{Said: "It is locked."}}, nil, "It is locked."},
		"nothing to rotate":   {rackAs("    rotates: true\n", ""), "rotate", module.Account{}, nil, `the engine never asks for "rotate" with this definition, which has nothing that it changes`},
		"no scope": {rackAs("    scope: {label: Projects, one: project, empty: every project}\n", ""), "scope", module.Account{}, nil,
			`the engine never asks for "scope" with this definition, which has nothing that it changes`},
		"an answer that is missing": {rackAs(", optional: true}\n  keeps:\n    token:", "}\n  keeps:\n    token:"), "create", module.Account{}, nil,
			"the engine waits for somebody to answer for ada: team has no answer"},
		"an answer that is wrong": {as, "create", module.Account{}, &moduletest.Agent{Given: module.Values{"team": "A 1"}},
			`ada: team is "A 1", and has to be lowercase letters`},
		"a level there is not": {as, "create", module.Account{}, &moduletest.Agent{Access: module.Access{Level: "root"}},
			`the company can't want this for ada: has the level "root", and the definition has no such level`},
	} {
		t.Run(name, func(t *testing.T) {
			p := idle()
			p.Accounts = func(context.Context, *module.Run, module.AccountsQuestion) (module.AccountsAnswer, error) {
				return module.AccountsAnswer{Agents: map[string]module.Account{"ada": c.has}}, nil
			}
			p.Change = func(context.Context, *module.Run, module.ChangeQuestion) (module.ChangeAnswer, error) {
				t.Error("the program is asked for the change")
				return module.ChangeAnswer{}, nil
			}
			engine := moduletest.New(t, c.definition(t), p, http.HandlerFunc(nobody))
			engine.Given["key"] = "company-key"
			if engine.Agents["ada"] = c.ada; c.ada == nil {
				engine.Agents["ada"] = &moduletest.Agent{}
			}
			if did, err := engine.Change("ada", c.change); err == nil || err.Error() != c.want || did != nil {
				t.Errorf("it comes to %+v, %v, want %s", did, err, c.want)
			}
		})
	}
	if _, err := racks(t, idle(), http.HandlerFunc(nobody)).Change("ada", "create"); err == nil || err.Error() != `there is no agent "ada"` {
		t.Errorf("an agent there is not: %v", err)
	}
	if _, err := plays(t, does(nil), nobody).Change("ada", "create"); err == nil || err.Error() != "agent.access is not by: program, so the engine asks for no change" {
		t.Errorf("a program that makes no accounts: %v", err)
	}
}

// WHAT THE VENDOR GIVES OUT ONCE STAYS WHILE THE AGENT IS OFF, as no change can make it again. One
// that can be made again is what the agent signs in with, wherever the definition has it, and all
// that a revoke deletes: with none of those the engine asks for no revoke.
func TestWhatIsGivenOutOnce(t *testing.T) {
	const (
		token = "    token: {label: Token, secret: true, by: program}\n"
		once  = "    app_key: {label: App key, secret: true, by: program, once: true}\n"
	)
	playing := func(t *testing.T, keeps string, has module.Account, answer module.ChangeAnswer) (*moduletest.Engine, *moduletest.Agent, *int) {
		t.Helper()
		asked := 0
		p := idle()
		p.Accounts = func(context.Context, *module.Run, module.AccountsQuestion) (module.AccountsAnswer, error) {
			return module.AccountsAnswer{Agents: map[string]module.Account{"ada": has}}, nil
		}
		p.Change = func(context.Context, *module.Run, module.ChangeQuestion) (module.ChangeAnswer, error) {
			asked++
			return answer, nil
		}
		engine := moduletest.New(t, definedFrom(t, rack, token, keeps), p, http.HandlerFunc(nobody))
		ada := &moduletest.Agent{Given: module.Values{"app_key": "given-out-once"}}
		engine.Given["key"], engine.Agents["ada"] = "company-key", ada
		return engine, ada, &asked
	}
	for name, c := range map[string]struct {
		keeps  string
		change string
		answer module.ChangeAnswer
		stays  []string // of the two that it has
		signs  bool     // whether what it signs in with is still on record
		err    string
	}{
		"alone, as the agent is turned off": {once, "disable", module.ChangeAnswer{}, []string{"app_key"}, true, ""},
		"alone, with a revoke": {once, "revoke", module.ChangeAnswer{}, []string{"app_key"}, true,
			`the engine never asks for "revoke" with this definition, which has nothing that it changes`},
		"before another":            {once + token, "revoke", module.ChangeAnswer{}, []string{"app_key"}, false, ""},
		"after another":             {token + once, "revoke", module.ChangeAnswer{}, []string{"app_key"}, false, ""},
		"that the vendor ended":     {once, "disable", module.ChangeAnswer{Dead: []string{"app_key"}}, nil, false, ""},
		"of an account that is out": {once + token, "remove", module.ChangeAnswer{Gone: true}, nil, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			engine, ada, asked := playing(t, c.keeps, module.Account{There: true, On: true, ID: "u-1"}, c.answer)
			ada.Off, ada.Account, ada.Credential = true, &module.Known{ID: "u-1"}, &module.Credential{ID: "k-1"}
			if c.keeps != once {
				ada.Given["token"] = "the-token"
			}
			_, err := engine.Change("ada", c.change)
			if (err == nil) != (c.err == "") || err != nil && err.Error() != c.err || (*asked == 0) != (c.err != "") {
				t.Errorf("it ends with %v, the program asked %d times, want %s", err, *asked, c.err)
			}
			if left := slices.Sorted(maps.Keys(ada.Given)); !slices.Equal(left, c.stays) || (ada.Credential != nil) != c.signs {
				t.Errorf("it keeps %q, and signs in with %+v, want %q", left, ada.Credential, c.stays)
			}
		})
	}

	engine, _, _ := playing(t, once+token, module.Account{}, module.ChangeAnswer{ID: "u-1"})
	const short = "the program says that the change is done, and no request has kept agent.token, which the agent signs in with"
	if _, err := engine.Change("ada", "create"); err == nil || err.Error() != short {
		t.Errorf("an account with nothing but what is given out once: %v, want %s", err, short)
	}
}

// WHAT BECAME OF A CHANGE that did not go through is on record as far as it went, for
// the next one to go on from.
func TestAChangeThatStops(t *testing.T) {
	made := func(ctx context.Context, run *module.Run) error {
		ctx, kept := module.Keep(ctx, "agent.token", "token")
		var got any
		return errors.Join(asksOf(ctx, run, "company", http.MethodPost, users+"/u-1/tokens", map[string]string{}, &got), kept.Err())
	}
	account := module.ChangeAnswer{ID: "u-1", Name: "crewlet-ada"}
	for name, c := range map[string]struct {
		change string // create, where nothing is said
		step   func(ctx context.Context, run *module.Run, step int) (module.ChangeAnswer, error)
		steps  int    // how many answers there are
		want   string // the error, none where a person has to act
		id     string // the account on record
		token  any    // and what it signs in with
	}{
		"refused at once": {"", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{}, &module.Refused{Said: "There is no place left."}
		}, 1, "There is no place left.", "", nil},
		"refused with the account made": {"", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return account, &module.Refused{Said: "It may have no token."}
		}, 1, "It may have no token.", "u-1", nil},
		"failed after the account": {"", func(_ context.Context, _ *module.Run, step int) (module.ChangeAnswer, error) {
			if step == 0 {
				return account, nil
			}
			return module.ChangeAnswer{}, errors.New("the vendor is down")
		}, 1, "the program failed: the vendor is down", "u-1", nil},
		"waits for a person": {"", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{ID: "u-1", Waits: &module.Waits{For: "Approve it.", URL: "https://rack.example.com/approve"}}, nil
		}, 1, "", "u-1", nil},
		"made nothing": {"", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{}, nil
		},
			2, "the program says that it made the account, and no step said which one it is", "", nil},
		"brought nothing": {"", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) { return account, nil },
			2, "the program says that the change is done, and no request has kept agent.token, which the agent signs in with", "u-1", nil},
		"kept, and then failed": {"", func(ctx context.Context, run *module.Run, step int) (module.ChangeAnswer, error) {
			if step == 0 {
				return account, nil
			}
			return module.ChangeAnswer{Made: "t-1"}, errors.Join(made(ctx, run), errors.New("it forgot what came next"))
		}, 1, "the program failed: it forgot what came next", "u-1", "the-token"},
		"an id of two lines": {"", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{ID: "a\nb"}, nil
		},
			0, "the engine does not take the answer: it has an id that is none, or more than 8 of them", "", nil},
		"dead, and nobody's": {"level", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{Dead: []string{"team"}}, nil
		}, 0, `the engine does not take the answer: "team" can't be dead: the program brings no such value of an agent's`, "u-1", "an-old-token"},
		"dead": {"level", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{Dead: []string{"token"}}, nil
		}, 1, "", "u-1", nil},
		"never settled": {"level", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{Settles: 2 * time.Hour}, nil
		}, 0, `the engine does not take the answer: it settles in "2h0m0s", and the most is an hour`, "u-1", "an-old-token"},
		"settled in a while": {"level", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{Settles: 2 * time.Minute, Did: "Gave it\nthe level."}, nil
		}, 1, "", "u-1", "an-old-token"},
		"waits for nothing": {"level", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{Waits: &module.Waits{}}, nil
		}, 0, "the engine does not take the answer: it waits for a person, and does not say what for", "u-1", "an-old-token"},
		"waits for no trip there is": {"level", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{Waits: &module.Waits{For: "Approve it.", Trip: "approve"}}, nil
		}, 0, `the engine does not take the answer: it waits for the trip "approve", which the definition has not`, "u-1", "an-old-token"},
		"waits, and is refused": {"level", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{Waits: &module.Waits{For: "Approve it."}}, &module.Refused{Said: "No."}
		}, 0, "the engine does not take the answer: it waits for a person, and is refused as well", "u-1", "an-old-token"},
		"turned on with what it has": {"enable", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{}, nil
		},
			2, "", "u-1", "an-old-token"},
		"another in its place": {"rotate", func(ctx context.Context, run *module.Run, step int) (module.ChangeAnswer, error) {
			if step == 0 {
				return module.ChangeAnswer{Made: "t-1"}, made(ctx, run)
			}
			return module.ChangeAnswer{Dead: []string{"token"}}, nil
		}, 2, "", "u-1", "the-token"},
		"gone": {"disable", func(context.Context, *module.Run, int) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{Gone: true}, nil
		},
			1, "", "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			p := idle()
			p.Accounts = func(_ context.Context, _ *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
				return module.AccountsAnswer{Agents: map[string]module.Account{"ada": {There: q.Agents[0].Account != nil, ID: "u-1"}}}, nil
			}
			p.Change = func(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
				return c.step(ctx, run, q.Step)
			}
			engine := racks(t, p, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"token":"the-token"}`) }))
			ada := &moduletest.Agent{}
			if engine.Agents["ada"] = ada; c.change == "" {
				c.change = "create"
			} else {
				ada.Account, ada.Credential, ada.Given = &module.Known{ID: "u-1"}, &module.Credential{ID: "t-0"}, module.Values{"token": "an-old-token", "token_id": "t-0"}
			}
			did, err := engine.Change("ada", c.change)
			if len(did) != c.steps || (err == nil) != (c.want == "") || err != nil && err.Error() != c.want {
				t.Errorf("it comes to %+v, %v, want %s", did, err, c.want)
			}
			id := ""
			if ada.Account != nil {
				id = ada.Account.ID
			}
			if id != c.id || ada.Given["token"] != c.token || (ada.Credential != nil) != (c.token != nil) || !ada.Tried.IsZero() {
				t.Errorf("the engine has %+v on record, want the account %q and the token %v", ada, c.id, c.token)
			}
			if c.change != "create" && ada.Given["token_id"] != "t-0" {
				t.Errorf("what is no secret is forgotten: %v", ada.Given)
			}
			if name == "settled in a while" && (did[0].Settles != 2*time.Minute || did[0].Did != "Gave it the level.") {
				t.Errorf("a person reads %+v", did[0])
			}
		})
	}
}

// A step knows what the ones before it came to. What a person alone reads, and what the
// engine alone acts on, is left out.
func TestAStepIsToldOfTheOnesBefore(t *testing.T) {
	first := module.ChangeAnswer{ID: "u-1", Name: "crewlet-ada", Also: []string{"7"}, Off: true, Made: "t-9", Did: "Turned it on.", Settles: time.Minute}
	var before [][]module.ChangeAnswer
	p := idle()
	p.Accounts = func(context.Context, *module.Run, module.AccountsQuestion) (module.AccountsAnswer, error) {
		return module.AccountsAnswer{Agents: map[string]module.Account{"ada": {There: true, ID: "u-1"}}}, nil
	}
	p.Change = func(_ context.Context, _ *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
		before = append(before, q.Before)
		return first, nil
	}
	engine := racks(t, p, http.HandlerFunc(nobody))
	engine.Agents["ada"] = &moduletest.Agent{Account: &module.Known{ID: "u-1"}, Given: module.Values{"token": "a-token"}}
	if _, err := engine.Change("ada", "enable"); err != nil {
		t.Fatal(err)
	}
	first.Did, first.Settles = "", 0
	if len(before) != 2 || len(before[0]) != 0 || len(before[1]) != 1 || fmt.Sprint(before[1][0]) != fmt.Sprint(first) {
		t.Errorf("the steps are told %+v, want nothing and then %+v", before, first)
	}
}

// NOBODY KNOWS WHAT CAME OF A CREATE THAT WAS NOT ANSWERED, so the next look asks for an
// account with our mark, and what it finds is the agent's.
func TestACreateWithoutAnAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tried []time.Time
		breaks, there := true, false
		p := keepsAccounts(new([]string))
		p.Accounts = func(_ context.Context, _ *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
			m := q.Agents[0]
			tried = append(tried, m.Tried)
			return module.AccountsAnswer{Agents: map[string]module.Account{m.Handle: {There: there && !m.Tried.IsZero(), ID: "u-1"}}}, nil
		}
		engine := racks(t, p, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if breaks {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(http.StatusForbidden)
		}))
		ada := &moduletest.Agent{}
		engine.Agents["ada"] = ada
		began := time.Now().UTC()
		if _, err := engine.Change("ada", "create"); err == nil || !strings.HasSuffix(err.Error(), "the vendor broke off before its answer") || !ada.Tried.Equal(began) {
			t.Fatalf("the create ends with %v, and tried is %v", err, ada.Tried)
		}
		breaks = false
		if _, err := engine.Change("ada", "create"); err == nil || err.Error() != "The rack does not take the key." || !ada.Tried.IsZero() {
			t.Fatalf("the vendor has said no, with %v, and tried is %v", err, ada.Tried)
		}
		breaks, there = true, true
		_, _ = engine.Change("ada", "create")
		time.Sleep(time.Hour)
		if all, err := engine.Accounts(); err != nil || all["ada"].ID != "u-1" || ada.Tried.IsZero() {
			t.Errorf("a look has %+v, %v", all, err)
		}
		if _, err := engine.Change("ada", "create"); err == nil || err.Error() != "the engine makes no second account, and ada has u-1" {
			t.Errorf("a second create ends with %v", err)
		}
		if _, err := engine.Change("ada", "level"); ada.Account == nil || ada.Account.ID != "u-1" || !ada.Tried.IsZero() {
			t.Errorf("the change ends with %v, and the engine has %+v on record", err, ada)
		}
		if tried[0] != (time.Time{}) || !tried[1].Equal(began) {
			t.Errorf("the program is told %v", tried)
		}
	})
}
