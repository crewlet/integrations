package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

// listing is a store with a draft and a live version of Field Notes, each with its English
// text, and one of the other app.
func listing(t *testing.T) *store {
	s := newStore(t)
	for id, of := range map[string]struct{ app, state string }{"draft": {notes, "PREPARE_FOR_SUBMISSION"}, "live": {notes, "READY_FOR_SALE"}, "other": {atlas, "PREPARE_FOR_SUBMISSION"}} {
		s.put("appStoreVersions", id, map[string]any{"versionString": "2.1", "appStoreState": of.state}, map[string]any{"app": ref{"apps", of.app}})
		s.put("appStoreVersionLocalizations", id+"-en", map[string]any{"locale": "en-US", "keywords": "field", "whatsNew": "Old news."},
			map[string]any{"appStoreVersion": ref{"appStoreVersions", id}})
		of := s.things[ref{"appStoreVersions", id}]
		of.relations["appStoreVersionLocalizations"] = []ref{{"appStoreVersionLocalizations", id + "-en"}}
	}
	return s
}

func edits(id string) map[string]any {
	return map[string]any{"operation": "appStoreVersionLocalizations_updateInstance", "id": id,
		"body": `{"data":{"type":"appStoreVersionLocalizations","id":"` + id + `","attributes":{"keywords":"field, notes","whatsNew":"New.\nAnd better."}}}`}
}

func TestWhoSeesATextDecidesWhoAllowsIt(t *testing.T) {
	s := listing(t)
	engine := company(t, s, "operate")
	for id, want := range map[string]module.Class{"draft-en": module.ClassOperate, "live-en": module.ClassPublic} {
		plan, err := engine.Plan("ada", "change", edits(id))
		if err != nil {
			t.Fatal(err)
		}
		if plan.Class != want {
			t.Errorf("the text of %s is of the class %q, want %q", id, plan.Class, want)
		}
	}
	s.refuse["/v1/appStoreVersionLocalizations/draft-en"] = "403 FORBIDDEN_ERROR"
	_, err := company(t, s, "operate").Plan("ada", "change", edits("draft-en"))
	refusal(t, err, "nobody can tell which app it is in")
}

func TestAScreenshotIsJudgedByTheVersionThatHasIt(t *testing.T) {
	s := listing(t)
	for _, id := range []string{"draft", "live"} {
		s.put("appScreenshotSets", id+"-set", nil, map[string]any{"appStoreVersionLocalization": ref{"appStoreVersionLocalizations", id + "-en"}})
		s.put("appScreenshots", id+"-1", map[string]any{"fileName": "1.png"}, map[string]any{"appScreenshotSet": ref{"appScreenshotSets", id + "-set"}})
	}
	engine := company(t, s, "operate")
	remove := func(id string) (module.PlanAnswer, error) {
		return engine.Plan("ada", "change", map[string]any{"operation": "appScreenshots_deleteInstance", "id": id})
	}
	plan, err := remove("live-1")
	if err != nil || plan.Class != module.ClassPublic || !plan.Final {
		t.Errorf("a screenshot of a live version goes as %+v: %v", plan, err)
	}
	if _, err = remove("draft-1"); err == nil {
		t.Error("the delete of a draft's screenshot, which nobody can undo, is no matter for the tool administer")
	}
	add := func(relations string) module.Class {
		plan, err := engine.Plan("ada", "change", map[string]any{"operation": "appScreenshots_createInstance",
			"body": `{"data":{"type":"appScreenshots","attributes":{"fileName":"2.png","fileSize":9007199254740993},"relationships":{` + relations + `}}}`})
		if err != nil {
			t.Fatal(err)
		}
		return plan.Class
	}
	const draft, live = `"appScreenshotSet":{"data":{"type":"appScreenshotSets","id":"draft-set"}}`, `"appPreviewSet":{"data":{"type":"appScreenshotSets","id":"live-set"}}`
	if class := add(draft); class != module.ClassOperate {
		t.Errorf("a new screenshot of a draft is %q", class)
	}
	if class := add(draft + "," + live); class != module.ClassPublic {
		t.Errorf("one that names a live version beside the draft is %q", class)
	}
}

