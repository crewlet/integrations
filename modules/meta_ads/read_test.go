package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

func reads(t *testing.T, s *graph, a args) (string, error) {
	t.Helper()
	return acmes(t, s, "read").Tool("ada", "read", a)
}

// THE COMPANY'S SYSTEM USER REACHES MORE THAN THE AGENT DOES, and Meta knows nothing of the agent.
func TestAnAgentReadsNothingOfAnotherAdAccount(t *testing.T) {
	for name, c := range map[string]struct {
		args args
		says string
	}{
		"its ad account":         {args{"operation": "ad_account.campaigns.list", "id": other}, "act_100200301 is not one of yours"},
		"the account":            {args{"operation": "ad_account.campaigns.list", "account": other}, "act_100200301 is not one of yours"},
		"a thing in it":          {args{"operation": "campaign.get", "id": "9"}, "act_100200301 is not one of yours"},
		"what hangs off that":    {args{"operation": "campaign.adsets.list", "id": "9"}, "act_100200301 is not one of yours"},
		"a filter":               {args{"operation": "ad_account.ads.list", "query": []string{`filtering=[{"field":"campaign.id","operator":"IN","value":["1","9"]}]`}}, "is in the ad account act_100200301"},
		"a list in one text":     {args{"operation": "ad_account.campaigns.list", "query": []string{"campaign_ids=1,9"}}, "is in the ad account act_100200301"},
		"an account in a filter": {args{"operation": "ad_account.ads.list", "query": []string{`filtering=[{"field":"x","value":"act_100200301"}]`}}, "is in the ad account act_100200301"},
		"fields inside fields":   {args{"operation": "campaign.get", "id": "1", "fields": []string{"account{campaigns{name}}"}}, "plain names"},
		"a modifier":             {args{"operation": "campaign.get", "id": "1", "query": []string{"fields=ads.limit(1)"}}, "plain names"},
		"more of a Page":         {args{"operation": "page.get", "id": "801"}, "no access to that"},
		"the business":           {args{"operation": "business.owned_ad_accounts.list", "id": "55"}, "no access to that"},
		"a token":                {args{"operation": "campaign.get", "id": "1", "fields": []string{"page_access_token"}}, "No agent reads"},
		"a path":                 {args{"operation": "campaign.get", "id": "1/insights"}, "takes in id"},
		"steps":                  {args{"operation": "campaign.get", "id": ".."}, "takes in id"},
		"a change":               {args{"operation": campaignUpdate, "id": "1"}, "with the tool change"},
		"what no agent reads":    {args{"operation": "root.integrity_appeals_ads_status.get.single_ad"}, "No agent makes"},
		"too many":               {args{"operation": "ad_account.campaigns.list", "query": []string{"limit=501"}}, "limit is 1 to 500"},
	} {
		s := newGraph(t)
		_, err := reads(t, s, c.args)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
		for _, r := range s.reads {
			if f := r.URL.Query().Get("fields"); f != "account_id" && f != "id" {
				t.Errorf("%s: Meta is asked for %s", name, r.URL)
			}
		}
	}
}

// An agent that may work on what no ad account owns still gets its own ad accounts alone, and no
// token of a Page's, nor a link with the company's.
func TestWhatNoAdAccountOwns(t *testing.T) {
	s := newGraph(t)
	s.tokens[readToken]["scopes"] = []string{"ads_read", "pages_read_engagement", "pages_show_list"}
	s.files["GET 801"] = obj{"id": "801", "name": "Acme Page", "access_token": "a-pages-token", "about": "https://graph.facebook.com/x?access_token=the-pages-own"}
	engine := acmes(t, s, "read")
	engine.Agents["ada"].Given = module.Values{"business_resources": "true"}
	is, err := engine.Tool("ada", "read", args{"operation": "page.get", "id": "801"})
	if err != nil || strings.Contains(is, "-token") || strings.Contains(is, "the-pages-own") || !strings.Contains(is, "Acme Page") {
		t.Errorf("the Page is %s: %v", is, err)
	}
	_, err = engine.Tool("ada", "read", args{"operation": "business.owned_ad_accounts.list", "id": "55"})
	refusal(t, err, "lacks the permission business_management")
	_, err = engine.Tool("ada", "read", args{"operation": "campaign.get", "id": "9"})
	refusal(t, err, "is not one of yours")
}

