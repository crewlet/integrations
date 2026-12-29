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
	plaza    = "testdata/plaza.yaml"
	plazaAPI = "https://api.plaza.example.com/v1/"
	settings = "https://north.plaza.example.com/settings/apps/"
)

// square is a chat whose apps a person makes on its own pages, from what they are sent
// there with, and lets in.
type square struct {
	mu    sync.Mutex
	apps  map[string]*app // by their ids
	codes map[string]*app // by the code that a person brings back once
	asked []string        // each request that may change something
}

type app struct {
	ID    string `json:"id"`
	Token string `json:"token,omitempty"`
	Proof string `json:"proof,omitempty"`
	In    bool   `json:"in"`
	Level string `json:"level"`

	// Back and Events are where the page sends its person back to, and where it says that
	// somebody named the app.
	Back   string `json:"back,omitempty"`
	Events string `json:"events,omitempty"`
}

// makes is a person who makes an app from a form, and what they bring back.
func (s *square) makes(t *testing.T, form string) url.Values {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	made := &app{}
	if err := json.Unmarshal([]byte(form), made); err != nil {
		t.Fatalf("the page can't make an app from %q: %v", form, err)
	}
	n := len(s.apps) + 1
	made.ID = fmt.Sprintf("app-%d", n)
	made.Token, made.Proof = "the-token-of-"+made.ID, "what-proves-"+made.ID
	code := fmt.Sprintf("code-%d", n)
	s.apps[made.ID], s.codes[code] = made, made
	return url.Values{"code": {code}, "state": {"as it was sent"}}
}

// letsIn is a person who lets an app in.
func (s *square) letsIn(id string) url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apps[id].In = true
	return url.Values{"app": {id}}
}

func (s *square) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method != http.MethodGet {
		s.asked = append(s.asked, r.Method+" "+r.URL.Path)
	}
	if code, is := strings.CutPrefix(r.URL.Path, "/v1/codes/"); is && r.Method == http.MethodPost {
		if made := s.codes[code]; made != nil {
			delete(s.codes, code)
			_ = json.NewEncoder(w).Encode(made)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		return
	}
	for id, a := range s.apps {
		if r.Header.Get("Authorization") != "Bearer "+a.Token {
			continue
		}
		if r.Method == http.MethodDelete {
			delete(s.apps, id)
		}
		_ = json.NewEncoder(w).Encode(app{ID: a.ID, In: a.In, Level: a.Level})
		return
	}
	w.WriteHeader(http.StatusUnauthorized)
}

// lookers is a program with a handler for all that the plaza's has, none of which does
// anything.
func lookers() module.Program {
	return module.Program{
		Company: func(context.Context, *module.Run, module.CompanyQuestion) (module.CompanyAnswer, error) {
			return module.CompanyAnswer{}, nil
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
		Trip: func(_ context.Context, _ *module.Run, q module.TripQuestion) (module.TripAnswer, error) {
			return module.TripAnswer{Open: settings + "?state=" + q.State}, nil
		},
		TripBack: func(context.Context, *module.Run, module.TripBackQuestion) (module.TripBackAnswer, error) {
			return module.TripBackAnswer{}, nil
		},
	}
}

// squares is the engine for the plaza, with ada, who has nothing there yet.
func squares(t testing.TB, p moduletest.Program, vendor http.Handler) (*moduletest.Engine, *moduletest.Agent) {
	t.Helper()
	engine := moduletest.New(t, plaza, p, vendor)
	ada := &moduletest.Agent{}
	engine.Given["square"], engine.Agents["ada"] = "north", ada
	return engine, ada
}

// A TRIP WITHOUT ITS TWO HANDLERS would fail only once somebody presses the button.
func TestADefinitionWithTripsAndItsProgram(t *testing.T) {
	there, back := lookers(), lookers()
	there.TripBack, back.Trip = nil, nil
	for want, c := range map[string]struct {
		program  module.Program
		old, now string // what is another way in the definition
	}{
		"": {program: lookers()},
		"agent.access.trips is by: program, and the program has no TripBack": {program: there},
		"agent.access.trips is by: program, and the program has no Trip":     {program: back},
		"the program has Trip, and agent.access.trips is not by: program\n" +
			"the program has TripBack, and agent.access.trips is not by: program": {program: lookers(), old: "    trips:\n", now: "    no_trips:\n"},
	} {
		at := definedFrom(t, plaza, c.old, c.now)
		failed := make(chan string, 1)
		go func() {
			defer close(failed)
			moduletest.New(&fatal{TB: t, said: failed}, at, c.program, nil)
		}()
		if said := strings.TrimPrefix(<-failed, at+": "); said != want {
			t.Errorf("it says\n%s\nwant\n%s", said, want)
		}
	}
}

// brings has the vendor give a token for a code, and keeps it with the app's id and with
// what proves the app's events.
func brings(ctx context.Context, run *module.Run, code string) (*app, error) {
	ctx, token := module.Keep(ctx, "agent.token", "token")
	ctx, proof := module.Keep(ctx, "agent.proof", "proof")
	ctx, id := module.Keep(ctx, "agent.app", "id")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, plazaAPI+"codes/"+code, nil)
	if err != nil {
		return nil, err
	}
	resp, err := run.HTTP(module.Nobody).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if module.OutcomeOf(resp) != module.OutcomeYes {
		return nil, &module.Refused{Said: "Plaza does not know this app.", Remedy: "Create it again."}
	}
	made := &app{}
	return made, errors.Join(json.NewDecoder(resp.Body).Decode(made), token.Err(), proof.Err(), id.Err())
}

