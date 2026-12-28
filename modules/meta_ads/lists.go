package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/crewlet/integrations/modules/meta_ads/meta"
	"github.com/crewlet/integrations/sdk/go/module"
)

// accounts lists the agent's ad accounts.
func accounts(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	d := deskOf(run, q.Question, q.Agent)
	defer d.leave(ctx)
	all, err := d.reach(ctx, false)
	if err != nil {
		return nil, told(err)
	}
	type row struct {
		Account  string `json:"account"`
		Name     string `json:"name,omitempty"`
		Currency string `json:"currency,omitempty"`
		Zone     string `json:"time_zone,omitempty"`
		Status   string `json:"status"`
		Shows    bool   `json:"shows_ads"`
		Spent    string `json:"spent,omitempty"`
		Limit    string `json:"spending_limit,omitempty"`
		Least    string `json:"least_daily_budget,omitempty"`
	}
	out := struct {
		Accounts []row  `json:"accounts"`
		Tier     string `json:"access_tier,omitempty"`
	}{Accounts: []row{}}
	whose := "the company's system user"
	if d.agent != "" {
		whose = "your own system user"
	}
	for _, id := range d.scope {
		i := slices.IndexFunc(all, func(a account) bool { return a.ID == id })
		if i < 0 {
			out.Accounts = append(out.Accounts, row{Account: id, Status: whose + " is not assigned to it"})
			continue
		}
		a := all[i]
		one := row{Account: id, Name: inLine(a.Name, 100), Currency: a.Currency, Zone: a.Zone, Status: a.state(), Shows: slices.Contains(serving, a.Status),
			Spent: amount(string(a.Spent), a.Currency), Least: amount(string(a.Least), a.Currency)}
		if a.Cap != "" && a.Cap != "0" {
			one.Limit = amount(string(a.Cap), a.Currency)
		}
		out.Accounts = append(out.Accounts, one)
	}
	_, _ = run.Recall(ctx, "tier", &out.Tier) // Meta says it with some answers alone
	return out, nil
}

// lists are what each level of the tool list reads.
var lists = map[string]struct{ operation, fields string }{
	"campaign": {"ad_account.campaigns.list", "id,name,status,effective_status,objective,daily_budget,lifetime_budget,bid_strategy,spend_cap,start_time,stop_time,account_id"},
	"ad_set": {"ad_account.adsets.list", "id,name,status,effective_status,campaign_id,daily_budget,lifetime_budget,bid_strategy,bid_amount,optimization_goal," +
		"promoted_object,start_time,end_time,targeting,account_id"},
	"ad": {"ad_account.ads.list", "id,name,status,effective_status,campaign_id,adset_id,creative,ad_review_feedback,issues_info,account_id"},
}

const (
	usualListed = 25
	mostShownAt = 50 // once, which fit an answer
)

// thing is a campaign, an ad set or an ad as an agent reads it.
type thing struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Now       string `json:"now,omitempty"` // what comes of it with those above
	Objective string `json:"objective,omitempty"`
	Campaign  string `json:"campaign,omitempty"`
	AdSet     string `json:"ad_set,omitempty"`
	Daily     string `json:"daily_budget,omitempty"`
	Lifetime  string `json:"lifetime_budget,omitempty"`
	Cap       string `json:"spending_limit,omitempty"`
	Strategy  string `json:"bid_strategy,omitempty"`
	Bid       string `json:"bid,omitempty"`
	Goal      string `json:"optimized_for,omitempty"`
	App       string `json:"app,omitempty"`
	Store     string `json:"store_url,omitempty"`
	Start     string `json:"start,omitempty"`
	End       string `json:"end,omitempty"`
	Countries string `json:"countries,omitempty"`
	Ages      string `json:"ages,omitempty"`
	Platforms string `json:"platforms,omitempty"`
	Creative  string `json:"creative,omitempty"`
	Review    string `json:"review,omitempty"`
	Issues    string `json:"issues,omitempty"`
}

