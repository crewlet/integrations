package growth_test

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/admob"
	"github.com/crewlet/integrations/modules/google_cloud/ads"
	"github.com/crewlet/integrations/modules/google_cloud/adsense"
	"github.com/crewlet/integrations/modules/google_cloud/analytics"
	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
	"github.com/crewlet/integrations/modules/google_cloud/play"
	"github.com/crewlet/integrations/modules/google_cloud/searchconsole"
)

// A product that a person signs in to has its APIs turned on, and no account is made that nobody
// would use.
func TestAProductWithoutAReader(t *testing.T) {
	program := searchconsole.Program()
	program.Company = growth.Setup{At: "Search Console", APIs: []string{"searchconsole.googleapis.com"}, NoReader: true}.Check
	e, g := growthtest.New(t, "..", "search_console", program)
	answer, err := e.Company(false)
	if err != nil || !g.APIs["searchconsole.googleapis.com"] || len(g.Accounts) != 0 || len(answer.Keep) != 0 {
		t.Errorf("it keeps %v, with the accounts %v and the APIs %v: %v", answer.Keep, g.Accounts, g.APIs, err)
	}
}

// NOBODY IS TOLD ABOUT AN AGENT where the company looks: at its own test, at what an agent can be
// given, at the atlas, and at what a step of work waits for.
func TestWhatTheCompanyIsToldWhereItLooks(t *testing.T) {
	const (
		reader  = "the company's reader, " + growthtest.Reader
		noToken = "Google does not let Crewlet sign in as " + reader + ": No."
		again   = "Save the connection's form, which makes that account again where it is gone. If Google still says no, turn the account on where it is off, or run Google Cloud's setup script again"
		signIn  = "Google does not take the company's sign-in: No."
		anew    = "Sign in again on the connection's settings"
		wait    = " did not answer (503). Try again in a few minutes."
	)
	test := func(e *moduletest.Engine) error { _, err := e.Company(false); return err }
	options := func(e *moduletest.Engine) error { _, err := e.Options(); return err }
	atlas := func(part string) func(*moduletest.Engine) error {
		return func(e *moduletest.Engine) error { _, err := e.Atlas(part); return err }
	}
	check := func(name string, args map[string]string) func(*moduletest.Engine) error {
		return func(e *moduletest.Engine) error { _, err := e.Check(name, args); return err }
	}
	track := check("track", map[string]string{"app": "com.example.shop", "track": "production"})
	reachable := check("app_reachable", map[string]string{"app": "com.example.shop"})
	given := map[string]module.Values{ // where it is more than the reader's token
		"admob": {"token": growthtest.SignedIn}, "adsense": {"token": growthtest.SignedIn},
		"google_play": {"reader_token": "reader-token", "looker_token": "reader-token"}}
	type words struct{ said, remedy string }
	for _, one := range []struct {
		product string
		program module.Program
		what    string
		look    func(*moduletest.Engine) error
		told    map[int]words // by Google's status, and nothing where the answer does without
	}{
		{"admob", admob.Program(), "its test", test, map[int]words{401: {signIn, anew},
			403: {"AdMob does not let the person who signed in read their accounts: No.", "Sign in as an Administrator or a Manager"}, 503: {"AdMob" + wait, ""}}},
		{"adsense", adsense.Program(), "its test", test, map[int]words{401: {signIn, anew},
			403: {"AdSense does not let the person who signed in read their accounts: No.", "Sign in as an Administrator or a Standard user"}, 503: {"AdSense" + wait, ""}}},
		{"admob", admob.Program(), "its options", options, map[int]words{}},
		{"adsense", adsense.Program(), "its options", options, map[int]words{}},
		{"google_ads", ads.Program(), "its options", options, map[int]words{503: {"Google Ads" + wait, ""}}},
		{"google_ads", ads.Program(), "the atlas", atlas("accounts"), map[int]words{401: {noToken, again},
			403: {"Google Ads does not let " + reader + ", do that: No.", "Give it the access level Read-only in your manager account"}, 503: {"Google Ads" + wait, ""}}},
		{"google_analytics", analytics.Program(), "its options", options, map[int]words{503: {"Google Analytics" + wait, ""}}},
		{"search_console", searchconsole.Program(), "its options", options, map[int]words{503: {"Search Console" + wait, ""}}},
		{"google_play", play.Program(), "its options", options, map[int]words{503: {"Google Play" + wait, ""}}},
		{"google_play", play.Program(), "the atlas", atlas("apps"), map[int]words{401: {noToken, again},
			403: {"Google Play does not let " + reader + ", do that: No.", "Invite it in Play Console with View app information"}, 503: {"Google Play" + wait, ""}}},
		{"google_play", play.Program(), "a release", track, map[int]words{401: {noToken, again},
			403: {"Google Play does not let " + reader + ", do that: No.", "Invite it in Play Console with View app information"}, 503: {"Google Play" + wait, ""}}},
		{"google_play", play.Program(), "an app", reachable, map[int]words{401: {noToken, again}, 503: {"Google Play" + wait, ""}}},
	} {
		e, g := growthtest.New(t, "..", one.product, one.program)
		if values, is := given[one.product]; is {
			e.Given = maps.Clone(values)
		}
		if _, err := e.Company(false); err != nil { // it turns the APIs on, and finds that they were off
			t.Fatalf("%s: %v", one.product, err)
		}
		for _, status := range []int{401, 403, 503} {
			g.Product = func(string, string, *http.Request, growthtest.Obj) (int, any) { return growthtest.Fault(status, "No.") }
			err := one.look(e)
			var got words
			if r, is := errors.AsType[*module.Refused](err); is {
				got = words{r.Said, r.Remedy}
			} else if err != nil {
				t.Errorf("%s, %s, at a %d: %v, want a refusal", one.product, one.what, status, err)
				continue
			}
			if got != one.told[status] {
				t.Errorf("%s, %s, at a %d: a person reads\n%q, want\n%q", one.product, one.what, status, got, one.told[status])
			}
		}
	}
}

