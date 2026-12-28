package main

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	adasEvents = here + "/ada"
	writeHook  = "PATCH " + appsSetting
	inside     = "http://localhost:8200/webhooks/github"
)

// allEvents are what an app may subscribe to with the permissions that those of [apps] have.
var allEvents = []any{
	"issues", "issue_comment", "pull_request", "pull_request_review", "pull_request_review_comment", "workflow_run",
}

// hooked has ada's app with the webhook that GitHub made of the manifest, which signs with a
// secret of GitHub's own.
func hooked(t *testing.T) (*github, *moduletest.Engine) {
	t.Helper()
	gh, engine := apps(t)
	engine.Addresses = module.Addresses{Back: comeBack, Webhook: here}
	gh.adas(thisApp, obj{"events": allEvents})
	gh.leads(obj{"url": adasEvents, "content_type": "json", "insecure_ssl": "0", "secret": "********"})
	gh.answers[writeHook] = perApp{"app 101": func() any {
		gh.leads(obj{})
		var now obj
		if err := json.Unmarshal([]byte(gh.sent[len(gh.sent)-1]), &now); err != nil {
			gh.t.Error(err)
		}
		now["secret"] = "********" // as it shows it to everybody
		gh.leads(now)
		return now
	}}
	return gh, engine
}

// leads is where the webhook of ada's app leads, as GitHub shows it.
func (g *github) leads(to any) { g.answers[appsSetting] = perApp{"app 101": to} }

// written are the bodies that GitHub was sent since the last look.
func (g *github) written() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	sent := g.sent
	g.sent = nil
	return sent
}

func finds(t *testing.T, what string, got module.WebhookAnswer, err error, want ...module.Found) {
	t.Helper()
	if err != nil || !slices.Equal(got.Found, want) {
		t.Errorf("%s: %+v (%v)\nwant %+v", what, got.Found, err, want)
	}
}

// TestAnAppsWebhook holds that it leads to the agent's own address and signs with the secret
// that the engine made, whatever became of it; that GitHub is told nothing where nothing
// differs; and that a look changes nothing.
func TestAnAppsWebhook(t *testing.T) {
	gh, engine := hooked(t)
	ada := engine.Agents["ada"]
	right := func(what string) {
		t.Helper()
		got, err := engine.Webhook("ada", module.WantKept, adasEvents, false)
		finds(t, what, got, err)
		want := obj{"url": adasEvents, "content_type": "json", "insecure_ssl": "0", "secret": ada.Given.Text("webhook_secret")}
		sent, is := gh.written(), obj{}
		if len(sent) != 1 || json.Unmarshal([]byte(sent[0]), &is) != nil || !reflect.DeepEqual(is, want) {
			t.Errorf("%s: GitHub is told %q, want %v once", what, sent, want)
		}
		got, err = engine.Webhook("ada", module.WantKept, adasEvents, false)
		finds(t, what+", once more", got, err)
		if sent := gh.written(); len(sent)+len(got.Keep) > 0 {
			t.Errorf("%s: once more GitHub is told %q, and %v is kept", what, sent, got.Keep)
		}
	}
	right("with the secret that GitHub made")
	before := ada.Given.Text("registered")
	ada.Given["webhook_secret"] = "another-secret"
	right("with another secret")
	if before == "" || ada.Given.Text("registered") == before {
		t.Errorf("on record is %q, after %q", ada.Given.Text("registered"), before)
	}

	for has, now := range map[string]obj{
		"another address":                    {"url": "https://old.acme.example/webhooks/github/ada"},
		"another format":                     {"content_type": "form"},
		"its certificate check off":          {"insecure_ssl": 1},
		"another address and another format": {"url": elsewhere, "content_type": "form"},
		"another secret and another address": {"url": elsewhere},
		"another secret":                     {},
	} {
		gh.leads(with(obj{"url": adasEvents, "content_type": "json", "insecure_ssl": 0, "secret": "********"}, now))
		if strings.Contains(has, "secret") {
			ada.Given["registered"] = "0123456789ab"
		}
		got, err := engine.Webhook("ada", module.WantKept, adasEvents, true)
		finds(t, "a look at "+has, got, err, module.Found{
			Kind: module.IngressBlocked, Title: "Webhook changed at GitHub", URL: strings.TrimSuffix(appPages, "/"),
			Said: "The webhook of the app acme-ada has " + has + ". Crewlet corrects it at the next sync.",
		})
		if sent := gh.written(); len(sent) > 0 {
			t.Errorf("a look at %s tells GitHub %q", has, sent)
		}
		right(has)
	}
}

