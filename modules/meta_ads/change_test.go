package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

type args = map[string]any

func calls(operation, id, body string) args {
	return args{"operation": operation, "id": id, "body": body}
}

// THE SAME OPERATION PAUSES A CAMPAIGN OR RAISES ITS BUDGET, so what a call changes decides who
// allows it, on the thing as it is.
func TestWhatAChangeCostsDecidesWhoAllowsIt(t *testing.T) {
	const operate, spend, public = module.ClassOperate, module.ClassSpend, module.ClassPublic
	const acct = "Acme (act_100200300)"
	for name, c := range map[string]struct {
		args  args
		class module.Class
		adds  int64 // in cents
		to    string
	}{
		"a pause":                         {calls(campaignUpdate, "1", `{"status":"PAUSED"}`), operate, 0, "pause the campaign Summer (1)"},
		"an enable":                       {calls(campaignUpdate, "2", `{"status":"ACTIVE"}`), spend, 2000, "enable the campaign Winter (2)"},
		"a status that nobody knows":      {calls(campaignUpdate, "2", `{"status":"active"}`), spend, 2000, "change the campaign Winter (2)"},
		"a lower budget":                  {calls(campaignUpdate, "1", `{"daily_budget":4999}`), operate, 0, "change the campaign Summer (1)"},
		"a higher budget":                 {calls(campaignUpdate, "1", `{"daily_budget":"6000"}`), spend, 1000, "change the campaign Summer (1)"},
		"a budget that is no number":      {calls(campaignUpdate, "2", `{"daily_budget":"1e3","status":"PAUSED"}`), "", 0, "no amount"},
		"a higher one that is paused":     {calls(campaignUpdate, "2", `{"daily_budget":9000}`), spend, 0, "change the campaign Winter (2)"},
		"a lower and an enable":           {calls(campaignUpdate, "2", `{"status":"ACTIVE","daily_budget":500}`), spend, 500, "change the campaign Winter (2)"},
		"a new name":                      {calls(campaignUpdate, "1", `{"name":"Autumn"}`), operate, 0, "change the campaign Summer (1)"},
		"a field that nobody knows":       {calls(campaignUpdate, "1", `{"name":"Autumn","boost":true}`), spend, 0, "change the campaign Summer (1)"},
		"what it is already and a name":   {calls(campaignUpdate, "1", `{"name":"Autumn","status":"ACTIVE"}`), operate, 0, "change the campaign Summer (1)"},
		"an ad set below a campaign":      {calls(adSetUpdate, "32", `{"status":"ACTIVE"}`), spend, 3000, "enable the ad set Paris (32)"},
		"a limit that is taken away":      {calls(adSetUpdate, "32", `{"daily_spend_cap":0}`), spend, 0, "change the ad set Paris (32)"},
		"a limit that is lower":           {calls(adSetUpdate, "32", `{"daily_spend_cap":3999}`), operate, 0, "change the ad set Paris (32)"},
		"a lower bid":                     {calls(adSetUpdate, "31", `{"bid_amount":149}`), operate, 0, "change the ad set Berlin (31)"},
		"a higher bid":                    {calls(adSetUpdate, "31", `{"bid_amount":151}`), spend, 0, "change the ad set Berlin (31)"},
		"a bid where there was none":      {calls(adSetUpdate, "32", `{"bid_amount":1}`), spend, 0, "change the ad set Paris (32)"},
		"no end any more":                 {calls(adSetUpdate, "32", `{"end_time":"0"}`), spend, 0, "change the ad set Paris (32)"},
		"an earlier end":                  {calls(adSetUpdate, "32", `{"end_time":"2098-01-01T00:00:00+0000"}`), operate, 0, "change the ad set Paris (32)"},
		"a later end":                     {calls(adSetUpdate, "32", `{"end_time":"2099-01-01T01:00:00Z"}`), spend, 0, "change the ad set Paris (32)"},
		"the same end in another zone":    {calls(adSetUpdate, "32", `{"end_time":"2099-01-01T01:00:00+01:00"}`), "", 0, "It is so already"},
		"another creative":                {calls(adUpdate, "311", `{"creative":{"creative_id":"51"}}`), public, 0, "change the ad Bear (311)"},
		"another creative of a paused ad": {calls(adUpdate, "312", `{"creative":{"creative_id":"51"}}`), operate, 0, "change the ad Wall (312)"},
		"a campaign":                      {calls(campaignCreate, "", `{"name":"New","daily_budget":1500}`), spend, 1500, "create a campaign: New"},
		"a campaign that is paused":       {calls(campaignCreate, "", `{"name":"New","daily_budget":1500,"status":"PAUSED"}`), operate, 0, "create a campaign: New"},
		"a copy":                          {calls(campaignCopy, "1", `{}`), spend, 0, "copy a campaign: Summer (1)"},
		"a copy as the source is":         {calls(campaignCopy, "3", `{"status_option":"INHERITED_FROM_SOURCE","deep_copy":true}`), spend, 1000, "copy a campaign: Sets (3)"},
		"a copy that is paused":           {calls(campaignCopy, "1", `{"status_option":"PAUSED"}`), operate, 0, "copy a campaign: Summer (1)"},
		"an ad set into another campaign": {calls(adSetCopy, "32", `{"status_option":"ACTIVE","campaign_id":"3"}`), spend, 3000, "copy an ad set: Paris (32)"},
		"a raise for some days":           {calls(campaignSchedule, "1", `{"budget_value":2500,"budget_value_type":"ABSOLUTE"}`), spend, 2500, "schedule a budget increase for a high-demand period: Summer (1)"},
		"an audience that an ad uses":     {calls("custom_audience.update", "61", `{"rule":{"inclusions":{"operator":"or"}}}`), spend, 0, "update an audience: Buyers (61)"},
		"an audience that none does":      {calls("custom_audience.update", "62", `{"rule":{"inclusions":{"operator":"or"}}}`), operate, 0, "update an audience: Nobody (62)"},
		"a rule that pauses":              {calls("ad_rule.update", "71", `{"evaluation_spec":{"evaluation_type":"SCHEDULE"}}`), operate, 0, "update an automated rule: Stop (71)"},
		"a rule that raises":              {calls("ad_rule.update", "71", `{"execution_spec":{"execution_type":"CHANGE_BUDGET"}}`), spend, 0, "update an automated rule: Stop (71)"},
		"what Meta only checks":           {calls(campaignUpdate, "1", `{"daily_budget":900000,"execution_options":["validate_only"]}`), operate, 0, "try, and not make: change the campaign Summer (1)"},
		"what looks as if it only checks": {calls(campaignUpdate, "1", `{"daily_budget":6000,"execution_options":"validate_only"}`), spend, 1000, "change the campaign Summer (1)"},
	} {
		t.Run(name, func(t *testing.T) {
			plan, err := acmes(t, newGraph(t), "operate").Plan("ada", "change", c.args)
			if c.class == "" {
				refusal(t, err, c.to)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if want := c.to + " in " + acct; plan.Class != c.class || plan.To != want || plan.Final || plan.Account.ID != acme {
				t.Errorf("it is of the class %q, to %q, in %q, final %t", plan.Class, plan.To, plan.Account.ID, plan.Final)
			}
			switch m := plan.Money; {
			case (m != nil) != (c.class == spend):
				t.Errorf("it has the money %+v", m)
			case m != nil && (m.Adds != c.adds*million/100 || m.Daily != 60*million || m.Currency != "EUR" || !m.Serves):
				t.Errorf("it adds %d to %d %s, serving %t", m.Adds, m.Daily, m.Currency, m.Serves)
			}
		})
	}
}

// AN ARCHIVE AND A DELETE CAN'T BE UNDONE, whichever operation makes them, so they are the
// administrator's level's alone.
func TestWhatNobodyCanUndo(t *testing.T) {
	for name, c := range map[string]args{
		"a delete":           calls("campaign.delete", "1", ""),
		"an archive":         calls(campaignUpdate, "1", `{"status":"ARCHIVED"}`),
		"a status of delete": calls(adUpdate, "311", `{"status":"DELETED"}`),
		"an unknown field":   calls(adSetUpdate, "31", `{"boost":true}`),
	} {
		s := newGraph(t)
		_, err := acmes(t, s, "operate").Plan("ada", "change", c)
		refusal(t, err, "takes the level Administer")
		_, err = acmes(t, s, "administer").Plan("ada", "change", c)
		refusal(t, err, "takes the tool administer")
		plan, err := acmes(t, s, "administer").Plan("ada", "administer", c)
		if err != nil || plan.Class != module.ClassAdmin || plan.Final != (name != "an unknown field") {
			t.Errorf("%s is of the class %q, final %t: %v", name, plan.Class, plan.Final, err)
		}
	}
}

// What an administrator allowed is made for as long as it is the same: a budget that somebody else
// changed is not, and what was spent since is no change.
func TestWhatWasAllowedIsHeldToWhatItWas(t *testing.T) {
	s := newGraph(t)
	judged := func() any {
		plan, err := acmes(t, s, "operate").Plan("ada", "set_budget", args{"level": "campaign", "id": "1", "amount": "60"})
		if err != nil {
			t.Fatal(err)
		}
		return plan.Judged
	}
	first := judged()
	s.things["1"]["budget_remaining"] = "12"
	if judged() != first {
		t.Error("a budget that is spent changes what was allowed")
	}
	for field, v := range map[string]any{"daily_budget": "5500", "status": paused, "name": "Autumn"} {
		was := s.things["1"][field]
		s.things["1"][field] = v
		if judged() == first {
			t.Errorf("another %s is what was allowed", field)
		}
		s.things["1"][field] = was
	}
}

// Meta says the ID of a copy by the kind of thing, and an agent goes on with it.
func TestACopyIsToldByItsID(t *testing.T) {
	told, err := acmes(t, newGraph(t), "operate").Allow("ada", "change", calls(campaignCopy, "1", `{"status_option":"PAUSED"}`))
	if err != nil || outcomes(told) != "made" || told[0].Answer["campaign"] != "9001" {
		t.Errorf("it is %+v: %v", told, err)
	}
}

// NOTHING IS MADE THAT NOBODY CAN COUNT: a budget inside of something else would pass every limit.
func TestABudgetThatNobodyCanCountIsNotMade(t *testing.T) {
	for _, c := range []args{
		calls(adUpdate, "311", `{"adset_spec":{"daily_budget":999999}}`),
		calls(adCreate, "", `{"name":"x","status":"PAUSED","adset_spec":"{\"campaign_spec\":{\"daily_budget\":999999}}"}`),
		calls("ad_account.asyncadrequestsets.create", "", `{"ad_specs":[{"status":"PAUSED","adset_spec":{"daily_budget":1}}]}`),
		calls(campaignUpdate, "3", `{"adset_budgets":[{"adset_id":"31","daily_budget":999999}]}`),
		calls(adSetUpdate, "31", `{"budget_schedule_specs":[{"budget_value":999999}]}`),
		calls(campaignSchedule, "1", `{"budget_value":900,"budget_value_type":"MULTIPLIER"}`),
	} {
		s := newGraph(t)
		_, err := acmes(t, s, "administer").Plan("ada", "change", c)
		refusal(t, err, "Nobody could tell what")
		if len(s.writes) > 0 {
			t.Errorf("%v is made", c)
		}
	}
}

// No name that would change what a request is, or whose it is, is sent, wherever it stands.
func TestWhatNoRequestHas(t *testing.T) {
	s := newGraph(t)
	engine := acmes(t, s, "administer")
	for _, name := range append(slices.Clone(unsent), "METHOD", "Batch", "Access_Token") {
		for tool, a := range map[string]args{
			"change":     calls(campaignUpdate, "1", `{"name":"x","`+name+`":"delete"}`),
			"administer": calls("campaign.delete", "1", `{"`+name+`":"x"}`),
			"read":       {"operation": "campaign.get", "id": "1", "query": []string{name + "=delete"}},
		} {
			var err error
			if tool == "read" {
				_, err = engine.Tool("ada", tool, a)
			} else {
				_, err = engine.Plan("ada", tool, a)
			}
			refusal(t, err, "No call takes the parameter")
		}
	}
	for _, body := range []string{
		`{"creative":{"access_token":"x"}}`, `{"creative":"{\"a\":[{\"appsecret_proof\":\"x\"}]}"}`, `{"batch[0][method]":"delete"}`, `{"na me":"x"}`,
	} {
		if _, err := engine.Plan("ada", "change", calls(adUpdate, "311", body)); err == nil {
			t.Errorf("%s is sent", body)
		}
	}
	if len(s.calls) != 0 {
		t.Errorf("Meta was asked %q", s.calls)
	}
}

func bodies(t *testing.T, plan module.PlanAnswer) (all []url.Values) {
	t.Helper()
	for _, w := range plan.Writes {
		from, err := io.ReadAll(w.Request.Body)
		if err != nil {
			t.Fatal(err)
		}
		form, err := url.ParseQuery(string(from))
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, form)
	}
	return all
}