// sendsPeople is a program that has a person make an agent's app and let it in. told is
// what it was asked of ada, and what it read of a token.
func sendsPeople(told *[]string) module.Program {
	p := lookers()
	p.Accounts = func(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
		return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, m module.Member) (module.Account, error) {
			*told = append(*told, fmt.Sprintf("accounts: tried %t, credential %t, token %t, app %q",
				!m.Tried.IsZero(), m.Credential != nil, m.Settings.Has("token"), m.Settings.Text("app")))
			if !m.Settings.Has("token") {
				return module.Account{}, nil
			}
			resp, err := run.HTTP("agent").Get(plazaAPI + "me")
			if err != nil {
				return module.Account{}, err
			}
			defer resp.Body.Close()
			var me app
			err = json.NewDecoder(resp.Body).Decode(&me)
			return module.Account{There: true, On: me.In, ID: me.ID, Access: module.Access{Level: me.Level}, Credential: module.Good}, err
		}), nil
	}
	p.Change = func(_ context.Context, _ *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
		return module.ChangeAnswer{Waits: &module.Waits{For: q.Agent.Name + " needs an app of its own.", Trip: "create"}}, nil
	}
	p.Trip = func(_ context.Context, _ *module.Run, q module.TripQuestion) (module.TripAnswer, error) {
		if id := q.Agent.Settings.Text("app"); q.Trip == "install" {
			return module.TripAnswer{Open: settings + id + "/let-in?state=" + q.State}, nil
		} else if id != "" {
			return module.TripAnswer{}, &module.Refused{Said: q.Agent.Name + " has an app already.", URL: settings + id}
		}
		form, err := json.Marshal(app{Level: q.Agent.Level, Back: q.Back, Events: q.Webhook})
		return module.TripAnswer{Send: &module.Form{URL: settings + "new?state=" + q.State, Fields: map[string]string{"app": string(form)}}}, err
	}
	p.TripBack = func(ctx context.Context, run *module.Run, q module.TripBackQuestion) (module.TripBackAnswer, error) {
		*told = append(*told, fmt.Sprintf("back from %s with %v", q.Trip, q.Query))
		if q.Trip == "install" {
			return module.TripBackAnswer{}, nil
		}
		made, err := brings(ctx, run, q.Query["code"])
		if err != nil {
			return module.TripBackAnswer{}, err
		}
		*told = append(*told, "it reads "+made.Token)
		return module.TripBackAnswer{Then: "install"}, nil
	}
	return p
}

