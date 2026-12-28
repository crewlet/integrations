package adsense

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/publisher"
)

const (
	usualRows = 200
	mostRows  = 1000

	// pacific is the one other time zone in which Google counts the days.
	pacific = "America/Los_Angeles"
)

var (
	dimensions = strings.Fields(`DATE WEEK MONTH ACCOUNT_NAME AD_CLIENT_ID HOSTED_AD_CLIENT_ID PRODUCT_NAME PRODUCT_CODE
		AD_UNIT_NAME AD_UNIT_ID AD_UNIT_SIZE_NAME AD_UNIT_SIZE_CODE CUSTOM_CHANNEL_NAME CUSTOM_CHANNEL_ID
		HOSTED_CUSTOM_CHANNEL_ID OWNED_SITE_DOMAIN_NAME OWNED_SITE_ID PAGE_URL URL_CHANNEL_NAME URL_CHANNEL_ID
		BUYER_NETWORK_NAME BUYER_NETWORK_ID BID_TYPE_NAME BID_TYPE_CODE CREATIVE_SIZE_NAME CREATIVE_SIZE_CODE DOMAIN_NAME
		DOMAIN_CODE COUNTRY_NAME COUNTRY_CODE PLATFORM_TYPE_NAME PLATFORM_TYPE_CODE TARGETING_TYPE_NAME TARGETING_TYPE_CODE
		TRAFFIC_SOURCE_NAME TRAFFIC_SOURCE_CODE CONTENT_PLATFORM_NAME CONTENT_PLATFORM_CODE AD_PLACEMENT_NAME
		AD_PLACEMENT_CODE REQUESTED_AD_TYPE_NAME REQUESTED_AD_TYPE_CODE SERVED_AD_TYPE_NAME SERVED_AD_TYPE_CODE
		AD_FORMAT_NAME AD_FORMAT_CODE CUSTOM_SEARCH_STYLE_NAME CUSTOM_SEARCH_STYLE_ID DOMAIN_REGISTRANT
		WEBSEARCH_QUERY_STRING OS_TYPE_NAME OS_TYPE_CODE BROWSER_TYPE_NAME BROWSER_TYPE_CODE WEBVIEW_TYPE_NAME
		WEBVIEW_TYPE_CODE`)
	metrics = strings.Fields(`PAGE_VIEWS AD_REQUESTS MATCHED_AD_REQUESTS TOTAL_IMPRESSIONS IMPRESSIONS
		INDIVIDUAL_AD_IMPRESSIONS CLICKS PAGE_VIEWS_SPAM_RATIO AD_REQUESTS_SPAM_RATIO MATCHED_AD_REQUESTS_SPAM_RATIO
		IMPRESSIONS_SPAM_RATIO INDIVIDUAL_AD_IMPRESSIONS_SPAM_RATIO CLICKS_SPAM_RATIO AD_REQUESTS_COVERAGE PAGE_VIEWS_CTR
		AD_REQUESTS_CTR MATCHED_AD_REQUESTS_CTR IMPRESSIONS_CTR INDIVIDUAL_AD_IMPRESSIONS_CTR ACTIVE_VIEW_MEASURABILITY
		ACTIVE_VIEW_VIEWABILITY ACTIVE_VIEW_TIME ESTIMATED_EARNINGS PAGE_VIEWS_RPM AD_REQUESTS_RPM MATCHED_AD_REQUESTS_RPM
		IMPRESSIONS_RPM INDIVIDUAL_AD_IMPRESSIONS_RPM COST_PER_CLICK ADS_PER_IMPRESSION TOTAL_EARNINGS
		WEBSEARCH_RESULT_PAGES FUNNEL_REQUESTS FUNNEL_IMPRESSIONS FUNNEL_CLICKS FUNNEL_RPM`)
)

