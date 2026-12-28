package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

type args = map[string]any

func calls(operation, id, body string) args {
	return args{"operation": operation, "id": id, "body": body}
}

// THE SAME OPERATION PAUSES A CAMPAIGN OR RAISES ITS BUDGET, so what a call changes decides
// who allows it, on the thing as it is.
func TestWhatAChangeCostsDecidesWhoAllowsIt(t *testing.T) {
	const operate, spend, public = module.ClassOperate, module.ClassSpend, module.ClassPublic
	for name, c := range map[string]struct {
		args  args
		class module.Class
		adds  int64 // in whole units
		to    string
	}{
		"a pause":                      {calls(campaignPut, "1", `{"status":"PAUSED"}`), operate, 0, "pause the campaign Summer (1) in Acme (100200300)"},
		"an enable":                    {calls(campaignPut, "2", `{"status":"ENABLED"}`), spend, 20, "enable the campaign Winter (2) in Acme (100200300)"},
		"a lower budget":               {calls(campaignPut, "1", `{"dailyBudget":{"value":{"amount":"49.99","currency":"EUR"}}}`), operate, 0, "change the campaign Summer (1) in Acme (100200300)"},
		"a higher budget":              {calls(campaignPut, "1", `{"dailyBudget":{"value":{"amount":"60","currency":"EUR"}}}`), spend, 10, "change the campaign Summer (1) in Acme (100200300)"},
		"a higher one that is paused":  {calls(campaignPut, "2", `{"dailyBudget":{"value":{"amount":"90"}}}`), spend, 0, "change the campaign Winter (2) in Acme (100200300)"},
		"a lower and an enable":        {calls(campaignPut, "2", `{"status":"ENABLED","dailyBudget":{"value":{"amount":"5"}}}`), spend, 5, "change the campaign Winter (2) in Acme (100200300)"},
		"a new name":                   {calls(campaignPut, "1", `{"name":"Autumn"}`), operate, 0, "change the campaign Summer (1) in Acme (100200300)"},
		"a field that nobody knows":    {calls(campaignPut, "1", `{"name":"Autumn","boost":true}`), spend, 0, "change the campaign Summer (1) in Acme (100200300)"},
		"a field beside the budget":    {calls(campaignPut, "1", `{"dailyBudget":{"pace":"FAST"}}`), spend, 0, "change the campaign Summer (1) in Acme (100200300)"},
		"a lower bid":                  {calls(keywordPut, "111", `{"bid":{"amount":"1.24"}}`), operate, 0, "change the keyword field notes 111 (111) in Acme (100200300)"},
		"a higher bid":                 {calls(keywordPut, "111", `{"bid":{"amount":"1.26"}}`), spend, 0, "change the keyword field notes 111 (111) in Acme (100200300)"},
		"a bid that is no amount":      {calls(keywordPut, "111", `{"bid":{"amount":"1e-3"}}`), spend, 0, "change the keyword field notes 111 (111) in Acme (100200300)"},
		"a lower target CPA":           {calls(adGroupPut, "11", `{"cpaCap":{"value":{"amount":"3"}}}`), operate, 0, "change the ad group Search (11) in Acme (100200300)"},
		"wider targeting":              {calls(adGroupPut, "11", `{"targeting":{"locationGroup":{"include":[]}}}`), spend, 0, "change the ad group Search (11) in Acme (100200300)"},
		"a campaign":                   {calls("campaignsPost", "", `{"name":"New","dailyBudget":{"value":{"amount":"15","currency":"EUR"}}}`), spend, 15, "add the new campaign New in Acme (100200300)"},
		"a campaign that is paused":    {calls("campaignsPost", "", `{"name":"New","status":"PAUSED","dailyBudget":{"value":{"amount":"15","currency":"EUR"}}}`), spend, 0, "add the new campaign New in Acme (100200300)"},
		"negative keywords":            {calls("negativeKeywordsPost", "", `{"campaignId":1,"text":"cheap","matchType":"BROAD"}`), operate, 0, "add the new negative keyword cheap in Acme (100200300)"},
		"a creative in an ad":          {calls("creativesIdPut", "cr-used", `{"name":"Better"}`), public, 0, "change the creative Seen (cr-used) in Acme (100200300)"},
		"a creative in none":           {calls("creativesIdPut", "cr-idle", `{"name":"Better"}`), operate, 0, "change the creative Unseen (cr-idle) in Acme (100200300)"},
		"a location group in use":      {calls("updateLocationGroup", "lg-used", `{"name":"Mitte"}`), spend, 0, "change the location group Berlin (lg-used) in Acme (100200300)"},
		"a location group that is not": {calls("updateLocationGroup", "lg-idle", `{"name":"Mitte"}`), operate, 0, "change the location group Paris (lg-idle) in Acme (100200300)"},
	} {
		plan, err := acmes(t, newAds(t), "operate").Plan("ada", "change", c.args)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if plan.Class != c.class || plan.To != c.to || plan.Final || plan.Account.ID != acme {
			t.Errorf("%s is of the class %q, to %q, in %q, final %t", name, plan.Class, plan.To, plan.Account.ID, plan.Final)
		}
		switch m := plan.Money; {
		case (m != nil) != (c.class == spend):
			t.Errorf("%s has the money %+v", name, m)
		case m != nil && (m.Adds != c.adds*million || m.Daily != 50*million || m.Currency != "EUR" || !m.Serves):
			t.Errorf("%s adds %d to %d %s, serving %t", name, m.Adds, m.Daily, m.Currency, m.Serves)
		}
	}
}