func outcomes(told []moduletest.Told) string {
	var all []string
	for _, one := range told {
		all = append(all, string(one.Outcome))
	}
	return strings.Join(all, ", ")
}

// An app campaign is three kinds of things, each in the one before it, and none of them shows.
func TestAnAppCampaignIsMadePausedAndInOneCall(t *testing.T) {
	s := newGraph(t)
	s.put("", "4400", "", obj{"name": "The app"})
	s.edges[acme+"/advertisable_applications"] = []obj{s.things["4400"]}
	engine := acmes(t, s, "operate")
	a := args{"name": "Installs", "app": "4400", "store_url": "https://apps.apple.com/app/id1", "daily_budget": "25.50", "countries": []string{"DE", "AT"}, "creatives": []string{"51"}}
	plan, err := engine.Plan("ada", "create_app_campaign", a)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Class != module.ClassOperate || plan.Money != nil || plan.Staged || plan.To != "create a paused app campaign with its ads: Installs in Acme (act_100200300)" ||
		!slices.ContainsFunc(plan.Notes, func(n string) bool { return strings.Contains(n, "stays there, paused") }) {
		t.Errorf("it is %q to %q, with the notes %q", plan.Class, plan.To, plan.Notes)
	}
	is := bodies(t, plan)
	if len(is) != 3 || is[0].Get("daily_budget") != "2550" || is[0].Get("status") != paused || is[1].Get("status") != paused || is[2].Get("status") != paused ||
		is[1].Get("campaign_id") != "{campaign.id}" || is[2].Get("adset_id") != "{ad_set.id}" || is[0].Get("special_ad_categories") != "[]" {
		t.Errorf("the requests are %v", is)
	}
	told, err := engine.Allow("ada", "create_app_campaign", a)
	if err != nil || outcomes(told) != "made, made, made" {
		t.Fatalf("it is %s: %v", outcomes(told), err)
	}
	if s.forms[1].Get("campaign_id") != "9001" || s.forms[2].Get("adset_id") != "9002" {
		t.Errorf("sent are %v", s.forms)
	}
	// What was made before a refusal is there, and the agent reads which.
	s = newGraph(t)
	s.edges[acme+"/advertisable_applications"] = []obj{s.put("", "4400", "", obj{})}
	s.refuse["POST "+acme+"/adsets"] = "400 100 0 Invalid parameter"
	if told, err = acmes(t, s, "operate").Allow("ada", "create_app_campaign", a); err != nil || outcomes(told) != "made, refused, not_sent" {
		t.Errorf("it is %s: %v", outcomes(told), err)
	}
}

