package play

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// app is one as Google's reporting names it.
type app struct {
	Package string `json:"packageName"`
	Title   string `json:"displayName"`
}

// search lists the apps that whoever signs with c sees.
func search(ctx context.Context, c *http.Client) ([]app, error) {
	var out []app
	query := url.Values{"pageSize": {"1000"}}
	for {
		var page struct {
			Apps []app  `json:"apps"`
			Next string `json:"nextPageToken"`
		}
		if err := growth.Do(ctx, c, http.MethodGet, reporting+"/v1beta1/apps:search?"+query.Encode(), nil, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Apps...)
		if page.Next == "" || page.Next == query.Get("pageToken") {
			return out, nil
		}
		query.Set("pageToken", page.Next)
	}
}

// apps lists the agent's apps, and which of them its account sees.
func apps(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	if len(q.Agent.Scope) == 0 {
		return nil, held(q.Question, q.Agent).app("")
	}
	all, err := search(ctx, run.HTTP(asQuality))
	if err != nil {
		return nil, growth.Told(err, catalog.At)
	}
	var out strings.Builder
	for _, name := range q.Agent.Scope {
		says := "Google does not show it to your account: it has no build yet, or nobody has invited you, which an administrator sees on the Agents tab"
		if i := slices.IndexFunc(all, func(one app) bool { return one.Package == name }); i >= 0 {
			says = growth.Line(all[i].Title, 200)
		}
		fmt.Fprintf(&out, "%s | %s\n", name, says)
	}
	return out.String(), nil
}

