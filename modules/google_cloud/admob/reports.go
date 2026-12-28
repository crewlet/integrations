package admob

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/publisher"
)

const (
	usualRows = 200
	mostRows  = 1000

	// mostDays is how many a report of campaigns can have.
	mostDays = 30

	// pacific is the one other time zone in which Google counts the days.
	pacific = "America/Los_Angeles"
)

// report is one of Google's three, and what it can be asked for.
type report struct {
	id                  string
	dimensions, metrics []string
}

var (
	network = report{reportsNetwork,
		[]string{"DATE", "MONTH", "WEEK", "AD_UNIT", "APP", "AD_TYPE", "COUNTRY", "FORMAT", "PLATFORM", "MOBILE_OS_VERSION", "GMA_SDK_VERSION", "APP_VERSION_NAME", "SERVING_RESTRICTION"},
		[]string{"AD_REQUESTS", "CLICKS", "ESTIMATED_EARNINGS", "IMPRESSIONS", "IMPRESSION_CTR", "IMPRESSION_RPM", "MATCHED_REQUESTS", "MATCH_RATE", "SHOW_RATE"}}
	mediation = report{reportsAll,
		[]string{"DATE", "MONTH", "WEEK", "AD_SOURCE", "AD_SOURCE_INSTANCE", "AD_UNIT", "APP", "MEDIATION_GROUP", "COUNTRY", "FORMAT", "PLATFORM", "MOBILE_OS_VERSION", "GMA_SDK_VERSION", "APP_VERSION_NAME", "SERVING_RESTRICTION"},
		[]string{"AD_REQUESTS", "CLICKS", "ESTIMATED_EARNINGS", "IMPRESSIONS", "IMPRESSION_CTR", "MATCHED_REQUESTS", "MATCH_RATE", "OBSERVED_ECPM", "AD_LOAD_LATENCY"}}
	campaign = report{reportsAds,
		[]string{"DATE", "CAMPAIGN_ID", "CAMPAIGN_NAME", "AD_ID", "AD_NAME", "PLACEMENT_ID", "PLACEMENT_NAME", "PLACEMENT_PLATFORM", "COUNTRY", "FORMAT"},
		[]string{"IMPRESSIONS", "CLICKS", "CLICK_THROUGH_RATE", "INSTALLS", "ESTIMATED_COST", "AVERAGE_CPI", "INTERACTIONS"}}
)

// estimates are the metrics of money, which Google corrects later.
var estimates = []string{"ESTIMATED_EARNINGS", "IMPRESSION_RPM", "OBSERVED_ECPM", "ESTIMATED_COST", "AVERAGE_CPI"}

// asked is what an agent gives for a report.
type asked struct {
	Account    string   `json:"account"`
	Metrics    []string `json:"metrics"`
	Dimensions []string `json:"dimensions"`
	Range      string   `json:"range"`
	Start      string   `json:"start"`
	End        string   `json:"end"`
	Filters    []string `json:"filters"`
	Order      []string `json:"order"`
	Currency   string   `json:"currency"`
	Pacific    bool     `json:"pacific"`
	Language   string   `json:"language"`
	Limit      float64  `json:"limit"`
}

// within is all of these as Google takes a list, and refuses one that is not among them.
func within(what string, all, of []string) ([]any, error) {
	out := []any{}
	for _, one := range all {
		if !slices.Contains(of, one) {
			return nil, growth.Refuse("%s takes %s, and %q is none.", what, strings.Join(of, ", "), growth.Line(one, 60))
		}
		out = append(out, one)
	}
	return out, nil
}

