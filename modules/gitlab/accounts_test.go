package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// TestWhatTheCompanysTokenIsToldOf: whose it is and when it ends, and what it lacks.
func TestWhatTheCompanysTokenIsToldOf(t *testing.T) {
	g := newGitLab(t)
	e := connected(t, g)
	good, err := e.Company(true)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "a good token", good, `{"ends":"2027-06-01T00:00:00Z","facts":[{"label":"Token of","value":"@ana"},{"label":"Group","value":"acme"}]}`)

	e.Given["projects"] = []string{"acme/shop", "acme/gone"}
	g.members[""][1]["access_level"] = 40
	less, err := e.Company(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(less.Found) != 2 || less.Found[0].Kind != module.GrantShort || !strings.Contains(less.Found[1].Said, "no project at acme/gone.") {
		t.Errorf("a maintainer's token, and a project that is gone: finds %+v", less.Found)
	}

	g.token = nil
	if old, err := e.Company(true); err != nil || !old.Ends.IsZero() {
		t.Errorf("a GitLab that says nothing of a token comes to %+v (%v)", old, err)
	}
	for what, c := range map[string]struct {
		change func(*gitlab, module.Values)
		said   string
	}{
		"a wrong token":   {func(_ *gitlab, v module.Values) { v["token"] = "another" }, "GitLab refused the access token: 401 Unauthorized."},
		"a smaller scope": {func(g *gitlab, _ module.Values) { g.token["scopes"] = []string{"read_api"} }, "GitLab took the access token of @ana, but it does not have the scope api."},
		"another group":   {func(_ *gitlab, v module.Values) { v["group"] = "acme/none" }, "GitLab shows @ana no group acme/none: 404 Not Found."},
	} {
		g := newGitLab(t)
		e := connected(t, g)
		c.change(g, e.Given)
		_, err := e.Company(true)
		if no := refusal(t, err); no.Said != c.said || no.Remedy == "" {
			t.Errorf("%s is told %+v", what, no)
		}
		if len(g.wrote) > 0 {
			t.Errorf("%s: a test wrote %q", what, g.wrote)
		}
	}
}

// changed is a change that has to succeed.
func changed(t *testing.T, e *moduletest.Engine, change string) []module.ChangeAnswer {
	t.Helper()
	did, err := e.Change("ada", change)
	if err != nil {
		t.Fatalf("%s: %v", change, err)
	}
	return did
}

// seen is what ada has at GitLab.
func seen(t *testing.T, e *moduletest.Engine) module.Account {
	t.Helper()
	all, err := e.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	return all["ada"]
}

// TestAnAgentsAccountFromItsStartToItsEnd: each change does at GitLab what the person was
// told, and what is read afterwards is what the company wants.
func TestAnAgentsAccountFromItsStartToItsEnd(t *testing.T) {
	g := newGitLab(t)
	e := connected(t, g)
	ada := e.Agents["ada"]
	if a := seen(t, e); a.There {
		t.Fatalf("before anything there is %+v", a)
	}

	changed(t, e, "create")
	same(t, "a create asks for", g.wrote, `["POST /groups/1/service_accounts","POST /groups/1/members","POST /groups/1/service_accounts/101/personal_access_tokens"]`)
	same(t, "the account", g.users[1], `{"ID":101,"Username":"crewlet-ada","State":"active","Service":true,"Tokens":[{"ID":102,"Name":"crewlet","Scopes":["read_api","read_repository"]}]}`)
	if ada.Given["token"] != "value-of-102" || ada.Credential.ID != "102" {
		t.Errorf("ada works with %v, recorded as %+v", ada.Given["token"], ada.Credential)
	}
	same(t, "it reads", seen(t, e), `{"there":true,"on":true,"id":"101","name":"crewlet-ada","also":["crewlet-ada"],"level":"reporter","credential":"good","ends":"2027-12-01T00:00:00Z"}`)

	// A ROLE THAT WRITES takes another token, and one that writes as well keeps it.
	ada.Level, g.wrote = "developer", nil
	changed(t, e, "level")
	same(t, "a developer's role asks for", g.wrote, `["PUT /groups/1/members/101","POST /groups/1/service_accounts/101/personal_access_tokens","DELETE /groups/1/service_accounts/101/personal_access_tokens/102"]`)
	ada.Level, g.wrote = "maintainer", nil
	changed(t, e, "level")
	same(t, "a maintainer's role asks for", g.wrote, `["PUT /groups/1/members/101"]`)
	same(t, "the tokens", g.users[1].Tokens, `[{"ID":103,"Name":"crewlet","Scopes":["api"]}]`)

	// FROM THE GROUP TO ONE PROJECT: a member there before it leaves the group.
	ada.Scope, g.wrote = []string{"acme/web/site"}, nil
	changed(t, e, "scope")
	same(t, "a narrower scope asks for", g.wrote, `["POST /projects/acme%2Fweb%2Fsite/members","DELETE /groups/1/members/101"]`)
	if a := seen(t, e); a.Level != "maintainer" || told(t, a.Scope) != `["acme/web/site"]` {
		t.Errorf("narrowed it reads %+v", a)
	}

	changed(t, e, "rotate")
	if ada.Given["token"] != "value-of-104" || len(g.users[1].Tokens) != 1 {
		t.Errorf("after a rotation ada works with %v, and there are %+v", ada.Given["token"], g.users[1].Tokens)
	}

	// OFF: no administrator's token, so it is a member of nothing any more.
	ada.Off, g.wrote = true, nil
	if did := changed(t, e, "disable"); !did[0].Off || !strings.HasPrefix(did[0].Did, "Ended 1 membership of @crewlet-ada.") {
		t.Errorf("a disable answers %+v", did)
	}
	changed(t, e, "revoke")
	same(t, "turning off asks for", g.wrote, `["DELETE /projects/acme%2Fweb%2Fsite/members/101","DELETE /groups/1/service_accounts/101/personal_access_tokens/104"]`)
	if a := seen(t, e); a.On || !a.There || a.Credential != module.Gone || ada.Given["token"] != nil {
		t.Errorf("turned off it is %+v, and ada has %v", a, ada.Given["token"])
	}

	ada.Off = false
	changed(t, e, "enable")
	if a := seen(t, e); !a.On || a.Level != "maintainer" || a.Credential != module.Good || len(g.users) != 2 {
		t.Errorf("turned on again it is %+v", a)
	}

	changed(t, e, "remove")
	if a := seen(t, e); a.There || len(g.users) != 1 {
		t.Errorf("removed there is still %+v", a)
	}
}

