package searchconsole

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// permissions are what Google calls a user's rights at a property, and what people do.
var permissions = map[string]string{
	"siteOwner": owner, "siteFullUser": full, "siteRestrictedUser": restricted, "siteUnverifiedUser": "a user who has not verified it",
}

// listed are the properties of one account at Google, each with its right there.
func listed(ctx context.Context, c *http.Client) (map[string]string, error) {
	var got struct {
		Sites []struct {
			URL   string `json:"siteUrl"`
			Right string `json:"permissionLevel"`
		} `json:"siteEntry"`
	}
	if err := growth.Do(ctx, c, http.MethodGet, sites, nil, &got); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, one := range got.Sites {
		out[one.URL] = one.Right
	}
	return out, nil
}

// sitesTool lists the agent's properties and what its account is there.
func sitesTool(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	if len(q.Agent.Scope) == 0 {
		return nil, holds(nil, "")
	}
	has, err := listed(ctx, run.HTTP(asReader))
	if err != nil {
		return nil, growth.Told(err, catalog.At)
	}
	var out strings.Builder
	for _, site := range q.Agent.Scope {
		right := "your account is not a user of it yet, and an administrator sees on the Agents tab whom to add"
		if has[site] != "" {
			right = permissions[has[site]]
		}
		fmt.Fprintf(&out, "%s | %s\n", site, right)
	}
	return out.String(), nil
}

// read makes any call that only reads.
func read(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a growth.Asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	call, _, err := asked(a, q.Tool, q.Agent.Level, q.Agent.Scope)
	if err != nil {
		return nil, err
	}
	return answer(ctx, run, q, call, a.From)
}

func answer(ctx context.Context, run *module.Run, q module.ToolQuestion, call *growth.Call, from float64) (any, error) {
	r := growth.Reading{Call: call, From: from}
	if slices.Contains(lists, call.Op.ID) {
		r.Cut = cut(q.Agent.Scope)
	}
	return catalog.Read(ctx, run, r)
}

// sitemaps lists the sitemaps of a property.
func sitemaps(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		Site  string  `json:"site"`
		Index string  `json:"index"`
		From  float64 `json:"from"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	query := url.Values{}
	if a.Index != "" {
		query.Set("sitemapIndex", a.Index)
	}
	call, err := catalog.New("webmasters.sitemaps.list", map[string]string{"siteUrl": a.Site}, query, nil)
	if call, _, err = made(q.Agent.Scope, call, err); err != nil {
		return nil, err
	}
	return answer(ctx, run, q, call, a.From)
}

// inspect reads how Google has a page.
func inspect(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		URL      string `json:"url"`
		Language string `json:"language"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	site, err := ofPage(q.Agent.Scope, a.URL)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"siteUrl": site, "inspectionUrl": a.URL}
	if a.Language != "" {
		body["languageCode"] = a.Language
	}
	call, err := catalog.New("searchconsole.urlInspection.index.inspect", nil, nil, body)
	if call, _, err = made(q.Agent.Scope, call, err); err != nil {
		return nil, err
	}
	return answer(ctx, run, q, call, 0)
}

// analytics is what a search report is asked with.
type analytics struct {
	Site        string   `json:"site"`
	Range       string   `json:"range"`
	Start       string   `json:"start"`
	End         string   `json:"end"`
	Dimensions  []string `json:"dimensions"`
	Filters     []string `json:"filters"`
	Type        string   `json:"type"`
	State       string   `json:"data_state"`
	Aggregation string   `json:"aggregation"`
	Limit       float64  `json:"limit"`
	From        float64  `json:"from"`
}

// How a filter compares, as Google calls it.
var compares = []string{"contains", "equals", "notContains", "notEquals", "includingRegex", "excludingRegex"}

const (
	usualRows = 200
	mostRows  = 1000
)