// run asks for the report, and is it as a table.
func (r report) run(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	limit := int(a.Limit)
	switch {
	case limit == 0:
		limit = usualRows
	case limit < 0 || limit > mostRows:
		return nil, growth.Refuse("limit is 1 to %d.", mostRows)
	}
	spec, err := r.spec(a, limit)
	if err != nil {
		return nil, err
	}
	call, err := catalog.New(r.id, map[string]string{"accountsId": a.Account}, nil, map[string]any{"reportSpec": spec})
	if call, err = made(q.Agent.Scope, call, err); err != nil {
		return nil, err
	}
	c := run.HTTP(publisher.Auth)
	of, err := account(ctx, c, a.Account)
	if err != nil {
		return nil, told(err, call.Op)
	}
	zone := of.TimeZone
	if a.Pacific {
		zone = pacific
		spec["timeZone"] = zone
	}
	at, err := time.LoadLocation(zone)
	if err != nil {
		return nil, fmt.Errorf("the time zone of %s: %w", a.Account, err)
	}
	first, last, err := growth.Days(a.Range, a.Start, a.End, q.Now.In(at))
	if err != nil {
		return nil, err
	}
	from, to, err := span(first, last)
	if err != nil {
		return nil, err
	}
	if r.id == reportsAds && to.Sub(from) >= mostDays*24*time.Hour {
		return nil, growth.Refuse("A report of campaigns has %d days at the most.", mostDays)
	}
	spec["dateRange"] = map[string]any{"startDate": date(from), "endDate": date(to)}
	// tidy has made a copy of the spec, so the call takes what came to it since.
	call.Body = map[string]any{"reportSpec": spec}

	got, err := r.ask(ctx, c, call)
	if err != nil {
		return nil, told(err, call.Op)
	}
	t := table{of: a, days: fmt.Sprintf("%s to %s, in the time zone %s", first, last, zone), currency: of.Currency, limit: limit}
	for _, m := range got {
		t.take(m)
	}
	return t.text(), nil
}

// span is both days as times in one zone without a summer's hour, so that days can be counted.
func span(first, last string) (from, to time.Time, err error) {
	if from, err = time.Parse(time.DateOnly, first); err == nil {
		to, err = time.Parse(time.DateOnly, last)
	}
	if err != nil {
		err = growth.Refuse("%s to %s are no days of the calendar.", first, last)
	}
	return from, to, err
}

func date(day time.Time) map[string]any {
	return map[string]any{"year": day.Year(), "month": int(day.Month()), "day": day.Day()}
}

// spec is what the report is asked with, but for its days.
func (r report) spec(a asked, limit int) (map[string]any, error) {
	if len(a.Metrics) == 0 {
		return nil, growth.Refuse("Give at least one of the metrics %s.", strings.Join(r.metrics, ", "))
	}
	metrics, err := within("metrics", a.Metrics, r.metrics)
	if err != nil {
		return nil, err
	}
	dimensions, err := within("dimensions", a.Dimensions, r.dimensions)
	if err != nil {
		return nil, err
	}
	spec := map[string]any{"metrics": metrics, "dimensions": dimensions}
	if r.id == reportsAds {
		if a.Language != "" {
			spec["languageCode"] = a.Language
		}
		return spec, nil
	}
	spec["maxReportRows"] = limit + 1 // one more says whether there are any
	var filters, order []any
	for _, one := range a.Filters {
		name, values, is := strings.Cut(one, "=")
		if name = strings.TrimSpace(name); !is || strings.TrimSpace(values) == "" || !slices.Contains(r.dimensions, name) {
			return nil, growth.Refuse("A filter is a dimension and what it has to be, any of them: COUNTRY=US,CA. %q is none.", growth.Line(one, 120))
		}
		has := []any{}
		for _, v := range strings.Split(values, ",") {
			has = append(has, strings.TrimSpace(v))
		}
		filters = append(filters, map[string]any{"dimension": name, "matchesAny": map[string]any{"values": has}})
	}
	for _, one := range a.Order {
		name, way, _ := strings.Cut(strings.TrimSpace(one), " ")
		by := map[string]any{"order": "ASCENDING"}
		switch {
		case way == "desc":
			by["order"] = "DESCENDING"
		case way != "" && way != "asc":
			return nil, growth.Refuse("order ends in asc or desc, and not in %q.", growth.Line(way, 40))
		}
		switch {
		case slices.Contains(a.Metrics, name):
			by["metric"] = name
		case slices.Contains(a.Dimensions, name):
			by["dimension"] = name
		default:
			return nil, growth.Refuse("order has the report's own metrics or dimensions, with desc behind one for the largest first. %q is none.", growth.Line(name, 80))
		}
		order = append(order, by)
	}
	words := map[string]any{}
	if a.Currency != "" {
		words["currencyCode"] = a.Currency
	}
	if a.Language != "" {
		words["languageCode"] = a.Language
	}
	for name, v := range map[string][]any{"dimensionFilters": filters, "sortConditions": order} {
		if len(v) > 0 {
			spec[name] = v
		}
	}
	if len(words) > 0 {
		spec["localizationSettings"] = words
	}
	return spec, nil
}

