package admob

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

const at = host + "/v1beta/accounts/" + ours

// EVERY CALL IS HELD TO THE AGENT'S ACCOUNTS before anything goes out, wherever an ID stands:
// Google sees one person, who reaches the other account too.
func TestACallOutsideTheAgentsAccountsIsNotMade(t *testing.T) {
	e, g := working(t, "administer")
	unit := `"ca-app-pub-2222222222222222/5"`
	for name, args := range map[string]map[string]any{
		"an account":       {"operation": "admob.accounts.get", "path": []any{"accountsId=" + others}},
		"no account":       {"operation": "admob.accounts.apps.list"},
		"a filter":         {"operation": listsGroups, "path": []any{"accountsId=" + ours}, "query": []any{"filter=IN(AD_UNIT_ID, " + unit + ")"}},
		"a report":         {"operation": reportsNetwork, "path": []any{"accountsId=" + others}, "body": `{}`},
		"a report of ours": {"operation": reportsAll, "path": []any{"accountsId=" + ours}, "body": `{"reportSpec": {"dimensionFilters": [{"matchesAny": {"values": [` + unit + `]}}]}}`},
		"another query":    {"operation": "admob.accounts.apps.list", "path": []any{"accountsId=" + ours}, "query": []any{"alt=media"}},
	} {
		if _, err := e.Tool("ada", "read", args); err == nil {
			t.Errorf("%s: it is read", name)
		}
	}
	for _, tool := range []string{"apps", "ad_units", "mediation_groups"} {
		if _, err := e.Tool("ada", tool, map[string]any{"account": others}); err == nil {
			t.Errorf("%s: it is read", tool)
		}
	}
	in := []any{"accountsId=" + ours}
	one := func(parent string) string {
		return `{"requests": [{"parent": "` + parent + `", "adUnitMapping": {"adapterId": "1"}}]}`
	}
	for name, args := range map[string]map[string]any{
		"an app":           {"operation": createsUnit, "path": in, "body": `{"appId": "ca-app-pub-2222222222222222~1", "displayName": "x"}`},
		"a batch":          {"operation": mapsUnits, "path": in, "body": one("accounts/" + others + "/adUnits/5")},
		"a batch of more":  {"operation": mapsUnits, "path": in, "body": one("accounts/" + ours + "/adUnits/5/../6")},
		"a batch of no ad": {"operation": mapsUnits, "path": in, "body": `{"requests": [{}]}`},
		"an empty batch":   {"operation": mapsUnits, "path": in, "body": `{}`},
		"a line's ad unit": {"operation": createsGroup, "path": in, "body": `{"mediation_group_lines": {"-1": {"ad_unit_mappings": {` + unit + `: "x"}}}}`},
		"another's group":  {"operation": changesGroup, "path": []any{in[0], "mediationGroupsId=77"}, "query": []any{"updateMask=targeting.ad_unit_ids"}, "body": `{"targeting": {"adUnitIds": [` + unit + `]}}`},
	} {
		if _, err := e.Plan("ada", "change", args); err == nil {
			t.Errorf("%s: it is planned", name)
		}
	}
	if len(g.Signed) != 0 {
		t.Errorf("Google was asked %v %v", g.Reads, g.Writes)
	}
}