// AN AGENT'S APP FROM THE BUTTON TO ITS FIRST DAY, as a module's own test goes through it.
// A person makes the app from what the program wrote, and brings back what is good for its
// token. Then they let it in, and the next look finds an account that nobody made here.
func TestAPersonMakesAnAgentsApp(t *testing.T) {
	var told []string
	vendor := &square{apps: map[string]*app{}, codes: map[string]*app{}}
	engine, ada := squares(t, sendsPeople(&told), vendor)
	hears := func(want ...string) {
		t.Helper()
		if !slices.Equal(told, want) {
			t.Fatalf("the program is told\n%s\nwant\n%s", strings.Join(told, "\n"), strings.Join(want, "\n"))
		}
		told = nil
	}

	did, err := engine.Change("ada", "create")
	if err != nil || len(did) != 1 || did[0].Waits == nil || did[0].Waits.Trip != "create" || did[0].Waits.For != "Ada needs an app of its own." {
		t.Fatalf("the change comes to %+v, %v", did, err)
	}
	hears(`accounts: tried false, credential false, token false, app ""`)

	to, err := engine.Trip("ada", "create")
	if err != nil || to.Send == nil || to.Open != "" || !strings.HasPrefix(to.Send.URL, settings+"new?state=") {
		t.Fatalf("a person is sent to %+v, %v", to, err)
	}
	back := vendor.makes(t, to.Send.Fields["app"])
	if made := vendor.apps["app-1"]; made.Level != "read" || made.Back != "https://crewlet.example.com/trips/plaza" ||
		made.Events != "https://crewlet.example.com/webhooks/plaza/ada" {
		t.Errorf("the app is made with %+v", made)
	}
	next, err := engine.TripBack("ada", "create", back)
	if err != nil || next.Then != "install" || ada.Given["token"] != "the-token-of-app-1" || ada.Given["proof"] != "what-proves-app-1" || ada.Given["app"] != "app-1" {
		t.Fatalf("they are sent on to %+v, %v, and the engine keeps %v", next, err, ada.Given)
	}
	hears("back from create with map[code:code-1]", "it reads [withheld]")

	if to, err = engine.Trip("ada", "install"); err != nil || to.Send != nil || !strings.HasPrefix(to.Open, settings+"app-1/let-in?state=") {
		t.Fatalf("then they are sent to %+v, %v", to, err)
	}
	if next, err = engine.TripBack("ada", "install", vendor.letsIn("app-1")); err != nil || next.Then != "" {
		t.Fatalf("and then to %+v, %v", next, err)
	}
	hears("back from install with map[app:app-1]")

	all, err := engine.Accounts()
	want := module.Account{There: true, On: true, ID: "app-1", Access: module.Access{Level: "read"}, Credential: module.Good}
	if err != nil || fmt.Sprint(all["ada"]) != fmt.Sprint(want) {
		t.Fatalf("ada has %+v, %v, want %+v", all["ada"], err, want)
	}
	hears(`accounts: tried true, credential false, token true, app "app-1"`)

	// Whoever presses the button again is told, and nothing is made twice.
	_, err = engine.Trip("ada", "create")
	if refused, is := errors.AsType[*module.Refused](err); !is || refused.Said != "Ada has an app already." {
		t.Errorf("a second trip ends with %v", err)
	}
	if want := []string{"POST /v1/codes/code-1"}; !slices.Equal(vendor.asked, want) {
		t.Errorf("the vendor was asked %q, want %q", vendor.asked, want)
	}
	if _, err = engine.Change("ada", "level"); err != nil || ada.Account == nil || ada.Account.ID != "app-1" || !ada.Tried.IsZero() ||
		ada.Credential == nil || ada.Credential.ID != "" || ada.Credential.Since.IsZero() {
		t.Errorf("a look puts %+v on record, %v", ada, err)
	}
}

// leading is a program that says to the state of a trip's question where that leads.
func leading(state *string, says func(state string) string) program {
	return func(_ context.Context, in io.Reader, out io.Writer) error {
		var asked struct{ Question struct{ State string } }
		if err := json.NewDecoder(in).Decode(&asked); err != nil {
			return err
		}
		*state = asked.Question.State
		_, err := fmt.Fprintf(out, `{"answer":%s}`+"\n", says(*state))
		return err
	}
}

