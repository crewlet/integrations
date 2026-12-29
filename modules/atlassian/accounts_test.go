package main

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// changed is a change of ada's that has to succeed.
func changed(t *testing.T, e *moduletest.Engine, change string) []module.ChangeAnswer {
	t.Helper()
	did, err := e.Change("ada", change)
	if err != nil {
		t.Fatalf("%s: %v", change, err)
	}
	return did
}

// seen is what ada has at the product.
func seen(t *testing.T, e *moduletest.Engine) module.Account {
	t.Helper()
	all, err := e.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	if all["ada"].Failed != "" || all["ada"].Refused != nil {
		t.Fatalf("ada's account reads %+v", all["ada"])
	}
	return all["ada"]
}

func with(level string, scope ...string) *moduletest.Agent {
	return &moduletest.Agent{Access: module.Access{Level: level, Scope: scope}}
}

func (a *atlassian) of(role, project string) []string { return a.actors[project][role] }

// TestOneAccountForBothProducts: the first product makes it, the second takes it, each has a
// token of its own, and it is deleted only with the last.
func TestOneAccountForBothProducts(t *testing.T) {
	a := newAtlassian(t)
	_, jira, wiki := connected(t, a)
	jira.Agents["ada"] = with("role_10101")
	did := changed(t, jira, "create")
	if did[2].Settles != settling {
		t.Errorf("a new account settles in %v", did[2].Settles)
	}
	one := a.accounts[1]
	if !strings.HasSuffix(one.Name, " (crewlet:ada)") || !slices.Equal(one.Has, []string{"jira-software"}) || len(one.Tokens) != 1 {
		t.Fatalf("after Jira's create the account is %+v", one)
	}
	if s := jira.Agents["ada"].Given; s["token"] != "value-of-"+one.Tokens[0]["id"].(string) || s["email"] != one.Email {
		t.Errorf("ada signs in with %v", s)
	}
	is := seen(t, jira)
	if !is.There || !is.On || is.ID != one.ID || is.Level != "role_10101" || is.Scope != nil || is.Credential != module.Good || len(is.Retired) > 0 || time.Until(is.Ends) < 299*24*time.Hour {
		t.Errorf("at Jira it reads %+v", is)
	}

	wiki.Agents["ada"] = with("role_r-writes", "DOCS")
	if at := seen(t, wiki); at.There {
		t.Errorf("before its create Confluence has %+v", at)
	}
	changed(t, wiki, "create")
	if len(a.accounts) != 2 || !slices.Contains(one.Has, "confluence") || len(one.Tokens) != 2 {
		t.Fatalf("after Confluence's create there are %d accounts, and ada's is %+v", len(a.accounts), one)
	}
	if at := seen(t, wiki); at.Level != "role_r-writes" || !slices.Equal(at.Scope, []string{"DOCS"}) || at.Credential != module.Good {
		t.Errorf("at Confluence it reads %+v", at)
	}

	// ONE PRODUCT OFF, and the other works on.
	jira.Agents["ada"].Off = true
	changed(t, jira, "disable")
	if len(one.Tokens) != 1 || len(a.of("10101", "ENG"))+len(a.of("10101", "OPS")) > 0 || a.assigned["1"][one.ID] != "r-writes" {
		t.Errorf("with Jira off the account is %+v, and has %v", one, a.assigned)
	}
	if at := seen(t, jira); at.On || !at.There || at.Credential != module.Gone {
		t.Errorf("turned off at Jira it reads %+v", at)
	}
	if at := seen(t, wiki); !at.On || at.Credential != module.Good {
		t.Errorf("Confluence's reads %+v by then", at)
	}
	changed(t, jira, "remove")
	if a.byID(one.ID) == nil {
		t.Fatal("Jira's removal deleted the account that Confluence works with")
	}
	delete(jira.Agents, "ada")
	wiki.Agents["ada"].Off = true
	changed(t, wiki, "disable")
	changed(t, wiki, "remove")
	if len(a.accounts) != 1 || a.accounts[0].ID != "sa-other" {
		t.Errorf("after the last removal there are %+v", a.accounts)
	}
}

