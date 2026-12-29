package main

import (
	"net/url"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

func TestTheCompanysTokenIsTriedWithTheAppOfAnAgent(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	if _, err := engine.Company(false); err != nil {
		t.Fatal(err)
	}
	same(t, "asked", vendor.were(), []string{"xoxe.xoxp-company apps.manifest.validate"})
	if changed(vendor.manifest("apps.manifest.validate"), kept(module.Addresses{})) == nil {
		t.Error("it tried an app without the address of its events")
	}

	vendor.answers["apps.manifest.validate"] = isNo("token_revoked")
	_, err := engine.Company(false)
	refused(t, err, "Slack no longer accepts the app configuration token.", "Generate a new one for the workspace, and paste its refresh token into the connection")
	vendor.answers["apps.manifest.validate"] = `{"ok":false,"error":"invalid_manifest","errors":[{"message":"No such scope","pointer":"/oauth_config/scopes/bot/3"}]}`
	_, err = engine.Company(false)
	refused(t, err, "Slack does not take the app that Crewlet makes for an agent: invalid_manifest (No such scope /oauth_config/scopes/bot/3).", "")
}

func TestWhatSlackSaysOfAnAgentsApp(t *testing.T) {
	there := module.Account{There: true, ID: itsApp, Name: "ada", Credential: module.Gone}
	on := module.Account{There: true, On: true, ID: itsApp, Name: "ada", Also: []string{"U0ADA", "B0ADA"}, Credential: module.Good}
	lacks := on
	lacks.Credential = module.Gone
	for name, c := range map[string]struct {
		token, test, export string
		want                module.Account
		asked               []string
	}{
		"approved":                            {"xoxb-ada", adasIdentity, "", on, []string{"xoxb-ada auth.test"}},
		"approved for less than it is to do":  {"xoxb-short", adasIdentity, "", lacks, []string{"xoxb-short auth.test"}},
		"made and not approved yet":           {"", "", `{"ok":true,"manifest":{}}`, there, []string{"xoxe.xoxp-company apps.manifest.export"}},
		"taken out of the workspace at Slack": {"xoxb-ada", isNo("account_inactive"), `{"ok":true,"manifest":{}}`, there, []string{"xoxb-ada auth.test", "xoxe.xoxp-company apps.manifest.export"}},
		"deleted at Slack":                    {"xoxb-ada", isNo("invalid_auth"), isNo("app_not_found"), module.Account{}, []string{"xoxb-ada auth.test", "xoxe.xoxp-company apps.manifest.export"}},
	} {
		t.Run(name, func(t *testing.T) {
			vendor := newSlack(t)
			engine := company(t, vendor)
			vendor.answers["auth.test"], vendor.answers["apps.manifest.export"] = c.test, c.export
			engine.Agents["ada"].Given["bot_token"] = c.token
			if c.token == "" {
				delete(engine.Agents["ada"].Given, "bot_token")
			}
			got, err := engine.Accounts()
			if err != nil {
				t.Fatal(err)
			}
			same(t, "ada", got["ada"], c.want)
			same(t, "asked", vendor.were(), c.asked)
		})
	}
}

// An app whose making broke off after its secrets were kept is on no record but that.
func TestAnAppIsFoundByWhatWasKeptOfIt(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	engine.Agents["ada"].Account = nil
	delete(engine.Agents["ada"].Given, "bot_token")
	vendor.answers["apps.manifest.export"] = `{"ok":true,"manifest":{}}`
	got, err := engine.Accounts()
	if err != nil || got["ada"].ID != itsApp {
		t.Errorf("it found %+v (%v)", got["ada"], err)
	}
}

func TestAnAgentThatSlackSaysNothingOfHasNotLostItsApp(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	vendor.answers["auth.test"] = isNo("fatal_error")
	got, err := engine.Accounts()
	if err != nil || got["ada"].Failed == "" || got["ada"].There {
		t.Errorf("it says %+v (%v)", got["ada"], err)
	}
	vendor.answers["auth.test"], vendor.answers["apps.manifest.export"] = isNo("token_revoked"), isNo("invalid_auth")
	if got, err = engine.Accounts(); err != nil || got["ada"].Refused == nil || got["ada"].Refused.Said != "Slack no longer accepts the app configuration token." {
		t.Errorf("without the company's token it says %+v (%v)", got["ada"], err)
	}
}

// Slack may leave out what a token may do, and that is no reason to have it approved again.
func TestATokenThatSlackSaysNothingOfIsGood(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	engine.Agents["ada"].Given["bot_token"] = "xoxb-silent"
	got, err := engine.Accounts()
	if err != nil || got["ada"].Credential != module.Good {
		t.Errorf("it is %+v (%v)", got["ada"], err)
	}
}

const madeApp = `{"ok":true,"app_id":"A0ADA","credentials":{"client_id":"1.2","client_secret":"adas-client-secret","verification_token":"v","signing_secret":"what-adas-app-signs-with"},"oauth_authorize_url":"https://slack.com/oauth/v2/authorize?client_id=1.2"}`

// newcomer is an agent that is to have an app and has none.
func newcomer(t *testing.T, vendor *slack) *moduletest.Engine {
	engine := company(t, vendor)
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{}}
	vendor.answers["apps.manifest.create"] = madeApp
	return engine
}