// An administrator reads all that customers will.
func TestANewAdIsReadWhole(t *testing.T) {
	s := newGraph(t)
	engine := acmes(t, s, "operate")
	a := args{"ad_set": "31", "name": "Launch", "image_hash": "abc", "page": "801", "message": "Write anywhere.\nEven here.", "headline": "Notes", "link": "https://example.com/?a=1&b=2"}
	plan, err := engine.Plan("ada", "create_ad", a)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Class != module.ClassSpend || plan.Money == nil || plan.Money.Adds != 0 || plan.To != "create an ad and its creative: Launch in Acme (act_100200300)" || len(plan.Writes) != 2 {
		t.Errorf("it is %q to %q with %+v", plan.Class, plan.To, plan.Money)
	}
	if text := plan.Changes[0].Text; text != "Link: https://example.com/?a=1&b=2\nText: Write anywhere.\nEven here.\nHeadline: Notes" {
		t.Errorf("the text is %q", text)
	}
	if is := bodies(t, plan); is[1].Get("creative") != `{"creative_id":"{creative.id}"}` || is[1].Get("status") != active {
		t.Errorf("the ad is %v", is[1])
	}
	if from, _ := json.Marshal(plan.Changes); !strings.Contains(string(from), "{creative.id}") {
		t.Errorf("the changes are %s", from)
	}
	if told, err := engine.Allow("ada", "create_ad", a); err != nil || outcomes(told) != "made, made" || s.forms[1].Get("creative") != `{"creative_id":"9001"}` {
		t.Errorf("it is %s, with %v: %v", outcomes(told), s.forms, err)
	}
	a["paused"] = true
	if plan, err = engine.Plan("ada", "create_ad", a); err != nil || plan.Class != module.ClassOperate {
		t.Errorf("a paused one is %q: %v", plan.Class, err)
	}
	a["page"] = "802"
	_, err = engine.Plan("ada", "create_ad", a)
	refusal(t, err, "is not among what the ad account act_100200300 can use")
	_, err = engine.Plan("ada", "create_ad", args{"ad_set": "91", "name": "x", "creative": "51"})
	refusal(t, err, "act_100200301 is not one of yours")
	_, err = engine.Plan("ada", "create_ad", args{"ad_set": "31", "name": "x", "creative": "51", "message": "y"})
	refusal(t, err, "not both")
	_, err = engine.Plan("ada", "create_ad", args{"ad_set": "31", "name": "x", "image_hash": "a", "page": "801", "message": "y", "link": "http://example.com"})
	refusal(t, err, "https address")
}