func TestAnAdministratorReadsEveryValue(t *testing.T) {
	s := listing(t)
	engine := company(t, s, "operate")
	plan, err := engine.Plan("ada", "change", edits("live-en"))
	if err != nil {
		t.Fatal(err)
	}
	if plan.To != "change app store version localizations in Field Notes ("+notes+")" || plan.Account.ID != notes || plan.Target != "appStoreVersionLocalizations/live-en" {
		t.Errorf("the plan is of %q, in %+v, on %q", plan.To, plan.Account, plan.Target)
	}
	if len(plan.Changes) != 2 {
		t.Fatalf("the changes are %+v", plan.Changes)
	}
	if f := plan.Changes[0].Fields; len(f) != 1 || f[0].Name != "keywords" || f[0].Before != "field" || f[0].After != "field, notes" {
		t.Errorf("the short values are %+v", f)
	}
	if c := plan.Changes[1]; c.Text != "New.\nAnd better." || len(c.Fields) != 1 || c.Fields[0].Before != "Old news." {
		t.Errorf("the text is %+v", c)
	}
	told, err := engine.Allow("ada", "change", edits("live-en"))
	if err != nil || len(told) != 1 || told[0].Outcome != "made" || told[0].Answer["id"] != "new-1" {
		t.Fatalf("it is told %+v: %v", told, err)
	}
	if len(s.writes) != 1 || !strings.HasPrefix(s.writes[0], "PATCH /v1/appStoreVersionLocalizations/live-en {") {
		t.Errorf("Apple was sent %q", s.writes)
	}
}

func TestACallStaysInTheAgentsApps(t *testing.T) {
	s := listing(t)
	s.put("builds", "b1", nil, map[string]any{"app": ref{"apps", notes}})
	s.put("builds", "b2", nil, map[string]any{"app": ref{"apps", atlas}})
	s.put("betaGroups", "g1", map[string]any{"isInternalGroup": true}, map[string]any{"app": ref{"apps", notes}})
	s.put("betaTesters", "t1", nil, nil)
	s.put("bundleIds", "lost", nil, map[string]any{"app": nil})
	version := func(data string) map[string]any {
		return map[string]any{"operation": "appStoreVersions_updateInstance", "id": "draft", "body": `{"data":{"type":"appStoreVersions","id":"draft"` + data + `}`}
	}
	for name, c := range map[string]struct {
		args map[string]any
		says string
	}{
		"another app's text":              {edits("other-en"), "in none of your apps"},
		"one that nobody has":             {edits("nobody"), "in none of your apps"},
		"another app's build in relation": {version(`,"relationships":{"build":{"data":{"type":"builds","id":"b2"}}}}`), "at data.relationships.build.data: builds b2 is in none"},
		"another app's build included":    {version(`},"included":[{"type":"builds","id":"b2"}]`), "at included[0]: builds b2 is in none"},
		"a type by another case":          {version(`,"relationships":{"build":{"data":{"type":"Builds","id":"b2"}}}}`), `no type "Builds"`},
		"an ID that is no text":           {version(`,"relationships":{"build":{"data":{"type":"builds","id":2}}}}`), "each a text"},
		"an ID that is a step":            {version(`,"relationships":{"build":{"data":{"type":"builds","id":".."}}}}`), "no ID"},
		"a tester, who is the team's": {map[string]any{"operation": "betaGroups_betaTesters_createToManyRelationship", "id": "g1",
			"body": `{"data":[{"type":"betaTesters","id":"t1"}]}`}, "at data[0]: betaGroups_betaTesters_createToManyRelationship names what no app owns"},
		"an app that is not given":  {map[string]any{"operation": "apps_updateInstance", "id": atlas, "body": `{"data":{"type":"apps","id":"` + atlas + `"}}`}, "is not one of yours"},
		"a body that is no JSON":    {map[string]any{"operation": "apps_updateInstance", "id": notes, "body": "name=x"}, "one JSON object"},
		"no such operation":         {map[string]any{"operation": "apps_explode"}, "no operation"},
		"a read":                    {map[string]any{"operation": "apps_getCollection"}, "changes nothing"},
		"an ID out of the path":     {map[string]any{"operation": "apps_updateInstance", "id": "../users", "body": "{}"}, "the resource's ID"},
		"a step that is dots alone": {map[string]any{"operation": "apps_updateInstance", "id": "..", "body": "{}"}, "the resource's ID"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := company(t, s, "operate").Plan("ada", "change", c.args)
			refusal(t, err, c.says)
		})
	}
	// What the body makes itself has no app yet, and its own build is hers.
	engine := company(t, s, "operate")
	if _, err := engine.Plan("ada", "change", version(`,"relationships":{"build":{"data":{"type":"builds","id":"b1"}}}},"included":[{"type":"appStoreVersionLocalizations","id":"${new-1}"}]`)); err != nil {
		t.Error(err)
	}
	engine.Agents["ada"].Given["team_resources"] = true
	tester := map[string]any{"operation": "betaGroups_betaTesters_createToManyRelationship", "id": "g1", "body": `{"data":[{"type":"betaTesters","id":"t1"}]}`}
	plan, err := engine.Plan("ada", "change", tester)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Class != module.ClassOperate || plan.To != "add 1 beta testers to beta groups in Field Notes ("+notes+")" {
		t.Errorf("a tester of an internal group is %q: %q", plan.Class, plan.To)
	}
	s.things[ref{"betaGroups", "g1"}].attributes["isInternalGroup"] = false
	if plan, err = engine.Plan("ada", "change", tester); err != nil || plan.Class != module.ClassPublic {
		t.Errorf("a tester of an external group is %q: %v", plan.Class, err)
	}
	if len(s.writes) > 0 {
		t.Errorf("planning sent %q", s.writes)
	}
}