// What an ad unit is mapped with may be another network's key. No agent reads it, nor does it
// stand in what an administrator reads, while Google is sent it.
func TestTheKeysOfOtherNetworksAreNotShown(t *testing.T) {
	e, g := working(t, "operate")
	g.Answers["GET "+at+"/adUnits/5/adUnitMappings"] = obj{"adUnitMappings": []any{obj{"displayName": "Meta", "adUnitConfigurations": obj{"placement_id": "k3y"}}}}
	text, err := e.Tool("ada", "read", map[string]any{"operation": "admob.accounts.adUnits.adUnitMappings.list", "path": []any{"accountsId=" + ours, "adUnitsId=5"}})
	if err != nil || strings.Contains(text, "k3y") || !strings.Contains(text, "Meta") {
		t.Errorf("it reads %s, %v", text, err)
	}
	args := map[string]any{"account": ours, "ad_unit": "5", "adapter": "3", "values": []any{"placement_id=k3y=="}}
	plan, err := e.Plan("ada", "map_ad_unit", args)
	if err != nil || plan.Class != module.ClassOperate || strings.Contains(fmt.Sprintf("%+v", plan.Changes), "k3y") || !strings.Contains(fmt.Sprintf("%+v", plan.Changes), "placement_id") {
		t.Fatalf("the plan is %+v, %v", plan, err)
	}
	if _, err = e.Allow("ada", "map_ad_unit", args); err != nil {
		t.Fatal(err)
	}
	if sent := g.Bodies["POST "+at+"/adUnits/5/adUnitMappings"]; growth.Lookup(sent, "adUnitConfigurations.placement_id") != any("k3y==") {
		t.Errorf("Google is sent %v", sent)
	}
	_, err = e.Plan("ada", "map_ad_unit", map[string]any{"account": ours, "ad_unit": "5", "adapter": "3", "values": []any{"k3y"}})
	if err == nil || strings.Contains(err.Error(), "k3y") {
		t.Errorf("a value without its name says %v", err)
	}
}

func TestWhatIsDoneAtOnce(t *testing.T) {
	e, g := working(t, "operate")
	in := []any{"accountsId=" + ours, "mediationGroupsId=77"}
	for name, c := range map[string]struct {
		tool, at, says string
		args           map[string]any
		sent           map[string]any // by the path in the body
	}{
		"an app": {"create_app", "POST " + at + "/apps", "add the app Shop",
			map[string]any{"account": ours, "platform": "android", "name": "Shop", "stores": []any{"AMAZON_APP_STORE"}},
			map[string]any{"platform": "ANDROID", "manualAppInfo.displayName": "Shop", "linkedAppInfo.androidAppStores": []any{"AMAZON_APP_STORE"}}},
		"an ad unit": {"create_ad_unit", "POST " + at + "/adUnits", "create the ad unit Coins",
			map[string]any{"account": ours, "app": "ca-app-pub-1111111111111111~1", "name": "Coins", "format": "REWARDED", "reward_amount": 10, "reward_item": "coins"},
			map[string]any{"adFormat": "REWARDED", "rewardSettings.unitAmount": "10"}},
		"a line's eCPM": {"change_line", "PATCH " + at + "/mediationGroups/77", "change lines or ad units in the mediation group Banners",
			map[string]any{"account": ours, "group": "77", "line": "12", "cpm": "2.05"},
			map[string]any{"mediationGroupLines.12.cpmMicros": "2050000"}},
		"a line off": {"change_line", "PATCH " + at + "/mediationGroups/77", "change lines or ad units in the mediation group Banners",
			map[string]any{"account": ours, "group": "77", "line": "12", "state": "disabled"},
			map[string]any{"mediationGroupLines.12.state": "DISABLED"}},
		"a new group": {"change", "POST " + at + "/mediationGroups", "create the mediation group New",
			map[string]any{"operation": createsGroup, "path": in[:1], "body": `{"display_name": "New", "mediation_group_lines": {"-1": {"id": "-1", "state": "ENABLED"}}}`},
			map[string]any{"displayName": "New", "mediationGroupLines.-1.state": "ENABLED"}},
		"a new line": {"change", "PATCH " + at + "/mediationGroups/77", "change lines or ad units in the mediation group Banners",
			map[string]any{"operation": changesGroup, "path": in, "query": []any{`updateMask=mediation_group_lines["-1"]`}, "body": `{"mediationGroupLines": {"-1": {"id": "-1", "adSourceId": "4", "state": "ENABLED"}}}`},
			map[string]any{"mediationGroupLines.-1.adSourceId": "4"}},
		"an experiment": {"change", "POST " + at + "/mediationGroups/77/mediationAbExperiments", "start an experiment in the mediation group Banners",
			map[string]any{"operation": startsTest, "path": in, "body": `{"displayName": "Bids", "treatmentTrafficPercentage": "10"}`},
			map[string]any{"displayName": "Bids"}},
		"an experiment without a change": {"change", "POST " + at + "/mediationGroups/77/mediationAbExperiments:stop", "end the experiment and keep the lines as they are in the mediation group Banners",
			map[string]any{"operation": stopsTest, "path": in, "body": `{"variantChoice": "VARIANT_CHOICE_A"}`},
			map[string]any{"variantChoice": "VARIANT_CHOICE_A"}},
	} {
		g.Forget()
		plan, err := e.Plan("ada", c.tool, c.args)
		if err != nil || plan.Class != module.ClassOperate || plan.To != c.says || plan.Account.ID != ours {
			t.Errorf("%s: the plan is %+v, %v", name, plan, err)
			continue
		}
		told, err := e.Allow("ada", c.tool, c.args)
		if err != nil || told[0].Outcome != moduletest.Made || !slices.Equal(g.Writes, []string{c.at}) {
			t.Errorf("%s: %+v, %v, with %v", name, told, err, g.Writes)
		}
		for path, want := range c.sent {
			if got := growth.Lookup(g.Bodies[c.at], path); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("%s: Google is sent %v as %s, want %v", name, got, path, want)
			}
		}
	}
}

