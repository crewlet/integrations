package main

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// portfolio is the ID of the business portfolio, and boss its Admin system user.
const (
	portfolio = "5500011"
	boss      = "700"
)

// staff is who works in the business portfolio. Only its Admin system user changes that, and that
// one does nothing else.
type staff struct {
	users    []obj
	assigned map[string]map[string][]string // the tasks, by ad account and user
	apps     []string                       // the users who have the app
	most     int
	minted   int
	unkept   bool // an answer without the token
}

func (p *staff) answers(s *graph, method, path, token string, query, form url.Values, answers func(any), fail func(int, int, int, string)) bool {
	id, edge, _ := strings.Cut(path, "/")
	mine := strings.HasPrefix(token, "minted-")
	if path == "me/adaccounts" && mine {
		var all []any
		user := s.tokens[strings.TrimSuffix(token, "-token")]["user_id"].(string)
		for _, of := range s.edges[path] {
			if p.assigned[of["id"].(string)][user] != nil {
				all = append(all, of)
			}
		}
		answers(obj{"data": all})
		return true
	}
	if !slices.Contains([]string{"system_users", "assigned_users", "assigned_ad_accounts", "applications", "access_tokens"}, edge) {
		if token == "maker-token" {
			s.t.Errorf("the admin system user makes %s %s", method, path)
		}
		return false
	}
	if token != "maker-token" {
		s.t.Errorf("%s %s is made with %s", method, path, token)
	}
	if method != http.MethodGet {
		s.writes, s.forms = append(s.writes, method+" "+path), append(s.forms, form)
	}
	if strings.HasPrefix(id, "act_") && cmp.Or(query.Get("business"), form.Get("business")) != portfolio {
		fail(400, 100, 0, "(#100) The parameter business is required")
		return true
	}
	list := []any{}
	switch method + " " + edge {
	case "GET system_users":
		for _, u := range p.users {
			list = append(list, u)
		}
	case "POST system_users":
		if len(p.users) >= p.most {
			fail(400, 3949, 0, "The maximum number of system users is reached")
			return true
		}
		made := obj{"id": fmt.Sprint(700 + len(p.users)), "name": form.Get("name"), "role": form.Get("role")}
		p.users = append(p.users, made)
		answers(obj{"id": made["id"]})
		return true
	case "GET assigned_users":
		for user, tasks := range p.assigned[id] {
			list = append(list, obj{"id": user, "tasks": tasks})
		}
	case "POST assigned_users":
		var tasks []string
		for _, t := range []string{"MANAGE", "ADVERTISE", "ANALYZE"} {
			if strings.Contains(form.Get("tasks"), `"`+t+`"`) {
				tasks = append(tasks, t)
			}
		}
		if p.assigned[id] == nil {
			p.assigned[id] = map[string][]string{}
		}
		p.assigned[id][form.Get("user")] = tasks
	case "DELETE assigned_users":
		delete(p.assigned[id], query.Get("user"))
	case "GET assigned_ad_accounts":
		for account, users := range p.assigned {
			if users[id] != nil {
				list = append(list, obj{"id": account})
			}
		}
	case "POST applications":
		p.apps = append(p.apps, id)
	case "DELETE access_tokens":
		for name, t := range s.tokens {
			if t["user_id"] == id && strings.HasPrefix(name, "minted-") {
				t["is_valid"] = false
			}
		}
	case "POST access_tokens":
		if !slices.Contains(p.apps, id) || form.Get("set_token_expires_in_60_days") != "true" {
			fail(400, 100, 0, "(#100) The app is not installed for the system user")
			return true
		}
		p.minted++
		name := fmt.Sprintf("minted-%d", p.minted)
		s.tokens[name] = obj{"app_id": form.Get("business_app"), "type": "SYSTEM_USER", "is_valid": true, "user_id": id,
			"scopes": strings.Split(form.Get("scope"), ","), "expires_at": time.Now().AddDate(0, 0, 60).Unix()}
		if p.unkept {
			answers(obj{})
			return true
		}
		answers(obj{"access_token": name + "-token"})
		return true
	}
	if method == http.MethodGet {
		answers(obj{"data": list})
	} else {
		answers(obj{"success": true})
	}
	return true
}