// A CALL FOR SEVERAL THINGS COMES TO WHAT ONE OF THEM DOES THAT ASKS FOR THE MOST. A negative
// keyword that is switched off lets ads match more, so it can cost more.
func TestAListIsJudgedThingByThing(t *testing.T) {
	const operate, spend = module.ClassOperate, module.ClassSpend
	item := func(data string) string { return `{"items":[` + data + `]}` }
	for name, c := range map[string]struct {
		kind, body string
		class      module.Class
		says       string
	}{
		"all are paused":                    {"keywords", item(`{"data":{"id":111,"status":"PAUSED"}},{"data":{"id":112,"status":"PAUSED"}}`), operate, ""},
		"a pause and a lower bid":           {"keywords", item(`{"correlationId":1,"data":{"id":111,"status":"PAUSED"}},{"data":{"id":112,"bid":{"amount":"1.99"}}}`), operate, ""},
		"a pause and a higher bid":          {"keywords", item(`{"data":{"id":111,"status":"PAUSED"}},{"data":{"id":112,"bid":{"amount":"2.01"}}}`), spend, ""},
		"a higher bid and a pause":          {"keywords", item(`{"data":{"id":112,"bid":{"amount":"2.01"}}},{"data":{"id":111,"status":"PAUSED"}}`), spend, ""},
		"negatives on":                      {"negative-keywords", item(`{"data":{"id":132,"status":"ENABLED"}}`), operate, ""},
		"negatives off":                     {"negative-keywords", item(`{"data":{"id":131,"status":"PAUSED"}}`), spend, ""},
		"one on and one off":                {"negative-keywords", item(`{"data":{"id":132,"status":"ENABLED"}},{"data":{"id":131,"status":"PAUSED"}}`), spend, ""},
		"another text of one":               {"negative-keywords", item(`{"data":{"id":131,"text":"cheap"}}`), spend, ""},
		"one without an ID":                 {"keywords", item(`{"data":{"id":111,"status":"PAUSED"}},{"data":{"status":"PAUSED"}}`), spend, ""},
		"one that is not written as others": {"keywords", item(`{"id":111,"status":"PAUSED"}`), spend, ""},
		"another's by another writing":      {"keywords", item(`{"id":119,"status":"PAUSED"}`), "", "in an ad account that the call is not made in"},
		"something beside a thing":          {"keywords", item(`{"id":112,"data":{"id":111,"status":"PAUSED"}}`), spend, ""},
		"something beside the list":         {"keywords", `{"allowPartialSuccess":true,"restart":true,"items":[{"data":{"id":111,"status":"PAUSED"}}]}`, spend, ""},
		"one that is not there":             {"keywords", item(`{"data":{"id":111,"status":"PAUSED"}},{"data":{"id":177,"status":"PAUSED"}}`), "", "There is no such thing."},
		"one that Apple does not show":      {"keywords", item(`{"data":{"id":111,"status":"PAUSED"}},{"data":{"id":113,"status":"PAUSED"}}`), "", "Apple Ads did not answer (500)."},
		"what is so already":                {"negative-keywords", item(`{"data":{"id":131,"status":"ENABLED"}}`), "", "It is so already"},
	} {
		s := newAds(t)
		s.put("negative-keywords", "132", acme, obj{"campaignId": 1, "text": "gratis", "matchType": "BROAD", "status": apple.Paused})
		s.refuse["GET /v1/keywords/113"] = "500 DOWN No."
		operation := map[string]string{"keywords": "keywordsBulkUpdatePost", "negative-keywords": "negativeKeywordsBulkUpdatePost"}[c.kind]
		plan, err := acmes(t, s, "operate").Plan("ada", "change", calls(operation, "", c.body))
		switch {
		case c.says != "":
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%s is refused as %v, and not with %q", name, err, c.says)
			}
		case err != nil:
			t.Errorf("%s: %v", name, err)
		case plan.Class != c.class:
			t.Errorf("%s is of the class %q, want %q", name, plan.Class, c.class)
		}
	}
}

