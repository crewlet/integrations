package admob

import (
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

func TestAReport(t *testing.T) {
	e, g := working(t, "read")
	to := "POST " + host + "/v1/accounts/" + ours + "/mediationReport:generate"
	row := func(day, source, name, micros string) obj {
		return obj{"row": obj{
			"dimensionValues": obj{"DATE": obj{"value": day}, "AD_SOURCE": obj{"value": source, "displayLabel": name}},
			"metricValues":    obj{"ESTIMATED_EARNINGS": obj{"microsValue": micros}, "IMPRESSIONS": obj{"integerValue": "340"}, "MATCH_RATE": obj{"doubleValue": 0.25}},
		}}
	}
	g.Answers[to] = []any{obj{"header": obj{"localizationSettings": obj{"currencyCode": "USD"}}},
		row("20261226", "9", "Meta", "6500000"), row("20261227", "1", "AdMob Network", "-10"),
		obj{"footer": obj{"matchingRowCount": "2", "warnings": []any{obj{"type": "DATA_DELAYED", "description": "Data is late."}}}}}
	args := map[string]any{"account": ours, "metrics": []any{"ESTIMATED_EARNINGS", "IMPRESSIONS", "MATCH_RATE"}, "dimensions": []any{"DATE", "AD_SOURCE"},
		"start": "2026-12-26", "end": "2026-12-27", "filters": []any{"COUNTRY=US, CA"}, "order": []any{"ESTIMATED_EARNINGS desc", "DATE"}, "currency": "USD", "limit": 1}
	text, err := e.Tool("ada", "mediation_report", args)
	want := "2026-12-26 to 2026-12-27, in the time zone Europe/Berlin.\nMoney is in USD, and an estimate that Google corrects for some days.\nGoogle says: Data is late.\n" +
		"DATE | AD_SOURCE | ESTIMATED_EARNINGS | IMPRESSIONS | MATCH_RATE\n2026-12-26 | Meta (9) | 6.5 | 340 | 0.25\n" +
		"There are more than these 1 rows. Ask for fewer days, or for less with filters.\n"
	if err != nil || strings.TrimSpace(text) != strings.TrimSpace(want) {
		t.Errorf("it reads\n%s\n%v, want\n%s", text, err, want)
	}
	sent := g.Bodies[to]
	for path, want := range map[string]any{
		"reportSpec.maxReportRows": 2.0, "reportSpec.dateRange.startDate.day": 26.0, "reportSpec.dateRange.endDate.month": 12.0,
		"reportSpec.localizationSettings.currencyCode": "USD", "reportSpec.timeZone": nil,
	} {
		if got := growth.Lookup(sent, path); got != want {
			t.Errorf("Google is asked with %v as %s, want %v", got, path, want)
		}
	}
	order := growth.Lookup(sent, "reportSpec.sortConditions").([]any)
	filter := growth.Lookup(sent, "reportSpec.dimensionFilters").([]any)[0].(obj)
	if order[0].(obj)["order"] != "DESCENDING" || order[1].(obj)["dimension"] != "DATE" || len(filter["matchesAny"].(obj)["values"].([]any)) != 2 {
		t.Errorf("Google is asked with %v", sent)
	}

	args["pacific"], args["limit"] = true, 5
	if text, err = e.Tool("ada", "mediation_report", args); err != nil || !strings.HasPrefix(text, "2026-12-26 to 2026-12-27, in the time zone America/Los_Angeles") ||
		!strings.Contains(text, "| -0.00001 |") || growth.Lookup(g.Bodies[to], "reportSpec.timeZone") != any(pacific) {
		t.Errorf("in Pacific time it reads\n%s\n%v", text, err)
	}
}

// Yesterday is the account's own: at any moment these two zones have different days.
func TestTheDaysAreTheAccounts(t *testing.T) {
	e, g := working(t, "read")
	days := map[string]bool{}
	for _, zone := range []string{"Pacific/Kiritimati", "Pacific/Pago_Pago"} {
		g.Answers["GET "+host+"/v1/accounts/"+ours] = obj{"publisherId": ours, "currencyCode": "EUR", "reportingTimeZone": zone}
		g.Answers["POST "+host+"/v1/accounts/"+ours+"/networkReport:generate"] = []any{}
		text, err := e.Tool("ada", "network_report", map[string]any{"account": ours, "metrics": []any{"CLICKS"}, "range": "yesterday"})
		if err != nil || !strings.Contains(text, zone) || !strings.Contains(text, "Google has no rows") {
			t.Fatalf("it reads %q, %v", text, err)
		}
		days[text[:len(time.DateOnly)]] = true
	}
	if len(days) != 2 {
		t.Errorf("yesterday is %v in both", days)
	}
}

// The report of the campaigns has another shape, and no filters.
func TestAReportOfCampaigns(t *testing.T) {
	e, g := working(t, "read")
	to := "POST " + at + "/campaignReport:generate"
	g.Answers[to] = obj{"rows": []any{obj{"dimensionValues": obj{"CAMPAIGN_NAME": obj{"value": "Winter | sale"}}, "metricValues": obj{"INSTALLS": obj{"integerValue": "4"}}}}}
	args := map[string]any{"account": ours, "metrics": []any{"INSTALLS"}, "dimensions": []any{"CAMPAIGN_NAME"}, "start": "2026-11-01", "end": "2026-11-30"}
	text, err := e.Tool("ada", "campaign_report", args)
	if err != nil || strings.Contains(text, "Money") || !strings.Contains(text, " | 4\n") {
		t.Errorf("it reads\n%s\n%v", text, err)
	}
	args["end"] = "2026-12-01"
	if _, err = e.Tool("ada", "campaign_report", args); err == nil || !strings.Contains(err.Error(), "30 days at the most") {
		t.Errorf("31 days say %v", err)
	}
}

func TestWhatAReportRefuses(t *testing.T) {
	e, g := working(t, "read")
	for says, args := range map[string]map[string]any{
		"metrics takes":      {"metrics": []any{"OBSERVED_ECPM"}},
		"dimensions takes":   {"dimensions": []any{"AD_SOURCE"}},
		"limit is 1 to 1000": {"limit": 1001},
		"A filter is":        {"filters": []any{"COUNTRY"}},
		"order has":          {"order": []any{"CLICKS desc"}},
		"order ends in":      {"order": []any{"IMPRESSIONS down"}},
		"none of your":       {"account": others},
	} {
		all := map[string]any{"account": ours, "metrics": []any{"IMPRESSIONS"}}
		for k, v := range args {
			all[k] = v
		}
		if _, err := e.Tool("ada", "network_report", all); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%v says %v, want %q", args, err, says)
		}
	}
	if len(g.Signed) != 0 {
		t.Errorf("Google was asked %v %v", g.Reads, g.Writes)
	}
}