func TestAnAgentsAppIsMadeAndApproved(t *testing.T) {
	vendor := newSlack(t)
	engine := newcomer(t, vendor)
	did, err := engine.Change("ada", "create")
	if err != nil {
		t.Fatal(err)
	}
	same(t, "did", did, []module.ChangeAnswer{
		{ID: itsApp, Name: "ada"},
		{ID: itsApp, Waits: &module.Waits{For: "Approve Ada's app in the workspace.", Trip: "install"}},
	})
	made := vendor.manifest("apps.manifest.create")
	same(t, "what differs of the app", changed(made, kept(module.Addresses{Back: backAt, Webhook: webhookAt})), []string(nil))
	same(t, "its bot", made["features"].(obj)["bot_user"], any(obj{"display_name": "ada", "always_online": true}))
	same(t, "its name", made["display_information"].(obj)["name"], any("Ada"))
	same(t, "where an approval leads back to", made["oauth_config"].(obj)["redirect_urls"], any([]any{backAt}))
	same(t, "where its events go", made["settings"].(obj)["event_subscriptions"].(obj)["request_url"], any(webhookAt))

	leads, err := engine.Trip("ada", "install")
	if err != nil {
		t.Fatal(err)
	}
	to, err := url.Parse(leads.Open)
	if err != nil {
		t.Fatal(err)
	}
	q := to.Query()
	same(t, "the page", to.Host+to.Path, "slack.com/oauth/v2/authorize")
	same(t, "asks for", []string{q.Get("client_id"), q.Get("scope"), q.Get("redirect_uri")}, []string{"1.2", strings.Join(scopes, ","), backAt})

	vendor.were()
	vendor.answers["oauth.v2.access"] = `{"ok":true,"app_id":"A0ADA","access_token":"xoxb-ada","token_type":"bot","scope":"chat:write","bot_user_id":"U0ADA","team":{"id":"T1","name":"Acme"}}`
	if _, err := engine.TripBack("ada", "install", url.Values{"code": {"c-1"}, "state": {q.Get("state")}}); err != nil {
		t.Fatal(err)
	}
	same(t, "asked", vendor.were(), []string{"1.2:adas-client-secret oauth.v2.access"})
	same(t, "handed in", vendor.sent["oauth.v2.access"], url.Values{"code": {"c-1"}, "redirect_uri": {backAt}})
	got, err := engine.Accounts()
	if err != nil || !got["ada"].On || engine.Agents["ada"].Given.Text("bot_token") != "xoxb-ada" {
		t.Errorf("after that it is %+v (%v)", got["ada"], err)
	}
	if _, err := engine.Trip("ada", "install"); err == nil {
		t.Error("somebody could go once more, for an app that is approved")
	}
}

// Slack gives an app's secrets out once, so one whose secrets were lost is of no use to anybody.
func TestAnAppWhoseSecretsWereNotKeptIsDeleted(t *testing.T) {
	vendor := newSlack(t)
	engine := newcomer(t, vendor)
	vendor.answers["apps.manifest.create"] = `{"ok":true,"app_id":"A0ADA","credentials":{"client_id":"1.2"}}`
	vendor.answers["apps.manifest.delete"] = `{"ok":true}`
	if _, err := engine.Change("ada", "create"); err == nil {
		t.Error("the app counts as made")
	}
	same(t, "deleted", vendor.sent["apps.manifest.delete"], url.Values{"app_id": {itsApp}})
	vendor.answers["apps.manifest.delete"], vendor.answers["apps.manifest.export"] = isNo("internal_error"), isNo("app_not_found")
	_, err := engine.Change("ada", "create")
	if r, ok := err.(*module.Refused); !ok || r.URL != "https://api.slack.com/apps/A0ADA" || r.Remedy != "Delete the app at Slack. Crewlet then makes another" { //nolint:errorlint // see refused
		t.Errorf("one that could not be deleted is told as %v", err)
	}
}