// message is a part of a report: what it was asked for, a row, or what there is to know of it.
type message struct {
	Header *struct {
		Words struct {
			Currency string `json:"currencyCode"`
		} `json:"localizationSettings"`
	} `json:"header"`
	Row    *row `json:"row"`
	Footer *struct {
		Warnings []struct {
			Said string `json:"description"`
		} `json:"warnings"`
	} `json:"footer"`
}

type row struct {
	Dimensions map[string]struct {
		Value string `json:"value"`
		Label string `json:"displayLabel"`
	} `json:"dimensionValues"`
	Metrics map[string]struct {
		Whole  string      `json:"integerValue"`
		Rate   json.Number `json:"doubleValue"`
		Micros string      `json:"microsValue"`
	} `json:"metricValues"`
}

// ask reads the report. That of the campaigns is one answer with all rows, and the others are a
// list of messages.
func (r report) ask(ctx context.Context, c *http.Client, call *growth.Call) ([]message, error) {
	var out []message
	if r.id != reportsAds {
		err := growth.Do(ctx, c, call.Op.Method, call.URL(), call.Body, &out)
		return out, err
	}
	var all struct {
		Rows []row `json:"rows"`
	}
	err := growth.Do(ctx, c, call.Op.Method, call.URL(), call.Body, &all)
	for i := range all.Rows {
		out = append(out, message{Row: &all.Rows[i]})
	}
	return out, err
}

// table is a report as an agent reads it.
type table struct {
	of             asked
	days, currency string
	limit          int
	rows           []*row
	warnings       []string
}

func (t *table) take(m message) {
	if m.Header != nil && m.Header.Words.Currency != "" {
		t.currency = m.Header.Words.Currency
	}
	if m.Row != nil {
		t.rows = append(t.rows, m.Row)
	}
	if m.Footer != nil {
		for _, w := range m.Footer.Warnings {
			t.warnings = append(t.warnings, growth.Line(w.Said, 300))
		}
	}
}

func (t *table) text() string {
	var out strings.Builder
	fmt.Fprintf(&out, "%s.\n", t.days)
	if slices.ContainsFunc(t.of.Metrics, func(m string) bool { return slices.Contains(estimates, m) }) {
		fmt.Fprintf(&out, "Money is in %s, and an estimate that Google corrects for some days.\n", t.currency)
	}
	for _, w := range t.warnings {
		fmt.Fprintf(&out, "Google says: %s\n", w)
	}
	if len(t.rows) == 0 {
		out.WriteString("Google has no rows for this.\n")
		return out.String()
	}
	fmt.Fprintln(&out, strings.Join(slices.Concat(t.of.Dimensions, t.of.Metrics), " | "))
	for i, r := range t.rows {
		if i == t.limit {
			fmt.Fprintf(&out, "There are more than these %d rows. Ask for fewer days, or for less with filters.\n", t.limit)
			break
		}
		var cells []string
		for _, name := range t.of.Dimensions {
			v := r.Dimensions[name]
			switch day, err := time.Parse("20060102", v.Value); {
			case err == nil && (name == "DATE" || name == "WEEK"):
				v.Value = day.Format(time.DateOnly)
			case v.Label != "" && v.Label != v.Value:
				v.Value = growth.Line(v.Label, 200) + " (" + v.Value + ")"
			}
			cells = append(cells, growth.Line(v.Value, 400))
		}
		for _, name := range t.of.Metrics {
			v := r.Metrics[name]
			switch {
			case v.Micros != "":
				cells = append(cells, money(v.Micros))
			case v.Whole != "":
				cells = append(cells, v.Whole)
			default:
				cells = append(cells, v.Rate.String())
			}
		}
		fmt.Fprintln(&out, strings.Join(cells, " | "))
	}
	return out.String()
}

// money is an amount in millionths as a decimal, without a float that would round it.
func money(micros string) string {
	sign, digits := "", micros
	if strings.HasPrefix(micros, "-") {
		sign, digits = "-", micros[1:]
	}
	digits = strings.Repeat("0", max(0, 7-len(digits))) + digits
	i := len(digits) - 6
	return strings.TrimSuffix(sign+digits[:i]+"."+strings.TrimRight(digits[i:], "0"), ".")
}