// What a day comes to counts what is enabled and has not ended, and is never less than it is.
func TestADayIsAllThatCanSpend(t *testing.T) {
	enable := calls(campaignPut, "2", `{"status":"ENABLED"}`)
	const layout = "2006-01-02T15:04:05"
	hours := func(n int) string { return time.Now().UTC().Add(time.Duration(n)*time.Hour).Format(layout) + ".000" }
	for name, c := range map[string]struct {
		of    obj
		daily int64
		says  string
	}{
		"on hold":                     {obj{"systemStatus": "NOT_RUNNING"}, 80, ""},
		"ended long ago":              {obj{"endTime": hours(-30)}, 50, ""},
		"ended in the east alone":     {obj{"endTime": hours(-3)}, 80, ""},
		"an end that nobody can read": {obj{"endTime": "soon"}, 80, ""},
		"deleted":                     {obj{"deleted": true}, 50, ""},
		"no budget":                   {obj{"dailyBudget": nil}, 0, `of the campaign 3 is no amount`},
		"another currency":            {obj{"dailyBudget": obj{"value": obj{"amount": "30", "currency": "USD"}}}, 0, "in USD, and the ad account has EUR"},
	} {
		s := newAds(t)
		third := s.campaign("3", acme, "Third", apple.Enabled, "30")
		for k, v := range c.of {
			third[k] = v
		}
		plan, err := acmes(t, s, "operate").Plan("ada", "change", enable)
		switch {
		case c.says != "":
			refusal(t, err, c.says)
		case err != nil:
			t.Errorf("%s: %v", name, err)
		case plan.Money.Daily != c.daily*million || plan.Money.Adds != 20*million:
			t.Errorf("%s: a day is %d and %d more", name, plan.Money.Daily, plan.Money.Adds)
		}
	}
}

func TestTheCompanysLimitsHold(t *testing.T) {
	s := newAds(t)
	engine := acmes(t, s, "operate")
	raise := args{"campaign": "1", "daily_budget": "150.01"}
	if _, err := engine.Allow("ada", "set_budget", raise); err == nil || len(s.writes) != 0 {
		t.Errorf("a raise past the limit of one change is made: %q", s.writes)
	}
	raise["daily_budget"] = "150"
	told, err := engine.Allow("ada", "set_budget", raise)
	if err != nil || len(told) != 1 || told[0].Outcome != moduletest.Made || told[0].Answer["id"] != "1" {
		t.Fatalf("a raise within the limits is told as %+v: %v", told, err)
	}
	if want := `PUT /v1/campaigns/1 {"dailyBudget":{"value":{"amount":"150","currency":"EUR"}}}`; !slices.Equal(s.writes, []string{want}) {
		t.Errorf("Apple is sent %q", s.writes)
	}
}