// TestARoleMovesWithoutAGap: what is new is there before anything goes, and only where the
// company has the agent.
func TestARoleMovesWithoutAGap(t *testing.T) {
	a := newAtlassian(t)
	_, jira, _ := connected(t, a)
	jira.Agents["ada"] = with("role_10101")
	changed(t, jira, "create")
	id := a.accounts[1].ID

	jira.Agents["ada"].Level, a.wrote = "role_10002", nil
	changed(t, jira, "level")
	same(t, "another role asks for", a.wrote[1:], `["POST /rest/api/3/project/ENG/role/10002","DELETE /rest/api/3/project/ENG/role/10101","POST /rest/api/3/project/OPS/role/10002","DELETE /rest/api/3/project/OPS/role/10101"]`)

	jira.Agents["ada"].Scope, a.wrote = []string{"OPS"}, nil
	changed(t, jira, "scope")
	same(t, "a narrower scope asks for", a.wrote[1:], `["DELETE /rest/api/3/project/ENG/role/10002"]`)
	if !slices.Equal(a.of("10002", "ENG"), []string{"ana"}) || !slices.Equal(a.of("10002", "OPS"), []string{id}) {
		t.Errorf("the roles are %v", a.actors)
	}
	if at := seen(t, jira); at.Level != "role_10002" || !slices.Equal(at.Scope, []string{"OPS"}) {
		t.Errorf("then it reads %+v", at)
	}

	// SOMEBODY TOOK THE ROLE AWAY at Jira, and that shows.
	a.actors["OPS"]["10002"] = nil
	if at := seen(t, jira); at.Level != productOnly || !at.On {
		t.Errorf("without the role it reads %+v", at)
	}
	jira.Agents["ada"].Level = productOnly
	changed(t, jira, "level")
	if at := seen(t, jira); at.Level != productOnly || !at.On || len(a.of("10002", "OPS")) > 0 {
		t.Errorf("with the product alone it reads %+v", at)
	}
}

// TestATokenThatIsRenewed: the older one goes only once there is a new one, and those of a
// person and of the other product stay.
func TestATokenThatIsRenewed(t *testing.T) {
	a := newAtlassian(t)
	_, jira, wiki := connected(t, a)
	jira.Agents["ada"], wiki.Agents["ada"] = with("role_10101"), with(productOnly)
	changed(t, jira, "create")
	changed(t, wiki, "create")
	one := a.accounts[1]
	was := one.Tokens[1]["id"]
	time.Sleep(2 * time.Millisecond) // a label has the time in it
	changed(t, jira, "rotate")
	if len(one.Tokens) != 2 || one.Tokens[0]["id"] != was || jira.Agents["ada"].Given["token"] != "value-of-"+one.Tokens[1]["id"].(string) {
		t.Errorf("after a rotation there are %v", one.Tokens)
	}

	a.noValue = true
	if _, err := jira.Change("ada", "rotate"); err == nil || len(one.Tokens) != 2 {
		t.Errorf("a token without its value comes to %v, and leaves %v", err, one.Tokens)
	}
}

// TestAnAccountThatIsNew: Atlassian knows it nowhere at first. Nothing is made twice, and the
// next sync gets on.
func TestAnAccountThatIsNew(t *testing.T) {
	a := newAtlassian(t)
	a.young, a.noEmail = true, true
	_, jira, _ := connected(t, a)
	jira.Agents["ada"] = with("role_10101")
	if _, err := jira.Change("ada", "create"); err == nil || !strings.Contains(err.Error(), "yet") {
		t.Fatalf("an account that is not in the directory comes to %v", err)
	}
	a.unlisted = 1
	if at := seen(t, jira); !at.There || at.ID != a.accounts[1].ID || at.Credential != module.Gone {
		t.Errorf("an account that is not listed yet reads %+v", at)
	}
	a.young, a.unlisted = false, 0
	changed(t, jira, "level")
	changed(t, jira, "mint")
	if at := seen(t, jira); at.Level != "role_10101" || at.Credential != module.Good || len(a.accounts) != 2 {
		t.Errorf("then it reads %+v", at)
	}
	if jira.Agents["ada"].Given["email"] != a.accounts[1].Email {
		t.Errorf("ada signs in as %v", jira.Agents["ada"].Given["email"])
	}

	a.accounts = a.accounts[:1]
	if at := seen(t, jira); at.There {
		t.Errorf("deleted at Atlassian it reads %+v", at)
	}
}