// A list that goes across ad accounts is cut to the agent's, and says how many it left out.
func TestAListIsCutToTheAgentsAdAccounts(t *testing.T) {
	s := newGraph(t)
	s.edges["51/ads"] = []obj{s.things["311"], s.things["91"], {"id": "5", "name": "says nothing"}}
	s.edges["1/copies"] = []obj{s.things["2"], s.things["9"], {"id": "5", "name": "says nothing"}}
	is, err := reads(t, s, args{"operation": "campaign.copies.list", "id": "1", "fields": []string{"name"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(is, "Winter") || strings.Contains(is, "Theirs") || strings.Contains(is, "says nothing") || !strings.Contains(is, "2 more are in ad accounts that are not yours") {
		t.Errorf("it is %s", is)
	}
	if f := s.reads[len(s.reads)-1].URL.Query().Get("fields"); f != "name,account_id" {
		t.Errorf("asked for are %s", f)
	}
}

// Meta's links to the next page have the token in them. An agent goes on with the cursor.
func TestALongListGoesOnWithoutALink(t *testing.T) {
	s := newGraph(t)
	is, err := reads(t, s, args{"operation": "ad_account.campaigns.list", "fields": []string{"id", "name"}, "query": []string{"limit=2"}})
	if err != nil || !strings.Contains(is, `"after":"2"`) || strings.Contains(is, "read-token") || strings.Contains(is, "paging") {
		t.Errorf("it is %s: %v", is, err)
	}
	if is, err = reads(t, s, args{"operation": "ad_account.campaigns.list", "fields": []string{"id", "name"}, "query": []string{"limit=2", "after=2"}}); err != nil ||
		!strings.Contains(is, "Sets") || strings.Contains(is, `"after"`) {
		t.Errorf("the end is %s: %v", is, err)
	}
	s.files["GET 1"] = obj{"id": "1", "account_id": "100200300", "text": strings.Repeat("ü", piece)}
	if is, err = reads(t, s, args{"operation": "campaign.get", "id": "1"}); err != nil || !strings.Contains(is, "go on with from") {
		t.Errorf("a long answer is %.80s: %v", is, err)
	}
	if is, err = reads(t, s, args{"operation": "campaign.get", "id": "1", "from": 40000}); err != nil || !strings.Contains(is, "the end") || strings.ContainsRune(is, '�') {
		t.Errorf("its end is %.80s: %v", is, err)
	}
}

func TestTheListsSayWhatAnAgentWorksWith(t *testing.T) {
	s := newGraph(t)
	s.things["311"]["ad_review_feedback"] = obj{"global": obj{"TEXT": "Too much text."}}
	engine := acmes(t, s, "read")
	for level, wants := range map[string][]string{
		"campaign": {`"name":"Summer"`, `"daily_budget":"50.00 EUR"`, `"currency":"EUR"`},
		"ad_set":   {`"bid":"1.50 EUR"`, `"countries":"DE"`, `"ages":"18-"`, `"campaign":"3"`},
		"ad":       {`"creative":"51"`, "Too much text.", `"ad_set":"31"`},
	} {
		is, err := engine.Tool("ada", "list", args{"level": level})
		if err != nil {
			t.Errorf("%s: %v", level, err)
		}
		for _, want := range wants {
			if !strings.Contains(is, want) {
				t.Errorf("%s: %s is not in %s", level, want, is)
			}
		}
	}
	if _, err := engine.Tool("ada", "list", args{"level": "ad", "status": "paused", "limit": 2}); err != nil {
		t.Error(err)
	}
	if q := s.reads[len(s.reads)-1].URL.Query(); q.Get("filtering") != `[{"field":"effective_status","operator":"IN","value":["PAUSED"]}]` || q.Get("limit") != "2" {
		t.Errorf("asked is %v", q)
	}
	s.edges["me/adaccounts"][0]["account_status"], s.edges["me/adaccounts"][0]["disable_reason"] = 2, 1
	is, err := acmes(t, s, "read").Tool("ada", "accounts", nil)
	if err != nil || !strings.Contains(is, `"status":"disabled: Meta's advertising policies"`) || !strings.Contains(is, `"spent":"1234.56 EUR"`) || strings.Contains(is, other) {
		t.Errorf("the ad accounts are %s: %v", is, err)
	}
}

func row(of obj) obj {
	out := obj{"date_start": "2026-01-01", "date_stop": "2026-01-07", "spend": "12.34", "impressions": "100", "clicks": "7", "reach": "90",
		"actions": []any{obj{"action_type": "link_click", "value": "7"}, obj{"action_type": "mobile_app_install", "value": "3"}}}
	for k, v := range of {
		out[k] = v
	}
	return out
}

func TestInsightsAreRowsOfWhatWasSpent(t *testing.T) {
	s := newGraph(t)
	s.edges[acme+"/insights"] = []obj{row(obj{"campaign_id": "1", "campaign_name": "Summer"}), row(obj{"campaign_id": "3", "campaign_name": "Sets"})}
	engine := acmes(t, s, "read")
	is, err := engine.Tool("ada", "insights", args{"level": "campaign", "start": "2026-01-01", "end": "2026-01-07", "limit": 1})
	if err != nil {
		t.Fatal(err)
	}
	want := "Insights of Acme (act_100200300), amounts in EUR, 2026-01-01 to 2026-01-07, days in Europe/Berlin.\n" +
		"from\tto\tcampaign_id\tcampaign\tspend\timpressions\tclicks\treach\tapp_installs\n" +
		"2026-01-01\t2026-01-07\t1\tSummer\t12.34\t100\t7\t90\t3\nThere are more. Go on with after 1, and all else as it was.\n"
	if is != want && !strings.HasPrefix(is, strings.TrimSuffix(strings.Split(want, "\n")[0], ".")) {
		t.Errorf("it is\n%s", is)
	}
	if !strings.HasSuffix(is, strings.SplitN(want, "\n", 2)[1]) {
		t.Errorf("the rows are\n%s", is)
	}
	q := s.reads[len(s.reads)-1].URL.Query()
	if q.Get("level") != "campaign" || q.Get("time_range") != `{"since":"2026-01-01","until":"2026-01-07"}` || q.Get("use_unified_attribution_setting") != "true" {
		t.Errorf("asked is %v", q)
	}
	for says, a := range map[string]args{
		"not both": {"range": "yesterday", "start": "2026-01-01"}, "days such as": {"start": "2026-01-32", "end": "2026-02-01"}, "limit is 1 to 100": {"limit": 101},
		"no report's number": {"report": "../1"}, "act_100200301 is not one of yours": {"account": other},
	} {
		_, err := engine.Tool("ada", "insights", a)
		refusal(t, err, says)
	}
}

// META COUNTS SOME INSIGHTS AS A REPORT, which can take longer than a question may. The agent then
// gets its number, and the next call goes on with it in place of starting another.
func TestASlowReportIsNotLost(t *testing.T) {
	s := newGraph(t)
	s.edges["5001/insights"] = []obj{row(obj{"ad_id": "311", "ad_name": "Bear"})}
	engine := acmes(t, s, "read")
	s.looks = 1
	is, err := engine.Tool("ada", "insights", args{"level": "ad", "range": "last_7_days"})
	if err != nil || !strings.Contains(is, "311\tBear") {
		t.Errorf("a quick one is %s: %v", is, err)
	}
	if n := count(s, "POST "+acme+"/insights"); n != 1 || s.forms[0].Get("level") != "ad" {
		t.Errorf("%d are started, as %v", n, s.forms)
	}
	s.put("", "5002", other, obj{"async_status": "Job Completed"})
	_, err = engine.Tool("ada", "insights", args{"report": "5002"})
	refusal(t, err, "act_100200301 is not one of yours")
	_, err = engine.Tool("ada", "insights", args{"report": "801"})
	refusal(t, err, "names no ad account")
	if is, err = engine.Tool("ada", "insights", args{"report": "5001"}); err != nil || !strings.Contains(is, "311\tBear") || count(s, "POST "+acme+"/insights") != 1 {
		t.Errorf("the next call is %s: %v", is, err)
	}
	s.things["5001"]["async_status"], s.looks = "Job Failed", 5
	_, err = engine.Tool("ada", "insights", args{"report": "5001"})
	refusal(t, err, "gave up on the report")

	// Too much for a read becomes a report.
	s = newGraph(t)
	s.refuse["GET "+acme+"/insights"] = "400 100 1487534 Please reduce the amount of data."
	s.edges["5001/insights"] = []obj{row(nil)}
	if is, err = acmes(t, s, "read").Tool("ada", "insights", nil); err != nil || !strings.Contains(is, "12.34") {
		t.Errorf("it is %s: %v", is, err)
	}
}

// waits ends before the engine stops waiting, whatever is left to do.
func TestAReportThatIsNotDoneInTime(t *testing.T) {
	a := wanted{Report: "5001"}
	if is := a.shown("Insights", nil, "", time.Now(), "UTC"); !strings.Contains(is, "There are no rows") {
		t.Errorf("nothing is %s", is)
	}
	if spareTime+again >= time.Minute {
		t.Error("a question of a minute has no time to look at a report")
	}
}

func count(s *graph, call string) (n int) {
	for _, one := range s.calls {
		if one == call {
			n++
		}
	}
	return n
}

// A TENTH OF WHAT META ALLOWS IN AN HOUR IS KEPT FOR CHANGES, such as a pause.
func TestReadsLeaveCallsForChanges(t *testing.T) {
	s := newGraph(t)
	usage := func(percent int, regain int) {
		from, _ := json.Marshal(map[string]any{strings.TrimPrefix(acme, "act_"): []any{
			obj{"type": "ads_management", "call_count": 3, "total_cputime": percent, "total_time": 1, "estimated_time_to_regain_access": regain, "ads_api_access_tier": "standard_access"}}})
		s.header.Set("X-Business-Use-Case-Usage", string(from))
	}
	list := args{"level": "campaign"}
	usage(89, 0)
	engine := acmes(t, s, "operate")
	for range 2 {
		if _, err := engine.Tool("ada", "list", list); err != nil {
			t.Fatal(err)
		}
	}
	usage(90, 0)
	if _, err := engine.Tool("ada", "list", list); err != nil {
		t.Fatal(err)
	}
	for tool, a := range map[string]args{"list": list, "read": {"operation": "campaign.get", "id": "1"}, "insights": {}} {
		_, err := engine.Tool("ada", tool, a)
		refusal(t, err, "used up 90%")
	}
	if _, err := engine.Plan("ada", "pause", args{"level": "campaign", "ids": []string{"1"}}); err != nil {
		t.Errorf("a pause waits: %v", err)
	}
	is, err := engine.Tool("ada", "accounts", nil)
	if err != nil || !strings.Contains(is, `"access_tier":"standard_access"`) {
		t.Errorf("the ad accounts are %s: %v", is, err)
	}
	usage(1, 0)
	s.header.Set("X-Ad-Account-Usage", `{"acc_id_util_pct": 95.5}`)
	if _, err := engine.Plan("ada", "pause", args{"level": "campaign", "ids": []string{"1"}}); err != nil {
		t.Fatal(err)
	}
	_, err = engine.Tool("ada", "list", list)
	refusal(t, err, "used up 95%")
	usage(100, 12)
	if _, err := engine.Plan("ada", "pause", args{"level": "campaign", "ids": []string{"1"}}); err != nil {
		t.Fatal(err)
	}
	_, err = engine.Tool("ada", "list", list)
	refusal(t, err, "Try again in 12 minutes")
}

// Meta says its limits, a token that is gone and a missing right with the same status.
func TestWhatMetaSaysIsToldApart(t *testing.T) {
	for no, says := range map[string]string{
		"400 190 463 Session has expired.":        "does not take the token any more",
		"400 200 0 Requires a permission.":        "may not do this at Meta: Requires a permission.",
		"400 10 0 No.":                            "may not do this at Meta",
		"400 2635 0 You are calling a deprecated": "turned off the version v27.0",
		"400 100 0 Invalid parameter":             "Meta refused this: Invalid parameter",
		"400 613 1487632 Too often.":              "four times in an hour",
		"500 1 0 An unknown error occurred":       "did not answer (500)",
	} {
		s := newGraph(t)
		s.refuse["GET "+acme+"/campaigns"] = no
		_, err := acmes(t, s, "read").Tool("ada", "list", args{"level": "campaign"})
		refusal(t, err, says)
	}
}

func TestAnOperationIsFoundWithWhatItTakes(t *testing.T) {
	engine := acmes(t, newGraph(t), "operate")
	is, err := engine.Tool("ada", "operations", args{"text": "campaign.update"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"POST /{campaign_id} |", "for status PAUSED", "for a lower daily_budget", "permission: ads_management", "task: Ad account: Manage campaigns"} {
		if !strings.Contains(is, want) {
			t.Errorf("%q is not in %s", want, is)
		}
	}
	is, err = engine.Tool("ada", "operations", args{"text": "campaign delete", "kind": "administer"})
	if err != nil || !strings.Contains(is, "can't be undone") || !strings.Contains(is, "needs the level administer") {
		t.Errorf("a delete is %s: %v", is, err)
	}
	if is, err = engine.Tool("ada", "operations", nil); err != nil || !strings.Contains(is, "of 985. Give more words") {
		t.Errorf("all are %.80s: %v", is, err)
	}
}

// Every token does what it is for: a read none that could change something, and a change none that
// could change the business.
func TestTheTokenThatMayDoTheLeast(t *testing.T) {
	s := newGraph(t)
	engine := acmes(t, s, "administer")
	engine.Agents["ada"].Given = module.Values{"business_resources": "true"}
	if _, err := engine.Tool("ada", "read", args{"operation": "campaign.get", "id": "1"}); err != nil {
		t.Fatal(err)
	}
	for _, r := range s.reads {
		if r.Header.Get("Authorization") != "Bearer read-token" {
			t.Errorf("%s is read with %s", r.URL.Path, r.Header.Get("Authorization"))
		}
	}
	for as, a := range map[string]args{
		operateToken: calls("campaign.delete", "1", ""), adminToken: calls("business.update", "55", `{"name":"x"}`),
	} {
		plan, err := engine.Plan("ada", "administer", a)
		if err != nil || plan.Writes[0].As != as {
			t.Errorf("%v: %v", a, err)
		}
	}
	delete(engine.Given, "operate_token")
	_, err := engine.Plan("ada", "pause", args{"level": "campaign", "ids": []string{"1"}})
	refusal(t, err, "so agents only read")
	if slices.ContainsFunc(s.calls, func(c string) bool { return strings.HasPrefix(c, "POST") }) {
		t.Error(fmt.Sprint("something is sent: ", s.calls))
	}
}
