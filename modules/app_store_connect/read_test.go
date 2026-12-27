package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
)

func reads(operation, id string, query ...string) map[string]any {
	args := map[string]any{"operation": operation}
	if id != "" {
		args["id"] = id
	}
	if len(query) > 0 {
		args["query"] = query
	}
	return args
}

func TestAReadShowsTheAgentsAppsAlone(t *testing.T) {
	s := listing(t)
	engine := company(t, s, "read")
	got, err := engine.Tool("ada", "read", reads("apps_getCollection", ""))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Field Notes") || strings.Contains(got, "Field Maps") {
		t.Errorf("the team's apps are shown as %s", got)
	}
	if strings.Contains(got, `"links"`) || strings.Contains(got, `"relationships":{"`) {
		t.Errorf("links take up room in %s", got)
	}
	for name, c := range map[string]struct {
		args map[string]any
		says string
	}{
		"another app":            {reads("apps_getInstance", atlas), "not one of yours"},
		"another app's version":  {reads("appStoreVersions_getInstance", "other"), "in none of your apps"},
		"a filter to another":    {reads("builds_getCollection", "", "filter[app]="+notes+","+atlas), "not one of yours"},
		"a list of no app":       {reads("builds_getCollection", ""), "has to name an app"},
		"the team's people":      {reads("users_getCollection", ""), "about what no app owns"},
		"a report of the team":   {reads("salesReports_getCollection", "", "filter[frequency]=DAILY", "filter[reportType]=SALES", "filter[reportSubType]=SUMMARY", "filter[vendorNumber]=1"), "about what no app owns"},
		"a parameter it needs":   {reads("nominations_getCollection", ""), "takes filter[state]"},
		"a parameter twice":      {reads("apps_getCollection", "", "limit=1", "limit=2"), "twice"},
		"a parameter's shape":    {reads("apps_getCollection", "", "limit&x=1"), "name=value"},
		"more than a page":       {reads("apps_getCollection", "", "limit=500"), "1 to 200"},
		"something that changes": {reads("appScreenshots_deleteInstance", "x"), "changes something"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := company(t, s, "read").Tool("ada", "read", c.args)
			refusal(t, err, c.says)
		})
	}
	// Apple's own lists are nobody's.
	s.things[ref{"territories", "USA"}] = thing{}
	if _, err := engine.Tool("ada", "read", reads("territories_getCollection", "")); err != nil {
		t.Error(err)
	}
}

func TestWhatATesterLeadsToIsShownToWhoeverHasAllApps(t *testing.T) {
	s := listing(t)
	s.put("betaGroups", "g2", map[string]any{"name": "Maps people"}, map[string]any{"app": ref{"apps", atlas}})
	s.put("betaTesters", "t1", nil, map[string]any{"betaGroups": []ref{{"betaGroups", "g2"}}})
	engine := company(t, s, "read")
	engine.Agents["ada"].Given["team_resources"] = true
	asks := reads("betaTesters_betaGroups_getToManyRelated", "t1")
	_, err := engine.Tool("ada", "read", asks)
	refusal(t, err, "you have not all of those")
	engine.Agents["ada"].Scope = []string{notes, atlas}
	if got, err := engine.Tool("ada", "read", asks); err != nil || !strings.Contains(got, "Maps people") {
		t.Errorf("an agent with all apps reads %q: %v", got, err)
	}
}

func TestTheTeamsOwnThingsShowNoOtherApp(t *testing.T) {
	s := listing(t)
	s.put("betaTesters", "t1", map[string]any{"firstName": "Jo"}, map[string]any{"apps": ref{"apps", atlas}})
	engine := company(t, s, "read")
	engine.Agents["ada"].Given["team_resources"] = true
	got, err := engine.Tool("ada", "read", reads("betaTesters_getInstance", "t1", "include=apps"))
	if err != nil || !strings.Contains(got, `"Jo"`) || strings.Contains(got, "Field Maps") {
		t.Errorf("a tester reads %q: %v", got, err)
	}
}

func TestALongAnswerComesInParts(t *testing.T) {
	s := listing(t)
	long := strings.Repeat("Größe 😀 ", 9_000)
	s.things[ref{"appStoreVersionLocalizations", "draft-en"}].attributes["description"] = long
	engine := company(t, s, "read")
	args := reads("appStoreVersionLocalizations_getInstance", "draft-en")
	var all strings.Builder
	for n, from := 0, 0; ; n++ {
		got, err := engine.Tool("ada", "read", args)
		if err != nil || n > 9 {
			t.Fatalf("part %d: %v", n, err)
		}
		if len([]rune(got)) >= 24_000 {
			t.Fatalf("part %d has %d characters, and the engine cuts it", n, len([]rune(got)))
		}
		head, text, _ := strings.Cut(got, "\n")
		all.WriteString(text)
		_, goes, more := strings.Cut(head, "go on with from ")
		if !more {
			break
		}
		if _, err := fmt.Sscan(goes, &from); err != nil {
			t.Fatal(err)
		}
		args["from"] = from
	}
	if !strings.Contains(all.String(), long) {
		t.Error("the parts together are not the text")
	}
}

func TestAReportIsCutToTheAgentsApps(t *testing.T) {
	s := listing(t)
	s.roles[adas] = apple.RoleSales
	engine := company(t, s, "read")
	engine.Agents["ada"].Given["team_resources"] = true
	args := reads("salesReports_getCollection", "", "filter[frequency]=DAILY", "filter[reportType]=SUBSCRIPTION", "filter[reportSubType]=SUMMARY", "filter[vendorNumber]=1")
	s.files["/v1/salesReports"] = zipped(t, "App Name\tApp Apple ID\tActive", "Field Notes\t"+notes+"\t7", "Field Maps\t"+atlas+"\t9")
	got, err := engine.Tool("ada", "read", args)
	if err != nil || !strings.HasSuffix(got, "App Name\tApp Apple ID\tActive\nField Notes\t"+notes+"\t7\n") {
		t.Errorf("the report reads %q: %v", got, err)
	}
	s.files["/v1/salesReports"] = zipped(t, "Name\tActive", "Field Maps\t9")
	_, err = engine.Tool("ada", "read", args)
	refusal(t, err, "can't be cut to yours")
}