// report asks for a report of the agent's own making, or for one that somebody saved in AdSense.
func report(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		Account    string   `json:"account"`
		Saved      string   `json:"report"`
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
	id, path, query := reportsSaved, map[string]string{"accountsId": a.Account, "reportsId": a.Saved}, url.Values{}
	if q.Tool == "report" {
		id = reports
		delete(path, "reportsId")
		var err error
		if query, err = asks(a.Metrics, a.Dimensions, a.Filters, a.Order); err != nil {
			return nil, err
		}
		query.Set("limit", strconv.Itoa(limit+1)) // one more says whether there are any
	}
	for name, v := range map[string]string{"currencyCode": a.Currency, "languageCode": a.Language} {
		if v != "" {
			query.Set(name, v)
		}
	}
	call, err := catalog.New(id, path, query, nil)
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
		call.Query.Set("reportingTimeZone", "GOOGLE_TIME_ZONE")
	}
	at, err := time.LoadLocation(zone)
	if err != nil {
		return nil, fmt.Errorf("the time zone of %s: %w", a.Account, err)
	}
	first, last, err := growth.Days(a.Range, a.Start, a.End, q.Now.In(at))
	if err != nil {
		return nil, err
	}
	call.Query.Set("dateRange", "CUSTOM")
	for name, day := range map[string]string{"startDate": first, "endDate": last} {
		on, wrong := time.Parse(time.DateOnly, day)
		if wrong != nil {
			return nil, growth.Refuse("%s is no day of the calendar.", day)
		}
		call.Query.Set(name+".year", strconv.Itoa(on.Year()))
		call.Query.Set(name+".month", strconv.Itoa(int(on.Month())))
		call.Query.Set(name+".day", strconv.Itoa(on.Day()))
	}
	var got result
	if err = growth.Do(ctx, c, http.MethodGet, call.URL()+"?"+call.Query.Encode(), nil, &got); err != nil {
		return nil, told(err, call.Op)
	}
	return fmt.Sprintf("%s to %s, in the time zone %s.\n", first, last, zone) + got.text(limit), nil
}

var part = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^([A-Z_]+)(?:==|!=|=@|!@).`) })

// asks are a report's columns, and which rows it has in which order, as Google takes them.
func asks(m, d, filters, order []string) (url.Values, error) {
	if len(m) == 0 {
		return nil, growth.Refuse("Give at least one of the metrics %s.", strings.Join(metrics, ", "))
	}
	if _, err := publisher.Within("metrics", m, metrics); err != nil {
		return nil, err
	}
	if _, err := publisher.Within("dimensions", d, dimensions); err != nil {
		return nil, err
	}
	for _, one := range filters {
		for _, or := range alternatives(one) {
			if is := part().FindStringSubmatch(or); is == nil || !slices.Contains(dimensions, is[1]) {
				return nil, growth.Refuse("A filter is a dimension, one of == != =@ !@ and a value: COUNTRY_CODE==US. %q is none.", growth.Line(one, 120))
			}
		}
	}
	query := url.Values{"metrics": m}
	for name, v := range map[string][]string{"dimensions": d, "filters": filters} {
		if len(v) > 0 {
			query[name] = v
		}
	}
	for _, one := range order {
		name, way, _ := strings.Cut(strings.TrimSpace(one), " ")
		sign := map[string]string{"": "+", "asc": "+", "desc": "-"}[way]
		if sign == "" || !slices.Contains(m, name) && !slices.Contains(d, name) {
			return nil, growth.Refuse("order has the report's own metrics or dimensions, with desc behind one for the largest first. %q is none.", growth.Line(one, 80))
		}
		query.Add("orderBy", sign+name)
	}
	return query, nil
}

// alternatives are what a filter has between its commas. One in a value is written \,.
func alternatives(filter string) []string {
	var out []string
	start := 0
	for i := 0; i < len(filter); i++ {
		switch filter[i] {
		case '\\':
			i++
		case ',':
			out, start = append(out, filter[start:i]), i+1
		}
	}
	return append(out, filter[start:])
}

// result is a report as Google answers it.
type result struct {
	Total   string `json:"totalMatchedRows"`
	Headers []struct {
		Name     string `json:"name"`
		Type     string `json:"type"`
		Currency string `json:"currencyCode"`
	} `json:"headers"`
	Rows []struct {
		Cells []struct {
			Value string `json:"value"`
		} `json:"cells"`
	} `json:"rows"`
	Warnings []string `json:"warnings"`
}

func (r result) text(limit int) string {
	var out strings.Builder
	var names []string
	money := false
	for _, h := range r.Headers {
		name := growth.Line(h.Name, 80)
		if h.Type == "METRIC_CURRENCY" {
			name, money = name+" ("+growth.Line(h.Currency, 10)+")", true
		}
		names = append(names, name)
	}
	if money {
		out.WriteString("Money is an estimate that Google corrects for some days.\n")
	}
	for _, w := range r.Warnings {
		fmt.Fprintf(&out, "Google says: %s\n", growth.Line(w, 300))
	}
	if len(r.Rows) == 0 {
		out.WriteString("Google has no rows for this.\n")
		return out.String()
	}
	fmt.Fprintln(&out, strings.Join(names, " | "))
	for _, row := range r.Rows[:min(limit, len(r.Rows))] {
		var cells []string
		for _, c := range row.Cells {
			cells = append(cells, growth.Line(c.Value, 400))
		}
		fmt.Fprintln(&out, strings.Join(cells, " | "))
	}
	if len(r.Rows) > limit {
		of := ""
		if r.Total != "" {
			of = ", of " + r.Total
		}
		fmt.Fprintf(&out, "There are more than these %d rows%s. Ask for fewer days, or for less with filters.\n", limit, of)
	}
	return out.String()
}