// ownUsers is the company Acme, which lets its agents have system users of their own. Ada is to
// have one at that level.
func ownUsers(t *testing.T, level string) (*graph, *moduletest.Engine) {
	t.Helper()
	s := newGraph(t)
	s.staff = staff{most: 12, users: []obj{{"id": boss, "name": "Boss", "role": roleAdmin}, {"id": "777", "name": "Agents", "role": roleEmployee}},
		assigned: map[string]map[string][]string{acme: {"777": {"ADVERTISE", "ANALYZE"}}, other: {"777": {"ADVERTISE", "ANALYZE"}}}}
	s.tokens[makerToken] = obj{"app_id": app, "type": "SYSTEM_USER", "is_valid": true, "user_id": boss, "scopes": []string{"ads_management", "business_management"}}
	engine := acmes(t, s, level)
	engine.Given["business_id"], engine.Given["maker_token"] = portfolio, "maker-token"
	engine.Agents["ada"].As = module.AsOwn
	return s, engine
}

func changed(t *testing.T, engine *moduletest.Engine, all ...string) {
	t.Helper()
	for _, change := range all {
		if _, err := engine.Change("ada", change); err != nil {
			t.Fatalf("%s: %v", change, err)
		}
	}
}

func adas(t *testing.T, engine *moduletest.Engine) module.Account {
	t.Helper()
	all, err := engine.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	return all["ada"]
}

// TestAnAgentGetsASystemUserOfItsOwn, which is an Employee one with the agent's ad account alone and
// a token that holds what its level takes, and every call of the agent's is made as that.
func TestAnAgentGetsASystemUserOfItsOwn(t *testing.T) {
	for level, want := range map[string]struct{ tasks, scopes string }{
		levelRead:       {"ANALYZE", "ads_read,pages_read_engagement,pages_show_list"},
		levelOperate:    {"ADVERTISE ANALYZE", "ads_management,ads_read,catalog_management,pages_manage_ads,pages_read_engagement,pages_show_list"},
		levelAdminister: {"MANAGE ADVERTISE ANALYZE", "ads_management,ads_read,business_management,catalog_management,pages_manage_ads,pages_read_engagement,pages_show_list"},
	} {
		t.Run(level, func(t *testing.T) {
			s, engine := ownUsers(t, level)
			changed(t, engine, "create")
			made := s.staff.users[2]
			if made["name"] != "crewlet-ada" || made["role"] != roleEmployee {
				t.Errorf("it is made as %v", made)
			}
			if got := strings.Join(s.staff.assigned[acme]["702"], " "); got != want.tasks || s.staff.assigned[other]["702"] != nil {
				t.Errorf("it has the tasks %q, and %v in an ad account that is not its own", got, s.staff.assigned[other]["702"])
			}
			if got := strings.Join(s.tokens["minted-1"]["scopes"].([]string), ","); got != want.scopes {
				t.Errorf("its token may do %s, want %s", got, want.scopes)
			}
			is := adas(t, engine)
			if !is.There || !is.On || is.ID != "702" || is.Level != level || !slices.Equal(is.Scope, []string{acme}) || is.Credential != module.Good || is.Ends.IsZero() {
				t.Errorf("it is read as %+v", is)
			}
			s.calls, s.reads = nil, nil
			if _, err := engine.Tool("ada", "list", map[string]any{"level": "campaign"}); err != nil {
				t.Fatal(err)
			}
			for _, r := range s.reads {
				if r.Header.Get("Authorization") != "Bearer minted-1-token" {
					t.Errorf("%s is read with %s", r.URL.Path, r.Header.Get("Authorization"))
				}
			}
			if len(s.reads) == 0 {
				t.Error("nothing is read")
			}
		})
	}
}