// TestAnAccountOfAnEarlierTime is taken over, wherever in the listing it is, and its older
// tokens go. One of somebody else's is never touched.
func TestAnAccountOfAnEarlierTime(t *testing.T) {
	a := newAtlassian(t)
	a.pageOf = 2
	a.accounts = append(a.accounts,
		&serviceAccount{ID: "sa-adam", Name: "Adam (crewlet:adam)"},
		&serviceAccount{ID: "sa-9", Name: "Ada, before (crewlet:ada)", Email: "ada-before@serviceaccount.example.com", Tokens: []row{{"id": "t-old", "label": "crewlet-jira-1"}}})
	_, jira, _ := connected(t, a)
	jira.Agents["ada"] = with("role_10101")
	changed(t, jira, "create")
	if len(a.accounts) != 3 {
		t.Fatalf("there are %d accounts", len(a.accounts))
	}
	one := a.byID("sa-9")
	if len(one.Tokens) != 1 || one.Tokens[0]["id"] == "t-old" || jira.Agents["ada"].Given["email"] != one.Email {
		t.Errorf("it is %+v, and ada signs in as %v", one, jira.Agents["ada"].Given["email"])
	}

	// A WRONG ID ON RECORD is no service account, and nothing is done to it.
	jira.Agents["eve"] = with("role_10101")
	jira.Agents["eve"].Account, a.wrote = &module.Known{ID: "ana"}, nil
	a.accounts = append(a.accounts, &serviceAccount{ID: "ana"})
	a.unlisted = 1
	if _, err := jira.Change("eve", "remove"); err == nil || len(a.wrote) > 0 {
		t.Errorf("a person's account comes to %v, and wrote %q", err, a.wrote)
	}
}

// TestARoleGivenByHand is seen whatever role it is, and the next sync takes it away: from the
// agent alone, and from nobody else who has it.
func TestARoleGivenByHand(t *testing.T) {
	for what, own := range map[string]bool{"beside its own": true, "in place of its own": false} {
		a := newAtlassian(t)
		_, jira, _ := connected(t, a)
		jira.Agents["ada"] = with("role_10101")
		changed(t, jira, "create")
		id := a.accounts[1].ID
		a.actors["ENG"]["10002"] = []string{"ana", id}
		if !own {
			a.actors["ENG"]["10101"] = nil
		}
		if at := seen(t, jira); at.Level != "role_10002" {
			t.Errorf("%s it reads %+v", what, at.Access)
		}
		changed(t, jira, "level")
		if !slices.Equal(a.of("10002", "ENG"), []string{"ana"}) || !slices.Equal(a.of("10101", "ENG"), []string{id}) {
			t.Errorf("%s, and put back, the roles are %v", what, a.actors["ENG"])
		}
		if at := seen(t, jira); at.Level != "role_10101" || at.Scope != nil {
			t.Errorf("%s, and put back, it reads %+v", what, at.Access)
		}
	}
}

// TestAPersonsOwnSpace has a key that Confluence knows as it is written alone.
func TestAPersonsOwnSpace(t *testing.T) {
	a := newAtlassian(t)
	a.spaces["~712020ab-cd"], a.assigned["9"] = "9", map[string]string{}
	_, _, wiki := connected(t, a)
	wiki.Agents["ada"] = with("role_r-writes", "~712020ab-cd", "docs")
	changed(t, wiki, "create")
	if id := a.accounts[1].ID; a.assigned["9"][id] != "r-writes" || a.assigned["1"][id] != "r-writes" {
		t.Errorf("the roles are %v", a.assigned)
	}
}

// TestAnAgentThatTheProductTurnsAway: somebody took the product from its account, which no
// listing shows. It is told once a new token had its time, and never of one that is turned
// off: the engine takes no step on an account that it was refused.
func TestAnAgentThatTheProductTurnsAway(t *testing.T) {
	a := newAtlassian(t)
	_, jira, wiki := connected(t, a)
	for word, e := range map[string]*moduletest.Engine{"Jira": jira, "Confluence": wiki} {
		e.Agents["ada"] = with(productOnly)
		changed(t, e, "create")
		one, ada := a.accounts[1], e.Agents["ada"]
		one.Has = nil
		if at := seen(t, e); at.Credential != module.Good {
			t.Errorf("%s: a token made just now reads %+v", word, at)
		}
		ada.Credential.Since = ada.Credential.Since.Add(-settling)
		all, err := e.Accounts()
		if err != nil {
			t.Fatal(err)
		}
		no := all["ada"].Refused
		if no == nil || !strings.HasPrefix(no.Said, word+" does not let this agent in") || !strings.Contains(no.Remedy, "still has "+word) || no.URL == "" {
			t.Fatalf("%s: with the product taken away it reads %+v", word, all["ada"])
		}
		ada.Off = true
		if at := seen(t, e); !at.There {
			t.Errorf("%s: turned off it reads %+v", word, at)
		}
		changed(t, e, "disable")
		ada.Off = false
		changed(t, e, "enable")
		ada.Credential.Since = ada.Credential.Since.Add(-settling)
		if at := seen(t, e); !at.On || at.Credential != module.Good {
			t.Errorf("%s: turned on again it reads %+v", word, at)
		}
	}
}