// ONE PAUSE THAT APPLE DOES NOT TAKE KEEPS NO OTHER FROM BEING MADE.
func TestThePauseIsMadeAtOnceForEach(t *testing.T) {
	s := newAds(t)
	s.refuse["PUT /v1/keywords/111"] = "400 INVALID It can't be paused now."
	engine := acmes(t, s, "operate")
	delete(engine.Spend, acme) // the brake takes no limits
	call := args{"level": "keyword", "ids": []string{"111", "112"}}
	plan, err := engine.Plan("ada", "pause", call)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Class != module.ClassOperate || plan.To != "pause 2 keywords in Acme (100200300)" || !plan.Each || len(plan.Changes) != 2 {
		t.Errorf("the plan is %+v", plan)
	}
	told, err := engine.Allow("ada", "pause", call)
	if err != nil || len(told) != 2 || told[0].Outcome == moduletest.Made || !strings.Contains(told[0].Why, "It can't be paused now.") || told[1].Outcome != moduletest.Made {
		t.Errorf("it is told %+v: %v", told, err)
	}
	if told, err = engine.Allow("ada", "pause", args{"level": "keyword", "ids": []string{"112", "111"}}); err != nil || len(told) != 1 {
		t.Errorf("of two where one is paused, it pauses %+v: %v", told, err)
	}
	_, err = engine.Plan("ada", "pause", args{"level": "keyword", "ids": []string{"112"}})
	refusal(t, err, "It is so already")
	_, err = engine.Plan("ada", "pause", args{"level": "keyword", "ids": []string{"112", "112"}})
	refusal(t, err, "stands there twice")
	_, err = engine.Plan("ada", "pause", args{"level": "campaign", "ids": []string{"9"}})
	refusal(t, err, "in an ad account that the call is not made in")
}

func TestBidsAreAllowedTogether(t *testing.T) {
	s := newAds(t)
	engine := acmes(t, s, "operate")
	for bid, class := range map[string]module.Class{"1.99": module.ClassOperate, "2.01": module.ClassSpend} {
		plan, err := engine.Plan("ada", "set_bids", args{"level": "keyword", "bids": []string{"111: 1.20", "112:" + bid}})
		if err != nil || plan.Class != class || len(plan.Writes) != 2 || plan.Each {
			t.Errorf("with a bid of %s it is %+v: %v", bid, plan, err)
		}
	}
	plan, err := engine.Plan("ada", "set_bids", args{"level": "ad_group", "bids": []string{"11: 2.00"}})
	if err != nil {
		t.Fatal(err)
	}
	f := plan.Changes[0].Fields
	if len(f) != 1 || f[0].Label != "Default bid" || f[0].Before != "1.50 EUR" || f[0].After != "2.00 EUR" || plan.Changes[0].About != "ad group Search (11)" {
		t.Errorf("the administrator reads %+v", plan.Changes)
	}
	for _, bid := range []string{"111", "111: a lot", "111: -1", "111: 1.0000001"} {
		_, err = engine.Plan("ada", "set_bids", args{"level": "keyword", "bids": []string{bid}})
		refusal(t, err, "is no amount")
	}
}