func TestOffersAndMetricsComeAsTheyAre(t *testing.T) {
	s := listing(t)
	s.files["/v1/apps/"+notes+"/perfPowerMetrics"] = []byte(`{"productData":[]}`)
	got, err := company(t, s, "read").Tool("ada", "read", reads("apps_perfPowerMetrics_getToManyRelated", notes))
	if err != nil || !strings.HasSuffix(got, `{"productData":[]}`) {
		t.Errorf("the metrics read %q: %v", got, err)
	}
}

func TestAnAgentFindsAnOperation(t *testing.T) {
	engine := company(t, listing(t), "operate")
	find := func(args map[string]any) string {
		t.Helper()
		got, err := engine.Tool("ada", "operations", args)
		if err != nil {
			t.Fatal(err)
		}
		if len([]rune(got)) > 24_000 {
			t.Errorf("%v finds %d characters, and the engine cuts them", args, len([]rune(got)))
		}
		return got
	}
	if got := find(map[string]any{"text": "appStoreVersionLocalizations update"}); got != "appStoreVersionLocalizations_updateInstance | PATCH /v1/appStoreVersionLocalizations/{id} | change | asks, at once on a draft | key: App Manager, Marketing or Customer Support\n" {
		t.Errorf("it finds %q", got)
	}
	if got := find(map[string]any{}); !strings.HasPrefix(got, "1") || !strings.Contains(got, fmt.Sprintf(" of %d. Give more words", len(apple.Operations()))) {
		t.Errorf("without a word it says %q", got[:80])
	}
	if got := find(map[string]any{"text": "devices", "kind": "administer"}); strings.Count(got, "needs the level administer") != strings.Count(got, "\n") {
		t.Errorf("it does not say what is above its level: %q", got)
	}
	if got := find(map[string]any{"text": "spaceships"}); !strings.Contains(got, "No operation") {
		t.Errorf("it finds %q", got)
	}
}

func TestReadsLeaveATenthOfTheHoursCalls(t *testing.T) {
	s := listing(t)
	engine := company(t, s, "operate")
	s.header.Set("X-Rate-Limit", "user-hour-lim:3500;user-hour-rem:350;")
	if _, err := engine.Tool("ada", "read", reads("apps_getCollection", "")); err != nil {
		t.Fatal(err)
	}
	_, err := engine.Tool("ada", "read", reads("apps_getCollection", ""))
	refusal(t, err, "350 of its 3500 calls left")
	if _, err := engine.Plan("ada", "change", edits("draft-en")); err != nil {
		t.Errorf("a change is refused for what reads may not take: %v", err)
	}
}

func TestWhatAppleSaysIsTold(t *testing.T) {
	s := listing(t)
	for says, code := range map[string]string{
		"accepts the latest agreement": "403 FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED",
		"role does not allow":          "403 FORBIDDEN_ERROR",
		"Something else.":              "409 ENTITY_ERROR",
		"did not answer (500)":         "500 UNEXPECTED_ERROR",
	} {
		s.refuse["/v1/apps"] = code
		_, err := company(t, s, "read").Tool("ada", "read", reads("apps_getCollection", ""))
		refusal(t, err, says)
	}
	s.roles = nil
	delete(s.refuse, "/v1/apps")
	_, err := company(t, s, "read").Tool("ada", "read", reads("apps_getCollection", ""))
	refusal(t, err, "does not take the key: it was revoked")
	// A signature is good for minutes, so a clock that is wrong makes every one bad.
	for says, theirs := range map[string]time.Duration{"20 minutes behind Apple's": 20*time.Minute + 20*time.Second, "20 minutes ahead of Apple's": -20*time.Minute - 20*time.Second} {
		s.header.Set("Date", time.Now().UTC().Add(theirs).Format(http.TimeFormat))
		_, err := company(t, s, "read").Tool("ada", "read", reads("apps_getCollection", ""))
		refusal(t, err, says)
	}
}

// A type that no way leads to can't be held to an app, so each has one.
func TestEveryTypeOfAnAppCanBePlaced(t *testing.T) {
	tables := apple.Topology()
	// Apple shows none of these by itself, or in a list below its app. What makes one is
	// placed by what it names, and a change to one is refused.
	unread := []string{"bundleIdCapabilities", "gameCenterLeaderboardSetMemberLocalizations", "inAppPurchaseSubmissions", "subscriptionSubmissions"}
	for typ := range tables.Owned {
		if slices.Contains(unread, typ) {
			if _, ok := (&call{op: apple.Operations()[0]}).instance(ref{typ, "x"}); ok {
				t.Errorf("Apple has a read of %s, so it can be placed", typ)
			}
			continue
		}
		_, up := tables.Upward[typ]
		if _, down := tables.Downward[typ]; typ != "apps" && !up && !down {
			t.Errorf("nothing leads from %s to its app", typ)
		}
	}
	for _, op := range apple.Operations() {
		if len(op.Roles) == 0 || !slices.Contains([]int{0, 1}, strings.Count(op.Path, "{")) {
			t.Errorf("%s has the path %s and the roles %v", op.ID, op.Path, op.Roles)
		}
		for _, rule := range op.States {
			if !rule.Class.Below(op.Class) {
				t.Errorf("a state of %s does not lower its class", op.ID)
			}
		}
	}
}