// WHERE A BUTTON LEADS IS HELD TO THE DEFINITION, to its hosts and its pages' alike, and
// nobody is sent off who could not come back.
func TestWhereATripLeads(t *testing.T) {
	const untaken = "the engine does not take the answer: "
	const nowhere = ", which is none of the definition's hosts and no page's"
	const noPage = ", which is no address of a page, of 8 KiB at the most"
	const noState = untaken + "it leaves out the state, without which nobody comes back"
	const one = untaken + "it says one of open, send and refused"
	open := func(at string) string { return fmt.Sprintf(`{"open":%q}`, at) }
	send := func(at, form string) string { return fmt.Sprintf(`{"send":{"url":%q,"form":%s}}`, at, form) }
	for name, c := range map[string]struct {
		says string
		want string // the address that a browser gets, or the error
	}{
		"a page's host":                       {open(settings + "app-1?state=STATE"), settings + "app-1?state=STATE"},
		"one of the hosts":                    {open(plazaAPI + "authorize?state=STATE"), plazaAPI + "authorize?state=STATE"},
		"with the port that is meant anyway":  {open("https://North.plaza.example.com:443/?state=STATE"), "https://North.plaza.example.com:443/?state=STATE"},
		"as it was read, and not as it reads": {open(settings + "an app?state=STATE"), settings + "an%20app?state=STATE"},
		"to a part of the page":               {open(settings + "?state=STATE#new"), settings + "?state=STATE#new"},
		"with a form":                         {send(settings+"new?state=STATE", `{"a":"1"}`), settings + "new?state=STATE"},
		"with the state in the form":          {send(settings+"new", `{"a":"1","state":"for STATE"}`), settings + "new"},

		"another square's":    {open("https://south.plaza.example.com/?state=STATE"), untaken + "it leads to https://south.plaza.example.com" + nowhere},
		"another port":        {open("https://north.plaza.example.com:8443/?state=STATE"), untaken + "it leads to https://north.plaza.example.com:8443" + nowhere},
		"without TLS":         {open("http://north.plaza.example.com/?state=STATE"), untaken + "it leads to http://north.plaza.example.com" + nowhere},
		"a form elsewhere":    {send("https://plaza.example.com/new?state=STATE", `{"a":"1"}`), untaken + "it leads to https://plaza.example.com" + nowhere},
		"no state":            {open(settings), noState},
		"a form without it":   {send(settings+"new", `{"a":"1"}`), noState},
		"somebody's name":     {open("https://ada@north.plaza.example.com/?state=STATE"), untaken + `it leads to "https://ada@north.plaza.example.com/?state=STATE"` + noPage},
		"no address":          {open("/settings?state=STATE"), untaken + `it leads to "/settings?state=STATE"` + noPage},
		"a part, with a form": {send(settings+"new#a", `{"state":"STATE"}`), untaken + `it leads to "` + settings + `new#a"` + noPage},
		"a form of nothing":   {send(settings+"new?state=STATE", `{}`), untaken + "its form has 0 fields of 0 bytes together, and one has 1 to 32 of 64 KiB at the most"},
		"a field of no name":  {send(settings+"new?state=STATE", `{"":"1"}`), untaken + "its form has a field without a name"},
		"both":                {`{"open":"` + settings + `","send":{"url":"` + settings + `","form":{"a":"1"}}}`, one},
		"neither":             {`{}`, one},
		"refused, and leads":  {`{"open":"` + settings + `","refused":{"said":"No."}}`, one},
		"refused":             {`{"refused":{"said":"The square\nis closed."}}`, "The square is closed."},
		"refused, not why":    {`{"refused":{"said":""}}`, untaken + "it refuses without a word about why"},
	} {
		t.Run(name, func(t *testing.T) {
			state := ""
			engine, _ := squares(t, leading(&state, func(state string) string { return strings.Replace(c.says, "STATE", state, 1) }), http.HandlerFunc(nobody))
			to, err := engine.Trip("ada", "create")
			got := to.Open
			if to.Send != nil {
				got = to.Send.URL
			}
			if err != nil {
				got = err.Error()
			}
			if len(state) < 32 || got != strings.Replace(c.want, "STATE", state, 1) {
				t.Errorf("it comes to\n%s\nwant\n%s", got, c.want)
			}
		})
	}
}

// Each bound is taken in full, and one more is not.
func TestHowMuchATripTakes(t *testing.T) {
	for name, c := range map[string]struct {
		says func(state string, over int) string
		want string
	}{
		"an address": {func(state string, over int) string {
			at := settings + "?state=" + state + "&more="
			return fmt.Sprintf(`{"open":%q}`, at+strings.Repeat("a", 8<<10-len(at)+over))
		}, "is no address of a page, of 8 KiB at the most"},
		"a form": {func(state string, over int) string {
			return fmt.Sprintf(`{"send":{"url":%q,"form":{"state":%q,"more":%q}}}`, settings, state,
				strings.Repeat("a", 64<<10-len("state"+state+"more")+over))
		}, "its form has 2 fields of 65537 bytes together, and one has 1 to 32 of 64 KiB at the most"},
		"its fields": {func(state string, over int) string {
			return fmt.Sprintf(`{"send":{"url":%q,"form":{%s"state":%q}}}`, settings, func() (all string) {
				for i := range 31 + over {
					all += fmt.Sprintf(`"f%d":"",`, i)
				}
				return all
			}(), state)
		}, "its form has 33 fields of "},
	} {
		for over := range 2 {
			engine, _ := squares(t, leading(new(string), func(state string) string { return c.says(state, over) }), http.HandlerFunc(nobody))
			_, err := engine.Trip("ada", "create")
			if (err != nil) != (over == 1) || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s, with %d more than the most: %.400v", name, over, err)
			}
		}
	}
}