// searchAnalytics reads how a property does in Google Search.
func searchAnalytics(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a analytics
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	// Search Console counts its days in Pacific time, wherever the property is.
	pacific, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return nil, err
	}
	start, end, err := growth.Days(a.Range, a.Start, a.End, q.Now.In(pacific))
	if err != nil {
		return nil, err
	}
	limit := int(a.Limit)
	switch {
	case limit == 0:
		limit = usualRows
	case limit < 0 || limit > mostRows || a.From < 0:
		return nil, growth.Refuse("limit is 1 to %d, and from is not below 0.", mostRows)
	}
	body := map[string]any{"startDate": start, "endDate": end, "dimensions": a.Dimensions, "rowLimit": limit, "startRow": int(a.From)}
	for field, v := range map[string]string{"type": a.Type, "dataState": a.State, "aggregationType": a.Aggregation} {
		if v != "" {
			body[field] = v
		}
	}
	filters, err := filtersOf(a.Filters)
	if err != nil {
		return nil, err
	}
	if len(filters) > 0 {
		body["dimensionFilterGroups"] = []any{map[string]any{"groupType": "and", "filters": filters}}
	}
	call, err := catalog.New("webmasters.searchanalytics.query", map[string]string{"siteUrl": a.Site}, nil, body)
	if call, _, err = made(q.Agent.Scope, call, err); err != nil {
		return nil, err
	}
	var got struct {
		Rows []struct {
			Keys        []string `json:"keys"`
			Clicks      float64  `json:"clicks"`
			Impressions float64  `json:"impressions"`
			CTR         float64  `json:"ctr"`
			Position    float64  `json:"position"`
		} `json:"rows"`
		Metadata struct {
			Date string `json:"firstIncompleteDate"`
			Hour string `json:"firstIncompleteHour"`
		} `json:"metadata"`
	}
	if err = growth.Do(ctx, run.HTTP(call.Op.As), call.Op.Method, call.URL(), body, &got); err != nil {
		return nil, growth.Told(err, catalog.At)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%s, %s to %s, in Pacific time\n", a.Site, start, end)
	if since := got.Metadata.Date + got.Metadata.Hour; since != "" {
		fmt.Fprintf(&out, "What is from %s on may still change.\n", since)
	}
	if len(got.Rows) == 0 {
		out.WriteString("Google has no rows for this. It leaves out searches that very few people made.\n")
		return out.String(), nil
	}
	fmt.Fprintln(&out, strings.Join(append(slices.Clone(a.Dimensions), "clicks", "impressions", "ctr", "position"), " | "))
	for _, row := range got.Rows {
		cells := slices.Clone(row.Keys)
		for _, v := range []float64{row.Clicks, row.Impressions} {
			cells = append(cells, strconv.FormatFloat(v, 'f', -1, 64))
		}
		cells = append(cells, strconv.FormatFloat(row.CTR*100, 'f', 2, 64)+"%", strconv.FormatFloat(row.Position, 'f', 1, 64))
		fmt.Fprintln(&out, strings.Join(cells, " | "))
	}
	if len(got.Rows) == limit {
		fmt.Fprintf(&out, "There may be more: go on with from %d.\n", int(a.From)+limit)
	}
	return out.String(), nil
}

// filtersOf reads filters such as "query contains shoes", all of which hold.
func filtersOf(from []string) ([]any, error) {
	var out []any
	for _, one := range from {
		parts := strings.SplitN(strings.TrimSpace(one), " ", 3)
		if len(parts) < 3 || !slices.Contains(compares, parts[1]) || strings.TrimSpace(parts[2]) == "" {
			return nil, growth.Refuse("A filter is a dimension, how it compares and a value, such as query contains shoes. It compares by %s, and %q does not.",
				strings.Join(compares, ", "), growth.Line(one, 120))
		}
		out = append(out, map[string]any{"dimension": parts[0], "operator": parts[1], "expression": strings.TrimSpace(parts[2])})
	}
	return out, nil
}

// token reads what proves that the agent's account owns a property, and says where that goes.
func token(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		Site   string `json:"site"`
		Method string `json:"method"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	call, _, err := verifying("siteVerification.webResource.getToken", a.Site, a.Method, q.Agent.Scope)
	if err != nil {
		return nil, err
	}
	var got struct {
		Token string `json:"token"`
	}
	if err = growth.Do(ctx, run.HTTP(call.Op.As), call.Op.Method, call.URL(), call.Body, &got); err != nil {
		return nil, growth.Told(err, catalog.At)
	}
	return got.Token + "\n" + places[a.Method] + " Then call verify_site.", nil
}

// places say where the token of a method goes.
var places = map[string]string{
	"META":        "This tag goes into the head of the property's home page.",
	"FILE":        "Serve a file of this name at the property's root, with one line in it: google-site-verification: and the name.",
	"ANALYTICS":   "Nothing has to be placed: the home page has the tag of a Google Analytics property that your account can edit.",
	"TAG_MANAGER": "Nothing has to be placed: the home page has the container of Google Tag Manager that your account can publish.",
	"DNS_TXT":     "Add this as a TXT record of the domain.",
	"DNS_CNAME":   "Add this name and target as a CNAME record of the domain.",
}

// verifying is a call that proves who owns a property, by one of the methods that fit it.
func verifying(id, site, method string, mine []string) (*growth.Call, string, error) {
	kind, name, _ := resource(site)
	if places[method] == "" || strings.HasPrefix(method, "DNS") != (kind == ofDomain) {
		return nil, "", growth.Refuse("%s does not prove %s. A domain goes by DNS_TXT or DNS_CNAME, and an address by META, FILE, ANALYTICS or TAG_MANAGER.",
			growth.Line(method, 40), growth.Line(site, 200))
	}
	body, query := map[string]any{"site": map[string]any{"type": kind, "identifier": name}}, url.Values{}
	if id == "siteVerification.webResource.getToken" {
		body["verificationMethod"] = method
	} else {
		query.Set("verificationMethod", method)
	}
	call, err := catalog.New(id, nil, query, body)
	return made(mine, call, err)
}