// TestAnAgentsChangeIsMadeAsItsOwnSystemUser, also one that an administrator allows, for which the
// company's admin token would stand by.
func TestAnAgentsChangeIsMadeAsItsOwnSystemUser(t *testing.T) {
	_, engine := ownUsers(t, levelAdminister)
	changed(t, engine, "create")
	for tool, args := range map[string]map[string]any{
		"pause": {"level": "campaign", "ids": []string{"1"}}, "administer": {"operation": "campaign.delete", "id": "1"},
	} {
		plan, err := engine.Plan("ada", tool, args)
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		for _, w := range plan.Writes {
			if w.As != agentToken {
				t.Errorf("%s is signed as %s", tool, w.As)
			}
		}
	}
	engine.Agents["ada"].As = module.AsCompany
	plan, err := engine.Plan("ada", "pause", map[string]any{"level": "campaign", "ids": []string{"1"}})
	if err != nil || plan.Writes[0].As != operateToken {
		t.Errorf("as the company it is signed as %+v, %v", plan.Writes, err)
	}
}

// TestASystemUserFollowsItsAgent through every change that the company makes.
func TestASystemUserFollowsItsAgent(t *testing.T) {
	s, engine := ownUsers(t, levelOperate)
	ada := engine.Agents["ada"]
	changed(t, engine, "create")

	// ONE THAT IS LOWERED can do no more with the token from before.
	ada.Access.Level = levelRead
	changed(t, engine, "level")
	if s.tokens["minted-1"]["is_valid"] != false || slices.Contains(s.tokens["minted-2"]["scopes"].([]string), "ads_management") ||
		!slices.Equal(s.staff.assigned[acme]["702"], tasksOf[levelRead]) {
		t.Errorf("lowered, it has %v and %v", s.tokens["minted-2"], s.staff.assigned[acme])
	}

	ada.Access.Scope = []string{other}
	changed(t, engine, "scope")
	if is := adas(t, engine); !slices.Equal(is.Scope, []string{other}) || is.Credential != module.Good || s.staff.minted != 2 {
		t.Errorf("moved to another ad account it is %+v after %d tokens", is, s.staff.minted)
	}

	changed(t, engine, "rotate")
	if s.tokens["minted-2"]["is_valid"] != false || adas(t, engine).Credential != module.Good {
		t.Error("the token from before still works, or the new one does not")
	}

	ada.Off = true
	changed(t, engine, "disable", "revoke")
	if is := adas(t, engine); !is.There || is.On || is.Credential != "" || s.tokens["minted-3"]["is_valid"] != false {
		t.Errorf("turned off it is %+v", is)
	}
	if s.staff.assigned[other]["777"] == nil {
		t.Error("the company's system user has lost its ad account")
	}

	ada.Off = false
	changed(t, engine, "enable")
	if is := adas(t, engine); !is.On || is.Level != levelRead || is.Credential != module.Good || len(s.staff.users) != 3 {
		t.Errorf("turned on again it is %+v of %d", is, len(s.staff.users))
	}
}

// TestASystemUserFromBeforeIsTakenAgain, since Meta deletes none and counts each. Whoever has one of
// its old tokens can do nothing with it.
func TestASystemUserFromBeforeIsTakenAgain(t *testing.T) {
	s, engine := ownUsers(t, levelOperate)
	changed(t, engine, "create")
	engine.Agents["ada"].Off = true
	changed(t, engine, "remove")
	if len(s.staff.users) != 3 || s.staff.assigned[acme]["702"] != nil || s.tokens["minted-1"]["is_valid"] != false {
		t.Errorf("removed, it still has %v", s.staff.assigned[acme])
	}
	s.tokens["minted-9"] = obj{"user_id": "702", "is_valid": true}
	s.staff.assigned[other]["702"] = tasksOf[levelAdminister]
	engine.Agents["ada"] = &moduletest.Agent{As: module.AsOwn, Access: module.Access{Level: levelOperate, Scope: []string{acme}}}
	changed(t, engine, "create")
	if is := adas(t, engine); is.ID != "702" || !slices.Equal(is.Scope, []string{acme}) || len(s.staff.users) != 3 || s.tokens["minted-9"]["is_valid"] != false {
		t.Errorf("back again it is %+v of %d", is, len(s.staff.users))
	}
}