// list reads a page of the campaigns, ad sets or ads of one ad account.
func list(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		Level   string  `json:"level"`
		Status  string  `json:"status"`
		Limit   float64 `json:"limit"`
		After   string  `json:"after"`
		Account string  `json:"account"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	limit, err := limitOf(a.Limit, usualListed, mostShownAt)
	if err != nil {
		return nil, err
	}
	d := deskOf(run, q.Question, q.Agent)
	defer d.leave(ctx)
	of, err := d.opens(ctx, a.Account)
	if err != nil {
		return nil, err
	}
	op, _ := meta.Find(lists[a.Level].operation)
	with := params{"fields": lists[a.Level].fields, "limit": limit}
	if a.After != "" {
		with["after"] = a.After
	}
	if a.Status != "" {
		with["filtering"] = []any{map[string]any{"field": "effective_status", "operator": "IN", "value": []any{strings.ToUpper(a.Status)}}}
	}
	as, err := d.as(ctx, meta.Read, op.Permissions)
	if err != nil {
		return nil, told(err)
	}
	var answer struct {
		Data   []map[string]any `json:"data"`
		Paging paging           `json:"paging"`
	}
	if err = d.into(ctx, as, http.MethodGet, op.At(strings.TrimPrefix(d.at, "act_")), with, &answer); err != nil {
		return nil, told(err)
	}
	out := struct {
		Account  string  `json:"account"`
		Currency string  `json:"currency"`
		Things   []thing `json:"things"`
		After    string  `json:"after,omitempty"`
	}{Account: d.at, Currency: of.Currency, Things: []thing{}, After: answer.Paging.after()}
	for _, one := range answer.Data {
		if accountID(scalar(one["account_id"])) == d.at {
			out.Things = append(out.Things, thingOf(one, of.Currency))
		}
	}
	return out, nil
}

// opens is the ad account that a read of the agent's is made in.
func (d *desk) opens(ctx context.Context, named string) (account, error) {
	in, err := d.mine(named)
	if err != nil {
		return account{}, err
	}
	if err = d.enter(in); err != nil {
		return account{}, err
	}
	if err = d.spare(ctx, d.at); err != nil {
		return account{}, err
	}
	of, err := d.details(ctx)
	if err != nil {
		return account{}, told(err)
	}
	return of, nil
}

func limitOf(given float64, usual, most int) (int, error) {
	if given == 0 {
		return usual, nil
	}
	if given != float64(int(given)) || given < 1 || given > float64(most) {
		return 0, refuse("limit is 1 to %d.", most)
	}
	return int(given), nil
}

func thingOf(one map[string]any, currency string) thing {
	says := func(name string, n int) string { return inLine(valueOf(clean(one[name])), n) }
	sum := func(name string) string {
		if v := scalar(one[name]); v == "" || v == "0" {
			return ""
		}
		return amount(one[name], currency)
	}
	t := thing{
		ID: says("id", 40), Name: says("name", 100), Status: says("status", 40), Now: says("effective_status", 40), Objective: says("objective", 60),
		Campaign: says("campaign_id", 40), AdSet: says("adset_id", 40), Daily: sum("daily_budget"), Lifetime: sum("lifetime_budget"), Cap: sum("spend_cap"),
		Strategy: says("bid_strategy", 60), Bid: sum("bid_amount"), Goal: says("optimization_goal", 60), Start: says("start_time", 40),
		End: says("stop_time", 40) + says("end_time", 40), Review: says("ad_review_feedback", 300), Issues: says("issues_info", 300),
	}
	if t.Now == t.Status {
		t.Now = ""
	}
	if of, ok := one["promoted_object"].(map[string]any); ok {
		t.App, t.Store = scalar(of["application_id"]), inLine(scalar(of["object_store_url"]), 200)
	}
	if of, ok := one["creative"].(map[string]any); ok {
		t.Creative = scalar(of["id"])
	}
	if of, ok := one["targeting"].(map[string]any); ok {
		if in, ok := of["geo_locations"].(map[string]any); ok {
			t.Countries = joined(in["countries"])
		}
		if from, to := scalar(of["age_min"]), scalar(of["age_max"]); from+to != "" {
			t.Ages = fmt.Sprintf("%s-%s", from, to)
		}
		t.Platforms = joined(of["publisher_platforms"])
	}
	return t
}

func joined(v any) string {
	all, _ := v.([]any)
	var out []string
	for _, one := range all {
		out = append(out, scalar(one))
	}
	return inLine(strings.Join(out, ","), 200)
}