func TestSlackMakesOneAppAMinute(t *testing.T) {
	vendor := newSlack(t)
	engine := newcomer(t, vendor)
	vendor.answers["apps.manifest.create"] = isNo("ratelimited")
	_, err := engine.Change("ada", "create")
	refused(t, err, "Slack makes and changes about one app a minute, and is not ready for the next.", "Wait: Crewlet goes on by itself")
}

// An approval brings no more than the app's manifest asks for, and leads back to no address that
// is not in it.
func TestAnAppIsPutRightBeforeSomebodyApprovesIt(t *testing.T) {
	for _, change := range []string{"enable", "mint"} {
		t.Run(change, func(t *testing.T) {
			vendor := newSlack(t)
			engine := company(t, vendor)
			is := asMade(t)
			is["oauth_config"] = obj{"redirect_urls": []string{"https://old.example.com/trips/slack"}, "scopes": obj{"bot": []string{"chat:write"}, "user": []string{"search:read"}}}
			vendor.answers["apps.manifest.export"], vendor.answers["apps.manifest.update"] = exported(t, is), `{"ok":true,"app_id":"A0ADA","permissions_updated":true}`
			engine.Agents["ada"].Given["bot_token"] = "xoxb-short"
			did, err := engine.Change("ada", change)
			if err != nil {
				t.Fatal(err)
			}
			lacks := "channels:read, files:read, groups:history, groups:read, im:history, im:read, im:write, mpim:history, mpim:read, reactions:write, usergroups:read and users:read"
			same(t, "did", did, []module.ChangeAnswer{{ID: itsApp, Waits: &module.Waits{For: "Approve Ada's app again. It lacks " + lacks + " so far, and works without.", Trip: "install"}}})
			same(t, "the app", vendor.sent["apps.manifest.update"].Get("app_id"), itsApp)
			now := vendor.manifest("apps.manifest.update")
			same(t, "what differs of it", changed(now, kept(module.Addresses{Back: backAt, Webhook: webhookAt})), []string(nil))
			same(t, "where an approval leads back to", now["oauth_config"].(obj)["redirect_urls"], any([]any{backAt}))
			same(t, "what was not Crewlet's", []any{now["display_information"].(obj)["background_color"], now["oauth_config"].(obj)["scopes"].(obj)["user"]}, []any{"#112233", []any{"search:read"}})
			same(t, "its token", engine.Agents["ada"].Given.Text("bot_token"), "xoxb-short")

			if change == "mint" {
				return // The engine asks for none where the token is as it should be.
			}
			engine.Agents["ada"].Given["bot_token"] = "xoxb-ada"
			vendor.were()
			if did, err = engine.Change("ada", change); err != nil || did[0].Waits != nil {
				t.Errorf("once approved it comes to %+v (%v)", did, err)
			}
			same(t, "where its workspace is", engine.Agents["ada"].Given.Text("site"), "https://acme-team.slack.com/")
			same(t, "asked", vendor.were(), []string{"xoxb-ada auth.test", "xoxb-ada auth.test"})
		})
	}
}

func TestAnAppWithoutItsClientSecretIsMadeAnew(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	delete(engine.Agents["ada"].Given, "client_secret")
	delete(engine.Agents["ada"].Given, "bot_token")
	vendor.answers["apps.manifest.export"] = exported(t, asMade(t))
	_, err := engine.Change("ada", "enable")
	refused(t, err, "Crewlet does not have the client secret of Ada's app, and Slack gives it out once.",
		"Turn Ada off, remove the access and turn it on again. That makes a new app")
}

func TestAnAgentThatIsTurnedOffHasNoTokenLeft(t *testing.T) {
	for name, answer := range map[string]string{"it worked": `{"ok":true,"revoked":true}`, "Slack had revoked it": isNo("token_revoked")} {
		t.Run(name, func(t *testing.T) {
			vendor := newSlack(t)
			engine := company(t, vendor)
			vendor.answers["auth.revoke"], vendor.answers["apps.manifest.export"] = answer, exported(t, asMade(t))
			did, err := engine.Change("ada", "disable")
			if err != nil {
				t.Fatal(err)
			}
			same(t, "did", did, []module.ChangeAnswer{{Off: true, Dead: []string{"bot_token"}}})
			given := engine.Agents["ada"].Given
			if given.Has("bot_token") || !given.Has("client_secret") || !given.Has("signing_secret") {
				t.Errorf("it keeps %v", given)
			}
			vendor.were()
			if _, err = engine.Change("ada", "revoke"); err != nil {
				t.Error(err)
			}
			same(t, "asked", vendor.were(), []string{"xoxe.xoxp-company apps.manifest.export"})
		})
	}
	vendor := newSlack(t)
	engine := company(t, vendor)
	vendor.answers["auth.revoke"] = isNo("internal_error")
	if _, err := engine.Change("ada", "disable"); err == nil {
		t.Error("an agent whose token still works counts as off")
	}
}