func TestAnAppIsNamedByItsBundleIDToo(t *testing.T) {
	event := func(bundle string) map[string]any {
		return map[string]any{"operation": "nominations_createInstance", "body": `{"data":{"type":"nominations","attributes":{"bundleId":"` + bundle + `"},"relationships":{"relatedApps":{"data":[{"type":"apps","id":"` + notes + `"}]}}}}`}
	}
	engine := company(t, listing(t), "operate")
	_, err := engine.Plan("ada", "change", event("com.example.maps"))
	refusal(t, err, "at data.attributes.bundleId: The bundle ID com.example.maps is of none of your apps")
}

func TestWhatAppleLeavesOutIsNotTheTeams(t *testing.T) {
	s := listing(t)
	s.put("builds", "b1", nil, nil) // Apple names no app of it, though it was asked for that
	engine := company(t, s, "operate")
	engine.Agents["ada"].Given["team_resources"] = true
	_, err := engine.Plan("ada", "change", map[string]any{"operation": "builds_updateInstance", "id": "b1", "body": `{"data":{"type":"builds","id":"b1","attributes":{"expired":true}}}`})
	refusal(t, err, "Apple did not say which app")
}

func TestAStateThatCantBeReadIsNoDraft(t *testing.T) {
	c, err := callOf(asked{Operation: "appScreenshotSets_createInstance", Body: `{"data":{"type":"appScreenshotSets","relationships":{` +
		`"appStoreVersionLocalization":{"data":{"type":"appStoreVersionLocalizations","id":"draft-en"}},` +
		`"appCustomProductPageLocalization":{"data":{"type":"ageRatingDeclarations","id":"x"}}}}}`})
	if err != nil {
		t.Fatal(err)
	}
	d := &desk{api: &api{}, found: &found{}}
	draft := element{Attributes: map[string]any{"state": "PREPARE_FOR_SUBMISSION"}}
	if _, err := d.states.do("/v1/appStoreVersionLocalizations/draft-en", func() (element, error) { return draft, nil }); err != nil {
		t.Fatal(err)
	}
	if class := d.class(t.Context(), c); class != apple.Public {
		t.Errorf("a set of a draft and of something unread is %q", class)
	}
}

