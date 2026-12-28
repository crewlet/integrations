package main

import (
	"cmp"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// Where a person sees to ada's app, at GitHub.
const (
	appPages     = "https://github.acme.example/organizations/acme/settings/apps/acme-ada/"
	installPage  = "https://github.acme.example/organizations/acme/settings/installations/9001"
	brokenSecret = "A JSON web token could not be decoded"
)

// apps has the two agents' apps at GitHub: made for all that they may have, and installed on
// acme/web and acme/docs.
func apps(t *testing.T) (*github, *moduletest.Engine) {
	t.Helper()
	gh := newGitHub(t)
	engine := company(t, gh)
	may := obj{"metadata": "read", "contents": "write", "issues": "write", "pull_requests": "write", "checks": "read", "actions": "read"}
	made, installed, covers := perApp{}, perApp{}, perApp{}
	for i, handle := range []string{"ada", "bo"} {
		who, slug, number := "app "+strconv.Itoa(101+i), "acme-"+handle, 9001+i
		made[who] = obj{"id": 101 + i, "slug": slug, "owner": obj{"login": "Acme"}, "permissions": maps.Clone(may)}
		installed[who] = obj{
			"id": number, "account": obj{"login": "Acme"}, "permissions": maps.Clone(may), "suspended_at": nil, "suspended_by": nil,
			"html_url": strings.Replace(installPage, "9001", strconv.Itoa(number), 1),
		}
		covers[who] = obj{"id": number}
		engine.Agents[handle].Permissions = levels{"contents": module.Write, "issues": module.Read}
		engine.Agents[handle].Account = &module.Known{ID: strconv.Itoa(101 + i), Name: slug, Also: []string{botOf(slug)}}
	}
	gh.answers["/app"], gh.answers["/orgs/acme/installation"] = made, installed
	gh.answers["/repos/acme/web/installation"], gh.answers["/repos/acme/docs/installation"] = covers, covers
	return gh, engine
}

// adas changes what GitHub has for ada's app at a path.
func (g *github) adas(path string, change obj) {
	of := g.answers[path].(perApp)
	of["app 101"] = with(of["app 101"].(obj), change)
}

func with(o, change obj) obj {
	o = maps.Clone(o)
	maps.Copy(o, change)
	return o
}

const (
	thisApp = "/app"
	inAcme  = "/orgs/acme/installation"
	suspend = "/app/installations/9001/suspended"
)

// theApp is what the look at ada comes to where nothing is changed.
func theApp() module.Account {
	return module.Account{
		There: true, On: true, ID: "101", Name: "acme-ada", Also: []string{bot}, Credential: module.Good,
		Access:  module.Access{Permissions: levels{"contents": module.Write, "issues": module.Read}},
		Ceiling: levels{"contents": "write", "issues": "write", "pull_requests": "write", "checks": "read", "actions": "read"},
	}
}

// same is whether two accounts say the same.
func same(a, b module.Account) bool {
	return a.There == b.There && a.On == b.On && a.ID == b.ID && a.Name == b.Name && slices.Equal(a.Also, b.Also) && a.Credential == b.Credential &&
		maps.Equal(a.Permissions, b.Permissions) && slices.Equal(a.Scope, b.Scope) && maps.Equal(a.Ceiling, b.Ceiling) && a.Failed == b.Failed &&
		(a.Refused == nil) == (b.Refused == nil)
}

// TestWhatAnAgentsAppHas holds that an agent's account is told as GitHub has it: a permission
// and a repository only where the company wants it AND the installation has it, and an app as
// one that can be used only where the engine's own installation of it works.
func TestWhatAnAgentsAppHas(t *testing.T) {
	const elsewhere = "/repos/other/site/installation"
	for name, c := range map[string]struct {
		change func(gh *github, ada *moduletest.Agent)
		want   func(a *module.Account)
	}{
		"as it was wanted": {},
		"for repositories": {func(_ *github, ada *moduletest.Agent) { ada.Scope = []string{"acme/web", "acme/docs"} },
			func(a *module.Account) { a.Scope = []string{"acme/web", "acme/docs"} }},
		"one is not covered": {func(gh *github, ada *moduletest.Agent) {
			ada.Scope = []string{"acme/web", "acme/new"}
		}, func(a *module.Account) { a.Scope = []string{"acme/web"} }},
		"one is another organization's": {func(gh *github, ada *moduletest.Agent) {
			ada.Scope, gh.answers[elsewhere] = []string{"acme/web", "other/site"}, obj{"id": 777}
		}, func(a *module.Account) { a.Scope = []string{"acme/web"} }},
		"less was accepted": {func(gh *github, _ *moduletest.Agent) {
			gh.adas(inAcme, obj{"permissions": obj{"contents": "read", "issues": "write"}})
		},
			func(a *module.Account) { a.Permissions = levels{"contents": module.Read, "issues": module.Read} }},
		"one was not accepted": {func(gh *github, _ *moduletest.Agent) { gh.adas(inAcme, obj{"permissions": obj{"contents": "write"}}) },
			func(a *module.Account) { a.Permissions = levels{"contents": module.Write} }},
		"nowhere installed": {func(gh *github, _ *moduletest.Agent) { delete(gh.answers[inAcme].(perApp), "app 101") },
			func(a *module.Account) { a.On, a.Access = false, module.Access{} }},
		"suspended": {func(gh *github, _ *moduletest.Agent) { gh.adas(inAcme, obj{"suspended_at": "2026-12-27T08:00:00Z"}) },
			func(a *module.Account) { a.On, a.Access = false, module.Access{} }},
		"installed anew": {func(gh *github, _ *moduletest.Agent) { gh.adas(inAcme, obj{"id": 9009}) },
			func(a *module.Account) { a.On, a.Access = false, module.Access{} }},
		"deleted there": {func(gh *github, _ *moduletest.Agent) { delete(gh.answers[thisApp].(perApp), "app 101") },
			func(a *module.Account) { *a = module.Account{} }},
		"never created": {func(_ *github, ada *moduletest.Agent) { delete(ada.Given, "private_key") },
			func(a *module.Account) { *a = module.Account{} }},
	} {
		t.Run(name, func(t *testing.T) {
			gh, engine := apps(t)
			want := theApp()
			if c.change != nil {
				c.change(gh, engine.Agents["ada"])
				c.want(&want)
			}
			got, err := engine.Accounts()
			if err != nil || !same(got["ada"], want) {
				t.Errorf("ada has %+v (%v)\nwant      %+v", got["ada"], err, want)
			}
			if b := got["bo"]; !b.On || b.ID != "102" || b.Name != "acme-bo" {
				t.Errorf("and bo has %+v", b)
			}
		})
	}
}

// TestAnAppThatGitHubDoesNotKnow holds that a key which GitHub refuses is a person's to see
// to, and that nothing else that goes wrong is taken for that, or for an app that is gone:
// another one would then be made.
func TestAnAppThatGitHubDoesNotKnow(t *testing.T) {
	gh, engine := apps(t)
	of := gh.answers[thisApp].(perApp)
	of["app 101"] = no{status: http.StatusUnauthorized, said: brokenSecret}
	got, err := engine.Accounts()
	if r := got["ada"].Refused; err != nil || r == nil || r.URL != appPages+"advanced" ||
		r.Said != "GitHub no longer accepts the key of Ada's app: "+brokenSecret+"." || r.Remedy != "Delete the app at GitHub, then check again and create it anew" {
		t.Errorf("a key that is another's: %+v, %v", got["ada"].Refused, err)
	}
	for says, answer := range map[string]no{
		"'Issued at' claim ('iat') must be": {status: http.StatusUnauthorized, said: "'Issued at' claim ('iat') must be an Integer representing the time that the assertion was issued"},
		"the status 502":                    {status: http.StatusBadGateway, said: "Bad Gateway"},
	} {
		of["app 101"] = answer
		got, err := engine.Accounts()
		if a := got["ada"]; err != nil || a.There || a.Refused != nil || !strings.Contains(a.Failed, says) || !got["bo"].On {
			t.Errorf("GitHub says %q: ada has %+v, %v", answer.said, a, err)
		}
	}
	gh, engine = apps(t)
	gh.answers[inAcme].(perApp)["app 101"] = no{status: http.StatusBadGateway, said: "Bad Gateway"}
	if got, err := engine.Accounts(); err != nil || got["ada"].There || got["ada"].Failed == "" {
		t.Errorf("whether it is installed can't be read: %+v, %v", got["ada"], err)
	}
	gh, engine = apps(t)
	engine.Agents["ada"].Scope = []string{web}
	gh.answers["/repos/"+web+"/installation"] = no{status: http.StatusBadGateway, said: "Bad Gateway"}
	if got, err := engine.Accounts(); err != nil || got["ada"].There || got["ada"].Failed == "" {
		t.Errorf("what it is installed on can't be read: %+v, %v", got["ada"], err)
	}
}

// TestAnAppThatIsThereByThen holds what comes of an agent that seemed to have no app: with
// none a person is sent to create it, and one that GitHub shows by then, which it may do a
// moment late, is named and turned on.
func TestAnAppThatIsThereByThen(t *testing.T) {
	gh, engine := apps(t)
	engine.Addresses = module.Addresses{Back: comeBack, Webhook: eventsTo}
	delete(engine.Agents["ada"].Given, "private_key")
	engine.Agents["ada"].Account = nil
	waits(t, did(t, gh, engine, "create"), "Create the GitHub App of Ada.", "create")

	gh, engine = apps(t)
	engine.Addresses = module.Addresses{Back: comeBack, Webhook: eventsTo}
	engine.Agents["ada"].Account = nil
	delete(gh.answers[inAcme].(perApp), "app 101")
	of, asked := gh.answers[thisApp].(perApp), 0
	app := of["app 101"]
	of["app 101"] = func() any {
		if asked++; asked == 1 {
			return nil
		}
		return app
	}
	steps, err := engine.Change("ada", "create")
	if err != nil || len(steps) != 2 || steps[0].ID != "101" || steps[0].Name != "acme-ada" || steps[0].Waits != nil {
		t.Fatalf("it is named with %+v, %v", steps, err)
	}
	waits(t, steps[1], "Install the app acme-ada in acme.", "install")
}

// did takes a change of ada's to its end, and holds what GitHub was asked to do.
func did(t *testing.T, gh *github, engine *moduletest.Engine, change string, writes ...string) (last module.ChangeAnswer) {
	t.Helper()
	gh.were()
	steps, err := engine.Change("ada", change)
	if err != nil {
		t.Fatalf("%s: %v", change, err)
	}
	wrote := slices.DeleteFunc(gh.were(), func(asked string) bool {
		return !strings.Contains(asked, " PUT ") && !strings.Contains(asked, " DELETE ") && !strings.Contains(asked, " POST ")
	})
	if !slices.Equal(wrote, writes) {
		t.Errorf("%s: it wrote %q, want %q", change, wrote, writes)
	}
	return steps[len(steps)-1]
}

// waits holds that a step waits for this, there.
func waits(t *testing.T, answer module.ChangeAnswer, what, where string) {
	t.Helper()
	w := answer.Waits
	if w == nil {
		w = &module.Waits{}
	}
	if w.For != what || cmp.Or(w.URL, w.Trip) != where {
		t.Errorf("it waits for %q at %q\nwant         %q at %q", w.For, cmp.Or(w.URL, w.Trip), what, where)
	}
}

// TestAnAppIsTurnedOffAndOn holds that off suspends the installation as the app itself and on
// takes that back, so neither needs a person: all but where a person at GitHub decided it.
func TestAnAppIsTurnedOffAndOn(t *testing.T) {
	gh, engine := apps(t)
	gh.answers["PUT "+suspend] = obj{}
	if off := did(t, gh, engine, "disable", "app 101 PUT "+suspend); !off.Off || off.Waits != nil {
		t.Errorf("it is off with %+v", off)
	}
	byApp := obj{"suspended_at": "2026-12-27T08:00:00Z", "suspended_by": obj{"login": bot, "type": "Bot"}}
	gh.adas(inAcme, byApp)
	if off := did(t, gh, engine, "disable"); !off.Off { // it is that already
		t.Errorf("it is off again with %+v", off)
	}
	gh.answers["DELETE "+suspend] = obj{}
	if on := did(t, gh, engine, "enable", "app 101 DELETE "+suspend); on.Waits != nil || on.ID != "101" || on.Name != "acme-ada" || !slices.Equal(on.Also, []string{bot}) {
		t.Errorf("it is on with %+v", on)
	}
	gh.answers["DELETE "+suspend] = no{status: http.StatusForbidden, said: "Cannot unsuspend"}
	waits(t, did(t, gh, engine, "enable", "app 101 DELETE "+suspend), "Unsuspend the app acme-ada in acme.", installPage)
	gh.adas(inAcme, obj{"suspended_by": obj{"login": "jo", "type": "User"}})
	waits(t, did(t, gh, engine, "enable"), "Unsuspend the app acme-ada in acme, which jo suspended.", installPage)
	gh.answers["DELETE "+suspend] = no{status: http.StatusBadGateway, said: "Bad Gateway"}
	gh.adas(inAcme, byApp)
	if _, err := engine.Change("ada", "enable"); err == nil || !strings.Contains(err.Error(), "the status 502") {
		t.Errorf("GitHub is away: %v", err)
	}
	gh.answers["PUT "+suspend] = no{status: http.StatusForbidden, said: "Resource not accessible"}
	gh.adas(inAcme, obj{"suspended_at": nil, "suspended_by": nil})
	_, err := engine.Change("ada", "disable")
	refused(t, err, "GitHub does not suspend the installation of Ada's app: Resource not accessible.", "Look at the app's settings at GitHub, then try again")
}

// TestAnInstallationIsTakenOverOnceItIsThere holds that the number which the agent's tokens
// are asked for with is what GitHub has for the app now.
func TestAnInstallationIsTakenOverOnceItIsThere(t *testing.T) {
	gh, engine := apps(t)
	ada := engine.Agents["ada"]
	there := gh.answers[inAcme].(perApp)["app 101"]
	delete(gh.answers[inAcme].(perApp), "app 101")
	waits(t, did(t, gh, engine, "enable"), "Install the app acme-ada in acme.", "install")
	gh.answers[inAcme].(perApp)["app 101"] = with(there.(obj), obj{"id": 9009})
	if on := did(t, gh, engine, "enable"); on.Waits != nil || ada.Given.Text("installation_id") != "9009" {
		t.Errorf("it is on with %+v, and %q on record", on, ada.Given.Text("installation_id"))
	}
	if _, err := engine.Change("ada", "enable"); err != nil {
		t.Fatal(err)
	}
	if asked := gh.were(); len(asked) != 4 { // the look and the change ask for the app and its installation
		t.Errorf("one on record is asked for again: %q", asked)
	}

	// One that belongs to somebody else can't be installed here at all.
	delete(gh.answers[inAcme].(perApp), "app 101")
	gh.adas(thisApp, obj{"owner": obj{"login": "acme-old"}})
	waits(t, did(t, gh, engine, "enable"), "Remove the app acme-ada from Ada. It belongs to acme-old, so it can't be installed in acme, whose own is created next.", "")
}

// TestAnAgentsCommitsAreItsApps holds that the number of the user an app writes as is asked for
// once it is on, as the agent and one time, and that nobody waits for it.
func TestAnAgentsCommitsAreItsApps(t *testing.T) {
	gh, engine := apps(t)
	ada := engine.Agents["ada"]
	delete(ada.Given, "bot_id")
	const user = "/users/acme-ada%5Bbot%5D"
	for said, status := range map[string]int{"Not Found": http.StatusNotFound, "Resource not accessible by integration": http.StatusForbidden} {
		gh.answers[user] = no{status: status, said: said}
		if on := did(t, gh, engine, "enable"); on.Waits != nil || ada.Given.Has("bot_id") {
			t.Errorf("GitHub says %q: it is on with %+v, and the user %q on record", said, on.Waits, ada.Given.Text("bot_id"))
		}
	}
	gh.answers[user] = no{status: http.StatusUnauthorized, said: "Bad credentials"}
	_, err := engine.Change("ada", "enable")
	refused(t, err, "GitHub does not take the first token of Ada's app: Bad credentials.", "Look at the app's settings at GitHub, then try again")
	gh.answers[user] = no{status: http.StatusBadGateway, said: "Bad Gateway"}
	if _, err := engine.Change("ada", "enable"); err == nil || !strings.Contains(err.Error(), "the status 502") {
		t.Errorf("GitHub is away: %v", err)
	}

	gh.answers[user] = perApp{"adas-token": obj{"login": bot, "id": 41898282, "type": "Bot"}}
	for range 2 {
		if on := did(t, gh, engine, "enable"); on.Waits != nil || ada.Given.Text("bot_id") != "41898282" {
			t.Errorf("it is on with %+v, and the user %q on record", on.Waits, ada.Given.Text("bot_id"))
		}
		delete(gh.answers, user) // from here on it is on record
	}
}

// TestWhatAnAppLacksIsAPersonsToGive holds that a change of what an agent may do waits for
// whoever has to act at GitHub, and says exactly what is missing: first at the app, where its
// owner adds it, and then at the installation, where an owner of the organization accepts it.
func TestWhatAnAppLacksIsAPersonsToGive(t *testing.T) {
	gh, engine := apps(t)
	ada := engine.Agents["ada"]
	ada.Permissions = levels{"contents": module.Read}
	if less := did(t, gh, engine, "level"); less.Waits != nil {
		t.Errorf("less than there is waits for %+v", less.Waits)
	}
	gh.adas(thisApp, obj{"permissions": obj{"contents": "write", "issues": "read"}})
	ada.Permissions = levels{"contents": module.Write, "issues": module.Write} // its events it has already
	waits(t, did(t, gh, engine, "level"), "Add Issues (Read and write) to the permissions of the app acme-ada.", appPages+"permissions")

	gh.adas(thisApp, obj{"permissions": obj{"contents": "write", "issues": "write", "checks": "read"}})
	ada.Permissions = levels{"contents": module.Write, "issues": module.Write, "checks": module.Write, "deployments": module.Read, "workflows": module.Write}
	waits(t, did(t, gh, engine, "level"),
		"Add Checks (Read and write), Deployments (Read-only) and Workflows (Read and write) to the permissions of the app acme-ada.", appPages+"permissions")

	gh.adas(thisApp, obj{"permissions": obj{"metadata": "read"}})
	ada.Permissions = levels{"issues": module.Read, "pull_requests": module.Write, "actions": module.Read}
	waits(t, did(t, gh, engine, "level"), "Add Issues (Read-only), Pull requests (Read and write) and Actions (Read-only) to the permissions of the app acme-ada, "+
		"and tick the events Issues, Issue comment, Pull request, Pull request review, Pull request review comment and Workflow run below them.", appPages+"permissions")
	waits(t, did(t, gh, engine, "enable"), "Add Issues (Read-only), Pull requests (Read and write) and Actions (Read-only) to the permissions of the app acme-ada, "+
		"and tick the events Issues, Issue comment, Pull request, Pull request review, Pull request review comment and Workflow run below them.", appPages+"permissions")

	gh.adas(thisApp, obj{"permissions": obj{"issues": "write", "pull_requests": "write", "actions": "read"}})
	gh.adas(inAcme, obj{"permissions": obj{"issues": "read", "actions": "read"}})
	waits(t, did(t, gh, engine, "level"), "Have an owner of acme accept Pull requests (Read and write) for the app acme-ada.", installPage)
}

// TestARepositoryThatAnAppDoesNotCoverIsAPersonsToAdd holds the same for what it reaches.
func TestARepositoryThatAnAppDoesNotCoverIsAPersonsToAdd(t *testing.T) {
	gh, engine := apps(t)
	ada := engine.Agents["ada"]
	for _, c := range []struct {
		scope []string
		asks  string
	}{
		{nil, ""}, {[]string{"acme/web", "acme/docs"}, ""},
		{[]string{"acme/web", "acme/a"}, "Add acme/a to the installation of the app acme-ada."},
		{[]string{"acme/a", "acme/b", "acme/c"}, "Add acme/a, acme/b and acme/c to the installation of the app acme-ada."},
		{[]string{"acme/a", "acme/b", "acme/c", "acme/d"}, "Add acme/a, acme/b and 2 more to the installation of the app acme-ada."},
	} {
		ada.Scope = c.scope
		where := installPage
		if c.asks == "" {
			where = ""
		}
		waits(t, did(t, gh, engine, "scope"), c.asks, where)
		waits(t, did(t, gh, engine, "enable"), c.asks, where)
	}
}

// TestAnAppIsRemoved holds that an agent's app is uninstalled first, so that it reaches
// nothing from then on, and is gone only once a person has deleted it.
func TestAnAppIsRemoved(t *testing.T) {
	gh, engine := apps(t)
	const installation = "/app/installations/9001"
	gh.answers["DELETE "+installation] = obj{}
	const last = "Delete the app acme-ada at GitHub. The button is at the end of its page."
	waits(t, did(t, gh, engine, "remove", "app 101 DELETE "+installation), last, appPages+"advanced")
	delete(gh.answers[inAcme].(perApp), "app 101")
	waits(t, did(t, gh, engine, "remove"), last, appPages+"advanced")

	gh, engine = apps(t)
	gh.answers["DELETE "+installation] = func() any {
		delete(gh.answers[thisApp].(perApp), "app 101")
		return obj{}
	}
	if gone, err := engine.Change("ada", "remove"); err != nil || len(gone) != 2 || !gone[1].Gone || gone[1].Waits != nil {
		t.Errorf("deleted there by then: %+v, %v", gone, err)
	}
	gh, engine = apps(t)
	gh.answers["DELETE "+installation] = no{status: http.StatusForbidden, said: "Resource not accessible"}
	_, err := engine.Change("ada", "remove")
	refused(t, err, "GitHub does not uninstall Ada's app: Resource not accessible.", "Look at the app's settings at GitHub, then try again")
}

// TestWhatAnAgentCanBeNarrowedTo holds that a person picks from what the agents' apps show,
// and may always name something else: the next app will show more.
func TestWhatAnAgentCanBeNarrowedTo(t *testing.T) {
	gh, engine := apps(t)
	at := func(paths ...string) rows {
		return rows{in: "repositories", all: many(len(paths), func(i int) any { return obj{"full_name": paths[i]} })}
	}
	shows := perApp{"adas-token": at("acme/web", "acme/docs"), "bos-token": at("acme/web", "acme/app")}
	gh.answers["/installation/repositories"] = shows
	paths := func(o module.OptionsAnswer) (out []string) {
		if o.Scope == nil || !o.Scope.Open || o.Where != "https://github.acme.example/organizations/acme/settings/installations" || o.VendorAccount != "acme" {
			t.Errorf("it offers %+v", o)
		}
		for _, e := range o.Scope.Entries {
			out = append(out, e.Value)
		}
		return out
	}
	got, err := engine.Options()
	if all := paths(got); err != nil || !slices.Equal(all, []string{"acme/app", "acme/docs", "acme/web"}) || got.Scope.WhyNot != "" {
		t.Errorf("it lists %q, %v", all, err)
	}
	shows["adas-token"] = no{status: http.StatusUnauthorized, said: "Bad credentials"}
	got, err = engine.Options()
	if all := paths(got); err != nil || !slices.Equal(all, []string{"acme/app", "acme/web"}) {
		t.Errorf("without ada's it lists %q, %v", all, err)
	}
	shows["bos-token"] = at()
	got, err = engine.Options()
	if all := paths(got); err != nil || len(all) > 0 || got.Scope.WhyNot != "No agent's app shows a repository yet. Name the first yourself." {
		t.Errorf("with nothing to show it lists %q, %q, %v", all, got.Scope.WhyNot, err)
	}
	shows["bos-token"] = rows{in: "repositories", all: many(700, func(i int) any { return obj{"full_name": "acme/r" + strconv.Itoa(1000+i)} })}
	gh.were()
	got, err = engine.Options()
	if all := paths(got); err != nil || len(all) != offered || all[0] != "acme/r1000" || len(gh.were()) != 6 { // ada's no, and five pages
		t.Errorf("of 700 it lists %d, %v", len(all), err)
	}
	for i, token := range []string{"adas-token", "bos-token"} {
		shows[token] = rows{in: "repositories", all: many(300, func(n int) any { return obj{"full_name": "acme/r" + strconv.Itoa(1000*(i+1)+n)} })}
	}
	got, err = engine.Options()
	if all := paths(got); err != nil || len(all) != offered || all[0] != "acme/r1000" {
		t.Errorf("of two times 300 it lists %d, %v", len(all), err)
	}
	shows["bos-token"] = no{status: http.StatusBadGateway, said: "Bad Gateway"}
	if _, err := engine.Options(); err == nil || !strings.Contains(err.Error(), "the status 502") {
		t.Errorf("GitHub is away: %v", err)
	}
}