// WHAT NOBODY CAN TAKE BACK IS AN ADMINISTRATOR'S TO ALLOW, however the call spells it.
func TestWhatAnAdministratorAllows(t *testing.T) {
	in := []any{"accountsId=" + ours, "mediationGroupsId=77"}
	calls := map[string]struct {
		field, before, after string
		args                 map[string]any
	}{
		"an app in its store": {"linkedAppInfo.appStoreId", "", "com.example.shop",
			map[string]any{"operation": createsApp, "path": in[:1], "body": `{"platform": "ANDROID", "linked_app_info": {"app_store_id": "com.example.shop"}}`}},
		"a line's state": {`mediationGroupLines["12"].state`, "ENABLED", "REMOVED",
			map[string]any{"operation": changesGroup, "path": in, "query": []any{`updateMask=mediation_group_lines["12"].state`}, "body": `{"mediation_group_lines": {"12": {"state": "REMOVED"}}}`}},
		"a whole line": {`mediationGroupLines["12"].state`, "ENABLED", "REMOVED",
			map[string]any{"operation": changesGroup, "path": in, "query": []any{`updateMask=mediationGroupLines["12"]`}, "body": `{"mediationGroupLines": {"12": {"id": "12", "state": "REMOVED"}}}`}},
		"a treatment": {"variantChoice", "", "VARIANT_CHOICE_B",
			map[string]any{"operation": stopsTest, "path": in, "body": `{"variant_choice": "VARIANT_CHOICE_B"}`}},
		"a field of tomorrow": {"soldTo", "", "x",
			map[string]any{"operation": createsApp, "path": in[:1], "body": `{"platform": "IOS", "soldTo": "x"}`}},
	}
	e, _ := working(t, "administer")
	for name, c := range calls {
		plan, err := e.Plan("ada", "administer", c.args)
		if err != nil || plan.Class != module.ClassAdmin || !plan.Final || len(plan.Notes) == 0 {
			t.Errorf("%s: the plan is %+v, %v", name, plan, err)
			continue
		}
		i := slices.IndexFunc(plan.Changes[0].Fields, func(f module.PlanField) bool { return f.Label == c.field })
		if i < 0 || plan.Changes[0].Fields[i].Before != c.before || plan.Changes[0].Fields[i].After != c.after {
			t.Errorf("%s: an administrator reads %+v", name, plan.Changes[0].Fields)
		}
		_, err = e.Plan("ada", "change", c.args)
		growthtest.Refused(t, err, "administer")
	}
}