// A PAGE IS WHERE ITS ADDRESS BEGINS, whatever path the definition has after that, and
// nowhere while the company has not said where that is.
func TestWhereAPageIs(t *testing.T) {
	const page = `url: "https://{company.square.host}.plaza.example.com/settings/apps"`
	for url, there := range map[string]bool{
		`"https://apps.example.com"`:                            true,
		`"https://apps.example.com/{company.nobodys}"`:          true,
		`"https://apps.example.com?in={company.nobodys}"`:       true,
		`"https://apps.example.com#{company.nobodys}"`:          true,
		`"{company.own}"`:                                       true,
		`"{company.own}/apps/{company.nobodys}"`:                true,
		`"{company.nobodys}/apps"`:                              false,
		`"https://{company.square}.example.com/apps"`:           false,
		`"https://example.com/https://apps.example.com/{x}/up"`: false,
	} {
		at := definedFrom(t, plaza, page, "url: "+url)
		at = definedFrom(t, at, "    square:\n", "    own: {kind: url, label: Own, optional: true}\n    nobodys: {kind: url, label: Theirs, optional: true}\n    square:\n")
		p := lookers()
		p.Trip = func(_ context.Context, _ *module.Run, q module.TripQuestion) (module.TripAnswer, error) {
			return module.TripAnswer{Open: "https://apps.example.com/new?state=" + q.State}, nil
		}
		engine := moduletest.New(t, at, p, http.HandlerFunc(nobody))
		engine.Given = module.Values{"square": "north", "own": "https://apps.example.com/under/"}
		engine.Agents["ada"] = &moduletest.Agent{}
		if _, err := engine.Trip("ada", "create"); (err == nil) != there {
			t.Errorf("with a page at %s, it ends with %v", url, err)
		}
	}
}

// AS SOMEBODY LEAVES NOTHING CHANGES: what does, and what is to be kept, is for the way back.
func TestATripOnlyLooks(t *testing.T) {
	var said []string
	p := lookers()
	p.Trip = func(ctx context.Context, run *module.Run, q module.TripQuestion) (module.TripAnswer, error) {
		if q.Until.Sub(q.Now) != 30*time.Second {
			t.Errorf("it has %s", q.Until.Sub(q.Now))
		}
		client := run.HTTP(module.Nobody)
		keeping, _ := module.Keep(ctx, "agent.token", "token")
		req, err := http.NewRequestWithContext(keeping, http.MethodGet, plazaAPI+"me", nil)
		if err != nil {
			return module.TripAnswer{}, err
		}
		said = append(said, says(client.Post(plazaAPI+"codes/1", "", nil)), says(client.Do(req)), says(client.Get(plazaAPI+"me")))
		return module.TripAnswer{Open: settings + "?state=" + q.State}, nil
	}
	engine, ada := squares(t, p, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "hello") }))
	if _, err := engine.Trip("ada", "create"); err != nil {
		t.Fatal(err)
	}
	want := []string{`the question "trip" only looks, and this request may change something at the app. A change belongs in a tool that says writes: true, in the writes of a plan, or in a question that asks for one. Only a request that changes nothing there goes under program.reads in the module's definition`,
		`the question "trip" keeps nothing`, "hello"}
	if !slices.Equal(said, want) || !ada.Tried.IsZero() {
		t.Errorf("it is told %q, want %q; and a create may have gone out: %v", said, want, ada.Tried)
	}
}