// TestAnAppWithoutAWebhook holds that a person is told what to tick, since GitHub has no call
// for it, and that nobody is where the organization's webhook brings everything.
func TestAnAppWithoutAWebhook(t *testing.T) {
	for what, none := range map[string]any{
		"GitHub knows of none": no{status: http.StatusNotFound, said: "Not Found"}, "one that leads nowhere": obj{"url": "", "content_type": "form", "insecure_ssl": "0"},
	} {
		gh, engine := hooked(t)
		gh.leads(none)
		gh.adas(thisApp, obj{"events": []any{}})
		got, err := engine.Webhook("ada", module.WantKept, adasEvents, false)
		finds(t, what, got, err, module.Found{
			Kind: module.IngressBlocked, Title: "The app has no webhook", URL: strings.TrimSuffix(appPages, "/"),
			Said: "The app acme-ada was made without a webhook, so nothing that happens at GitHub wakes Ada.",
			Remedy: "In the app's settings tick Active under Webhook, enter " + adasEvents + " as its URL and save. Then tick " +
				"Issues, Issue comment, Pull request, Pull request review, Pull request review comment and Workflow run " +
				"under Permissions & events. Crewlet sets the secret itself",
		})
		engine.Given["coverage"], engine.Given["token"] = everywhere, "owners-token"
		got, err = engine.Webhook("ada", module.WantKept, adasEvents, false)
		finds(t, what+", and the organization has one", got, err)
		if sent := gh.written(); len(sent) > 0 || engine.Agents["ada"].Given.Has("registered") {
			t.Errorf("%s: GitHub is told %q", what, sent)
		}
		delete(engine.Given, "coverage")
		gh.adas(thisApp, obj{"events": []any{}, "permissions": obj{"contents": "write"}})
		got, err = engine.Webhook("ada", module.WantKept, adasEvents, false)
		finds(t, what+", and its permissions bring no events", got, err)
	}
}

// TestAnAppThatHearsLessThanItMay holds that an event that nobody subscribed the app to is
// told, and one that its permissions do not allow is not.
func TestAnAppThatHearsLessThanItMay(t *testing.T) {
	gh, engine := hooked(t)
	gh.adas(thisApp, obj{"events": []any{"issues", "pull_request", "pull_request_review", "pull_request_review_comment"}, "permissions": obj{"issues": "write", "pull_requests": "read"}})
	got, err := engine.Webhook("ada", module.WantKept, adasEvents, false)
	finds(t, "without the comments", got, err, module.Found{
		Kind: module.CoveragePartial, Title: "The app does not hear everything", URL: appPages + "permissions",
		Said:   "The app acme-ada is not subscribed to Issue comment, so none of that wakes Ada.",
		Remedy: "Tick Issue comment under Subscribe to events",
	})
	if sent := gh.written(); len(sent) != 1 || !engine.Agents["ada"].Given.Has("registered") {
		t.Errorf("its webhook is not put right for that: GitHub is told %q", sent)
	}
	engine.Given["coverage"], engine.Given["token"] = everywhere, "owners-token"
	got, err = engine.Webhook("ada", module.WantKept, adasEvents, false)
	finds(t, "where the organization's webhook brings them", got, err)
}

// TestWhereGitHubCannotReachCrewlet holds that this is said once, and not for every agent, and
// that GitHub is asked for nothing then.
func TestWhereGitHubCannotReachCrewlet(t *testing.T) {
	gh, engine := hooked(t)
	gh.were()
	got, err := engine.Webhook("ada", module.WantKept, inside+"/ada", false)
	finds(t, "ada's", got, err)
	got, err = engine.Webhook("", module.WantKept, inside, false)
	finds(t, "the company's", got, err, module.Found{
		Kind: module.IngressBlocked, Title: "GitHub can't reach Crewlet",
		Said:   "GitHub can't send anything to localhost:8200, so nothing that happens there wakes an agent. The agents still push, review and comment.",
		Remedy: "Give Crewlet an address that GitHub reaches",
	})
	got, err = engine.Webhook("", module.WantGone, inside, false)
	finds(t, "the company's, wanted gone", got, err)
	if asked := gh.were(); len(asked) > 0 {
		t.Errorf("GitHub is asked %q", asked)
	}
}

// TestAWebhookThatGitHubDoesNotChange holds that a no is told with GitHub's words, that a fault
// is asked again, and that neither counts as told.
func TestAWebhookThatGitHubDoesNotChange(t *testing.T) {
	const remedy = "Look at the app's settings at GitHub, then try again"
	gh, engine := hooked(t)
	ada := engine.Agents["ada"].Given
	gh.answers[writeHook] = perApp{"app 101": no{status: http.StatusUnprocessableEntity, said: "Url is not supported"}}
	_, err := engine.Webhook("ada", module.WantKept, adasEvents, false)
	refused(t, err, "GitHub does not change the webhook of Ada's app: Url is not supported.", remedy)
	gh.answers[writeHook] = perApp{"app 101": no{status: http.StatusBadGateway, said: "Bad Gateway"}}
	_, err = engine.Webhook("ada", module.WantKept, adasEvents, false)
	failed(t, err, "the status 502")
	if ada.Has("registered") {
		t.Errorf("on record is %q", ada.Text("registered"))
	}
	gh.leads(no{status: http.StatusForbidden, said: "Not for you"})
	_, err = engine.Webhook("ada", module.WantKept, adasEvents, false)
	refused(t, err, "GitHub does not show the webhook of Ada's app: Not for you.", remedy)

	delete(gh.answers[thisApp].(perApp), "app 101")
	got, err := engine.Webhook("ada", module.WantKept, adasEvents, false)
	finds(t, "an app that somebody deleted", got, err)
}
