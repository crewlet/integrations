package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	comeBack = "https://crewlet.example.com/trips/github"
	eventsTo = "https://crewlet.example.com/webhooks/github"
	convert  = "POST /app-manifests/c0de/conversions"
)

// away has a company whose ada has no app yet, and what GitHub hands over for the code of a
// new one.
func away(t *testing.T) (*github, *moduletest.Engine) {
	t.Helper()
	gh, engine := apps(t)
	engine.Addresses = module.Addresses{Back: comeBack, Webhook: eventsTo}
	ada := engine.Agents["ada"]
	ada.Given, ada.Account = module.Values{"token": "adas-token", "webhook_secret": "made-by-the-engine"}, nil
	ada.Permissions = levels{"contents": module.Write, "pull_requests": module.Write, "actions": module.Read}
	gh.answers[convert] = obj{
		"id": 101, "slug": "acme-ada", "owner": obj{"login": "Acme"}, "pem": aKey(), "webhook_secret": "what-github-signs-with",
		"client_secret": "nobody-needs-this", "html_url": "https://github.acme.example/apps/acme-ada",
	}
	return gh, engine
}

// asked is what the browser hands GitHub.
func asked(t *testing.T, to module.TripAnswer) (m map[string]any) {
	t.Helper()
	if to.Send == nil || len(to.Send.Fields) != 1 {
		t.Fatalf("it leads to %+v", to)
	}
	if err := json.Unmarshal([]byte(to.Send.Fields["manifest"]), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestTheAppThatAPersonCreates holds what is asked of GitHub in their name: an app of the
// organization's that nobody else can install, with what the company gives the agent and no
// more, and that brings them back.
func TestTheAppThatAPersonCreates(t *testing.T) {
	_, engine := away(t)
	to, err := engine.Trip("ada", "create")
	if err != nil {
		t.Fatal(err)
	}
	const at = "https://github.acme.example/organizations/acme/settings/apps/new?state="
	if !strings.HasPrefix(to.Send.URL, at) || len(to.Send.URL) < len(at)+8 {
		t.Errorf("it leads to %s", to.Send.URL)
	}
	want := map[string]any{
		"name": "acme Ada", "url": "https://crewlet.ai", "description": "Crewlet agent Ada, acting as itself on GitHub.", "public": false,
		"default_permissions": map[string]any{"metadata": "read", "contents": "write", "pull_requests": "write", "actions": "read"},
		"redirect_url":        comeBack, "setup_url": comeBack, "setup_on_update": true,
		"hook_attributes": map[string]any{"url": eventsTo + "/ada", "active": true},
		"default_events":  []any{"pull_request", "pull_request_review", "pull_request_review_comment", "workflow_run"},
	}
	if got := asked(t, to); !reflect.DeepEqual(got, want) {
		t.Errorf("GitHub is asked for %v\nwant                %v", got, want)
	}

	engine.Addresses.Webhook = "http://localhost:8200/webhooks/github"
	if to, err = engine.Trip("ada", "create"); err != nil {
		t.Fatal(err)
	}
	delete(want, "hook_attributes")
	delete(want, "default_events") // which GitHub takes of no app without a webhook
	if got := asked(t, to); !reflect.DeepEqual(got, want) {
		t.Errorf("where GitHub can't reach Crewlet it is asked for %v\nwant %v", got, want)
	}
}

// TestAnAgentGetsOneApp holds that whoever presses the button twice makes no second app: the
// first one's key would be overwritten, and the app left at GitHub for good.
func TestAnAgentGetsOneApp(t *testing.T) {
	gh, engine := apps(t)
	engine.Addresses = module.Addresses{Back: comeBack, Webhook: eventsTo}
	_, err := engine.Trip("ada", "create")
	refused(t, err, "Ada has the app acme-ada already.", "Check the agent again")
	gh.answers[thisApp].(perApp)["app 101"] = no{status: http.StatusUnauthorized, said: brokenSecret}
	_, err = engine.Trip("ada", "create")
	refused(t, err, "GitHub no longer accepts the key of Ada's app: "+brokenSecret+".", "Delete the app at GitHub, then check again and create it anew")
	delete(gh.answers[thisApp].(perApp), "app 101")
	if to, err := engine.Trip("ada", "create"); err != nil || to.Send == nil {
		t.Errorf("once it is deleted there it leads to %+v, %v", to, err)
	}
}

// TestWhatAnAppIsCalled holds that the name fits what GitHub takes, that it tells the agent
// where the two are too long together, and that two names cut alike still differ.
func TestWhatAnAppIsCalled(t *testing.T) {
	const long = "an-organization-with-a-long-name"
	for of, want := range map[[2]string]string{
		{"acme", "Ada"}:                                   "acme Ada",
		{"acme", "The keeper of our releases"}:            "acme The keeper of our releases",
		{long, "Ada"}:                                     "an-organization-with-a- Ada",
		{"acme", "The keeper of all our release"}:         "acme The keeper of all our release",
		{"acme", "The keeper of all our releases"}:        "acme The keeper of all our",
		{long, "Keeper of the releases"}:                  "an-o Keeper of the releases",
		{long, "Keepers of the releases"}:                 "an-o Keepers of the release",
		{"ab", "Keepers of the releases, and of more"}:    "ab Keepers of the releases,",
		{"acme", "Somebody whose name goes on and on"}:    "acme Somebody whose name go",
		{"acme", "Šārūnas, who writes in full"}:           "acme Šārūnas, who writes in full",
		{"acme", "Šārūnas, who writes in many alphabets"}: "acme Šārūnas, who writes in",
	} {
		got := appName(of[0], of[1])
		rest, whole := strings.CutPrefix(got, want)
		if utf8.RuneCountInString(got) > nameMost || !whole || rest != "" && (len(rest) != 7 || rest[0] != ' ') || (rest == "") != (utf8.RuneCountInString(of[0]+" "+of[1]) <= nameMost) {
			t.Errorf("%q is called %q, want %q", of, got, want)
		}
	}
	if a, b := appName(long, "Somebody whose name goes on and on"), appName(long, "Somebody whose name goes on and off"); a == b {
		t.Errorf("two agents' apps are both called %q", a)
	}
}

// TestWhereGitHubReachesCrewlet holds whom an app gets a webhook for: GitHub refuses an app
// whose webhook it can't reach, and one without a webhook brings no event.
func TestWhereGitHubReachesCrewlet(t *testing.T) {
	for host, want := range map[string]struct{ public, own bool }{
		"crewlet.example.com": {true, true}, "Crewlet.Example.com.": {true, true}, "203.0.114.7": {true, true}, "[2600:1f18::1]": {true, true},
		"crewlet": {false, true}, "crewlet.internal": {false, true}, "crewlet.home.arpa": {false, true}, "nas.local": {false, true}, "nas.lan": {false, true},
		"10.0.0.7": {false, true}, "192.168.1.7": {false, true}, "100.64.0.7": {false, true}, "169.254.1.1": {false, true}, "[fd00::7]": {false, true},
		"[::ffff:10.0.0.7]": {false, true}, "[::ffff:100.64.0.7]": {false, true}, "crewlet.internal.": {false, true},
		"localhost": {}, "a.localhost": {}, "127.0.0.1": {}, "[::1]": {}, "0.0.0.0": {}, "": {}, "localhost.": {},
	} {
		for url, want := range map[string]bool{"https://github.com": want.public, "https://GitHub.com/": want.public, "https://github.acme.example": want.own} {
			q := module.Question{Company: module.Values{"url": url}}
			if got := deliveryTo(q, "https://"+host+"/webhooks/github"); (got != nil) != want {
				t.Errorf("%s sends to %q: %v, want %v", url, host, got != nil, want)
			}
		}
	}
	q := module.Question{Company: module.Values{"url": "https://github.com"}}
	if to := deliveryTo(q, "http://crewlet.example.com:8200/webhooks/github/ada"); to == nil || to.URL != "http://crewlet.example.com:8200/webhooks/github/ada" || !to.Active {
		t.Errorf("it sends to %+v", to)
	}
	for _, address := range []string{"", "crewlet.example.com", "ftp://crewlet.example.com/", "https://%zz/"} {
		if to := deliveryTo(q, address); to != nil {
			t.Errorf("%q is taken for an address: %+v", address, to)
		}
	}
}

// TestTheNewAppIsKept holds that what GitHub hands over once goes to the engine as it comes,
// and that whoever created the app goes on to install it.
func TestTheNewAppIsKept(t *testing.T) {
	gh, engine := away(t)
	next, err := engine.TripBack("ada", "create", url.Values{"code": {"c0de"}, "state": {"any"}})
	if err != nil || next.Then != "install" {
		t.Fatalf("it leads on to %+v, %v", next, err)
	}
	if asked := gh.were(); len(asked) != 1 || asked[0] != " "+convert { // which nobody signs: the code is what counts
		t.Errorf("GitHub is asked %q", asked)
	}
	want := module.Values{"token": "adas-token", "app_id": "101", "slug": "acme-ada", "private_key": aKey(), "webhook_secret": "made-by-the-engine"}
	if got := engine.Agents["ada"].Given; !reflect.DeepEqual(got, want) {
		t.Errorf("the engine keeps %v", got)
	}

	// GitHub's own secret of the webhook is not kept, so an app without a webhook, which has
	// none, is taken alike.
	gh, engine = away(t)
	engine.Addresses.Webhook = "http://localhost:8200/webhooks/github"
	gh.answers[convert] = with(gh.answers[convert].(obj), obj{"webhook_secret": nil})
	if next, err = engine.TripBack("ada", "create", url.Values{"code": {"c0de"}}); err != nil || next.Then != "install" {
		t.Fatalf("without a webhook it leads on to %+v, %v", next, err)
	}
	if ada := engine.Agents["ada"].Given; !reflect.DeepEqual(ada, want) {
		t.Errorf("without a webhook the engine keeps %v", ada)
	}
}

// TestAnAppThatCantBeTakenIsToBeDeleted holds that a person is told of an app that stands at
// GitHub and that nobody can use, and where to delete it. Nothing of it is kept.
func TestAnAppThatCantBeTakenIsToBeDeleted(t *testing.T) {
	const listed = "https://github.acme.example/organizations/acme/settings/apps"
	for name, c := range map[string]struct {
		change       func(gh *github)
		with         url.Values
		said, remedy string
		where        string
	}{
		"no code": {nil, url.Values{"installation_id": {"9001"}}, "GitHub handed over no new app.", "Create it again", listed},
		"a code that was used": {func(gh *github) { delete(gh.answers, convert) }, nil,
			"GitHub no longer hands over the app that was created: Not Found.", "Look for it among the organization's apps, delete it there, and create it again", listed},
		"a code it can't read": {func(gh *github) {
			gh.answers[convert] = no{status: http.StatusUnprocessableEntity, said: "Validation Failed"}
		}, nil,
			"GitHub no longer hands over the app that was created: Validation Failed.", "Look for it among the organization's apps, delete it there, and create it again", listed},
		"another's app": {func(gh *github) {
			gh.answers[convert] = with(gh.answers[convert].(obj), obj{"owner": obj{"login": "jo"}})
		}, nil, "The app acme-ada belongs to jo, so it can't be installed in acme.", "Delete it at GitHub, then create it again for acme", "https://github.acme.example/apps/acme-ada"},
	} {
		t.Run(name, func(t *testing.T) {
			gh, engine := away(t)
			if c.change != nil {
				c.change(gh)
			}
			if c.with == nil {
				c.with = url.Values{"code": {"c0de"}}
			}
			_, err := engine.TripBack("ada", "create", c.with)
			refused(t, err, c.said, c.remedy)
			if r, ok := err.(*module.Refused); ok && r.URL != c.where { //nolint:errorlint // the kit hands over what the program told
				t.Errorf("a person is sent to %q, want %q", r.URL, c.where)
			}
			if ada := engine.Agents["ada"].Given; len(ada) != 2 {
				t.Errorf("the engine keeps %v", ada)
			}
		})
	}
	gh, engine := away(t)
	gh.answers[convert] = with(gh.answers[convert].(obj), obj{"pem": nil})
	_, err := engine.TripBack("ada", "create", url.Values{"code": {"c0de"}})
	r, ok := err.(*module.Refused) //nolint:errorlint // see above
	if !ok || !strings.HasPrefix(r.Said, "Crewlet could not keep the key of the new app acme-ada, and GitHub tells it once: ") ||
		r.Remedy != "Delete the app at GitHub, then create it again" || r.URL != appPages+"advanced" {
		t.Errorf("a key that is not there: %v", err)
	}
	gh.answers[convert] = no{status: http.StatusBadGateway, said: "Bad Gateway"}
	_, err = engine.TripBack("ada", "create", url.Values{"code": {"c0de"}})
	failed(t, err, "the status 502")
}

// TestAPersonInstallsTheApp holds where they go, and that GitHub is asked which installation
// there is: the number in the address is anybody's to write.
func TestAPersonInstallsTheApp(t *testing.T) {
	gh, engine := apps(t)
	engine.Addresses = module.Addresses{Back: comeBack, Webhook: eventsTo}
	ada := engine.Agents["ada"]
	delete(ada.Given, "installation_id")
	to, err := engine.Trip("ada", "install")
	if err != nil || !strings.HasPrefix(to.Open, appPages+"installations?state=") {
		t.Errorf("it leads to %+v, %v", to, err)
	}
	if next, err := engine.TripBack("ada", "install", url.Values{"installation_id": {"666"}, "setup_action": {"install"}}); err != nil || next.Then != "" {
		t.Errorf("back again it leads to %+v, %v", next, err)
	}
	if got := ada.Given.Text("installation_id"); got != "9001" {
		t.Errorf("the engine keeps the installation %q", got)
	}
	delete(gh.answers[inAcme].(perApp), "app 101")
	delete(ada.Given, "installation_id")
	_, err = engine.TripBack("ada", "install", url.Values{"installation_id": {"9001"}, "setup_action": {"request"}})
	refused(t, err, "The app acme-ada is not installed in acme yet.", "Have an owner of acme install it")
	if ada.Given.Has("installation_id") {
		t.Error("the engine keeps an installation that there is not")
	}

	_, engine = away(t)
	_, err = engine.Trip("ada", "install")
	refused(t, err, "Ada has no GitHub App.", "Create it first")
	_, err = engine.TripBack("ada", "install", nil)
	refused(t, err, "Ada has no GitHub App.", "Create it first")
}
