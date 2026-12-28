package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// propertiesTool lists the agent's properties, each with its account.
func propertiesTool(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	if len(q.Agent.Scope) == 0 {
		return nil, growth.Refuse("You have no property. An administrator gives you one on the Agents tab.")
	}
	all, err := known(ctx, run.HTTP(asReader))
	if err != nil {
		return nil, growth.Told(err, catalog.At)
	}
	var out strings.Builder
	for _, id := range q.Agent.Scope {
		p, there := all[id]
		if !there {
			fmt.Fprintf(&out, "%s | your account is not a user of it yet, and an administrator sees on the Agents tab whom to add\n", id)
			continue
		}
		fmt.Fprintf(&out, "%s | %s | in the account %s (%s)\n", id, growth.Line(p.Name, 120), growth.Line(p.AccountName, 120), p.Account)
	}
	return out.String(), nil
}

// report is what a report is asked with.
type report struct {
	Property   string   `json:"property"`
	Range      string   `json:"range"`
	Start      string   `json:"start"`
	End        string   `json:"end"`
	Metrics    []string `json:"metrics"`
	Dimensions []string `json:"dimensions"`
	Filters    []string `json:"filters"`
	Order      string   `json:"order"`
	Limit      float64  `json:"limit"`
	From       float64  `json:"from"`
}

const (
	usualRows = 200
	mostRows  = 1000
)

// ranges are the days of a report in Google's own words, which it counts in the property's time
// zone. That zone is not known here.
var ranges = map[string][2]string{
	"":             {"28daysAgo", "yesterday"},
	"yesterday":    {"yesterday", "yesterday"},
	"last_7_days":  {"7daysAgo", "yesterday"},
	"last_28_days": {"28daysAgo", "yesterday"},
	"last_90_days": {"90daysAgo", "yesterday"},
}