func TestAnAppIsDeleted(t *testing.T) {
	for name, answer := range map[string]string{"it worked": `{"ok":true}`, "somebody had deleted it": isNo("app_not_found")} {
		t.Run(name, func(t *testing.T) {
			vendor := newSlack(t)
			engine := company(t, vendor)
			delete(engine.Agents["ada"].Given, "bot_token")
			vendor.answers["apps.manifest.delete"], vendor.answers["apps.manifest.export"] = answer, exported(t, asMade(t))
			did, err := engine.Change("ada", "remove")
			if err != nil {
				t.Fatal(err)
			}
			same(t, "did", did, []module.ChangeAnswer{{Off: true, Gone: true}})
		})
	}
}

func TestATripThatBringsNothing(t *testing.T) {
	const again = "Press Approve in Slack on Ada's row again"
	for name, c := range map[string]struct {
		query, answer string
		said, remedy  string
	}{
		"denied":          {"error=access_denied", "", "The app of Ada was not approved.", "Have somebody approve it who may add apps to the workspace"},
		"another no":      {"error=invalid_scope", "", "Slack did not approve the app of Ada: invalid_scope.", again},
		"nothing at all":  {"", "", "Slack handed over nothing for Ada.", again},
		"too late":        {"code=c-1", isNo("invalid_code"), "Slack does not hand over the token of Ada's app: the approval is too old by now.", again},
		"another's agent": {"code=c-1", `{"ok":true,"app_id":"A0BO","access_token":"xoxb-bo"}`, "That was the app A0BO, and Ada's is A0ADA.", again},
	} {
		t.Run(name, func(t *testing.T) {
			vendor := newSlack(t)
			engine := company(t, vendor)
			vendor.answers["oauth.v2.access"], vendor.answers["auth.revoke"] = c.answer, `{"ok":true,"revoked":true}`
			engine.Agents["ada"].Given["bot_token"] = "xoxb-short"
			query, err := url.ParseQuery(c.query)
			if err != nil {
				t.Fatal(err)
			}
			_, err = engine.TripBack("ada", "install", query)
			refused(t, err, c.said, c.remedy)
			same(t, "its token", engine.Agents["ada"].Given.Text("bot_token"), "xoxb-short")
			for _, asked := range vendor.were() {
				if strings.HasSuffix(asked, "auth.revoke") && asked != "xoxb-bo auth.revoke" {
					t.Errorf("it took the agent's own token from it: %s", asked)
				}
			}
			if _, gaveBack := vendor.sent["auth.revoke"]; gaveBack != (name == "another's agent") {
				t.Errorf("it gave a token back: %v", gaveBack)
			}
		})
	}
}

func TestATripNeedsAnApp(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	delete(engine.Agents["ada"].Given, "client_id")
	_, err := engine.Trip("ada", "install")
	refused(t, err, "Ada has no Slack app yet.", "Wait until Crewlet has made it")
}

