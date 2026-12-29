package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// expo is a stand-in for Expo's API with one account, acme. It answers more than it is
// asked for where a wider query would be sent more.
type expo struct {
	mu     sync.Mutex
	actors map[string]string // who a token is, as Expo's JSON
	roles  map[string]string // its role on acme, empty where it has none
	pages  []string          // the pages of projects, each a list of nodes
	builds string            // what a project's builds are answered with

	// answers are operations answered with this in place of the above.
	answers map[string]string

	asked []string // each operation, and who signed it
	wrote []string // what was not a query, or went elsewhere
}

func newExpo() *expo {
	return &expo{
		actors: map[string]string{
			"ada-token":   `{"__typename":"Robot","id":"robot-1","displayName":"crewlet-ada","accessTokens":[{"visibleTokenPrefix":"ada"}]}`,
			"bob-token":   `{"__typename":"Robot","id":"robot-2","displayName":""}`,
			"ana-token":   `{"__typename":"User","id":"user-1","displayName":"Ana Torres"}`,
			"atlas-token": `{"__typename":"Robot","id":"robot-9","displayName":"crewlet-atlas"}`,
		},
		roles:   map[string]string{"ada-token": "DEVELOPER", "bob-token": "VIEW_ONLY", "ana-token": "DEVELOPER", "atlas-token": "VIEW_ONLY"},
		answers: map[string]string{},
	}
}

func (e *expo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var asked struct {
		OperationName, Query string
		Variables            struct{ Account, Project, After string }
	}
	body, _ := io.ReadAll(r.Body)
	op := "nothing"
	if json.Unmarshal(body, &asked) == nil {
		op = asked.OperationName
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	e.asked = append(e.asked, op+" "+token)
	if r.Method != http.MethodPost || r.URL.String() != "https://api.expo.dev/graphql" || !strings.HasPrefix(asked.Query, "query "+op) {
		e.wrote = append(e.wrote, r.Method+" "+r.URL.String()+" "+asked.Query)
	}
	w.Header().Set("Content-Type", "application/json")
	say := func(format string, args ...any) { fmt.Fprintf(w, format, args...) }
	actor, known := e.actors[token]
	if !known {
		w.WriteHeader(http.StatusUnauthorized)
		say(`{"errors":[{"message":"Invalid access token"}]}`)
		return
	}
	if answer, ok := e.answers[op]; ok {
		say("%s", answer)
		return
	}
	if role, account := e.roles[token], asked.Variables.Account; op != "Viewer" && (role == "" || account != "" && account != "acme") {
		say(`{"data":null,"errors":[{"message":"not a member","extensions":{"errorCode":"UNAUTHORIZED_ERROR"}}]}`)
		return
	}
	switch op {
	case "Viewer":
		say(`{"data":{"meActor":%s}}`, actor)
	case "Role":
		say(`{"data":{"account":{"byName":{"viewerUserPermission":{"role":%q}}}}}`, e.roles[token])
	case "Projects":
		page := 0
		fmt.Sscan(asked.Variables.After, &page)
		say(`{"data":{"account":{"byName":{"name":"Acme","owners":[{"email":"ana@example.com"}],"appsPaginated":{"edges":%s,"pageInfo":{"hasNextPage":%t,"endCursor":"%d"}}}}}}`,
			e.pages[page], page+1 < len(e.pages), page+1)
	case "LatestBuild":
		if asked.Variables.Project != "@acme/shop" {
			say(`{"data":null,"errors":[{"message":"no such project","extensions":{"errorCode":"EXPERIENCE_NOT_FOUND","errorType":"USER"}}]}`)
			return
		}
		say(`{"data":{"app":{"byFullName":{"builds":%s}}}}`, e.builds)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// connected is the engine with a connection to e: two agents, and a robot for the atlas.
func connected(t *testing.T, e *expo) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, "module.yaml", program, e)
	engine.Given["account"] = "acme"
	engine.Given["atlas_token"] = "atlas-token"
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "ada-token"}}
	engine.Agents["bob"] = &moduletest.Agent{Given: module.Values{"token": "bob-token"}}
	t.Cleanup(func() {
		if len(e.wrote) > 0 {
			t.Errorf("it sent what is no query of Expo's: %q", e.wrote)
		}
	})
	return engine
}

