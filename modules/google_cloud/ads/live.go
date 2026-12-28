package ads

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// needed are the fields that the rules, the day's money and a person need of a kind of thing,
// beside those that the change itself names.
var needed = map[string][]string{
	"account_budget":                   {"approved_spending_limit_micros", "approved_end_date_time"},
	"ad_group":                         {"name", "status"},
	"ad_group_ad":                      {"status"},
	"ad_group_bid_modifier":            {"bid_modifier"},
	"ad_group_criterion":               {"negative", "type", "keyword.text"},
	"asset":                            {"name"},
	"asset_group":                      {"name", "status"},
	"asset_group_listing_group_filter": {"type"},
	"asset_set":                        {"name", "type"},
	"batch_job":                        {"status", "metadata.operation_count"},
	"bidding_seasonality_adjustment":   {"name", "conversion_rate_modifier"},
	"bidding_strategy":                 {"name", "type"},
	"campaign":                         {"name", "status", "bidding_strategy_type", "bidding_strategy", "campaign_budget"},
	"campaign_bid_modifier":            {"bid_modifier"},
	"campaign_budget":                  {"name", "amount_micros", "total_amount_micros", "reference_count"},
	"campaign_criterion":               {"negative", "type", "keyword.text"},
	"campaign_draft":                   {"name", "status"},
	"conversion_action":                {"name", "status"},
	"customer_user_access":             {"email_address", "access_role"},
	"customer_user_access_invitation":  {"email_address", "access_role"},
	"experiment":                       {"name", "status"},
	"label":                            {"name"},
	"recommendation":                   {"type", "campaign_budget"},
	"shared_set":                       {"name", "type"},
	"user_list":                        {"name"},
}

// mostPages is how much of one search is read whole. A page has 10,000 rows.
const mostPages = 20

// desk is Google Ads as one account at Google works in it, in one question.
type desk struct {
	client *http.Client
	ways   ways
}

// search is every row of a query in an account, each field in snake_case.
func (d *desk) search(ctx context.Context, customer, query string) ([]map[string]any, error) {
	return search(ctx, d.client, customer, d.ways.To[customer].Through, query)
}

func search(ctx context.Context, c *http.Client, customer, through, query string) ([]map[string]any, error) {
	var out []map[string]any
	token := ""
	for range mostPages {
		page, err := searchPage(ctx, c, customer, through, query, token)
		if err != nil {
			return nil, err
		}
		for _, row := range page.Results {
			out = append(out, object(snaked(row)))
		}
		if token = page.Next; token == "" {
			return out, nil
		}
	}
	return nil, growth.Refuse("The account %s has more than %d rows for one of Crewlet's own questions, which are too many to read.", customer, mostPages*10_000)
}

// rows are a page of a search as Google answers it.
type rows struct {
	Results []map[string]any `json:"results"`
	Next    string           `json:"nextPageToken"`
	Fields  string           `json:"fieldMask"`
}

func searchPage(ctx context.Context, c *http.Client, customer, through, query, token string) (rows, error) {
	body := map[string]any{"query": query}
	if token != "" {
		body["pageToken"] = token
	}
	var out rows
	call, err := catalog.New(searches, map[string]string{"customersId": customer}, nil, body)
	if err != nil {
		return out, err
	}
	call.Header = header(through)
	err = growth.Make(ctx, c, call, &out)
	return out, err
}

// header says which manager account a call goes through, and nothing for none.
func header(through string) http.Header {
	if through == "" {
		return nil
	}
	return http.Header{"Login-Customer-Id": {through}}
}

// look reads what the mutations of a call compare with: what they change, what that points at, and
// the fields of their masks. A kind that Google can't be asked for, or a field of one, leaves all
// of that kind unread, and the rules then take the highest class that the change may be.
func (d *desk) look(ctx context.Context, customer string, names []string, masks map[string][]string) (live, error) {
	byKind := map[string][]string{}
	fields := map[string]map[string]bool{}
	for _, name := range names {
		owner, kind, is := kindOf(name)
		if name == "customers/"+customer {
			owner, kind, is = customer, "customer", true
		}
		if !is || owner != customer || strings.Contains(name, "/-") {
			continue // one that the same request makes has a number below 0
		}
		if fields[kind] == nil {
			fields[kind] = map[string]bool{"resource_name": true}
		}
		if !slices.Contains(byKind[kind], name) {
			byKind[kind] = append(byKind[kind], name)
		}
		for _, f := range slices.Concat(needed[kind], masks[name]) {
			fields[kind][f] = true
		}
	}
	out := live{}
	for _, kind := range slices.Sorted(maps.Keys(byKind)) {
		var of []string
		for _, f := range slices.Sorted(maps.Keys(fields[kind])) {
			of = append(of, kind+"."+f)
		}
		ask := "SELECT " + strings.Join(of, ", ") + " FROM " + kind
		if kind != "customer" {
			ask += " WHERE " + kind + ".resource_name IN (" + quoted(byKind[kind]) + ")"
		}
		found, err := d.search(ctx, customer, ask)
		if growth.Came(err, module.OutcomeWrong) || growth.Came(err, module.OutcomeGone) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, row := range found {
			thing := object(row[kind])
			if name := str(thing["resource_name"]); name != "" {
				out[name] = thing
			}
		}
		for _, name := range byKind[kind] {
			if out[name] == nil {
				return nil, growth.Refuse("The account %s has no %s. If somebody made it just now, try again in a minute.", customer, name)
			}
		}
	}
	return out, nil
}

// quoted are names as GAQL takes a list of texts. Those of resources have no quote in them.
func quoted(names []string) string { return "'" + strings.Join(names, "', '") + "'" }

// comparing are the resources that a call is judged by, with the fields that each changes.
func comparing(call *growth.Call, all []mutation) (names []string, masks map[string][]string) {
	masks = map[string][]string{}
	for _, m := range all {
		names = append(names, m.name)
		if m.deed == update {
			masks[m.name] = append(masks[m.name], m.mask...)
		}
		for _, field := range []string{"campaign_budget", "account_budget", "asset_set"} {
			names = append(names, str(m.object[field]))
		}
	}
	if ruleOf(call.Op.ID) == "recommendation" {
		names = append(names, recommendations(call.Body)...)
	}
	return append(names, subject(call)), masks
}

// around are what the things as they are point at: the budget that a campaign leaves for another or
// spends in another time, and the one that a recommendation is about.
func around(op growth.Operation, all []mutation, body map[string]any, l live) []string {
	var out []string
	for _, m := range all {
		if m.of == "campaign" && slices.ContainsFunc(m.mask, func(field string) bool { return field == "campaign_budget" || slices.Contains(window, field) }) {
			out = append(out, str(l[m.name]["campaign_budget"]))
		}
	}
	if ruleOf(op.ID) == "recommendation" {
		for _, name := range recommendations(body) {
			out = append(out, str(l[name]["campaign_budget"]))
		}
	}
	return slices.DeleteFunc(out, func(name string) bool { return name == "" || l[name] != nil })
}

// shown is a value of Google's in one line.
func shown(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case map[string]any, []any:
		text, err := json.Marshal(v)
		if err == nil {
			return string(text)
		}
	}
	return fmt.Sprint(v)
}
