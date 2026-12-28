package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

// column is one of a report's, and where a row has it.
type column struct{ name, path string }

// rowsOf are what a row of each level is about, in its metadata.
var rowsOf = map[string][]column{
	"campaign":    {{"campaign_id", "id"}, {"campaign", "name"}, {"status", "status"}},
	"ad_group":    {{"ad_group_id", "id"}, {"ad_group", "name"}, {"status", "status"}},
	"keyword":     {{"ad_group_id", "adGroupId"}, {"keyword_id", "id"}, {"keyword", "text"}, {"match_type", "matchType"}, {"status", "status"}},
	"search_term": {{"ad_group_id", "adGroupId"}, {"search_term", "searchTermText"}, {"source", "searchTermSource"}},
	"ad":          {{"ad_group_id", "adGroupId"}, {"ad_id", "id"}, {"ad", "name"}, {"status", "status"}},
}

// figures are what every report counts. Apple counts installs for the App Store alone.
var figures = []column{
	{"impressions", "impressions"}, {"taps", "taps"}, {"installs", "totalInstalls"}, {"spend", "localSpend.amount"},
	{"average_cost_per_tap", "cpt.amount"}, {"tap_through_rate", "ttr"},
}

// reports are the operations that make them, by what is promoted and by level.
var reports = map[string]map[string]string{
	"app": {"campaign": "appsCampaignReports", "ad_group": "appsAdGroupReports", "keyword": "appsKeywordReports",
		"search_term": "appsSearchTermReports", "ad": "appsAdReports"},
	"brand": {"campaign": "brandsCampaignReports", "ad_group": "brandsAdGroupReports", "keyword": "brandsKeywordReports",
		"search_term": "brandsSearchTermReports", "ad": "brandsAdReports"},
}

const (
	// usualRows fit an answer, with names of a usual length.
	usualRows = 200

	// moves is for how many days the figures of a day may still rise: Apple counts an install
	// on the day of its tap or view, as it learns of it.
	moves = 3
)

var dayShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`) })

// reported is what an agent asks a report of.
type reported struct {
	Level    string  `json:"level"`
	Promoted string  `json:"promoted"`
	Campaign string  `json:"campaign"`
	Range    string  `json:"range"`
	Start    string  `json:"start"`
	End      string  `json:"end"`
	Zone     string  `json:"time_zone"`
	Limit    float64 `json:"limit"`
	From     float64 `json:"from"`
	Account  string  `json:"account"`
}

// report reads one report of one ad account.
func report(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a reported
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	a.Promoted = cmp.Or(a.Promoted, "app")
	switch {
	case a.Campaign == "" && a.Level != "campaign":
		return nil, refuse("A report of this level is of one campaign. Give its ID in campaign.")
	case a.Campaign != "" && !digits().MatchString(a.Campaign):
		return nil, refuse("%q is no campaign's ID, which is digits alone.", inLine(a.Campaign, 40))
	case a.Zone == "utc" && a.Level == "search_term":
		return nil, refuse("Apple counts search terms in the ad account's own time zone alone. Leave time_zone out.")
	}
	rows, from := usualRows, max(0, int(a.From))
	if a.Limit != 0 {
		if rows = int(a.Limit); rows < 1 || rows > page {
			return nil, refuse("limit is 1 to %d.", page)
		}
	}
	op, _ := apple.Find(reports[a.Promoted][a.Level])
	d := deskOf(run, q.Agent, q.Now)
	defer d.spent(ctx)
	if err := d.spare(ctx); err != nil {
		return nil, err
	}
	if err := d.enter(ctx, op, a.Account); err != nil {
		return nil, err
	}
	of, err := d.details(ctx)
	if err != nil {
		return nil, told(err)
	}
	name, theirs := of.Zone, "ORTZ"
	if a.Zone == "utc" {
		name, theirs = "UTC", "UTC"
	}
	zone, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("the ad account's time zone %q: %w", name, err)
	}
	today := q.Now.In(zone)
	start, end, err := a.days(today)
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"timeRange":  map[string]any{"start": start, "end": end, "timeZone": theirs},
		"pagination": map[string]any{"offset": from, "pageSize": rows},
	}
	if a.Campaign != "" {
		body["filters"] = []any{equals("campaignId", json.Number(a.Campaign))}
	}
	answer, err := d.answer(ctx, &call{op: op, query: url.Values{}, body: body})
	if err != nil {
		return nil, err
	}
	head := fmt.Sprintf("%s report of %s, %s to %s, days in %s, amounts in %s", strings.ReplaceAll(a.Level, "_", " "), d.at, start, end, name, of.Currency)
	if end >= today.AddDate(0, 0, -moves).Format(time.DateOnly) {
		head += fmt.Sprintf(". The last %d days may still rise, as Apple learns of installs", moves)
	}
	if start > today.Format(time.DateOnly) {
		return head + ".\nThere are no rows: the days are still to come.", nil
	}
	table, err := a.table(answer, from)
	return head + ".\n" + table, err
}

// days are the first and the last day that a report is of.
func (a reported) days(today time.Time) (start, end string, err error) {
	ago := func(n int) string { return today.AddDate(0, 0, -n).Format(time.DateOnly) }
	switch {
	case a.Range != "" && a.Start+a.End != "":
		return "", "", refuse("Give range, or start and end, and not both.")
	case a.Range == "yesterday":
		return ago(1), ago(1), nil
	case a.Range == "last_28_days":
		return ago(28), ago(1), nil
	case a.Range == "month_to_date":
		return ago(today.Day() - 1), ago(0), nil
	case a.Start+a.End == "":
		return ago(7), ago(1), nil
	case !dayShape().MatchString(a.Start) || !dayShape().MatchString(a.End) || a.End < a.Start:
		return "", "", refuse("start and end are days such as 2026-01-31, and the end is not before the start.")
	}
	return a.Start, a.End, nil
}

// table is a report's rows as text, tabs between the columns, as many as fit an answer.
func (a reported) table(answer []byte, from int) (string, error) {
	var of struct {
		Result struct {
			Rows []struct {
				Metadata map[string]any `json:"metadata"`
				Total    map[string]any `json:"totalMetrics"`
			} `json:"rows"`
		} `json:"result"`
		Pagination struct {
			Total int `json:"totalCount"`
		} `json:"pagination"`
	}
	d := json.NewDecoder(strings.NewReader(string(answer)))
	d.UseNumber()
	if err := d.Decode(&of); err != nil {
		return "", fmt.Errorf("reading Apple's report: %w", err)
	}
	about, counts := rowsOf[a.Level], figures
	if a.Promoted != "app" {
		counts = nil
		for _, c := range figures {
			if c.name != "installs" {
				counts = append(counts, c)
			}
		}
	}
	if len(of.Result.Rows) == 0 {
		return "There are no rows: Apple counted nothing in these days.", nil
	}
	var out strings.Builder
	line := func(cells []string) { out.WriteString(strings.Join(cells, "\t") + "\n") }
	var names []string
	for _, c := range append(append([]column{}, about...), counts...) {
		names = append(names, c.name)
	}
	line(names)
	shown := 0
	for _, row := range of.Result.Rows {
		var cells []string
		for _, c := range about {
			cells = append(cells, inLine(scalar(lookup(row.Metadata, c.path)), 200))
		}
		for _, c := range counts {
			cells = append(cells, scalar(lookup(row.Total, c.path)))
		}
		if out.Len() > 0 && out.Len()+len(strings.Join(cells, "\t")) > piece-1000 {
			break
		}
		line(cells)
		shown++
	}
	total := max(of.Pagination.Total, from+len(of.Result.Rows))
	if from+shown < total {
		fmt.Fprintf(&out, "These are the rows %d to %d of %d. Go on with from %d.\n", from+1, from+shown, total, from+shown)
	}
	return out.String(), nil
}
