package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
)

func TestAnOperationIsFoundWithTheToolThatMakesIt(t *testing.T) {
	engine := acmes(t, newAds(t), "operate")
	for words, want := range map[string]string{
		"campaignsIdPut":                 "campaignsIdPut | PUT /v1/campaigns/{id} | change | at once for status PAUSED, a lower dailyBudget.value.amount, a lower bidStrategy.bid.amount, a new name, and asks for all else | role: ",
		"campaigns query":                "campaignsQueryPost | POST /v1/campaigns/query | read | role: ",
		"negativeKeywordsBulkUpdatePost": "| change | at once for status ENABLED, and asks for all else, then for all of them together | role: ",
		"campaignsIdDelete":              "campaignsIdDelete | DELETE /v1/campaigns/{id} | administer | asks | can't be undone | role: ",
		"creativesIdPut":                 "creativesIdPut | PUT /v1/creatives/{id} | change | at once while no ad uses it, and asks after that | role: ",
		"sharedBudgetsPost":              "sharedBudgetsPost | POST /v1/shared-budgets | administer | asks | takes no account | role: ",
		"uploadAsset":                    "uploadAsset | POST /v1/assets/upload | upload_image | at once | role: ",
		"negativeKeywordsPost":           "negativeKeywordsPost | POST /v1/negative-keywords | change | at once | role: ",
		"no such words in there, now":    "No operation has all of these words",
	} {
		found, err := engine.Tool("ada", "operations", args{"text": words})
		if err != nil || !strings.Contains(found, want) {
			t.Errorf("%q finds %s: %v", words, found, err)
		}
		if above := strings.Contains(found, "needs the level administer"); above != strings.Contains(want, "| administer |") {
			t.Errorf("%q finds %s, for the level operate", words, found)
		}
	}
	seen := 0
	for _, kind := range []string{"read", "change", "administer"} {
		found, err := engine.Tool("ada", "operations", args{"kind": kind})
		if err != nil {
			t.Fatal(err)
		}
		seen += strings.Count(found, "| role: ")
	}
	if seen != len(apple.Operations()) {
		t.Errorf("the three kinds have %d operations, and Apple %d", seen, len(apple.Operations()))
	}
}

// THE ENGINE TAKES A POST FOR A WRITE, but for those that the definition lists: the queries,
// and nothing that changes anything.
func TestTheDefinitionListsTheQueriesAndNothingElse(t *testing.T) {
	file, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var reads [][]string
	for _, m := range regexp.MustCompile(`- \{post: "`+origin+`([^"]+)"\}`).FindAllStringSubmatch(string(file), -1) {
		reads = append(reads, strings.Split(m[1], "/"))
	}
	for _, op := range apple.Operations() {
		path := strings.Split(op.At("1"), "/")
		listed := op.Method == "POST" && slices.ContainsFunc(reads, func(of []string) bool {
			return slices.EqualFunc(of, path, func(want, is string) bool { return want == "*" || want == is })
		})
		if listed != op.Queries() {
			t.Errorf("%s %s is listed under program.reads: %t", op.Method, op.Path, listed)
		}
	}
}