func same(t *testing.T, what string, got any, want string) {
	t.Helper()
	text, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(text) != want {
		t.Errorf("%s:\n got %s\nwant %s", what, text, want)
	}
}

// TestEachAgentIsReadWithItsOwnToken: whose robot it is, and the level its role is.
func TestEachAgentIsReadWithItsOwnToken(t *testing.T) {
	for role, level := range map[string]string{"VIEW_ONLY": "viewer", "RUNNER": "runner", "DEVELOPER": "developer", "RELEASE_MANAGER": "release_manager"} {
		e := newExpo()
		e.roles["ada-token"] = role
		seen, err := connected(t, e).Accounts()
		if err != nil {
			t.Fatal(err)
		}
		if a := seen["ada"]; !a.There || !a.On || a.ID != "robot-1" || a.Name != "crewlet-ada" || a.Level != level || a.Refused != nil || a.Failed != "" {
			t.Errorf("a robot that is a %s is read as %+v", role, a)
		}
		if b := seen["bob"]; b.ID != "robot-2" || b.Name != "robot-2" || b.Level != "viewer" {
			t.Errorf("beside it, a robot without a name is read as %+v", b)
		}
		slices.Sort(e.asked)
		same(t, "who asked", e.asked, `["Role ada-token","Role bob-token","Viewer ada-token","Viewer atlas-token","Viewer bob-token"]`)
	}
}

// TestATokenNoAgentMayWorkWithIsRefused, saying what to do. The other agent is read all
// the same.
func TestATokenNoAgentMayWorkWithIsRefused(t *testing.T) {
	role := func(is string) func(*expo) { return func(e *expo) { e.roles["ada-token"] = is } }
	answer := func(op, with string) func(*expo) {
		return func(e *expo) {
			if e.actors["ada-token"] = e.actors["bob-token"]; op != "" {
				e.answers[op] = with
			}
		}
	}
	for name, tc := range map[string]struct {
		change func(*expo)
		said   string
	}{
		"a person's":           {func(e *expo) { e.actors["ada-token"] = e.actors["ana-token"] }, "belongs to the person Ana Torres"},
		"the atlas's own":      {func(e *expo) { e.actors["ada-token"] = e.actors["atlas-token"] }, "the robot the atlas reads with"},
		"of another account":   {role(""), "Robot crewlet-ada has no role on acme."},
		"an administrator's":   {role("ADMIN"), "is an Admin of acme, which no agent may be"},
		"the owner's":          {role("OWNER"), "is an Owner of acme, which no agent may be"},
		"with a role of its":   {role("CUSTOM"), "has a custom role on acme"},
		"with a new role":      {role("AUDITOR"), "has the role AUDITOR on acme"},
		"whose role is unsaid": {answer("Role", `{"data":{"account":{"byName":{"viewerUserPermission":{"role":null}}}}}`), "did not say this robot's role"},
		"whose role is gone from the API": {answer("Role", `{"errors":[{"message":"Cannot query field \"role\"","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`),
			"did not say this robot's role"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newExpo()
			tc.change(e)
			seen, err := connected(t, e).Accounts()
			if err != nil {
				t.Fatal(err)
			}
			no := seen["ada"].Refused
			if no == nil || !strings.Contains(no.Said, tc.said) || no.Remedy == "" || no.URL != "https://expo.dev/accounts/acme/settings/access-tokens" {
				t.Errorf("it is read as %+v, refused with %+v", seen["ada"], no)
			}
		})
	}
}