// TestAnAdministratorsToken blocks an account, and undoes that. The accounts are the
// instance's here, with routes of their own.
func TestAnAdministratorsToken(t *testing.T) {
	g := newGitLab(t)
	g.admin = true
	e := connected(t, g)
	e.Given["accounts"] = "instance"
	changed(t, e, "create")
	same(t, "a create asks for", g.wrote, `["POST /service_accounts","POST /groups/1/members","POST /users/101/personal_access_tokens"]`)
	ada := e.Agents["ada"]
	ada.Off, g.wrote = true, nil
	changed(t, e, "disable")
	changed(t, e, "revoke")
	same(t, "turning off asks for", g.wrote, `["POST /users/101/block","DELETE /personal_access_tokens/102"]`)
	if a := seen(t, e); a.On || a.Level != "reporter" {
		t.Errorf("turned off it is %+v", a)
	}
	ada.Off, g.wrote = false, nil
	changed(t, e, "enable")
	same(t, "turning on asks for", g.wrote, `["POST /users/101/unblock","POST /users/101/personal_access_tokens"]`)

	g.users[1].State = "ldap_blocked"
	_, err := e.Change("ada", "enable")
	if no := refusal(t, err); !strings.Contains(no.Said, "@crewlet-ada is ldap_blocked at GitLab, which Crewlet can't undo") {
		t.Errorf("a state it doesn't know is told as %+v", no)
	}
}

// TestAnAccountOfThatNameIsTakenOnlyWhereItIsOurs.
func TestAnAccountOfThatNameIsTakenOnlyWhereItIsOurs(t *testing.T) {
	g := newGitLab(t)
	g.users = append(g.users, &accountThere{ID: 50, Username: "Crewlet-ada", State: "active"})
	e := connected(t, g)
	_, err := e.Change("ada", "create")
	if no := refusal(t, err); !strings.Contains(no.Said, "Somebody else at GitLab has the username crewlet-ada") || len(g.wrote) > 0 {
		t.Errorf("a person of that name is told as %+v, and it wrote %q", no, g.wrote)
	}

	g.users[1].Service, g.users[1].Tokens = true, []tokenThere{{ID: 60, Name: tokenName}}
	changed(t, e, "create")
	same(t, "taking over asks for", g.wrote, `["DELETE /groups/1/service_accounts/50/personal_access_tokens/60","POST /groups/1/members","POST /groups/1/service_accounts/50/personal_access_tokens"]`)

	// One that was made while the answer was lost is found, and only then looked for.
	g.asked = nil
	lost := connected(t, g)
	if a := seen(t, lost); a.There || strings.Contains(strings.Join(g.asked, " "), "/service_accounts") {
		t.Errorf("without a create there is %+v, and it asked %q", a, g.asked)
	}
	lost.Agents["ada"].Tried = time.Now()
	if a := seen(t, lost); a.ID != "50" {
		t.Errorf("after a create without an answer there is %+v", a)
	}

	// A person's id on record: nothing is done to that account.
	g.wrote = nil
	lost.Agents["ada"].Account = &module.Known{ID: "1", Name: "ana"}
	if _, err := lost.Change("ada", "disable"); err == nil || !strings.Contains(err.Error(), "is a person's account") || len(g.wrote) > 0 {
		t.Errorf("a person's account comes to %v, and it wrote %q", err, g.wrote)
	}
}