func TestWhatAdministersTakesTheOtherTool(t *testing.T) {
	s := listing(t)
	s.put("devices", "d1", map[string]any{"name": "Old phone"}, nil)
	rename := map[string]any{"operation": "devices_updateInstance", "id": "d1", "body": `{"data":{"type":"devices","id":"d1","attributes":{"name":"New phone"}}}`}
	engine := company(t, s, "administer")
	engine.Agents["ada"].Given["team_resources"] = true
	if _, err := engine.Plan("ada", "change", rename); err == nil {
		t.Error("the tool change takes what administers the account")
	}
	plan, err := engine.Plan("ada", "administer", rename)
	if err != nil || plan.Class != module.ClassAdmin || plan.To != "change devices for the whole team" || plan.Account.ID != "" {
		t.Errorf("the plan is %+v: %v", plan, err)
	}
	if _, err := company(t, s, "operate").Plan("ada", "administer", rename); err == nil {
		t.Error("an agent that operates has the tool administer")
	}
	// Apple keeps some for the Account Holder and the Admins, and no agent's key is one's.
	_, err = engine.Plan("ada", "administer", map[string]any{"operation": "alternativeDistributionKeys_deleteInstance", "id": "k1"})
	refusal(t, err, "only the Account Holder or an Admin")
}

func TestARemovalSaysAllThatGoes(t *testing.T) {
	s := listing(t)
	s.put("betaGroups", "g1", map[string]any{"isInternalGroup": false}, map[string]any{"app": ref{"apps", notes}})
	var ids []string
	for i := range 45 {
		id := fmt.Sprintf("b%02d", i)
		s.put("builds", id, nil, map[string]any{"app": ref{"apps", notes}})
		ids = append(ids, `{"type":"builds","id":"`+id+`"}`)
	}
	removes := func(body string) map[string]any {
		return map[string]any{"operation": "betaGroups_builds_deleteToManyRelationship", "id": "g1", "body": body}
	}
	engine := company(t, s, "operate")
	plan, err := engine.Plan("ada", "change", removes(`{"data":[`+strings.Join(ids, ",")+`]}`))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(plan.Changes); n != 2 || len(plan.Changes[0].Fields) != 40 || len(plan.Changes[1].Fields) != 5 || plan.Changes[1].Fields[4].Before != "b44" {
		t.Errorf("%d changes say what goes: %+v", n, plan.Changes)
	}
	if plan.To != "remove 45 builds from beta groups in Field Notes ("+notes+")" {
		t.Errorf("it is asked whether she may %q", plan.To)
	}
	for _, body := range []string{"", `{"data":[]}`, `{"data":[{"type":"builds","id":"b01"}],"meta":{}}`, `{"data":[{"type":"betaTesters","id":"b01"}]}`, `{"data":[{"type":"builds","id":"b01","attributes":{}}]}`} {
		if _, err := engine.Plan("ada", "change", removes(body)); err == nil {
			t.Errorf("a removal of %q is planned", body)
		}
	}
}

// sells gives Ada's app the subscription monthly with those price points.
func (s *store) sells(points ...string) {
	all := make([]ref, len(points))
	for i, id := range points {
		all[i] = ref{"subscriptionPricePoints", id}
	}
	s.things[ref{"apps", notes}] = thing{s.things[ref{"apps", notes}].attributes, map[string]any{"subscriptionGroups": []ref{{"subscriptionGroups", "sg"}}}}
	s.put("subscriptionGroups", "sg", nil, map[string]any{"subscriptions": []ref{{"subscriptions", "monthly"}}, "app": ref{"apps", notes}})
	s.put("subscriptions", "monthly", nil, map[string]any{"group": ref{"subscriptionGroups", "sg"}, "pricePoints": all})
}