// tracks lists what is on each track of an app.
func tracks(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		App string `json:"app"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	if err := held(q.Question, q.Agent).app(a.App); err != nil {
		return nil, err
	}
	all, err := tracksOf(ctx, run.HTTP(asAgent), a.App)
	if err != nil {
		return nil, growth.Told(err, catalog.At)
	}
	var out strings.Builder
	for _, track := range all {
		fmt.Fprintf(&out, "%s\n", growth.Line(fmt.Sprint(track["track"]), 100))
		releases := releasesOf(track)
		if len(releases) == 0 {
			out.WriteString("  no release\n")
		}
		for _, one := range releases {
			parts := []string{inWords(one)}
			if name, _ := one["name"].(string); name != "" {
				parts = append(parts, "called "+growth.Line(name, 100))
			}
			if in := countriesOf(one); in != "" {
				parts = append(parts, "in "+growth.Line(in, 300))
			}
			if priority := one["inAppUpdatePriority"]; priority != nil {
				parts = append(parts, fmt.Sprintf("update priority %v", priority))
			}
			fmt.Fprintf(&out, "  %s\n", strings.Join(parts, " | "))
			notes := notesOf(one)
			for _, language := range languages(notes) {
				fmt.Fprintf(&out, "    %s: %s\n", growth.Line(language, 40), growth.Line(notes[language], mostNotes))
			}
		}
	}
	return cmp.Or(cut(out.String(), "Read one with read, edits.tracks.get and its track."), "The app has no track."), nil
}

// tracksOf are an app's tracks, read in an edit that is thrown away.
func tracksOf(ctx context.Context, c *http.Client, app string) ([]map[string]any, error) {
	var got struct {
		Tracks []map[string]any `json:"tracks"`
	}
	err := inEdit(ctx, c, app, func(edit string) error {
		return growth.Do(ctx, c, http.MethodGet, editsOf(app)+"/"+url.PathEscape(edit)+"/tracks", nil, &got)
	})
	return got.Tracks, err
}

// cut is text in whole lines, as many as one answer has, and how to have the others.
func cut(text, others string) string {
	if len(text) <= mostText {
		return text
	}
	return text[:strings.LastIndexByte(text[:mostText], '\n')+1] + "There is more than fits here. " + others + "\n"
}

// read makes any call that only reads.
func read(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a growth.Asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	h := held(q.Question, q.Agent)
	call, in, err := h.asked(a, q.Tool)
	if err != nil {
		return nil, err
	}
	r := growth.Reading{Call: call, From: a.From}
	switch call.Op.ID {
	case inReporting + "apps.search":
		r.Cut = func(answer any) (any, error) {
			return only(answer, "apps", func(one map[string]any) bool { return slices.Contains(h.apps, fmt.Sprint(one["packageName"])) }), nil
		}
	case "storage.objects.list":
		r.Cut = func(answer any) (any, error) {
			return only(answer, "items", func(one map[string]any) bool { return h.object(fmt.Sprint(one["name"])) == nil }), nil
		}
	}
	if call.Op.As == asBucket {
		if err = readable(q.Question); err != nil {
			return nil, err
		}
		r.Told = func(err error) error { return unread(err, q.Question) }
	}
	if !staged(call.Op) {
		return catalog.Read(ctx, run, r)
	}
	r.Told = func(err error) error { return err } // so inEdit sees what Google said
	var text string
	c := run.HTTP(asAgent)
	err = inEdit(ctx, c, in, func(edit string) (err error) {
		r.Call.Path["editId"] = edit
		text, err = catalog.Read(ctx, run, r)
		return err
	})
	return text, growth.Told(err, catalog.At)
}

// only is an answer with those of its list that may stay.
func only(answer any, field string, stays func(map[string]any) bool) any {
	of, _ := answer.(map[string]any)
	list, _ := of[field].([]any)
	of[field] = slices.DeleteFunc(list, func(v any) bool {
		one, _ := v.(map[string]any)
		return !stays(one)
	})
	return of
}

// tryChanges puts changes in an edit, has Google say whether it would take them, and throws the
// edit away. Nothing in an edit takes effect before it is committed.
func tryChanges(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a asking
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	calls, in, err := held(q.Question, q.Agent).calls(a, "change")
	if err != nil {
		return nil, err
	}
	if !staged(calls[0].Op) {
		return nil, growth.Refuse("%s is not made in an edit, so Google can't try it.", calls[0].Op.ID)
	}
	c := run.HTTP(asAgent)
	at := 0
	err = inEdit(ctx, c, in, func(edit string) error {
		for i, call := range calls {
			at = i + 1
			one := *call
			one.Path = within(call.Path, edit)
			if refused := growth.Make(ctx, c, &one, nil); refused != nil {
				return refused
			}
		}
		at = 0
		return growth.Do(ctx, c, http.MethodPost, editsOf(in)+"/"+url.PathEscape(edit)+":validate", nil, nil)
	})
	f, is := errors.AsType[*growth.Fault](err)
	switch {
	case no(err) && is && at > 0:
		return fmt.Sprintf("Google does not take change %d, %s: %s\nNothing was changed.", at, calls[at-1].Op.ID, cmp.Or(f.Said, "it gives no reason")), nil
	case no(err) && is:
		return fmt.Sprintf("Google does not take these changes together: %s\nNothing was changed.", cmp.Or(f.Said, "it gives no reason")), nil
	case err != nil:
		return nil, growth.Told(err, catalog.At)
	}
	return "Google would take this. Nothing was changed: make it with change.", nil
}

// metrics are the sets of an app's vitals, each by the method that reads it.
var metrics = map[string]string{
	"anrRate":                     "vitals.anrrate.query",
	"anonRssAndSwapMemoryUsage":   "vitals.anonrssandswapmemoryusage.query",
	"bitmapMemoryUsage":           "vitals.bitmapmemoryusage.query",
	"crashRate":                   "vitals.crashrate.query",
	"errorCount":                  "vitals.errors.counts.query",
	"excessiveWakeupRate":         "vitals.excessivewakeuprate.query",
	"lmkRate":                     "vitals.lmkrate.query",
	"slowRenderingRate":           "vitals.slowrenderingrate.query",
	"slowStartRate":               "vitals.slowstartrate.query",
	"stuckBackgroundWakelockRate": "vitals.stuckbackgroundwakelockrate.query",
}

// hourly are the sets that Google counts by the hour too.
var hourly = []string{"anrRate", "crashRate", "errorCount"}

const (
	pacific   = "America/Los_Angeles" // where Google Play's days are
	usualRows = 200
	mostRows  = 1000
)

// vitals reads how an app does on its users' devices.
func vitals(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		App        string   `json:"app"`
		Set        string   `json:"metric_set"`
		Metrics    []string `json:"metrics"`
		Dimensions []string `json:"dimensions"`
		Hourly     bool     `json:"hourly"`
		Start      string   `json:"start"`
		End        string   `json:"end"`
		Filter     string   `json:"filter"`
		Limit      float64  `json:"limit"`
		Page       string   `json:"page"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	limit := int(a.Limit)
	switch {
	case metrics[a.Set] == "":
		return nil, growth.Refuse("metric_set is one of %s.", strings.Join(slices.Sorted(maps.Keys(metrics)), ", "))
	case len(a.Metrics) == 0:
		return nil, growth.Refuse("Give at least one of the set's metrics, such as crashRate.")
	case a.Hourly && !slices.Contains(hourly, a.Set):
		return nil, growth.Refuse("Google counts %s by the hour, and no other.", strings.Join(hourly, ", "))
	case limit == 0:
		limit = usualRows
	case limit < 0 || limit > mostRows:
		return nil, growth.Refuse("limit is 1 to %d.", mostRows)
	}
	period, zone := "DAILY", pacific
	if a.Hourly {
		period, zone = "HOURLY", "UTC"
	}
	at, err := time.LoadLocation(zone)
	if err != nil {
		return nil, err
	}
	// Google is a day behind with these, so the usual days end with the one before yesterday.
	start, end, err := growth.Days("", a.Start, a.End, q.Now.In(at).AddDate(0, 0, -1))
	if err != nil {
		return nil, err
	}
	first, err := time.Parse(time.DateOnly, start)
	if err != nil {
		return nil, growth.Refuse("%s is no day of the calendar.", start)
	}
	last, err := time.Parse(time.DateOnly, end)
	if err != nil {
		return nil, growth.Refuse("%s is no day of the calendar.", end)
	}
	day := func(t time.Time) map[string]any {
		return map[string]any{"year": t.Year(), "month": int(t.Month()), "day": t.Day(), "timeZone": map[string]any{"id": zone}}
	}
	body := map[string]any{
		// Google counts up to the end, and not that day itself.
		"timelineSpec": map[string]any{"aggregationPeriod": period, "startTime": day(first), "endTime": day(last.AddDate(0, 0, 1))},
		"metrics":      a.Metrics, "pageSize": limit,
	}
	if len(a.Dimensions) > 0 {
		body["dimensions"] = a.Dimensions
	}
	for field, v := range map[string]string{"filter": a.Filter, "pageToken": a.Page} {
		if v != "" {
			body[field] = v
		}
	}
	call, err := catalog.New(inReporting+metrics[a.Set], map[string]string{"appsId": a.App}, nil, body)
	if call, _, err = held(q.Question, q.Agent).made(call, err); err != nil {
		return nil, err
	}
	var got measured
	if err = growth.Make(ctx, run.HTTP(call.Op.As), call, &got); err != nil {
		return nil, growth.Told(err, catalog.At)
	}
	return fmt.Sprintf("%s of %s, %s to %s, in the time zone %s\n", a.Set, a.App, start, end, zone) + got.text(a.Metrics, a.Dimensions, a.Hourly), nil
}