// TestPermissionsOfASiteWithoutRoles: reading comes first and goes last, and nothing is left
// of a set that was changed.
func TestPermissionsOfASiteWithoutRoles(t *testing.T) {
	for _, mode := range []string{"", "PRE_ROLES"} {
		a := newAtlassian(t)
		a.mode = mode
		_, _, wiki := connected(t, a)
		wiki.Agents["ada"] = with("write", "DOCS")
		changed(t, wiki, "create")
		id := a.accounts[1].ID
		same(t, "a writer has", slices.Sorted(maps.Keys(a.granted["1"][id])), `["create:attachment","create:blogpost","create:comment","create:page","delete:space","read:space"]`)
		if at := seen(t, wiki); at.Level != "write" || !slices.Equal(at.Scope, []string{"DOCS"}) {
			t.Errorf("it reads %+v", at)
		}
		delete(a.granted["1"][id], "create:page")
		if at := seen(t, wiki); at.Level != anotherSet {
			t.Errorf("with one taken away it reads %+v", at)
		}
		wiki.Agents["ada"].Level = "view"
		changed(t, wiki, "level")
		same(t, "a reader has", slices.Sorted(maps.Keys(a.granted["1"][id])), `["read:space"]`)
		wiki.Agents["ada"].Off = true
		changed(t, wiki, "disable")
		if len(a.granted["1"]) > 0 {
			t.Errorf("turned off it has %v", a.granted)
		}
	}
}

// TestWhatCanBeGiven: the site's own roles, those that administer last and marked, and never
// one of a single project.
func TestWhatCanBeGiven(t *testing.T) {
	a := newAtlassian(t)
	_, jira, wiki := connected(t, a)
	jira.Agents["ada"], wiki.Agents["ada"] = with(productOnly), with(productOnly)
	levels := func(e *moduletest.Engine) (out []string) {
		o, err := e.Options()
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range o.Levels {
			if l.Administers {
				l.Value += " administers"
			}
			out = append(out, l.Value)
		}
		for _, s := range o.Scope.Entries {
			out = append(out, s.Value+" "+s.Label)
		}
		return out
	}
	same(t, "Jira offers", levels(jira), `["product","role_10101","role_10002 administers","ENG Project ENG","OPS Project OPS"]`)
	same(t, "Confluence offers", levels(wiki), `["product","role_r-writes","role_r-admin administers","DOCS Space DOCS","TEAM Space TEAM"]`)
	a.mode = ""
	same(t, "Confluence without roles offers", levels(wiki), `["product","view","write","administer administers","DOCS Space DOCS","TEAM Space TEAM"]`)
}

// TestWhatAPersonHasToSeeTo in a change: a role and a project that are not there any more, and
// an administrator who is none.
func TestWhatAPersonHasToSeeTo(t *testing.T) {
	for what, c := range map[string]struct {
		agent *moduletest.Agent
		deny  string
		said  string
	}{
		"a role that is gone":    {with("role_99"), "", "Jira has no longer the role"},
		"a project that is gone": {with("role_10101", "GONE"), "", "Jira shows no project with the key GONE"},
		"no administrator":       {with("role_10101"), "GET /rest/api/3/role", "Jira did not let Crewlet look after the agents' access: it was denied."},
	} {
		a := newAtlassian(t)
		if c.deny != "" {
			a.deny[c.deny] = http.StatusForbidden
		}
		_, jira, _ := connected(t, a)
		jira.Agents["ada"] = c.agent
		_, err := jira.Change("ada", "create")
		if no := refusal(t, err); !strings.Contains(no.Said, c.said) || no.Remedy == "" {
			t.Errorf("%s is told %+v", what, no)
		}
	}
}