// TestADeadTokenIsNoAccount: the engine then asks for another. Expo says so with a
// status, or inside an answer that has a good one.
func TestADeadTokenIsNoAccount(t *testing.T) {
	for name, change := range map[string]func(*expo){
		"by its status": func(e *expo) { delete(e.actors, "ada-token") },
		"inside":        func(e *expo) { e.answers["Viewer"] = `{"errors":[{"extensions":{"errorCode":"UNAUTHENTICATED"}}]}` },
		"as nobody":     func(e *expo) { e.answers["Viewer"] = `{"data":{"meActor":null}}` },
	} {
		t.Run(name, func(t *testing.T) {
			e := newExpo()
			change(e)
			seen, err := connected(t, e).Accounts()
			if a := seen["ada"]; err != nil || a.There || a.Refused != nil || a.Failed != "" {
				t.Errorf("it is read as %+v, %v", a, err)
			}
		})
	}
}

// TestExpoFailingIsNoAnswerAboutAnAgent, so nothing is changed or asked for over it.
func TestExpoFailingIsNoAnswerAboutAnAgent(t *testing.T) {
	e := newExpo()
	e.answers["Role"] = `{"errors":[{"message":"Try again","extensions":{"isTransient":true}}]}`
	seen, err := connected(t, e).Accounts()
	if a := seen["ada"]; err != nil || a.Refused != nil || !strings.Contains(a.Failed, "Try again") {
		t.Errorf("it is read as %+v, %v", a, err)
	}
}

// TestNoAgentWaitsForTheAtlassRobot: its token is optional, and may be a dead one.
func TestNoAgentWaitsForTheAtlassRobot(t *testing.T) {
	for name, given := range map[string]any{"none": nil, "a dead one": "a-dead-token"} {
		e := newExpo()
		engine := connected(t, e)
		engine.Given["atlas_token"] = given
		seen, err := engine.Accounts()
		if err != nil || !seen["ada"].There || !seen["bob"].There {
			t.Errorf("%s: they are read as %+v, %v", name, seen, err)
		}
	}
}

// TestTheCompanysLookIsAtTheAtlassRobotAlone.
func TestTheCompanysLookIsAtTheAtlassRobotAlone(t *testing.T) {
	e := newExpo()
	engine := connected(t, e)
	got, err := engine.Company(true)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "a good one", got, `{"facts":[{"label":"The atlas reads as","value":"crewlet-atlas"}]}`)
	delete(engine.Given, "atlas_token")
	e.asked = nil
	if got, err = engine.Company(true); err != nil || len(got.Found)+len(got.Facts) > 0 || len(e.asked) > 0 {
		t.Errorf("without a token it says %+v, %v, and asked %q", got, err, e.asked)
	}
}

// unfits are tokens the atlas does not read with.
var unfits = map[string]struct {
	change func(*expo)
	said   string
}{
	"dead":             {func(e *expo) { delete(e.actors, "atlas-token") }, "did not accept the atlas's token"},
	"a person's":       {func(e *expo) { e.actors["atlas-token"] = e.actors["ana-token"] }, "belongs to the person Ana Torres"},
	"with no role":     {func(e *expo) { e.roles["atlas-token"] = "" }, "Robot crewlet-atlas has no role on acme."},
	"a runner's":       {func(e *expo) { e.roles["atlas-token"] = "RUNNER" }, "has the role Runner on acme"},
	"an administrator": {func(e *expo) { e.roles["atlas-token"] = "ADMIN" }, "has the role Admin on acme"},
	"of an unsaid role": {func(e *expo) { e.answers["Role"] = `{"data":{"account":{"byName":{"viewerUserPermission":{}}}}}` },
		"did not say the role"},
}