func TestADeleteShowsWhatGoes(t *testing.T) {
	s := newAds(t)
	engine := acmes(t, s, "administer")
	remove := calls("campaignsIdDelete", "1", "")
	plan, err := engine.Plan("ada", "administer", remove)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Class != module.ClassAdmin || !plan.Final || plan.To != "delete the campaign Summer (1) in Acme (100200300)" || plan.Target != "campaigns/1" {
		t.Errorf("the plan is %+v", plan)
	}
	var all []string
	for _, f := range plan.Changes[0].Fields {
		all = append(all, f.Label+": "+f.Before+" > "+f.After)
	}
	if want := []string{"Name: Summer > ", "Status: ENABLED > ", "Daily budget: 50.00 EUR > "}; !slices.Equal(all, want) {
		t.Errorf("the administrator reads %q", all)
	}
	if _, err = engine.Plan("ada", "change", remove); err == nil {
		t.Error("a delete goes through the tool change")
	}
	several := calls("keywordsBulkDeletePost", "", `{"items":[{"data":{"id":111}},{"data":{"id":112}}]}`)
	if plan, err = engine.Plan("ada", "administer", several); err != nil || !plan.Final || plan.To != "delete 2 keywords in Acme (100200300)" || len(plan.Changes) != 2 {
		t.Errorf("a delete of several is %+v: %v", plan, err)
	}
	if told, err := engine.Allow("ada", "administer", remove); err != nil || told[0].Outcome != moduletest.Made || s.writes[0] != "DELETE /v1/campaigns/1" {
		t.Errorf("it is told %+v, and Apple %q: %v", told, s.writes, err)
	}
}

// An order names no ad account beside its request, and those that it is for are the agent's.
func TestABudgetOrderIsForTheAgentsAccountsAlone(t *testing.T) {
	s := newAds(t)
	engine := acmes(t, s, "administer")
	order := func(accounts string) args {
		return calls("sharedBudgetsPost", "", `{"name":"May","adAccountIds":[`+accounts+`],"value":{"amount":"500","currency":"EUR"}}`)
	}
	plan, err := engine.Plan("ada", "administer", order(acme))
	if err != nil || plan.Class != module.ClassAdmin || plan.To != "add the new budget order May for the whole organization" || plan.Account.ID != "" {
		t.Errorf("an order is %+v: %v", plan, err)
	}
	_, err = engine.Plan("ada", "administer", order(acme+","+other))
	refusal(t, err, "At adAccountIds stands the ad account "+other)
	_, err = engine.Plan("ada", "administer", order(`{"id":`+acme+`}`))
	refusal(t, err, "At adAccountIds stands the ad account")
	_, err = engine.Plan("ada", "administer", calls("sharedBudgetsIdPut", "39", `{"name":"Mine"}`))
	refusal(t, err, "in an ad account that the call is not made in")
	named := order(acme)
	named["account"] = acme
	_, err = engine.Plan("ada", "administer", named)
	refusal(t, err, "takes no account")
}

// WHAT A CALL NAMES IS LOOKED AT BEFORE, wherever it stands: Apple does not say that it holds a
// request to the ad account named beside it.
func TestACallStaysInItsAdAccount(t *testing.T) {
	s := newAds(t)
	engine := acmes(t, s, "operate")
	const elsewhere = "in an ad account that the call is not made in"
	for name, c := range map[string]struct {
		args args
		says string
	}{
		"another's campaign":          {calls(campaignPut, "9", `{"name":"Mine"}`), "What stands at id, 9 is " + elsewhere},
		"one that nobody has":         {calls(campaignPut, "77", `{"name":"Mine"}`), "Apple says: There is no such thing."},
		"another's in the body":       {calls("adgroupsPost", "", `{"campaignId":9,"name":"New"}`), "What stands at campaignId is " + elsewhere},
		"by another case":             {calls("adgroupsPost", "", `{"CampaignID":9,"name":"New"}`), "What stands at CampaignID is " + elsewhere},
		"deep in the body":            {calls("adsPost", "", `{"adGroupId":11,"parts":[{"creative":{"keywordIds":[111,119]}}]}`), "What stands at parts[0].creative.keywordIds is " + elsewhere},
		"another in a list of things": {calls("keywordsBulkUpdatePost", "", `{"items":[{"data":{"id":111,"status":"PAUSED"}},{"data":{"id":119,"status":"PAUSED"}}]}`), "What stands at items[1].data.id is " + elsewhere},
		"the ad account in the body":  {calls("campaignsPost", "", `{"adAccountId":100200301,"name":"New"}`), "At adAccountId stands the ad account 100200301"},
		"an account of others":        {args{"operation": campaignPut, "id": "9", "body": `{"name":"x"}`, "account": other}, "is not one of yours"},
		"an ID that is a step":        {calls("adgroupsPost", "", `{"campaignId":"..","name":"New"}`), "At campaignId stands no ID"},
		"an object for an ID":         {calls("adgroupsPost", "", `{"campaignId":{"id":9},"name":"New"}`), "At campaignId stands no ID"},
		"a step in the path":          {calls(campaignPut, "..", `{"name":"x"}`), "takes in id what stands in its path"},
		"a path":                      {calls(campaignPut, "../ads/1", `{"name":"x"}`), "takes in id what stands in its path"},
		"a body that is no JSON":      {calls(campaignPut, "1", `name=x`), "one JSON object or list"},
		"two bodies":                  {calls(campaignPut, "1", `{"name":"x"} {"name":"y"}`), "one JSON object or list"},
		"no such operation":           {calls("campaignsExplode", "", ""), "There is no operation"},
		"a read":                      {calls("campaignsIdGet", "1", ""), "changes nothing. Make it with the tool read."},
		"an image":                    {calls(upload, "", ""), "the tool upload_image"},
		"nothing in a list":           {calls("keywordsBulkCreatePost", "", `{"items":[]}`), "takes 1 to 200 things at once"},
	} {
		_, err := engine.Plan("ada", "change", c.args)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s is refused as %v, and not with %q", name, err, c.says)
		}
	}
	if len(s.writes) != 0 {
		t.Errorf("Apple is sent %q", s.writes)
	}
}