// TestATokenThatIsNoUseIsRevoked: one that GitLab refuses at once, and one that came
// without its value. Else each sync would leave one more.
func TestATokenThatIsNoUseIsRevoked(t *testing.T) {
	for what, change := range map[string]func(*gitlab){
		"refused":         func(g *gitlab) { g.dead = true },
		"without a value": func(g *gitlab) { g.noValue = true },
	} {
		g := newGitLab(t)
		change(g)
		e := connected(t, g)
		if _, err := e.Change("ada", "create"); err == nil {
			t.Errorf("%s: a create succeeds", what)
		}
		if len(g.users) != 2 || len(g.users[1].Tokens) > 0 {
			t.Errorf("%s: it leaves %+v", what, g.users[len(g.users)-1])
		}
	}
}

// TestWhatSomebodyChangedAtGitLabIsSeen: another role, a membership too many, a token
// beside the one in use.
func TestWhatSomebodyChangedAtGitLabIsSeen(t *testing.T) {
	g := newGitLab(t)
	e := connected(t, g)
	changed(t, e, "create")
	g.members["acme/shop"][101] = row{"id": 101, "access_level": 50}
	e.Given["projects"] = []string{"Acme/Shop"}
	g.users[1].Tokens = append(g.users[1].Tokens, tokenThere{ID: 90, Name: tokenName})
	a := seen(t, e)
	if a.Level != "owner" || told(t, a.Scope) != `["Acme/Shop","acme"]` || len(a.Retired) != 1 || a.Retired[0].Label != "access token 90" {
		t.Errorf("it reads %+v", a)
	}
	changed(t, e, "scope")
	changed(t, e, "retire")
	if a = seen(t, e); a.Level != "reporter" || len(a.Scope) > 0 || len(a.Retired) > 0 {
		t.Errorf("put right it reads %+v", a)
	}

	g.members[""][101]["access_level"] = 5
	if a = seen(t, e); a.Level != "level_5" {
		t.Errorf("a level that nobody knows reads %+v", a)
	}
	g.users = g.users[:1]
	if a = seen(t, e); a.There {
		t.Errorf("deleted at GitLab it reads %+v", a)
	}
}

// TestARoleThatSomebodyMade is offered, given with its id, and taken away again by a
// role of GitLab's own. One that is gone is refused.
func TestARoleThatSomebodyMade(t *testing.T) {
	g := newGitLab(t)
	g.roles = []row{{"id": 77, "name": "Triager", "base_access_level": 20}}
	e := connected(t, g)
	offer, err := e.Options()
	if err != nil {
		t.Fatal(err)
	}
	var levels []string
	for _, l := range offer.Levels {
		if l.Administers {
			l.Label += "!"
		}
		levels = append(levels, l.Label)
	}
	same(t, "the roles", levels, `["Guest","Planner","Reporter","Developer","Maintainer!","Owner!","Triager"]`)
	same(t, "the projects", offer.Scope.Entries, `[{"value":"acme/shop","label":"Shop"},{"value":"acme/web/site","label":"Site"}]`)

	ada := e.Agents["ada"]
	ada.Level = "role_77"
	changed(t, e, "create")
	same(t, "the membership", g.bodies["POST /groups/1/members"], `"{\"access_level\":20,\"member_role_id\":77,\"user_id\":101}"`)
	if a := seen(t, e); a.Level != "role_77" {
		t.Errorf("it reads %+v", a)
	}
	ada.Level = "reporter"
	changed(t, e, "level")
	if a := seen(t, e); a.Level != "reporter" {
		t.Errorf("after GitLab's own it reads %+v", a)
	}

	g.roles, ada.Level = nil, "role_77"
	_, err = e.Change("ada", "level")
	if no := refusal(t, err); !strings.Contains(no.Said, "no role with the id 77 any more") {
		t.Errorf("a role that is gone is told as %+v", no)
	}
}

// TestARefusalSaysWhatToDo: what GitLab denies differs by who owns the accounts.
func TestARefusalSaysWhatToDo(t *testing.T) {
	g := newGitLab(t)
	g.deny["GET /groups/1/service_accounts"] = http.StatusForbidden
	_, err := connected(t, g).Change("ada", "create")
	if no := refusal(t, err); !strings.HasPrefix(no.Remedy, "Make @ana an owner of acme") {
		t.Errorf("the group's are told as %+v", no)
	}
	e := connected(t, newGitLab(t))
	e.Given["accounts"] = "instance"
	_, err = e.Change("ada", "create")
	if no := refusal(t, err); !strings.HasPrefix(no.Remedy, "Use an administrator's token") {
		t.Errorf("the instance's are told as %+v", no)
	}
}

// TestAListingThatDidNotEndFails, and says nothing of what it has.
func TestAListingThatDidNotEndFails(t *testing.T) {
	g := newGitLab(t)
	for i := range int64(maxPages*rowsAPage + 1) {
		g.lists["/groups/1/members"] = append(g.lists["/groups/1/members"], row{"id": 1000 + i, "access_level": 10})
	}
	e := connected(t, g)
	if _, err := e.Accounts(); err == nil {
		t.Error("a listing of 5,001 is read as if it had ended")
	}
	g.lists["/groups/1/members"] = g.lists["/groups/1/members"][1:]
	if _, err := e.Accounts(); err != nil {
		t.Errorf("a listing of 5,000 fails: %v", err)
	}
}