// WHAT A TRIP LEAVES BEHIND. Beside a refusal that is nothing, so whoever approved another
// agent's app leaves this one with its own. What a run without an answer has kept stays: it
// may be all there is of an app that was made.
func TestWhatATripLeavesBehind(t *testing.T) {
	brought := func(ctx context.Context, run *module.Run) error {
		ctx, owner := module.Keep(ctx, "company.owner", "owner")
		_, err := brings(ctx, run, "1")
		return errors.Join(err, owner.Err())
	}
	const before, now = "an-old-token app-0 olga", "the-new-token app-1 otto"
	for name, c := range map[string]struct {
		does func(context.Context, *module.Run) (module.TripBackAnswer, error)
		had  bool   // whether there was something before
		want string // the error
		has  string // what the engine keeps then
		same bool   // whether the credential on record is still the one in use
	}{
		"done": {func(ctx context.Context, run *module.Run) (module.TripBackAnswer, error) {
			return module.TripBackAnswer{}, brought(ctx, run)
		}, true, "", now, false},
		"done, with nothing brought": {func(context.Context, *module.Run) (module.TripBackAnswer, error) {
			return module.TripBackAnswer{Then: "install"}, nil
		}, true, "", before, true},
		"refused": {func(ctx context.Context, run *module.Run) (module.TripBackAnswer, error) {
			return module.TripBackAnswer{}, errors.Join(brought(ctx, run), &module.Refused{Said: "This is Bob's app."})
		}, true, "This is Bob's app.", before, true},
		"refused, and nothing before": {func(ctx context.Context, run *module.Run) (module.TripBackAnswer, error) {
			return module.TripBackAnswer{}, errors.Join(brought(ctx, run), &module.Refused{Said: "This is Bob's app."})
		}, false, "This is Bob's app.", "  ", true},
		"failed": {func(ctx context.Context, run *module.Run) (module.TripBackAnswer, error) {
			return module.TripBackAnswer{}, errors.Join(brought(ctx, run), errors.New("it forgot what came next"))
		}, true, "the program failed: it forgot what came next", now, false},
		"in a circle": {func(ctx context.Context, run *module.Run) (module.TripBackAnswer, error) {
			return module.TripBackAnswer{Then: "create"}, brought(ctx, run)
		}, true, `the engine does not take the answer: it leads on to "create", which is no trip that the definition has after "create"`, now, false},
		"to nowhere": {func(ctx context.Context, run *module.Run) (module.TripBackAnswer, error) {
			return module.TripBackAnswer{Then: "approve"}, brought(ctx, run)
		}, true, `the engine does not take the answer: it leads on to "approve", which is no trip that the definition has after "create"`, now, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := lookers()
				p.TripBack = func(ctx context.Context, run *module.Run, q module.TripBackQuestion) (module.TripBackAnswer, error) {
					if fmt.Sprint(q.Query) != "map[code:1]" || q.Until.Sub(q.Now) != time.Minute || !q.Agent.Tried.IsZero() {
						t.Errorf("the program is asked %+v", q)
					}
					return c.does(ctx, run)
				}
				engine, ada := squares(t, p, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					fmt.Fprint(w, `{"id":"app-1","token":"the-new-token","proof":"the-new-proof","owner":"otto"}`)
				}))
				if c.had {
					ada.Given = module.Values{"token": "an-old-token", "app": "app-0"}
					ada.Account, ada.Credential = &module.Known{ID: "app-0"}, &module.Credential{ID: "t-0"}
					engine.Given["owner"] = "olga"
				}
				given, own := engine.Given, ada.Given
				_, err := engine.TripBack("ada", "create", url.Values{"code": {"1"}, "state": {"s"}, "twice": {"a", "b"}})
				if (err == nil) != (c.want == "") || err != nil && err.Error() != c.want {
					t.Errorf("it ends with %v, want %s", err, c.want)
				}
				has := ada.Given.Text("token") + " " + ada.Given.Text("app") + " " + engine.Given.Text("owner")
				if has != c.has || (ada.Credential != nil) != (c.same && c.had) {
					t.Errorf("the engine keeps %q, and %+v is on record; want %q", has, ada.Credential, c.has)
				}
				if c.had && fmt.Sprint(given, own) != fmt.Sprint(engine.Given, ada.Given) {
					t.Error("a test that holds what was given no longer sees what the engine keeps")
				}
				// Where nobody knew of an account the next look is for one that the trip made.
				if ada.Tried.IsZero() != c.had || !c.had && !ada.Tried.Equal(time.Now()) {
					t.Errorf("a create went out at %v", ada.Tried)
				}
			})
		})
	}
}

// What a program in another language can answer of a way back, and the library never does.
func TestWhatAWayBackMayNotAnswer(t *testing.T) {
	for answer, want := range map[string]string{
		`{"then":"install","refused":{"said":"No."}}`: "the engine does not take the answer: it leads on, and is refused as well",
		`{"refused":{"said":" "}}`:                    "the engine does not take the answer: it refuses without a word about why",
		`{"open":"` + settings + `"}`:                 "",
	} {
		engine, _ := squares(t, script(`{"answer":`+answer+`}`), http.HandlerFunc(nobody))
		if _, err := engine.TripBack("ada", "create", nil); err == nil || want != "" && err.Error() != want {
			t.Errorf("%s ends with %v, want %s", answer, err, want)
		}
	}
}