// One pause that Meta refuses keeps no other from being made.
func TestEachPauseStandsByItself(t *testing.T) {
	s := newGraph(t)
	s.refuse["POST 1"] = "400 100 0 Not now."
	engine := acmes(t, s, "operate")
	told, err := engine.Allow("ada", "pause", args{"level": "campaign", "ids": []string{"1", "3"}})
	if err != nil || outcomes(told) != "refused, made" {
		t.Errorf("it is %s: %v", outcomes(told), err)
	}
	plan, err := engine.Plan("ada", "enable", args{"level": "campaign", "ids": []string{"2"}})
	if err != nil || plan.Class != module.ClassSpend || plan.Money.Adds != 20*million {
		t.Errorf("enabling is %+v: %v", plan, err)
	}
	for says, ids := range map[string][]string{
		"act_100200301 is not one of yours": {"9"}, "stands there twice": {"1", "1"}, "It is so already": {"2"}, "no ID at Meta": {"1/copies"}, "names no ad account": {"801"},
	} {
		_, err := engine.Plan("ada", "pause", args{"level": "campaign", "ids": ids})
		refusal(t, err, says)
	}
}

func TestABudgetIsSetWhereItIs(t *testing.T) {
	engine := acmes(t, newGraph(t), "operate")
	set := func(level, id, amount, kind string) (module.PlanAnswer, error) {
		return engine.Plan("ada", "set_budget", args{"level": level, "id": id, "amount": amount, "kind": kind})
	}
	plan, err := set("campaign", "1", "49.9", "daily")
	if err != nil || plan.Class != module.ClassOperate || bodies(t, plan)[0].Encode() != "daily_budget=4990" {
		t.Errorf("a lower one is %+v: %v", plan, err)
	}
	if f := plan.Changes[0].Fields[0]; f.Label != "Daily budget" || f.Before != "50.00 EUR" || f.After != "49.90 EUR" {
		t.Errorf("the administrator reads %+v", f)
	}
	if plan, err = set("ad_set", "31", "12", "daily"); err != nil || plan.Class != module.ClassSpend || plan.Money.Adds != 2*million {
		t.Errorf("a higher one is %+v: %v", plan, err)
	}
	for says, c := range map[string][4]string{
		"its ad sets do":           {"campaign", "3", "10", "daily"},
		"its campaign does":        {"ad_set", "11", "10", "daily"},
		"has a daily budget":       {"campaign", "1", "10", "lifetime"},
		"the least daily budget":   {"campaign", "1", "0.99", "daily"},
		"finer than EUR":           {"campaign", "1", "10.001", "daily"},
		"is no amount":             {"campaign", "1", "10 EUR", "daily"},
		"is not one of yours":      {"campaign", "9", "10", "daily"},
		"It is so already":         {"campaign", "1", "50.00", "daily"},
		"the per-change limit":     {"campaign", "1", "151", "daily"},
		"is no ID at Meta":         {"campaign", "1?fields=x", "10", "daily"},
		"names no ad account for ": {"campaign", "802", "10", "daily"},
	} {
		_, err := set(c[0], c[1], c[2], c[3])
		if says == "the per-change limit" {
			if err == nil {
				t.Error("nothing holds a raise to the company's limit")
			}
			continue
		}
		refusal(t, err, says)
	}
}