// TestAnUnfitTokenReadsNothingForTheAtlas, a robot's that can change something above all.
// It is found beside its field, and refuses nothing else.
func TestAnUnfitTokenReadsNothingForTheAtlas(t *testing.T) {
	for name, tc := range unfits {
		t.Run(name, func(t *testing.T) {
			e := newExpo()
			tc.change(e)
			engine := connected(t, e)
			got, err := engine.Company(false)
			if err != nil || len(got.Found) != 1 {
				t.Fatalf("it says %+v, %v", got, err)
			}
			if f := got.Found[0]; f.Kind != module.GrantShort || !strings.Contains(f.Said, tc.said) || f.About != "atlas_token" || f.Remedy == "" {
				t.Errorf("it finds %+v", f)
			}
			if all, err := engine.Atlas("projects"); err == nil || !strings.Contains(err.Error(), tc.said) {
				t.Errorf("the atlas reads %+v, %v", all, err)
			}
			if _, err := engine.Check("build", map[string]string{"project": "shop", "platform": "ios"}); err == nil || !strings.Contains(err.Error(), tc.said) {
				t.Errorf("a check reads, %v", err)
			}
			if holds, err := engine.Holds("build"); holds || err != nil {
				t.Errorf("a check is offered: %t, %v", holds, err)
			}
			for _, op := range e.asked {
				if !strings.HasPrefix(op, "Viewer ") && !strings.HasPrefix(op, "Role ") {
					t.Errorf("it asked %s", op)
				}
			}
		})
	}
}

// TestTheAtlasGetsEachProject, the repository it is built from, and how its newest build
// went on each platform. Nothing more of what Expo sent is told.
func TestTheAtlasGetsEachProject(t *testing.T) {
	e := newExpo()
	e.pages = []string{
		`[{"node":{"id":"app-1","slug":"shop","name":"Shop","description":"unasked",
			"githubRepository":{"metadata":{"githubRepoOwnerName":"Acme","githubRepoName":"shop-app"}},
			"android":[{"platform":"ANDROID","status":"FINISHED","message":"unasked"}],"ios":[{"platform":"IOS","status":"ERRORED"}]}}]`,
		`[{"node":{"id":"app-2","slug":"kiosk","name":"","githubRepository":null,
			"android":[{"platform":"ANDROID","status":"A_NEW_ONE"}],"ios":[{"platform":"IOS","status":"IN_PROGRESS"}]}}]`,
	}
	all, err := connected(t, e).Atlas("projects")
	if err != nil {
		t.Fatal(err)
	}
	text, _ := json.MarshalIndent(all, "", " ")
	const want = `[
 {"at":"account","kind":"vendor_account","key":"expo/acme","says":{"account_name":"Acme"}},
 {"at":"apps[app-1]","kind":"service","key":"shop","says":{"name":"Shop"},"relates":[
  {"as":"belongs_to","to":{"kind":"vendor_account","key":"expo/acme"}},
  {"as":"depends_on","to":{"kind":"vendor_account","key":"expo/acme"}},
  {"as":"built_from","to":{"kind":"repository","key":"github.com/Acme/shop-app"}},
  {"as":"deployed_by","to":{"kind":"pipeline","key":"expo.dev/acme/shop#android"}},
  {"as":"deployed_by","to":{"kind":"pipeline","key":"expo.dev/acme/shop#ios"}}]},
 {"at":"apps[app-1].builds[ANDROID]","kind":"pipeline","key":"expo.dev/acme/shop#android","says":{"last_result":"passed","name":"Shop Android build","runner":"external"},"relates":[
  {"as":"belongs_to","to":{"kind":"vendor_account","key":"expo/acme"}},
  {"as":"built_from","to":{"kind":"repository","key":"github.com/Acme/shop-app"}}]},
 {"at":"apps[app-1].builds[IOS]","kind":"pipeline","key":"expo.dev/acme/shop#ios","says":{"last_result":"failed","name":"Shop iOS build","runner":"external"},"relates":[
  {"as":"belongs_to","to":{"kind":"vendor_account","key":"expo/acme"}},
  {"as":"built_from","to":{"kind":"repository","key":"github.com/Acme/shop-app"}}]},
 {"at":"apps[app-2]","kind":"service","key":"kiosk","relates":[
  {"as":"belongs_to","to":{"kind":"vendor_account","key":"expo/acme"}},
  {"as":"depends_on","to":{"kind":"vendor_account","key":"expo/acme"}},
  {"as":"deployed_by","to":{"kind":"pipeline","key":"expo.dev/acme/kiosk#ios"}}]},
 {"at":"apps[app-2].builds[IOS]","kind":"pipeline","key":"expo.dev/acme/kiosk#ios","says":{"last_result":"running","runner":"external"},"relates":[
  {"as":"belongs_to","to":{"kind":"vendor_account","key":"expo/acme"}}]}
]`
	var of any
	if err := json.Unmarshal([]byte(want), &of); err != nil {
		t.Fatal(err)
	}
	plain, _ := json.Marshal(of)
	var got any
	_ = json.Unmarshal(text, &got)
	same(t, "the entries", got, string(plain))
}