// WHAT THE ENGINE WOULD NOT ASK IS AN ERROR, and the program hears nothing. Somebody can
// still come back for an agent that was turned off meanwhile: the program is told so, and
// what it brings is there to be taken away again.
func TestATripThatNobodyGoesOn(t *testing.T) {
	const noWayBack = "the engine sends nobody to the vendor while it has no address for them to come back to"
	heard := 0
	p := lookers()
	p.TripBack = func(_ context.Context, _ *module.Run, q module.TripBackQuestion) (module.TripBackAnswer, error) {
		if heard++; q.Agent.On {
			t.Errorf("the program is asked %+v", q)
		}
		return module.TripBackAnswer{}, nil
	}
	p.Trip = func(context.Context, *module.Run, module.TripQuestion) (module.TripAnswer, error) {
		heard++
		return module.TripAnswer{}, nil
	}
	p.Accounts = func(context.Context, *module.Run, module.AccountsQuestion) (module.AccountsAnswer, error) {
		return module.AccountsAnswer{Agents: map[string]module.Account{"ada": {There: true, ID: "app-1"}}}, nil
	}
	engine, ada := squares(t, p, http.HandlerFunc(nobody))
	refuses := func(of string, err error, want string) {
		t.Helper()
		if err == nil || err.Error() != want || heard != 0 {
			t.Errorf("%s: %v, and the program is asked %d times; want %s", of, err, heard, want)
		}
	}
	trip := func(agent, trip string) error { _, err := engine.Trip(agent, trip); return err }
	back := func(agent, trip string) error { _, err := engine.TripBack(agent, trip, nil); return err }
	change := func(change string) error { _, err := engine.Change("ada", change); return err }
	refuses("another trip", trip("ada", "approve"), `the definition has no trip "approve"`)
	refuses("back from it", back("ada", "approve"), `the definition has no trip "approve"`)
	refuses("nobody", trip("bob", "create"), `there is no agent "bob"`)
	refuses("nobody, back", back("bob", "create"), `there is no agent "bob"`)
	engine.Addresses.Back = ""
	refuses("no way back", trip("ada", "create"), noWayBack)
	refuses("back from nowhere", back("ada", "create"), noWayBack)
	for _, brings := range []string{"create", "enable", "mint", "rotate"} {
		refuses(brings, change(brings), noWayBack)
	}
	for _, other := range []string{"level", "disable", "revoke", "remove"} {
		if err := change(other); err != nil {
			t.Errorf("a %s needs no way back, and ends with %v", other, err)
		}
	}
	engine.Addresses.Back, ada.Off = "https://crewlet.example.com/trips/plaza", true
	refuses("turned off", trip("ada", "create"), "the connection is turned off for ada, so nothing is done there as this agent")
	if err := back("ada", "create"); err != nil || heard != 1 {
		t.Errorf("back for an agent that is off: %v, and the program is asked %d times", err, heard)
	}
}

// THE ENGINE'S OWN ADDRESSES are in each question that an app may be made or finished in,
// as they are for that agent. A definition that sends nobody away is told where the agent's
// events go, and nothing where they have no address of their own.
func TestTheEnginesOwnAddresses(t *testing.T) {
	const at = "https://crewlet.example.com"
	untraveled := definedFrom(t, plaza, "    trips:\n", "    no_trips:\n")
	for name, c := range map[string]struct {
		file   string
		change func(*module.Addresses)
		want   module.Addresses
		stays  bool // whether nobody is sent away
	}{
		"an address for each agent": {file: plaza, want: module.Addresses{Back: at + "/trips/plaza", Webhook: at + "/webhooks/plaza/ada"}},
		"one more for the company": {file: definedFrom(t, plaza, "address: agent\n", "address: [company, agent]\n"),
			want: module.Addresses{Back: at + "/trips/plaza", Webhook: at + "/webhooks/plaza/ada"}},
		"one for the company": {file: definedFrom(t, plaza, "  address: agent\n", ""), want: module.Addresses{Back: at + "/trips/plaza", Webhook: at + "/webhooks/plaza"}},
		"no webhook":          {file: definedFrom(t, plaza, "\nwebhook:\n", "\nno_webhook:\n"), want: module.Addresses{Back: at + "/trips/plaza"}},
		"none that a vendor reaches": {file: plaza, change: func(a *module.Addresses) { a.Webhook = "" },
			want: module.Addresses{Back: at + "/trips/plaza"}},
		"no trips": {file: untraveled, want: module.Addresses{Webhook: at + "/webhooks/plaza/ada"}, stays: true},
		// It needs none to begin a change either.
		"no trips, and one for the company": {file: definedFrom(t, untraveled, "  address: agent\n", ""),
			change: func(a *module.Addresses) { a.Back = "" }, stays: true},
	} {
		t.Run(name, func(t *testing.T) {
			told := map[string]module.Addresses{}
			p := lookers()
			p.Change = func(_ context.Context, _ *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
				told["change"] = q.Addresses
				return module.ChangeAnswer{ID: "app-1", Waits: &module.Waits{For: "Ada needs an app."}}, nil
			}
			p.Trip = func(_ context.Context, _ *module.Run, q module.TripQuestion) (module.TripAnswer, error) {
				told["trip"] = q.Addresses
				return module.TripAnswer{Open: settings + "?state=" + q.State}, nil
			}
			p.TripBack = func(_ context.Context, _ *module.Run, q module.TripBackQuestion) (module.TripBackAnswer, error) {
				told["trip_back"] = q.Addresses
				return module.TripBackAnswer{}, nil
			}
			want := map[string]module.Addresses{"change": c.want, "trip": c.want, "trip_back": c.want}
			if c.stays {
				p.Trip, p.TripBack, want = nil, nil, map[string]module.Addresses{"change": c.want}
			}
			engine := moduletest.New(t, c.file, p, http.HandlerFunc(nobody))
			engine.Given["square"], engine.Agents["ada"] = "north", &moduletest.Agent{}
			if c.change != nil {
				c.change(&engine.Addresses)
			}
			_, err := engine.Change("ada", "create")
			if p.Trip != nil {
				_, left := engine.Trip("ada", "create")
				_, back := engine.TripBack("ada", "create", nil)
				err = errors.Join(err, left, back)
			}
			if err != nil || !maps.Equal(told, want) {
				t.Errorf("the program is told %+v, %v, want %+v", told, err, want)
			}
		})
	}
}