func TestAnAppIsKeptAsCrewletMadeIt(t *testing.T) {
	other := func(change func(obj)) func(*testing.T) string {
		return func(t *testing.T) string {
			m := asMade(t)
			change(m)
			return exported(t, m)
		}
	}
	hears := func(m obj) obj { return m["settings"].(obj)["event_subscriptions"].(obj) }
	for name, c := range map[string]struct {
		is   func(*testing.T) string
		said string
	}{
		"as it was made":        {other(func(obj) {}), ""},
		"another name":          {other(func(m obj) { m["display_information"].(obj)["name"] = "Ada of Acme" }), ""},
		"another way back":      {other(func(m obj) { m["oauth_config"].(obj)["redirect_urls"] = []string{"https://old.example.com"} }), ""},
		"another address":       {other(func(m obj) { hears(m)["request_url"] = "https://old.example.com" }), "the address of its events"},
		"an event less":         {other(func(m obj) { hears(m)["bot_events"] = events[1:] }), "the events it hears of"},
		"no events at all":      {other(func(m obj) { delete(m["settings"].(obj), "event_subscriptions") }), "the events it hears of and the address of its events"},
		"a permission more":     {other(func(m obj) { m["oauth_config"].(obj)["scopes"].(obj)["bot"] = append([]string{"team:read"}, scopes...) }), "its permissions"},
		"a socket":              {other(func(m obj) { m["settings"].(obj)["socket_mode_enabled"] = true }), "Socket Mode"},
		"tokens that end":       {other(func(m obj) { m["settings"].(obj)["token_rotation_enabled"] = true }), "Token Rotation"},
		"many workspaces":       {other(func(m obj) { m["settings"].(obj)["org_deploy_enabled"] = true }), "Org Level Apps"},
		"no way to write to it": {other(func(m obj) { m["features"].(obj)["app_home"] = obj{"home_tab_enabled": true} }), "its Messages tab"},
		"nobody may write to it": {other(func(m obj) {
			m["features"].(obj)["app_home"].(obj)["messages_tab_read_only_enabled"] = true
		}), "who may write in its Messages tab"},
		"deleted": {func(*testing.T) string { return isNo("app_not_found") }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			vendor := newSlack(t)
			engine := company(t, vendor)
			vendor.answers["apps.manifest.export"], vendor.answers["apps.manifest.update"] = c.is(t), `{"ok":true,"app_id":"A0ADA"}`
			var want []module.Found
			if c.said != "" {
				want = []module.Found{{
					Kind: module.IngressBlocked, Title: "App changed at Slack", URL: "https://api.slack.com/apps/A0ADA",
					Said: "The app of Ada is not as Crewlet made it. This differs: " + c.said + ". Crewlet puts it right at the next sync.",
				}}
			}
			looks, err := engine.Webhook("ada", module.WantKept, webhookAt, true)
			if err != nil {
				t.Fatal(err)
			}
			same(t, "found", looks.Found, want)
			if _, changes := vendor.sent["apps.manifest.update"]; changes {
				t.Error("a mere look changed the app")
			}
			if did, err := engine.Webhook("ada", module.WantKept, webhookAt, false); err != nil || did.Found != nil {
				t.Errorf("it comes to %+v (%v)", did, err)
			}
			if _, changes := vendor.sent["apps.manifest.update"]; changes != (c.said != "") {
				t.Fatalf("it changed the app: %v", changes)
			}
			if c.said != "" {
				same(t, "what differs then", changed(vendor.manifest("apps.manifest.update"), kept(module.Addresses{Webhook: webhookAt})), []string(nil))
			}
		})
	}
}

// Slack takes a name of 35 characters, and small letters, digits, dots, dashes and underscores
// for a bot, 80 of them.
func TestAnAppsNameFits(t *testing.T) {
	long := module.Agent{Name: strings.Repeat("Ä", 36), Handle: strings.Repeat("a", 81), Short: "aaaa-1f"}
	m := manifestOf(long, module.Addresses{})
	about := m["display_information"].(obj)
	same(t, "the app's name", about["name"], any(strings.Repeat("Ä", 34)+"…"))
	same(t, "the bot's", m["features"].(obj)["bot_user"].(obj)["display_name"], any("aaaa-1f"))
	if n := len([]rune(about["description"].(string))); n > 140 {
		t.Errorf("its description has %d characters", n)
	}
	same(t, "one that fits", cut(strings.Repeat("Ä", 35), 35), strings.Repeat("Ä", 35))
}

func TestTheAtlasIsToldWhichWorkspaceItIs(t *testing.T) {
	vendor := newSlack(t)
	engine := company(t, vendor)
	engine.Agents["bo"] = &moduletest.Agent{Given: module.Values{"app_id": "A0BO", "client_id": "1.3", "client_secret": "bos", "signing_secret": "bos-app-signs", "bot_token": "xoxb-bo"}}
	vendor.answers["auth.test"] = func(a ask) string {
		if a.who == "xoxb-ada" {
			return isNo("account_inactive")
		}
		return adasIdentity
	}
	got, err := engine.Atlas("workspace")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Entries) != 1 {
		t.Fatalf("it holds %+v", got.Entries)
	}
	same(t, "says", got.Entries[0].Says, map[string]string{"account_ref": "T1", "account_name": "Acme", "site": "https://acme-team.slack.com"})
	same(t, "is", got.Entries[0].Kind, "vendor_account")

	vendor.answers["auth.test"] = isNo("account_inactive")
	_, err = engine.Atlas("workspace")
	refused(t, err, "Slack accepts the token of no agent's app.", "Approve an agent's app in the workspace again")
	vendor.answers["auth.test"] = isNo("internal_error")
	if _, err = engine.Atlas("workspace"); err == nil {
		t.Error("a workspace that Slack said nothing of was read")
	}
}