// Somebody else works in the ad account too: what is no longer as it was allowed is not made.
func TestWhatMovedIsPlannedAnew(t *testing.T) {
	s := newAds(t)
	engine := acmes(t, s, "operate")
	first := calls(campaignPut, "1", `{"name":"Autumn"}`)
	was, err := engine.Plan("ada", "change", first)
	if err != nil {
		t.Fatal(err)
	}
	s.things["/v1/campaigns/1"]["systemStatus"] = "PENDING"
	same, err := engine.Plan("ada", "change", first)
	if err != nil || same.Judged != was.Judged {
		t.Errorf("what Apple alone moves makes it another call: %v", err)
	}
	s.things["/v1/campaigns/1"]["modificationTime"] = "2026-05-02T10:00:00.000"
	if then, err := engine.Plan("ada", "change", first); err != nil || then.Judged == was.Judged {
		t.Errorf("a campaign that somebody changed is judged as before: %v", err)
	}
	several := calls("keywordsBulkUpdatePost", "", `{"items":[{"data":{"id":111,"status":"PAUSED"}}]}`)
	if was, err = engine.Plan("ada", "change", several); err != nil {
		t.Fatal(err)
	}
	s.things["/v1/keywords/111"]["modificationTime"] = "2026-05-02T10:00:00.000"
	if then, err := engine.Plan("ada", "change", several); err != nil || then.Judged == was.Judged {
		t.Errorf("a keyword in a list that somebody changed is judged as before: %v", err)
	}
}

func TestARecommendationAddsWhatAppleProposes(t *testing.T) {
	s := newAds(t)
	s.files["/v1/recommendations/daily-budgets/query"] = []any{
		obj{"id": "rec-1", "adAccountId": 100200300, "suggestedDailyBudgetAmount": obj{"amount": "80", "currency": "EUR"}, "dailyBudget": obj{"amount": "50", "currency": "EUR"}}}
	engine := acmes(t, s, "operate")
	apply := func(id, more string) args {
		return calls("applyDailyBudgetRecommendations", "", `[{"id":"`+id+`","promotedObjectId":"1","promotedObjectType":"APP_STORE_APP"`+more+`}]`)
	}
	for more, adds := range map[string]int64{"": 30, `,"appliedDailyBudget":{"amount":"65","currency":"EUR"}`: 15} {
		plan, err := engine.Plan("ada", "change", apply("rec-1", more))
		if err != nil || plan.Class != module.ClassSpend || plan.Money.Adds != adds*million || plan.To != "apply 1 daily budget recommendation in Acme (100200300)" {
			t.Errorf("with %q it is %+v: %v", more, plan, err)
		}
	}
	_, err := engine.Plan("ada", "change", apply("rec-2", ""))
	refusal(t, err, "nobody can tell what it adds")
}