// measured is a report of vitals as Google answers it.
type measured struct {
	Rows []struct {
		Start struct {
			Year  int         `json:"year"`
			Month int         `json:"month"`
			Day   int         `json:"day"`
			Hours json.Number `json:"hours"`
		} `json:"startTime"`
		Dimensions []struct {
			Name  string `json:"dimension"`
			Text  string `json:"stringValue"`
			Whole string `json:"int64Value"`
			Label string `json:"valueLabel"`
		} `json:"dimensions"`
		Metrics []struct {
			Name  string `json:"metric"`
			Value struct {
				Value string `json:"value"`
			} `json:"decimalValue"`
		} `json:"metrics"`
	} `json:"rows"`
	Next string `json:"nextPageToken"`
}

func (m measured) text(metrics, dimensions []string, hourly bool) string {
	if len(m.Rows) == 0 {
		return "Google has no rows for this. It leaves out what too few users had.\n"
	}
	var out strings.Builder
	fmt.Fprintln(&out, strings.Join(slices.Concat([]string{"day"}, dimensions, metrics), " | "))
	for _, row := range m.Rows {
		day := fmt.Sprintf("%04d-%02d-%02d", row.Start.Year, row.Start.Month, row.Start.Day)
		if hourly {
			day += fmt.Sprintf(" %02s:00", cmp.Or(row.Start.Hours.String(), "0"))
		}
		cells := []string{day}
		for _, name := range dimensions {
			value := ""
			for _, d := range row.Dimensions {
				if d.Name == name {
					value = cmp.Or(d.Text, d.Whole)
					if d.Label != "" && d.Label != value {
						value += " (" + d.Label + ")"
					}
				}
			}
			cells = append(cells, growth.Line(value, 200))
		}
		for _, name := range metrics {
			value := ""
			for _, one := range row.Metrics {
				if one.Name == name {
					value = one.Value.Value
				}
			}
			cells = append(cells, growth.Line(value, 60))
		}
		fmt.Fprintln(&out, strings.Join(cells, " | "))
	}
	if m.Next != "" && out.Len() <= mostText {
		fmt.Fprintf(&out, "There are more rows: go on with page %s\n", m.Next)
	}
	return cut(out.String(), "Ask for fewer days, or for fewer rows with limit.")
}