// A PRODUCT RESTS ON GOOGLE CLOUD'S OWN SIGN-IN. Where that is refused, a person is sent there,
// and not to roles that are as they should be.
func TestAProductWithoutGoogleCloudsSignIn(t *testing.T) {
	e, g := growthtest.New(t, "..", "search_console", searchconsole.Program())
	at := "GET serviceusage.googleapis.com/v1/projects/" + growthtest.Project + "/services:batchGet"
	for name, c := range map[string]struct {
		no        string
		says, not []string
	}{
		"the sign-in": {`401 The target service indicated by the "audience" parameters is invalid.`, []string{"does not let Crewlet in through the Google Cloud connection", "Open Google Cloud", "press Test"}, []string{"its roles", "audience"}},
		"its roles":   {"403 The caller does not have permission.", []string{"look after agents' accounts", "setup script again", "its roles", "https://shell.cloud.google.com/"}, []string{"press Test"}},
	} {
		g.Refuse[at] = c.no
		_, err := e.Company(true)
		r, is := errors.AsType[*module.Refused](err)
		if !is {
			t.Errorf("%s: it says %v, want a refusal", name, err)
			continue
		}
		words := r.Said + " " + r.Remedy + " " + r.URL
		for _, one := range c.says {
			if !strings.Contains(words, one) {
				t.Errorf("%s: it says %q, want %q", name, words, one)
			}
		}
		for _, one := range c.not {
			if strings.Contains(words, one) {
				t.Errorf("%s: it says %q, with %q", name, words, one)
			}
		}
	}
}

// Google answers some methods with a list, and some with a text.
func TestAnAnswerThatIsNoObject(t *testing.T) {
	const at = "searchconsole.googleapis.com/v1/report"
	table := growth.Catalog{At: "Search Console", Levels: []string{"read"}, Needs: map[growth.Class]string{growth.Read: "read"},
		Operations: func() []growth.Operation {
			return []growth.Operation{
				{ID: "report", Method: "GET", URL: "https://" + at, As: "read"},
				{ID: "csv", Method: "GET", URL: "https://" + at + ":csv", As: "read", Text: true},
			}
		}}
	var cut func(any) (any, error)
	program := searchconsole.Program()
	program.Tools["sites"] = func(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
		call, err := table.New("report", nil, nil, nil)
		if err != nil {
			return nil, err
		}
		return table.Read(ctx, run, growth.Reading{Call: call, Cut: cut, Secrets: []string{"key"}})
	}
	program.Tools["sitemaps"] = func(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
		call, err := table.New("csv", nil, nil, nil)
		if err != nil {
			return nil, err
		}
		return table.Read(ctx, run, growth.Reading{Call: call})
	}
	e, g := growthtest.New(t, "..", "search_console", program)
	e.Agents["ada"] = &moduletest.Agent{Given: module.Values{"read_token": growthtest.SignedIn}, Access: module.Access{Level: "read", Scope: []string{"sc-domain:example.com"}}}

	g.Answers["GET "+at] = []any{growthtest.Obj{"key": "s3cr3t"}, growthtest.Obj{"row": 9007199254740993}}
	text, err := e.Tool("ada", "sites", nil)
	if err != nil || text != "report\n"+`[{"key":"[withheld by Crewlet]"},{"row":9007199254740993}]` {
		t.Errorf("a list reads %q, %v", text, err)
	}
	cut = func(answer any) (any, error) { return slices.Delete(answer.([]any), 0, 1), nil }
	if text, err = e.Tool("ada", "sites", nil); err != nil || strings.Contains(text, "key") || !strings.Contains(text, "row") {
		t.Errorf("a list that is cut reads %q, %v", text, err)
	}
	g.Answers["GET "+at+":csv"] = "day,\"a <b>\"\n1,2\n"
	if text, err = e.Tool("ada", "sitemaps", map[string]any{"site": "sc-domain:example.com"}); err != nil || text != "csv\nday,\"a <b>\"\n1,2\n" {
		t.Errorf("a text reads %q, %v", text, err)
	}
}