// AN ANSWER IS CUT TO THE CALL'S AD ACCOUNT, since nothing says that Apple cuts it.
func TestAReadShowsTheAgentsAdAccountAlone(t *testing.T) {
	s := newAds(t)
	s.files["/v1/reports/apps/campaigns/query"] = obj{"rows": []any{
		obj{"metadata": obj{"id": 1, "adAccountId": 100200300, "name": "Mine"}}, obj{"metadata": obj{"id": 9, "adAccountId": 100200301, "name": "Theirs"}}}}
	s.files["/v1/ad-accounts/"+acme] = obj{"id": 100200300, "name": "Mine"}
	engine := acmes(t, s, "read")
	for name, c := range map[string]struct {
		args args
		not  string
	}{
		"a query":        {calls("campaignsQueryPost", "", `{"pagination":{"offset":0,"pageSize":50}}`), "Maps"},
		"a report":       {calls("appsCampaignReports", "", `{}`), "Theirs"},
		"who reaches it": {args{"operation": "getUserAcls"}, other},
		"budget orders":  {calls("sharedBudgetsQueryPost", "", `{"pagination":{"offset":0,"pageSize":50}}`), "Both"},
	} {
		answer, err := engine.Tool("ada", "read", c.args)
		if err != nil || !strings.Contains(answer, `"id":`) || strings.Contains(answer, c.not) {
			t.Errorf("%s shows %s: %v", name, answer, err)
		}
	}
	for name, c := range map[string]struct {
		args args
		says string
	}{
		"another's campaign":       {args{"operation": "campaignsIdGet", "id": "9"}, "in an ad account that the call is not made in"},
		"another's ad account":     {args{"operation": "adAccountsIdGet", "id": other}, "so its id is " + acme},
		"another's budget order":   {args{"operation": "sharedBudgetsIdGet", "id": "39"}, "in an ad account that the call is not made in"},
		"another's in a query":     {calls("keywordsQueryPost", "", `{"campaignId":9}`), "What stands at campaignId"},
		"a change":                 {calls(campaignPut, "1", `{"status":"PAUSED"}`), "changes something. Make it with the tool change."},
		"a parameter without name": {args{"operation": "getAdvertiserResources", "query": []string{"BUSINESS_BRAND"}}, "takes name=value"},
	} {
		_, err := engine.Tool("ada", "read", c.args)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s is refused as %v, and not with %q", name, err, c.says)
		}
	}
}

func TestALongAnswerComesInPieces(t *testing.T) {
	s := newAds(t)
	for i := range 300 {
		s.put("campaigns", fmt.Sprint(1000+i), acme, obj{"name": strings.Repeat("ü", 90), "status": apple.Paused})
	}
	engine := acmes(t, s, "read")
	var whole string
	from := 0
	for range 20 {
		q := calls("campaignsQueryPost", "", `{"pagination":{"offset":0,"pageSize":1000}}`)
		q["from"] = from
		answer, err := engine.Tool("ada", "read", q)
		if err != nil {
			t.Fatal(err)
		}
		head, part, _ := strings.Cut(answer, "\n")
		whole += part
		_, next, more := strings.Cut(head, "go on with from ")
		if !more {
			break
		}
		if _, err = fmt.Sscan(next, &from); err != nil {
			t.Fatal(err)
		}
	}
	var all struct {
		Result []obj `json:"result"`
	}
	if err := json.Unmarshal([]byte(whole), &all); err != nil || len(all.Result) != 302 {
		t.Errorf("the pieces are %d campaigns: %v", len(all.Result), err)
	}
}

// The last tenth of the calls is kept for changes, which an administrator may have allowed.
func TestReadsLeaveCallsForChanges(t *testing.T) {
	s := newAds(t)
	s.header.Set("RateLimit-Limit", "500")
	s.header.Set("RateLimit-Remaining", "50")
	s.header.Set("RateLimit-Reset", "600")
	engine := acmes(t, s, "operate")
	one := args{"operation": "campaignsIdGet", "id": "1"}
	if _, err := engine.Tool("ada", "read", one); err != nil {
		t.Fatal(err)
	}
	_, err := engine.Tool("ada", "read", one)
	refusal(t, err, "has 50 of its 500 calls left at Apple for now")
	if _, err = engine.Plan("ada", "pause", args{"level": "campaign", "ids": []string{"1"}}); err != nil {
		t.Errorf("the brake waits for calls: %v", err)
	}
}