func TestABidAndItsStrategy(t *testing.T) {
	engine := acmes(t, newGraph(t), "operate")
	for want, a := range map[string]args{
		"operate bid_amount=149":                     {"level": "ad_set", "id": "31", "amount": "1.49"},
		"spend bid_amount=151":                       {"level": "ad_set", "id": "31", "amount": "1.51"},
		"operate bid_strategy=COST_CAP":              {"level": "ad_set", "id": "31", "strategy": "COST_CAP"},
		"spend bid_strategy=LOWEST_COST_WITHOUT_CAP": {"level": "ad_set", "id": "31", "strategy": "LOWEST_COST_WITHOUT_CAP"},
	} {
		plan, err := engine.Plan("ada", "set_bid", a)
		if err != nil {
			t.Errorf("%s: %v", want, err)
			continue
		}
		if got := fmt.Sprint(plan.Class, " ", bodies(t, plan)[0].Encode()); got != want {
			t.Errorf("it is %s, and not %s", got, want)
		}
	}
	_, err := engine.Plan("ada", "set_bid", args{"level": "ad", "id": "311", "strategy": "COST_CAP"})
	refusal(t, err, "Only an ad set")
}

// Meta takes a targeting whole, so what the agent does not name goes back as it was.
func TestTheRestOfATargetingStays(t *testing.T) {
	engine := acmes(t, newGraph(t), "operate")
	plan, err := engine.Plan("ada", "change_targeting", args{"ad_set": "31", "countries": []string{"FR"}, "age_max": 40, "platforms": []string{"all"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bodies(t, plan)[0].Get("targeting"), `{"age_max":40,"age_min":18,"geo_locations":{"countries":["FR"],"location_types":["home"]}}`; got != want || plan.Class != module.ClassSpend {
		t.Errorf("it is %q with %s", plan.Class, got)
	}
	for says, a := range map[string]args{
		"13 to 65": {"ad_set": "31", "age_min": 12}, "is not one of": {"ad_set": "31", "platforms": []string{"radio"}},
		"no country": {"ad_set": "31", "countries": []string{"Germany"}}, "Give what to change": {"ad_set": "31"},
	} {
		_, err := engine.Plan("ada", "change_targeting", a)
		refusal(t, err, says)
	}
}

// Each limit is one ad account's, so a change is in one, and what spends in none that anybody can
// name is not made.
func TestAChangeIsInOneAdAccount(t *testing.T) {
	s := newGraph(t)
	s.put("", "95", "", obj{"name": "Sites"})
	engine := acmes(t, s, "administer")
	engine.Agents["ada"].Scope = []string{acme, other}
	engine.Agents["ada"].Given = module.Values{"business_resources": "true"}
	_, err := engine.Plan("ada", "pause", args{"level": "campaign", "ids": []string{"1", "9"}})
	refusal(t, err, "Make one for each ad account")
	_, err = engine.Plan("ada", "change", args{"operation": campaignUpdate, "id": "1", "body": `{"name":"x"}`, "account": other})
	refusal(t, err, "What the call is about is in act_100200300")
	_, err = engine.Plan("ada", "create_app_campaign", args{"name": "x", "app": "4400", "store_url": "https://example.com/", "daily_budget": "5", "countries": []string{"DE"}, "creatives": []string{"51"}})
	refusal(t, err, "account")
	_, err = engine.Plan("ada", "change", calls("publisher_block_list.update", "95", `{"spec":"x"}`))
	refusal(t, err, "Nobody can tell in which ad account")
}