// TestASystemUserThatNobodyHeardOf is the agent's where a create went out whose answer never came,
// and no Admin one is, whatever its name.
func TestASystemUserThatNobodyHeardOf(t *testing.T) {
	for role, there := range map[string]bool{roleEmployee: true, roleAdmin: false} {
		s, engine := ownUsers(t, levelOperate)
		s.staff.users = append(s.staff.users, obj{"id": "702", "name": "crewlet-ada", "role": role})
		if adas(t, engine).There {
			t.Errorf("an %s system user is an agent's by its name alone", role)
		}
		engine.Agents["ada"].Tried = time.Now()
		if is := adas(t, engine); is.There != there || is.Refused != nil {
			t.Errorf("an %s system user is read as %+v", role, is)
		}
	}
}

// TestWhatIsRememberedIsOfOneAgentAsItIsNow: what Meta said of a token or of the ad accounts counts
// for no other agent, and no longer than until the next change.
func TestWhatIsRememberedIsOfOneAgentAsItIsNow(t *testing.T) {
	_, engine := ownUsers(t, levelRead)
	ada := engine.Agents["ada"]
	engine.Agents["bob"] = &moduletest.Agent{As: module.AsOwn, Access: module.Access{Level: levelRead, Scope: []string{acme}}}
	changed(t, engine, "create")
	if _, err := engine.Change("bob", "create"); err != nil {
		t.Fatal(err)
	}
	asks := func(agent, tool string) string {
		t.Helper()
		said, err := engine.Tool(agent, tool, map[string]map[string]any{"list": {"level": "campaign"}}[tool])
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return said
	}
	asks("ada", "list")
	ada.Access.Level = levelOperate
	changed(t, engine, "level")
	asks("bob", "list")
	if _, err := engine.Plan("ada", "pause", map[string]any{"level": "campaign", "ids": []string{"1"}}); err != nil {
		t.Errorf("raised, it can pause nothing: %v", err)
	}

	asks("ada", "accounts")
	ada.Access.Scope = []string{other}
	changed(t, engine, "scope")
	if said := asks("ada", "accounts"); !strings.Contains(said, "Acme Shop") {
		t.Errorf("given another ad account, it is told %s", said)
	}
	if said := asks("bob", "accounts"); strings.Contains(said, "not assigned") {
		t.Errorf("the other agent is told %s", said)
	}
}

// TestWhatSomebodyChangedAtMetaIsSeen, so that the engine sets it right.
func TestWhatSomebodyChangedAtMetaIsSeen(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*graph)
		is     func(module.Account) bool
	}{
		"a task of one ad account": {func(s *graph) { s.staff.assigned[other]["702"] = tasksOf[levelAdminister] }, func(a module.Account) bool { return a.Level == levelAdminister }},
		"an ad account more": {func(s *graph) {
			s.put("", "act_9", "act_9", obj{})
			s.staff.assigned["act_9"] = map[string][]string{"702": {"ANALYZE"}}
		}, func(a module.Account) bool { return len(a.Scope) == 3 }},
		"no ad account":                {func(s *graph) { s.staff.assigned = map[string]map[string][]string{} }, func(a module.Account) bool { return a.There && !a.On }},
		"a token that was revoked":     {func(s *graph) { s.tokens["minted-1"]["is_valid"] = false }, func(a module.Account) bool { return a.Credential == module.Gone }},
		"a token that lacks something": {func(s *graph) { s.tokens["minted-1"]["scopes"] = []string{"ads_read"} }, func(a module.Account) bool { return a.Credential == module.Gone }},
		"a token that may do more": {func(s *graph) {
			s.tokens["minted-1"]["scopes"] = []string{"ads_read", "ads_management", "business_management"}
		}, func(a module.Account) bool { return a.Credential == module.Gone }},
		"an Admin one": {func(s *graph) { s.staff.users[2]["role"] = roleAdmin }, func(a module.Account) bool {
			return a.Refused != nil && strings.Contains(a.Refused.Said, "is an Admin one")
		}},
		"none there":                 {func(s *graph) { s.staff.users = s.staff.users[:2] }, func(a module.Account) bool { return !a.There && a.Refused == nil && a.Failed == "" }},
		"Meta says one thing of two": {func(s *graph) { s.staff.assigned[acme]["702"] = []string{} }, func(a module.Account) bool { return a.Level == "" }},
	} {
		t.Run(name, func(t *testing.T) {
			s, engine := ownUsers(t, levelOperate)
			engine.Agents["ada"].Access.Scope = []string{acme, other}
			changed(t, engine, "create")
			c.change(s)
			if is := adas(t, engine); !c.is(is) {
				t.Errorf("it is read as %+v, %+v", is, is.Refused)
			}
		})
	}
}