func TestAReportIsATable(t *testing.T) {
	s := newAds(t)
	const at = "/v1/reports/apps/keywords/query"
	s.files[at] = obj{"rows": []any{
		obj{"metadata": obj{"id": 111, "adGroupId": 11, "adAccountId": 100200300, "text": "field\tnotes", "matchType": "EXACT", "status": "ENABLED"},
			"totalMetrics": obj{"impressions": 1200, "taps": 60, "totalInstalls": 21, "localSpend": obj{"amount": "75.10", "currency": "EUR"}, "cpt": obj{"amount": "1.2517"}, "ttr": 0.05}}}}
	engine := acmes(t, s, "read")
	table, err := engine.Tool("ada", "report", args{"level": "keyword", "campaign": "1"})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(table, "\n")
	if len(lines) < 3 || lines[1] != "ad_group_id\tkeyword_id\tkeyword\tmatch_type\tstatus\timpressions\ttaps\tinstalls\tspend\taverage_cost_per_tap\ttap_through_rate" ||
		lines[2] != "11\t111\tfield notes\tEXACT\tENABLED\t1200\t60\t21\t75.10\t1.2517\t0.05" {
		t.Errorf("the table is %q", lines)
	}
	if !strings.HasPrefix(lines[0], "keyword report of Acme ("+acme+"), ") || !strings.Contains(lines[0], "days in America/Los_Angeles, amounts in EUR. The last 3 days may still rise") {
		t.Errorf("it says of itself %q", lines[0])
	}
	asks, _ := json.Marshal(s.bodies[at][0])
	zone, _ := time.LoadLocation("America/Los_Angeles")
	day := func(ago int) string { return time.Now().In(zone).AddDate(0, 0, -ago).Format(time.DateOnly) }
	if want := `{"filters":[{"field":"campaignId","operator":"EQUALS","value":1}],"pagination":{"offset":0,"pageSize":200},"timeRange":{"end":"` + day(1) + `","start":"` + day(7) + `","timeZone":"ORTZ"}}`; string(asks) != want {
		t.Errorf("Apple is asked %s, want %s", asks, want)
	}
	for name, c := range map[string]struct {
		args args
		says string
	}{
		"keywords of all campaigns": {args{"level": "keyword"}, "is of one campaign"},
		"search terms in UTC":       {args{"level": "search_term", "campaign": "1", "time_zone": "utc"}, "own time zone alone"},
		"a range and days":          {args{"level": "campaign", "range": "yesterday", "start": "2026-01-01"}, "and not both"},
		"an end before the start":   {args{"level": "campaign", "start": "2026-01-02", "end": "2026-01-01"}, "not before the start"},
		"too many rows":             {args{"level": "campaign", "limit": 1001}, "limit is 1 to 1000"},
	} {
		_, err := engine.Tool("ada", "report", c.args)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s is refused as %v, and not with %q", name, err, c.says)
		}
	}
}

func TestAReportsDaysAreCutInTheAccountsZone(t *testing.T) {
	today := time.Date(2026, 5, 10, 23, 30, 0, 0, time.UTC)
	for asks, want := range map[string]string{"": "2026-05-03 2026-05-09", "yesterday": "2026-05-09 2026-05-09",
		"last_7_days": "2026-05-03 2026-05-09", "last_28_days": "2026-04-12 2026-05-09", "month_to_date": "2026-05-01 2026-05-10"} {
		start, end, err := reported{Range: asks}.days(today)
		if err != nil || start+" "+end != want {
			t.Errorf("%q is %s to %s: %v", asks, start, end, err)
		}
	}
}

// A page of long names does not fit an answer, and says where it goes on.
func TestAReportGoesOnWhereItBreaksOff(t *testing.T) {
	s := newAds(t)
	var rows []any
	for i := range 400 {
		rows = append(rows, obj{"metadata": obj{"id": i, "name": strings.Repeat("n", 150), "status": "ENABLED"}, "totalMetrics": obj{"impressions": 1}})
	}
	s.files["/v1/reports/business-brands/campaigns/query"] = obj{"rows": rows}
	table, err := acmes(t, s, "read").Tool("ada", "report", args{"level": "campaign", "promoted": "brand", "limit": 400, "from": 100})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(table), "\n")
	shown := len(lines) - 3
	if want := fmt.Sprintf("These are the rows 101 to %d of 500. Go on with from %d.", 100+shown, 100+shown); lines[len(lines)-1] != want || len(table) > 24_000 {
		t.Errorf("it ends with %q after %d rows and %d bytes", lines[len(lines)-1], shown, len(table))
	}
	if slices.Contains(strings.Split(lines[1], "\t"), "installs") {
		t.Error("a report of ads on Maps has installs, which Apple counts for the App Store alone")
	}
}