// TestAListingIsReadToItsEndOrNotAtAll: a part of it would take the rest off the atlas.
func TestAListingIsReadToItsEndOrNotAtAll(t *testing.T) {
	for name, answer := range map[string]string{
		"it breaks off": `{"data":{"account":{"byName":null}},"errors":[{"message":"Try again","extensions":{"isTransient":true}}]}`,
		"it is no list": `<html>`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newExpo()
			e.answers["Projects"] = answer
			if all, err := connected(t, e).Atlas("projects"); err == nil {
				t.Errorf("it is read as %+v", all)
			}
		})
	}
}

// TestAListingWithoutAnEndIsTooLong, which the atlas tells a person.
func TestAListingWithoutAnEndIsTooLong(t *testing.T) {
	e := newExpo()
	e.answers["Projects"] = `{"data":{"account":{"byName":{"appsPaginated":{"edges":[{"node":{"id":"p1","slug":"shop"}}],"pageInfo":{"hasNextPage":true,"endCursor":"more"}}}}}}`
	_, err := connected(t, e).Atlas("projects")
	if many, ok := errors.AsType[module.TooMany](err); !ok || many != maxPages {
		t.Errorf("it comes to %v", err)
	}
}

// TestABuildIsTheNewestOfItsPlatformAndProfile.
func TestABuildIsTheNewestOfItsPlatformAndProfile(t *testing.T) {
	const one = `[{"platform":"IOS","status":%q,"buildProfile":"production","appVersion":"1.4.0","appBuildVersion":"","updatedAt":"2026-12-27T08:00:00.5+01:00","gitCommitMessage":"unasked"}]`
	args := map[string]string{"project": "shop", "platform": "ios", "profile": "production"}
	for status, pending := range map[string]bool{"FINISHED": false, "ERRORED": false, "CANCELED": false, "NEW": true, "IN_QUEUE": true, "IN_PROGRESS": true, "PENDING_CANCEL": true} {
		e := newExpo()
		e.builds = fmt.Sprintf(one, status)
		got, err := connected(t, e).Check("build", args)
		if err != nil || got.Pending != pending {
			t.Errorf("one that is %s is read as %+v, %v", status, got, err)
		}
		same(t, "its values", got.Values, fmt.Sprintf(`{"app_version":"1.4.0","status":%q,"updated_at":"2026-12-27T07:00:00Z"}`, status))
	}

	e := newExpo()
	e.builds = "[]"
	engine := connected(t, e)
	for name, args := range map[string]map[string]string{
		"a project never built": {"project": "shop", "platform": "android"},
		"no such project":       {"project": "gone", "platform": "android"},
	} {
		if got, err := engine.Check("build", args); err != nil || len(got.Values) > 0 {
			t.Errorf("%s is read as %+v, %v", name, got, err)
		}
	}
	e.builds = fmt.Sprintf(one, "FINISHED")
	for name, args := range map[string]map[string]string{
		"another platform": {"project": "shop", "platform": "android"},
		"another profile":  {"project": "shop", "platform": "ios", "profile": "preview"},
	} {
		if got, err := engine.Check("build", args); err == nil {
			t.Errorf("Expo answered with a build of %s, and it is read as %+v", name, got)
		}
	}
	if holds, err := engine.Holds("build"); !holds || err != nil {
		t.Errorf("the check is not offered: %v", err)
	}
}