// A STEP THAT WAITS FOR A TRIP says so of one there is, and leaves it to the engine where
// that leads.
func TestAStepThatWaitsForATrip(t *testing.T) {
	for want, waits := range map[string]module.Waits{
		"": {For: "Ada needs an app.", Trip: "install"},
		`the engine does not take the answer: it waits for the trip "approve", which the definition has not`:              {For: "Ada needs an app.", Trip: "approve"},
		"the engine does not take the answer: it waits for a trip, and sends the person to an address of its own as well": {For: "Ada needs an app.", Trip: "install", URL: settings},
	} {
		p := lookers()
		p.Change = func(context.Context, *module.Run, module.ChangeQuestion) (module.ChangeAnswer, error) {
			return module.ChangeAnswer{Waits: &waits}, nil
		}
		engine, _ := squares(t, p, http.HandlerFunc(nobody))
		did, err := engine.Change("ada", "create")
		if (err == nil) != (want == "") || err != nil && err.Error() != want {
			t.Errorf("%+v ends with %v, want %s", waits, err, want)
		}
		if err == nil && (len(did) != 1 || *did[0].Waits != waits) {
			t.Errorf("the change comes to %+v", did)
		}
	}

	p := lookers()
	p.Change = func(context.Context, *module.Run, module.ChangeQuestion) (module.ChangeAnswer, error) {
		return module.ChangeAnswer{Waits: &module.Waits{For: "Ada needs an app.", URL: "http://plaza.example.com"}}, nil
	}
	engine, _ := squares(t, p, http.HandlerFunc(nobody))
	if did, err := engine.Change("ada", "create"); err != nil || *did[0].Waits != (module.Waits{For: "Ada needs an app."}) {
		t.Errorf("without TLS an address is left out, and it comes to %+v, %v", did, err)
	}
}

// WHAT SOMEBODY BROUGHT WHILE A CREATE WAITED FOR THEM IS THE CREATE'S, which then need not
// make another one. A rotate has to: what is there is what it is to replace. An enable only
// makes one where there is none.
func TestACreateThatWaitedForATrip(t *testing.T) {
	const nothing = "the program says that the change is done, and no request has kept agent.token, which the agent signs in with"
	for name, c := range map[string]struct {
		change string
		there  bool // whether a look finds the account
		token  any
		trips  string // what the definition has for its trips
		want   string
	}{
		"a create":                    {"create", false, "the-new-token", "trips", ""},
		"a create with nothing":       {"create", false, nil, "trips", nothing},
		"a rotate":                    {"rotate", true, "the-new-token", "trips", nothing},
		"an enable":                   {"enable", true, "the-new-token", "trips", ""},
		"an enable with nothing":      {"enable", true, nil, "trips", nothing},
		"a create of no trips at all": {"create", false, "the-new-token", "no_trips", nothing},
	} {
		t.Run(name, func(t *testing.T) {
			p := lookers()
			p.Accounts = func(context.Context, *module.Run, module.AccountsQuestion) (module.AccountsAnswer, error) {
				return module.AccountsAnswer{Agents: map[string]module.Account{"ada": {There: c.there, ID: "app-1"}}}, nil
			}
			p.Change = func(context.Context, *module.Run, module.ChangeQuestion) (module.ChangeAnswer, error) {
				return module.ChangeAnswer{ID: "app-1"}, nil
			}
			if c.trips != "trips" {
				p.Trip, p.TripBack = nil, nil
			}
			engine := moduletest.New(t, definedFrom(t, plaza, "    trips:\n", "    "+c.trips+":\n"), p, http.HandlerFunc(nobody))
			ada := &moduletest.Agent{Given: module.Values{}}
			if engine.Given["square"], engine.Agents["ada"] = "north", ada; c.token != nil {
				ada.Given["token"] = c.token
			}
			_, err := engine.Change("ada", c.change)
			if (err == nil) != (c.want == "") || err != nil && err.Error() != c.want {
				t.Errorf("it ends with %v, want %s", err, c.want)
			}
			if err == nil && (ada.Credential == nil || ada.Credential.Since.IsZero()) {
				t.Errorf("the engine has %+v on record", ada)
			}
		})
	}
}
