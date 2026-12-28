package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// slack is a stand-in for Slack's Web API. It is held to what theirs does: whatever comes of a
// call it answers 200 and says in the body whether it did it, and a call that takes no JSON
// answers one with JSON as if nothing had been asked.
type slack struct {
	t *testing.T

	mu sync.Mutex

	// answers are what a call comes to, by its name: a text of JSON, or a function of what
	// was sent and of who asked.
	answers map[string]any

	// asked are the calls that came, each with who made it.
	asked []string
	sent  map[string]url.Values // what came with the last of each
}

// ask is one call as a function of the stand-in's sees it.
type ask struct {
	who  string // the token that signed it
	form url.Values
}

func newSlack(t *testing.T) *slack {
	return &slack{t: t, sent: map[string]url.Values{}, answers: map[string]any{
		"tooling.tokens.rotate":  `{"ok":true,"token":"xoxe.xoxp-company","refresh_token":"xoxe-the-next","team_id":"T1","user_id":"U7","iat":1766900000,"exp":4070908800}`,
		"apps.manifest.validate": `{"ok":true}`,
	}}
}

// scopes are what the stand-in says of every bot's token in its header.
func (s *slack) scopes(who string) string {
	if strings.HasPrefix(who, "xoxb-short") {
		return "app_mentions:read,channels:history,chat:write"
	}
	return strings.Join(scopes, ",") + ",identify"
}

func (s *slack) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	who := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if user, password, ok := r.BasicAuth(); ok {
		who = user + ":" + password
	}
	call, ok := strings.CutPrefix(r.URL.Scheme+"://"+r.URL.Host+r.URL.Path, calls)
	if !ok {
		call = r.URL.String() // a file
	}
	form := r.URL.Query()
	if r.Method == http.MethodPost {
		if of := r.Header.Get("Content-Type"); of != "application/x-www-form-urlencoded" {
			s.t.Errorf("%s was sent as %q", call, of)
		}
		body, _ := io.ReadAll(r.Body)
		form, _ = url.ParseQuery(string(body))
	}
	if writes := strings.HasPrefix(call, "apps.") || strings.HasPrefix(call, "auth.") || strings.HasPrefix(call, "oauth.") || strings.HasPrefix(call, "tooling."); writes != (r.Method == http.MethodPost) {
		s.t.Errorf("%s came as a %s", call, r.Method)
	}
	s.asked = append(s.asked, who+" "+call)
	s.sent[call] = form
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if strings.HasPrefix(who, "xoxb-") && who != "xoxb-silent" {
		w.Header().Set("X-OAuth-Scopes", s.scopes(who))
	}
	switch answer := s.answers[call].(type) {
	case nil:
		_, _ = io.WriteString(w, `{"ok":false,"error":"unknown_method"}`)
	case string:
		_, _ = io.WriteString(w, answer)
	case http.HandlerFunc:
		answer(w, r)
	case func(ask) string:
		_, _ = io.WriteString(w, answer(ask{who, form}))
	default:
		s.t.Errorf("%s has an answer of %T", call, answer)
	}
}

// were are the calls that came since the last look, in the order of their names, without those
// that renew the company's token.
func (s *slack) were() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	asked := slices.DeleteFunc(s.asked, func(a string) bool { return strings.HasSuffix(a, "tooling.tokens.rotate") })
	s.asked = nil
	slices.Sort(asked)
	return asked
}

// manifest is the one that came with a call.
func (s *slack) manifest(call string) obj {
	s.t.Helper()
	var m obj
	if err := json.Unmarshal([]byte(s.sent[call].Get("manifest")), &m); err != nil {
		s.t.Fatalf("the manifest of %s: %v", call, err)
	}
	return m
}

const (
	itsApp    = "A0ADA"
	webhookAt = "https://crewlet.example.com/webhooks/slack/ada"
	backAt    = "https://crewlet.example.com/trips/slack"
)

// adasIdentity is what Slack says to a token of ada's app.
const adasIdentity = `{"ok":true,"url":"https://acme-team.slack.com/","team":"Acme","user":"ada","team_id":"T1","user_id":"U0ADA","bot_id":"B0ADA"}`

func isNo(code string) string { return `{"ok":false,"error":"` + code + `"}` }

// company plays the engine for a company with one agent, whose app is made and approved.
func company(t *testing.T, vendor *slack) *moduletest.Engine {
	t.Helper()
	return companyOf(t, vendor, program)
}

// companyOf is [company] with another program than the module's.
func companyOf(t *testing.T, vendor *slack, program module.Program) *moduletest.Engine {
	t.Helper()
	vendor.answers["auth.test"] = adasIdentity
	engine := moduletest.New(t, "module.yaml", program, vendor)
	engine.Given = module.Values{"refresh_token": "xoxe-the-first"}
	engine.Agents["ada"] = &moduletest.Agent{
		Given: module.Values{
			"app_id": itsApp, "client_id": "1.2", "client_secret": "adas-client-secret", "signing_secret": "what-adas-app-signs-with", "bot_token": "xoxb-ada",
		},
		Account:    &module.Known{ID: itsApp, Name: "ada", Also: []string{"U0ADA", "B0ADA"}},
		Credential: &module.Credential{Since: time.Now().Add(-time.Hour)},
	}
	return engine
}

// asMade is the manifest that ada's app was made with, as Slack exports it: with what it adds,
// and without what is off.
func asMade(t *testing.T) obj {
	t.Helper()
	text, err := json.Marshal(manifestOf(module.Agent{Handle: "ada", Name: "Ada"}, module.Addresses{Back: backAt, Webhook: webhookAt}))
	if err != nil {
		t.Fatal(err)
	}
	var m obj
	if err := json.Unmarshal(text, &m); err != nil {
		t.Fatal(err)
	}
	m["display_information"].(obj)["background_color"] = "#112233"
	delete(m["settings"].(obj), "socket_mode_enabled")
	delete(m["features"].(obj)["app_home"].(obj), "messages_tab_read_only_enabled")
	slices.Reverse(m["oauth_config"].(obj)["scopes"].(obj)["bot"].([]any))
	return m
}

func exported(t *testing.T, m obj) string {
	t.Helper()
	text, err := json.Marshal(obj{"ok": true, "manifest": m})
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// same holds got to be want.
func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}

// refused holds err to be a refusal in these words, with this remedy.
func refused(t *testing.T, err error, said, remedy string) {
	t.Helper()
	r, ok := err.(*module.Refused) //nolint:errorlint // the kit hands over what the program told
	if !ok || r.Said != said || r.Remedy != remedy {
		t.Errorf("refused as %+v (%v)\nwant %q\n     %q", r, err, said, remedy)
	}
}