// TestNoSystemUserIsMadeWithoutAReason: what is in the way is said to whoever can do something
// about it, and nobody's system user is taken for the agent's.
func TestNoSystemUserIsMadeWithoutAReason(t *testing.T) {
	for says, change := range map[string]func(*graph, *moduletest.Engine){
		"no more system users than the 2 it has": func(s *graph, _ *moduletest.Engine) { s.staff.most = 2 },
		"is an Admin one": func(s *graph, _ *moduletest.Engine) {
			s.staff.users = append(s.staff.users, obj{"id": "9", "name": "crewlet-ada", "role": roleAdmin})
		},
		"Nobody gave Crewlet the token of an Admin system user": func(_ *graph, e *moduletest.Engine) { delete(e.Given, "maker_token") },
		"does not take the admin system user's token any more":  func(s *graph, _ *moduletest.Engine) { s.tokens[makerToken]["is_valid"] = false },
		"Meta did not add the app to the system user: No": func(s *graph, _ *moduletest.Engine) {
			s.refuse["POST 702/applications"] = "400 100 0 No"
		},
	} {
		t.Run(says, func(t *testing.T) {
			s, engine := ownUsers(t, levelOperate)
			change(s, engine)
			_, err := engine.Change("ada", "create")
			refusal(t, err, says)
		})
	}
}

// TestATokenThatWasNotKeptIsRevoked: nobody could ever use it or know of it.
func TestATokenThatWasNotKeptIsRevoked(t *testing.T) {
	s, engine := ownUsers(t, levelOperate)
	s.staff.unkept = true
	if _, err := engine.Change("ada", "create"); err == nil {
		t.Error("it is made without a token")
	}
	if s.tokens["minted-1"]["is_valid"] != false {
		t.Error("the token that nobody has still works")
	}
}

// TestWhatMakesTheSystemUsersIsLookedAt while a person tries the connection, and later beside a
// connection that works.
func TestWhatMakesTheSystemUsersIsLookedAt(t *testing.T) {
	for says, change := range map[string]func(*graph, *moduletest.Engine){
		"":                                     func(*graph, *moduletest.Engine) {},
		"go together":                          func(_ *graph, e *moduletest.Engine) { delete(e.Given, "business_id") },
		"lacks the permission business_":       func(s *graph, _ *moduletest.Engine) { s.tokens[makerToken]["scopes"] = []string{"ads_management"} },
		"none of the business portfolio's Adm": func(s *graph, _ *moduletest.Engine) { s.tokens[makerToken]["user_id"] = "777" },
		"does not list the system users": func(s *graph, _ *moduletest.Engine) {
			s.refuse["GET "+portfolio+"/system_users"] = "400 100 33 Unsupported get request"
		},
	} {
		t.Run(says, func(t *testing.T) {
			s, engine := ownUsers(t, levelOperate)
			change(s, engine)
			_, tried := engine.Company(true)
			later, err := engine.Company(false)
			if err != nil {
				t.Fatal(err)
			}
			if says == "" {
				if tried != nil || len(later.Found) != 0 {
					t.Errorf("a good one is found wrong: %v, %+v", tried, later.Found)
				}
				return
			}
			refusal(t, tried, says)
			if len(later.Found) != 1 || later.Found[0].Kind != module.GrantShort || !strings.Contains(later.Found[0].Said, says) {
				t.Errorf("it finds %+v", later.Found)
			}
		})
	}
}

// TestNobodyChoosesASystemUserThatCantBeMade.
func TestNobodyChoosesASystemUserThatCantBeMade(t *testing.T) {
	_, engine := ownUsers(t, levelOperate)
	if offer, err := engine.Options(); err != nil || offer.Own != nil {
		t.Errorf("with all that it takes: %+v, %v", offer.Own, err)
	}
	delete(engine.Given, "maker_token")
	if offer, err := engine.Options(); err != nil || offer.Own == nil || !strings.Contains(offer.Own.Fix, "business portfolio's ID") {
		t.Errorf("without the token: %+v, %v", offer.Own, err)
	}
}