// Apple takes some of a list and not the others, and an agent is told of each.
func TestAListIsToldOneByOne(t *testing.T) {
	s := newAds(t)
	told, err := acmes(t, s, "operate").Allow("ada", "change", calls("negativeKeywordsBulkCreatePost", "",
		`{"items":[{"data":{"campaignId":1,"text":"cheap","matchType":"BROAD"}},{"data":{"campaignId":1,"text":"free","matchType":"BROAD"}}]}`))
	if err != nil || len(told) != 1 {
		t.Fatalf("it is told %+v: %v", told, err)
	}
	if of := told[0].Answer; of["ids"] != "501" || of["taken"] != `["true","false"]` || of["why_not"] != "It is there already." {
		t.Errorf("the agent is told %q", of)
	}
}

// AN ADMINISTRATOR READS ALL THAT A LONG CALL CHANGES, or is told how much more there is.
func TestALongCallIsShownWhole(t *testing.T) {
	s := newAds(t)
	engine := acmes(t, s, "operate")
	list := func(n int) args {
		all := make([]string, n)
		for i := range all {
			all[i] = fmt.Sprintf(`{"data":{"campaignId":1,"adGroupId":11,"text":"word %d","matchType":"EXACT","bid":{"amount":"1"}}}`, i)
		}
		return calls("keywordsBulkCreatePost", "", `{"items":[`+strings.Join(all, ",")+`]}`)
	}
	for n, want := range map[int]struct{ changes, notes int }{3: {3, 0}, 12: {2, 0}, 100: {10, 1}} {
		plan, err := engine.Plan("ada", "change", list(n))
		if err != nil {
			t.Fatalf("%d: %v", n, err)
		}
		if len(plan.Changes) != want.changes || len(plan.Notes) != want.notes {
			t.Errorf("%d keywords are %d parts with the notes %q", n, len(plan.Changes), plan.Notes)
		}
	}
}

func TestAnImageGoesAsTheFileThatItIs(t *testing.T) {
	s := newAds(t)
	engine := acmes(t, s, "operate")
	give := args{"brand": "brand-1", "image": moduletest.File{Name: "front.png", Type: "image/png", Bytes: []byte("pixels")}}
	told, err := engine.Allow("ada", "upload_image", give)
	if err != nil || len(told) != 1 || told[0].Answer["id"] != "as-1" || len(s.forms) != 1 {
		t.Fatalf("it is told %+v: %v", told, err)
	}
	form := s.forms[0]
	file, head, err := form.FormFile("file")
	if err != nil {
		t.Fatal(err)
	}
	content, _ := io.ReadAll(file)
	if string(content) != "pixels" || head.Filename != "front.png" || form.FormValue("promotedObjectId") != "brand-1" || form.FormValue("promotedObjectType") != "BUSINESS_BRAND" ||
		form.Header.Get("X-AP-Context") != "adAccountId="+acme {
		t.Errorf("Apple has %q as %q, for %q", content, head.Filename, form.Form)
	}
	give["image"] = moduletest.File{Name: "front.pdf", Type: "application/pdf", Bytes: []byte("%PDF")}
	_, err = engine.Plan("ada", "upload_image", give)
	refusal(t, err, "front.pdf is no image")
}

func TestARoleThatMayNotIsNamed(t *testing.T) {
	s := newAds(t)
	s.roles[acme] = []string{apple.RoleAccountReadOnly}
	_, err := acmes(t, s, "operate").Plan("ada", "pause", args{"level": "campaign", "ids": []string{"1"}})
	refusal(t, err, "has the role "+apple.RoleAccountReadOnly+" there, and campaignsIdPut takes ")
	delete(s.roles, acme)
	_, err = acmes(t, s, "operate").Plan("ada", "pause", args{"level": "campaign", "ids": []string{"1"}})
	refusal(t, err, "has no access to the ad account "+acme)
}