func TestAPriceIsFoundBelowItsProduct(t *testing.T) {
	s := newStore(t)
	s.sells("p1", "p2", "p3")
	for id, in := range map[string]string{"p1": "USA", "p2": "DEU", "p3": "DEU"} {
		s.put("territories", in, nil, nil)
		s.put("subscriptionPricePoints", id, nil, map[string]any{"territory": ref{"territories", in}})
	}
	price := func(relations string) map[string]any {
		return map[string]any{"operation": "subscriptionPrices_createInstance", "body": `{"data":{"type":"subscriptionPrices","relationships":{` + relations + `}}}`}
	}
	const at, of = `"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"p2"}}`, `,"subscription":{"data":{"type":"subscriptions","id":"monthly"}}`
	engine := company(t, s, "operate")
	_, err := engine.Plan("ada", "change", price(at))
	refusal(t, err, "found through its product")
	plan, err := engine.Plan("ada", "change", price(at+of))
	if err != nil || plan.Account.ID != notes || plan.Class != module.ClassPublic {
		t.Fatalf("the price is planned as %+v: %v", plan, err)
	}
	// Once found, it is remembered, and the search is not made again.
	s.reads = nil
	if _, err := engine.Plan("ada", "change", price(at+of)); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.reads, "/v1/subscriptions/monthly/pricePoints") {
		t.Errorf("the price point is searched for again: %q", s.reads)
	}
	// One of another territory than the call names is found too, among all that Apple has.
	const other = `"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"p3"}},"territory":{"data":{"type":"territories","id":"USA"}}`
	if _, err := engine.Plan("ada", "change", price(other+of)); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.reads, "/v1/territories") {
		t.Errorf("Apple's territories are read again within the day: %q", s.reads)
	}
	const none = `"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"p4"}}`
	_, err = engine.Plan("ada", "change", price(none+of))
	refusal(t, err, "is in none of your apps")
}

func TestAPriceIsLookedForInTheTerritoriesOfEveryPage(t *testing.T) {
	s := newStore(t)
	s.sells("p1")
	last := ""
	for i := range apple.Page + 1 {
		last = fmt.Sprintf("T%03d", i)
		s.put("territories", last, nil, nil)
	}
	s.put("subscriptionPricePoints", "p1", nil, map[string]any{"territory": ref{"territories", last}})
	if _, err := company(t, s, "operate").Plan("ada", "change", map[string]any{"operation": "subscriptionPrices_createInstance", "body": `{"data":{"type":"subscriptionPrices","relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"p1"}},"subscription":{"data":{"type":"subscriptions","id":"monthly"}}}}}`}); err != nil {
		t.Fatal(err)
	}
}

func TestAPriceIsNotLookedForWhereAppleSaysNoTerritory(t *testing.T) {
	s := newStore(t)
	s.sells("p1")
	_, err := company(t, s, "operate").Plan("ada", "change", map[string]any{"operation": "subscriptionPrices_createInstance", "body": `{"data":{"type":"subscriptionPrices","relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"p1"}},"subscription":{"data":{"type":"subscriptions","id":"monthly"}}}}}`})
	refusal(t, err, "did not say which territories")
}

func TestAWriteOfWhatAppleShowsNobodySaysSo(t *testing.T) {
	var types []string
	for _, op := range apple.Operations {
		of := strings.Split(op.Path, "/")
		if op.Method == "PATCH" && len(of) == 4 && !slices.Contains(types, of[2]) {
			if _, shown := (&call{op: op}).instance(ref{of[2], "x"}); !shown {
				types = append(types, of[2])
			}
		}
	}
	if !slices.Contains(types, "ageRatingDeclarations") {
		t.Fatalf("Apple shows no %q", types)
	}
	c, err := callOf(asked{Operation: "ageRatingDeclarations_updateInstance", ID: "x", Body: `{"data":{"type":"ageRatingDeclarations","id":"x","attributes":{"gambling":false}}}`})
	if err != nil {
		t.Fatal(err)
	}
	d := &desk{api: &api{}, found: &found{}}
	if was, err := d.before(t.Context(), c); err != nil || !was.unseen {
		t.Errorf("before is %+v: %v", was, err)
	}
	if class := d.class(t.Context(), c); class != apple.Public {
		t.Errorf("what nobody can look at is %q", class)
	}
}