func TestAMediationGroupsMask(t *testing.T) {
	e, _ := working(t, "administer")
	for name, c := range map[string]struct{ mask, body, says string }{
		"none":               {"", `{"state": "DISABLED"}`, ""},
		"everything":         {"*", `{"state": "DISABLED"}`, "none that Google documents"},
		"the group's state":  {"state", `{"state": "DISABLED"}`, "none that Google documents"},
		"every line":         {"mediation_group_lines", `{"mediationGroupLines": {}}`, "none that Google documents"},
		"a line without ID":  {`mediation_group_lines[""].state`, `{}`, "none that Google documents"},
		"a deeper path":      {`mediation_group_lines["12"].state.x`, `{}`, "none that Google documents"},
		"a dot at the end":   {`mediation_group_lines["12"].`, `{}`, "none that Google documents"},
		"nothing to put":     {`mediation_group_lines["12"].cpm_micros`, `{}`, "has to say what it will be"},
		"a line left out":    {`mediation_group_lines["12"]`, `{}`, "has to say what it will be"},
		"a line of no state": {`mediation_group_lines["12"]`, `{"mediationGroupLines": {"12": {"displayName": "x"}}}`, "has its state there too"},
		"a line of words":    {`mediation_group_lines["12"]`, `{"mediationGroupLines": {"12": "REMOVED"}}`, "has its state there too"},
		"another line":       {`mediation_group_lines["12"].state`, `{"mediationGroupLines": {"12": {"id": "13", "state": "REMOVED"}}}`, "says that its id is 13"},
		"Google's own":       {`mediation_group_lines["12"]`, `{"mediationGroupLines": {"12": {"state": "ENABLED", "experimentVariant": "VARIANT_A"}}}`, "only Google does"},
		"another group":      {`mediation_group_lines["12"].state`, `{"mediationGroupId": "78", "mediationGroupLines": {"12": {"state": "DISABLED"}}}`, "its body names 78"},
		"as it is":           {`mediation_group_lines["12"].state`, `{"mediationGroupLines": {"12": {"state": "ENABLED"}}}`, "It is so already"},
	} {
		args := map[string]any{"operation": changesGroup, "path": []any{"accountsId=" + ours, "mediationGroupsId=77"}, "body": c.body}
		if c.mask != "" {
			args["query"] = []any{"updateMask=" + c.mask}
		}
		for _, tool := range []string{"change", "administer"} {
			if _, err := e.Plan("ada", tool, args); err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%s: %s says %v, want %q", name, tool, err, c.says)
			}
		}
	}
	// A line named whole loses what the body leaves out, and an administrator would read that.
	plan, err := e.Plan("ada", "change", map[string]any{"operation": changesGroup, "path": []any{"accountsId=" + ours, "mediationGroupsId=77"},
		"query": []any{`updateMask=mediation_group_lines["12"]`}, "body": `{"mediationGroupLines": {"12": {"state": "ENABLED", "cpmMode": "MANUAL", "cpmMicros": "1500000", "adSourceId": "9"}}}`})
	if err != nil || len(plan.Changes[0].Fields) != 1 || plan.Changes[0].Fields[0].Label != `mediationGroupLines["12"].displayName` || plan.Changes[0].Fields[0].Before != "Meta" {
		t.Errorf("the plan is %+v, %v", plan, err)
	}
}

func TestWhatATypedCallRefuses(t *testing.T) {
	e, _ := working(t, "operate")
	for name, c := range map[string]struct {
		tool, says string
		args       map[string]any
	}{
		"nothing":           {"change_line", "Say what is to change", map[string]any{}},
		"a cpm of nothing":  {"change_line", "cpm is an amount", map[string]any{"cpm": "0.00"}},
		"a cpm of 3 euros":  {"change_line", "cpm is an amount", map[string]any{"cpm": "3 EUR"}},
		"a cpm that floats": {"change_line", "cpm is an amount", map[string]any{"cpm": "1e3"}},
		"a cpm Google sets": {"change_line", "cpm is an amount", map[string]any{"cpm": "3", "mode": "live"}},
		"a new line":        {"change_line", "line is the number", map[string]any{"line": "-1", "state": "enabled"}},
		"a group not there": {"change_line", "has no mediation group 78", map[string]any{"group": "78", "state": "enabled"}},
		"a store on iOS":    {"create_app", "for an app on android", map[string]any{"platform": "ios", "stores": []any{"AMAZON_APP_STORE"}}},
		"an unknown store":  {"create_app", "is none", map[string]any{"platform": "android", "stores": []any{"SHOP"}}},
		"a banner's reward": {"create_ad_unit", "A reward is", map[string]any{"format": "BANNER", "reward_amount": 1, "reward_item": "coins"}},
		"half a coin":       {"create_ad_unit", "A reward is", map[string]any{"format": "REWARDED", "reward_amount": 0.5, "reward_item": "coins"}},
	} {
		args := map[string]map[string]any{
			"change_line":    {"account": ours, "group": "77", "line": "12"},
			"create_app":     {"account": ours, "name": "Shop"},
			"create_ad_unit": {"account": ours, "app": "ca-app-pub-1111111111111111~1", "name": "x"},
		}[c.tool]
		for k, v := range c.args {
			args[k] = v
		}
		_, err := e.Plan("ada", c.tool, args)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: it says %v, want %q", name, err, c.says)
		}
	}
	if of, is := micros("0.000001"); of != "1" || !is {
		t.Errorf("a millionth is %q", of)
	}
}

