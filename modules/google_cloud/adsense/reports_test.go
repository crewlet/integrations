package adsense

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAReport(t *testing.T) {
	e, g := working(t, "read")
	var sent url.Values
	rest := g.Product
	cells := func(all ...string) obj {
		out := []any{}
		for _, v := range all {
			out = append(out, obj{"value": v})
		}
		return obj{"cells": out}
	}
	g.Product = func(email, at string, r *http.Request, body obj) (int, any) {
		if !strings.Contains(at, "/reports") {
			return rest(email, at, r, body)
		}
		sent = r.URL.Query()
		return 200, obj{"totalMatchedRows": "7", "warnings": []any{"Some data is late."},
			"headers": []any{obj{"name": "DATE", "type": "DIMENSION"}, obj{"name": "ESTIMATED_EARNINGS", "type": "METRIC_CURRENCY", "currencyCode": "EUR"}},
			"rows":    []any{cells("2026-12-01", "6.50"), cells("2026-12-02", "7.25")}}
	}
	args := map[string]any{"account": ours, "metrics": []any{"ESTIMATED_EARNINGS"}, "dimensions": []any{"DATE"}, "start": "2026-12-01", "end": "2026-12-28",
		"filters": []any{"COUNTRY_CODE==US,COUNTRY_CODE==CA", `DOMAIN_NAME=@a\,b`}, "order": []any{"ESTIMATED_EARNINGS desc", "DATE"}, "limit": 1, "currency": "EUR"}
	text, err := e.Tool("ada", "report", args)
	want := `2026-12-01 to 2026-12-28, in the time zone Europe/Berlin.
Money is an estimate that Google corrects for some days.
Google says: Some data is late.
DATE | ESTIMATED_EARNINGS (EUR)
2026-12-01 | 6.50
There are more than these 1 rows, of 7. Ask for fewer days, or for less with filters.`
	if err != nil || strings.TrimSpace(text) != want {
		t.Errorf("it reads\n%s\n%v", text, err)
	}
	for name, v := range map[string][]string{"filters": {"COUNTRY_CODE==US,COUNTRY_CODE==CA", `DOMAIN_NAME=@a\,b`}, "orderBy": {"-ESTIMATED_EARNINGS", "+DATE"},
		"limit": {"2"}, "dateRange": {"CUSTOM"}, "startDate.month": {"12"}, "endDate.day": {"28"}, "currencyCode": {"EUR"}, "reportingTimeZone": nil} {
		if !slices.Equal(sent[name], v) {
			t.Errorf("Google is asked with %v as %s, want %v", sent[name], name, v)
		}
	}
	text, err = e.Tool("ada", "saved_report", map[string]any{"account": ours, "report": "3", "start": "2026-12-01", "end": "2026-12-28", "limit": 1, "pacific": true})
	if err != nil || !strings.Contains(text, pacific) || strings.Contains(text, "7.25") || sent["limit"] != nil || sent.Get("reportingTimeZone") != "GOOGLE_TIME_ZONE" {
		t.Errorf("a saved one reads\n%s\n%v, asked with %v", text, err, sent)
	}
}

// Yesterday is the account's own: at any moment these two zones have different days.
func TestTheDaysAreTheAccounts(t *testing.T) {
	e, g := working(t, "read")
	days := map[string]bool{}
	for _, zone := range []string{"Pacific/Kiritimati", "Pacific/Pago_Pago"} {
		g.Answers["GET "+host] = obj{"timeZone": obj{"id": zone}}
		text, err := e.Tool("ada", "report", map[string]any{"account": ours, "metrics": []any{"CLICKS"}, "range": "yesterday"})
		if err != nil || !strings.Contains(text, zone) || !strings.Contains(text, "Google has no rows") {
			t.Fatalf("it reads %q, %v", text, err)
		}
		days[text[:len(time.DateOnly)]] = true
	}
	if len(days) != 2 {
		t.Errorf("yesterday is %v in both", days)
	}
}

// Google takes a report's lists as one name given often, and answers a CSV as it is.
func TestAReportAsCSV(t *testing.T) {
	e, g := working(t, "read")
	g.Answers["GET "+host+"/reports:generateCsv"] = "DATE,CLICKS\n2026-12-01,4\n"
	args := map[string]any{"operation": "adsense.accounts.reports.generateCsv", "path": []any{"accountsId=" + ours},
		"query": []any{"metrics=CLICKS", "metrics=PAGE_VIEWS", "dateRange=LAST_7_DAYS"}}
	text, err := e.Tool("ada", "read", args)
	if err != nil || !strings.Contains(text, "DATE,CLICKS\n2026-12-01,4") {
		t.Errorf("it reads %q, %v", text, err)
	}
	args["query"] = []any{"limit=1", "limit=2"}
	if _, err = e.Tool("ada", "read", args); err == nil {
		t.Errorf("two limits are taken")
	}
}

func TestWhatAReportRefuses(t *testing.T) {
	e, g := working(t, "read")
	for says, args := range map[string]map[string]any{
		"metrics takes":      {"metrics": []any{"EARNINGS"}},
		"dimensions takes":   {"dimensions": []any{"COUNTRY"}},
		"limit is 1 to 1000": {"limit": 1001},
		"A filter is":        {"filters": []any{"COUNTRY_CODE==US,COUNTRY=CA"}},
		"order has":          {"order": []any{"CLICKS desc"}},
		"none of your":       {"account": others},
	} {
		all := map[string]any{"account": ours, "metrics": []any{"IMPRESSIONS"}}
		for k, v := range args {
			all[k] = v
		}
		if _, err := e.Tool("ada", "report", all); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%v says %v, want %q", args, err, says)
		}
	}
	if len(g.Signed) != 0 {
		t.Errorf("Google was asked %v %v", g.Reads, g.Writes)
	}
}
