package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crewlet/integrations/modules/meta_ads/meta"
	"github.com/crewlet/integrations/sdk/go/module"
)

// column is one of an insight's, and where Meta has it. A row that has nothing there leaves the
// column out for all.
type column struct{ name, field string }

var (
	abouts = []column{
		{"from", "date_start"}, {"to", "date_stop"}, {"campaign_id", "campaign_id"}, {"campaign", "campaign_name"},
		{"ad_set_id", "adset_id"}, {"ad_set", "adset_name"}, {"ad_id", "ad_id"}, {"ad", "ad_name"},
		{"age", "age"}, {"gender", "gender"}, {"country", "country"}, {"publisher_platform", "publisher_platform"},
		{"platform_position", "platform_position"}, {"device_platform", "device_platform"}, {"impression_device", "impression_device"},
	}
	figures = []column{{"spend", "spend"}, {"impressions", "impressions"}, {"clicks", "clicks"}, {"reach", "reach"}}
)

const (
	// mostRows fit an answer, with the longest names cut.
	mostRows = 100

	// atOnce is how many days are read without a report. Meta answers a longer time, a row for
	// each ad and a breakdown more surely as one.
	atOnce = 31

	// settled is for how many days the figures of a day may still change: Meta counts what somebody
	// did up to 28 days after they saw the ad.
	settled = 28

	// again is how long a report is left alone between two looks at it.
	again = 2 * time.Second

	// spareTime is what is kept of a question's minute to read the report and to answer.
	spareTime = 15 * time.Second
)

var dayShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`) })

// wanted is what an agent asks insights of.
type wanted struct {
	Level     string  `json:"level"`
	Range     string  `json:"range"`
	Start     string  `json:"start"`
	End       string  `json:"end"`
	Daily     bool    `json:"daily"`
	Breakdown string  `json:"breakdown"`
	Limit     float64 `json:"limit"`
	After     string  `json:"after"`
	Report    string  `json:"report"`
	Account   string  `json:"account"`
}

// levelsOf are Meta's names of the levels.
var levelsOf = map[string]string{"account": "account", "campaign": "campaign", "ad_set": "adset", "ad": "ad"}

// insights reads what the ads of one ad account brought and cost. A report that Meta is not done
// with in time is not lost: the agent gets its number, and asks for it again.
func insights(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a wanted
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	a.Level = cmp.Or(a.Level, "account")
	limit, err := limitOf(a.Limit, mostRows, mostRows)
	if err != nil {
		return nil, err
	}
	d := deskOf(run, q.Question, q.Agent)
	defer d.leave(ctx)
	if a.Report != "" {
		if !digits().MatchString(a.Report) {
			return nil, refuse("%q is no report's number.", inLine(a.Report, 40))
		}
		op, _ := meta.Find("ad_report_run.get")
		if err = d.place(ctx, &call{op: op, id: a.Report}, a.Account); err != nil {
			return nil, err
		}
		a.Account = d.at
	}
	of, err := d.opens(ctx, a.Account)
	if err != nil {
		return nil, err
	}
	as, err := d.as(ctx, meta.Read, []string{"ads_read"})
	if err != nil {
		return nil, told(err)
	}
	head := fmt.Sprintf("Insights of %s, amounts in %s", of, of.Currency)
	path, with := at(d.at, "insights"), params{}
	if a.Report == "" {
		start, end, days, err := a.days(q.Now, of.Zone)
		if err != nil {
			return nil, err
		}
		head += fmt.Sprintf(", %s to %s, days in %s", start, end, of.Zone)
		with = a.params(start, end)
		if a.Level == "ad" || a.Breakdown != "" || days > atOnce {
			if a.Report, err = d.starts(ctx, as, path, with); err != nil {
				return nil, told(err)
			}
		}
	}
	for {
		if a.Report != "" {
			done, percent, err := d.waits(ctx, as, a.Report, q.Until.Add(-spareTime))
			if err != nil {
				return nil, told(err)
			}
			if !done {
				return fmt.Sprintf("%s.\nMeta is still counting (%s%%). Ask again in a minute, with report %s.", head, cmp.Or(percent, "0"), a.Report), nil
			}
			path, with = at(a.Report, "insights"), params{}
		}
		with["limit"] = limit
		if a.After != "" {
			with["after"] = a.After
		}
		var answer struct {
			Data   []map[string]any `json:"data"`
			Paging paging           `json:"paging"`
		}
		err := d.into(ctx, as, http.MethodGet, path, with, &answer)
		if f, ok := errorOf(err); ok && f.code == codeWrong && f.subcode == tooMuchData && a.Report == "" {
			// It is too much to count while somebody waits, so Meta takes it as a report alone.
			delete(with, "limit")
			delete(with, "after")
			if a.Report, err = d.starts(ctx, as, path, with); err != nil {
				return nil, told(err)
			}
			a.After = ""
			continue
		}
		if err != nil {
			return nil, told(err)
		}
		return a.shown(head, answer.Data, answer.Paging.after(), q.Now, of.Zone), nil
	}
}

// params are what Meta counts by. The figures are those that Ads Manager shows.
func (a wanted) params(start, end string) params {
	level := levelsOf[a.Level]
	fields := "spend,impressions,clicks,reach,actions,date_start,date_stop"
	if level != "account" {
		fields += "," + level + "_id," + level + "_name"
	}
	with := params{"level": level, "fields": fields, "use_unified_attribution_setting": "true",
		"time_range": map[string]any{"since": start, "until": end}}
	if a.Daily {
		with["time_increment"] = "1"
	} else {
		with["sort"] = []any{"spend_descending"}
	}
	if a.Breakdown != "" {
		with["breakdowns"] = a.Breakdown
	}
	return with
}

// days are the first and the last day in the ad account's zone, and how many those are.
func (a wanted) days(now time.Time, zone string) (start, end string, n int, err error) {
	in, err := time.LoadLocation(zone)
	if err != nil {
		return "", "", 0, fmt.Errorf("the ad account's time zone %q: %w", zone, err)
	}
	today := now.In(in)
	ago := func(n int) string { return today.AddDate(0, 0, -n).Format(time.DateOnly) }
	start, end = ago(7), ago(1)
	switch {
	case a.Range != "" && a.Start+a.End != "":
		return "", "", 0, refuse("Give range, or start and end, and not both.")
	case a.Range == "yesterday":
		start = ago(1)
	case a.Range == "last_28_days":
		start = ago(28)
	case a.Range == "month_to_date":
		start, end = ago(today.Day()-1), ago(0)
	case a.Start+a.End != "":
		start, end = a.Start, a.End
	}
	first, err1 := time.Parse(time.DateOnly, start)
	last, err2 := time.Parse(time.DateOnly, end)
	if err1 != nil || err2 != nil || !dayShape().MatchString(start) || !dayShape().MatchString(end) || last.Before(first) {
		return "", "", 0, refuse("start and end are days such as 2026-01-31, and the end is not before the start.")
	}
	return start, end, int(last.Sub(first).Hours()/24) + 1, nil
}

// starts has Meta begin a report, and is its number.
func (d *desk) starts(ctx context.Context, as, path string, with params) (string, error) {
	var answer struct {
		Run text `json:"report_run_id"`
	}
	if err := d.into(ctx, as, http.MethodPost, path, with, &answer); err != nil {
		return "", err
	}
	if !digits().MatchString(string(answer.Run)) {
		return "", fmt.Errorf("a report of Meta's has the number %q", inLine(string(answer.Run), 40))
	}
	return string(answer.Run), nil
}

// waits looks at a report until Meta is done with it, or until there is no more time.
func (d *desk) waits(ctx context.Context, as, report string, until time.Time) (done bool, percent string, err error) {
	for {
		var is struct {
			Status  string `json:"async_status"`
			Percent text   `json:"async_percent_completion"`
		}
		if err := d.into(ctx, as, http.MethodGet, at(report), params{"fields": "async_status,async_percent_completion"}, &is); err != nil {
			return false, "", err
		}
		switch is.Status {
		case "Job Completed":
			return true, "", nil
		case "Job Failed", "Job Skipped":
			return false, "", refuse("Meta gave up on the report. Ask for fewer days, or without the breakdown.")
		}
		if !time.Now().Add(again).Before(until) {
			return false, inLine(string(is.Percent), 10), nil
		}
		select {
		case <-ctx.Done():
			return false, "", ctx.Err()
		case <-time.After(again):
		}
	}
}

// shown are the rows as text, tabs between the columns.
func (a wanted) shown(head string, rows []map[string]any, after string, now time.Time, zone string) string {
	var out strings.Builder
	out.WriteString(head)
	latest := ""
	for _, row := range rows {
		latest = max(latest, scalar(row["date_stop"]))
	}
	if in, err := time.LoadLocation(zone); err == nil && latest > now.In(in).AddDate(0, 0, -settled).Format(time.DateOnly) {
		fmt.Fprintf(&out, ". The last %d days may still change", settled)
	}
	out.WriteString(".\n")
	if len(rows) == 0 {
		out.WriteString("There are no rows: Meta counted nothing in these days.")
		return out.String()
	}
	var columns []column
	for _, c := range abouts {
		if slices.ContainsFunc(rows, func(row map[string]any) bool { return scalar(row[c.field]) != "" }) {
			columns = append(columns, c)
		}
	}
	columns = append(columns, figures...)
	var names []string
	for _, c := range columns {
		names = append(names, c.name)
	}
	out.WriteString(strings.Join(append(names, "app_installs"), "\t") + "\n")
	for _, row := range rows {
		var cells []string
		for _, c := range columns {
			cell := inLine(scalar(row[c.field]), 70)
			if cell == "" && slices.Contains(figures, c) {
				cell = "0"
			}
			cells = append(cells, cell)
		}
		out.WriteString(strings.Join(append(cells, installs(row)), "\t") + "\n")
	}
	if after != "" {
		out.WriteString("There are more. Go on with after " + after)
		if a.Report != "" {
			out.WriteString(" and report " + a.Report)
		} else {
			out.WriteString(", and all else as it was")
		}
		out.WriteString(".\n")
	}
	return out.String()
}

// installs are how often the app was installed, which Meta counts among what people did.
func installs(row map[string]any) string {
	all, _ := row["actions"].([]any)
	for _, one := range all {
		if of, _ := one.(map[string]any); of["action_type"] == "mobile_app_install" {
			if n, err := asInt(of["value"]); err == nil {
				return strconv.FormatInt(n, 10)
			}
		}
	}
	return "0"
}