// An agent has no sign-in of its own to mend, so it is told what the company's lacks.
func TestWhatGoogleRefuses(t *testing.T) {
	e, g := working(t, "operate")
	list := "GET " + at + "/mediationGroups"
	for status, says := range map[string]string{
		"403 The caller does not have permission": "asks its account manager at Google",
		"401 Request had invalid credentials.":    "An administrator signs in again",
	} {
		g.Refuse[list] = status
		_, err := e.Tool("ada", "mediation_groups", map[string]any{"account": ours})
		growthtest.Refused(t, err, says)
	}
	g.Refuse["GET "+host+"/v1/accounts/"+ours+"/apps"] = "403 The caller does not have permission"
	_, err := e.Tool("ada", "apps", map[string]any{"account": ours})
	growthtest.Refused(t, err, "The person who signed in for the company needs there: Inventory management: View.")
}

// The definition names what the program may ask for without a plan, and Google's addresses are
// those of its own list of methods.
func TestEveryMethodThatReadsGoesOut(t *testing.T) {
	e, g := working(t, "read")
	n := 0
	for _, op := range operations() {
		if op.Class != growth.Read {
			continue
		}
		n++
		address, path := op.URL, []any{}
		for name, value := range map[string]string{"accountsId": ours, "adUnitsId": "5", "adSourcesId": "5"} {
			if strings.Contains(address, "{"+name+"}") {
				address, path = strings.ReplaceAll(address, "{"+name+"}", value), append(path, name+"="+value)
			}
		}
		args := map[string]any{"operation": op.ID, "path": path}
		if op.Method == http.MethodPost {
			args["body"] = `{"reportSpec": {}}`
		}
		g.Forget()
		if _, err := e.Tool("ada", "read", args); err != nil {
			t.Errorf("%s: %v", op.ID, err)
			continue
		}
		if asked, want := slices.Concat(g.Reads, g.Writes), op.Method+" "+strings.TrimPrefix(address, "https://"); !slices.Equal(asked, []string{want}) {
			t.Errorf("%s asks %v, want %s", op.ID, asked, want)
		}
	}
	if n != 11 {
		t.Errorf("%d methods read, want 11", n)
	}
}

func TestTheTableIsWhole(t *testing.T) {
	seen := map[string]bool{}
	for _, op := range operations() {
		if seen[op.ID] {
			t.Errorf("%s is there twice", op.ID)
		}
		seen[op.ID] = true
		if op.Class != growth.Read && says(&growth.Call{Op: op}) == op.ID {
			t.Errorf("%s has no words for an administrator", op.ID)
		}
		if slices.ContainsFunc(op.Fields, func(f growth.Field) bool { return f.Class == growth.Admin }) != (why[op.ID] != "") {
			t.Errorf("%s: why an administrator is asked says %q", op.ID, why[op.ID])
		}
	}
	for _, id := range slices.Concat(limited, slices.Collect(func(yield func(string) bool) {
		for id := range fields {
			if !yield(id) {
				return
			}
		}
	})) {
		if !seen[id] {
			t.Errorf("there is no method %s", id)
		}
	}
	e, _ := working(t, "read")
	text, err := e.Tool("ada", "operations", nil)
	if err != nil || strings.Count(text, "\n") != 19 || !strings.Contains(text, "asks its account manager") {
		t.Errorf("it lists %s, %v", text, err)
	}
}