var day = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}|\d{1,4}daysAgo|yesterday|today)$`)
})

func (r report) days() (map[string]any, error) {
	from := ranges[r.Range]
	if r.Start+r.End != "" {
		if r.Range != "" || !day().MatchString(r.Start) || !day().MatchString(r.End) {
			return nil, growth.Refuse("Give range, or start and end: each a day such as 2026-01-31, or today, yesterday or 7daysAgo.")
		}
		from = [2]string{r.Start, r.End}
	}
	return map[string]any{"startDate": from[0], "endDate": from[1]}, nil
}

// runReport reads how a property did over some days.
func runReport(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var r report
	if err := json.Unmarshal(q.Args, &r); err != nil {
		return nil, err
	}
	days, err := r.days()
	if err != nil {
		return nil, err
	}
	body := map[string]any{"dateRanges": []any{days}}
	if r.From < 0 {
		return nil, growth.Refuse("from is not below 0.")
	}
	if r.From > 0 {
		body["offset"] = int(r.From)
	}
	return r.run(ctx, run, q, "analyticsdata.properties.runReport", body)
}

// runRealtime reads what happens in a property now.
func runRealtime(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var r report
	if err := json.Unmarshal(q.Args, &r); err != nil {
		return nil, err
	}
	return r.run(ctx, run, q, "analyticsdata.properties.runRealtimeReport", map[string]any{})
}

// table is a report as Google answers it.
type table struct {
	Dimensions []heading `json:"dimensionHeaders"`
	Metrics    []heading `json:"metricHeaders"`
	Rows       []struct {
		Dimensions []cell `json:"dimensionValues"`
		Metrics    []cell `json:"metricValues"`
	} `json:"rows"`
	Count    int `json:"rowCount"`
	Metadata struct {
		Currency    string `json:"currencyCode"`
		TimeZone    string `json:"timeZone"`
		Thresholded bool   `json:"subjectToThresholding"`
		Other       bool   `json:"dataLossFromOtherRow"`
		Sampled     []any  `json:"samplingMetadatas"`
		Empty       string `json:"emptyReason"`
	} `json:"metadata"`
	Quota map[string]struct {
		Remaining int `json:"remaining"`
	} `json:"propertyQuota"`
}

type heading struct {
	Name string `json:"name"`
}

type cell struct {
	Value string `json:"value"`
}

func (r report) run(ctx context.Context, run *module.Run, q module.ToolQuestion, id string, body map[string]any) (any, error) {
	limit := int(r.Limit)
	switch {
	case limit == 0:
		limit = usualRows
	case limit < 0 || limit > mostRows:
		return nil, growth.Refuse("limit is 1 to %d.", mostRows)
	}
	body["limit"], body["returnPropertyQuota"] = limit, true
	body["metrics"], body["dimensions"] = names(r.Metrics), names(r.Dimensions)
	if err := r.filter(body); err != nil {
		return nil, err
	}
	if err := r.order(body); err != nil {
		return nil, err
	}
	call, err := catalog.New(id, map[string]string{"propertiesId": r.Property}, nil, body)
	if call, _, err = made(ctx, run, q.Agent.Scope, call, err); err != nil {
		return nil, err
	}
	var got table
	if err = growth.Do(ctx, run.HTTP(call.Op.As), call.Op.Method, call.URL(), body, &got); err != nil {
		return nil, growth.Told(err, catalog.At)
	}
	return got.text(int(r.From)), nil
}

func names(of []string) []any {
	out := []any{}
	for _, name := range of {
		out = append(out, map[string]any{"name": name})
	}
	return out
}

// text is a report as an agent reads it, with what Google says about how good it is.
func (t table) text(from int) string {
	var out strings.Builder
	say := func(when bool, format string, args ...any) {
		if when {
			fmt.Fprintf(&out, format+"\n", args...)
		}
	}
	m := t.Metadata
	say(m.TimeZone != "", "Days are those of %s.", m.TimeZone)
	say(m.Currency != "", "Money is in %s.", m.Currency)
	say(m.Thresholded, "Google leaves out rows with so few users that one could be recognised.")
	say(len(m.Sampled) > 0, "The figures are estimated from a sample.")
	say(m.Other, "Google put the rarest rows together as (other).")
	if len(t.Rows) == 0 {
		out.WriteString("Google has no rows for this")
		if m.Empty != "" {
			out.WriteString(": " + growth.Line(m.Empty, 200))
		}
		out.WriteString(".\n")
		return out.String()
	}
	var head []string
	for _, h := range slices.Concat(t.Dimensions, t.Metrics) {
		head = append(head, h.Name)
	}
	fmt.Fprintln(&out, strings.Join(head, " | "))
	for _, row := range t.Rows {
		var cells []string
		for _, c := range slices.Concat(row.Dimensions, row.Metrics) {
			cells = append(cells, growth.Line(c.Value, 500))
		}
		fmt.Fprintln(&out, strings.Join(cells, " | "))
	}
	next := from + len(t.Rows)
	say(next < t.Count, "This is %d to %d of %d rows: go on with from %d.", from+1, next, t.Count, next)
	if left, is := t.Quota["tokensPerDay"]; is {
		say(true, "The property has %d of Google's tokens left today, and %d this hour.", left.Remaining, t.Quota["tokensPerHour"].Remaining)
	}
	return out.String()
}

// How a filter compares, and what the Data API calls it. A dimension is a text and a metric a
// number.
var (
	texts = map[string]string{
		"equals": "EXACT", "contains": "CONTAINS", "beginsWith": "BEGINS_WITH", "endsWith": "ENDS_WITH", "matches": "PARTIAL_REGEXP",
		"notEquals": "EXACT", "notContains": "CONTAINS", "notMatches": "PARTIAL_REGEXP",
	}
	numbers = map[string]string{
		"is": "EQUAL", "above": "GREATER_THAN", "atLeast": "GREATER_THAN_OR_EQUAL", "below": "LESS_THAN", "atMost": "LESS_THAN_OR_EQUAL",
	}
)

// filter puts the filters into a body, all of which hold: those of a metric, which compare a
// number, and those of a dimension.
func (r report) filter(body map[string]any) error {
	var dimensions, metrics []any
	for _, one := range r.Filters {
		name, rest, _ := strings.Cut(strings.TrimSpace(one), " ")
		how, value, _ := strings.Cut(strings.TrimSpace(rest), " ")
		value = strings.TrimSpace(value)
		n, bad := strconv.ParseFloat(value, 64)
		switch {
		case name != "" && value != "" && texts[how] != "":
			f := map[string]any{"filter": map[string]any{"fieldName": name, "stringFilter": map[string]any{"matchType": texts[how], "value": value}}}
			if strings.HasPrefix(how, "not") {
				f = map[string]any{"notExpression": f}
			}
			dimensions = append(dimensions, f)
		case name != "" && numbers[how] != "" && bad == nil:
			metrics = append(metrics, map[string]any{"filter": map[string]any{"fieldName": name,
				"numericFilter": map[string]any{"operation": numbers[how], "value": map[string]any{"doubleValue": n}}}})
		default:
			return growth.Refuse("A filter is a dimension with equals, contains, beginsWith, endsWith, matches, notEquals, notContains or notMatches and a text, "+
				"or a metric with is, above, atLeast, below or atMost and a number: country equals Germany, sessions above 100. %q is neither.", growth.Line(one, 120))
		}
	}
	for field, all := range map[string][]any{"dimensionFilter": dimensions, "metricFilter": metrics} {
		if len(all) > 0 {
			body[field] = map[string]any{"andGroup": map[string]any{"expressions": all}}
		}
	}
	return nil
}

// order puts into a body which column the rows go by.
func (r report) order(body map[string]any) error {
	if r.Order == "" {
		return nil
	}
	name, way, _ := strings.Cut(strings.TrimSpace(r.Order), " ")
	by := map[string]any{}
	switch {
	case slices.Contains(r.Metrics, name):
		by["metric"] = map[string]any{"metricName": name}
	case slices.Contains(r.Dimensions, name):
		by["dimension"] = map[string]any{"dimensionName": name}
	default:
		return growth.Refuse("order is one of the report's own metrics or dimensions, with desc behind it for the largest first. %q is none.", growth.Line(name, 80))
	}
	switch way {
	case "desc":
		by["desc"] = true
	case "", "asc":
	default:
		return growth.Refuse("order ends in asc or desc, and not in %q.", growth.Line(way, 40))
	}
	body["orderBys"] = []any{by}
	return nil
}
