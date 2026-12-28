package admob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/publisher"
)

// takes are the parameters that a method has in its query.
func takes(op growth.Operation) []string {
	switch {
	case op.ID == changesGroup:
		return []string{"updateMask"}
	case op.ID == listsGroups || op.ID == "admob.accounts.adUnits.adUnitMappings.list":
		return []string{"pageSize", "pageToken", "filter"}
	case strings.HasSuffix(op.ID, ".list"):
		return []string{"pageSize", "pageToken"}
	}
	return nil
}

// made is the call with its body in one spelling, held to the agent's accounts. Nothing is
// asked of Google that did not go through here.
func made(mine []string, call *growth.Call, err error) (*growth.Call, error) {
	if err != nil {
		return nil, err
	}
	if call.Body != nil { // a call without one stays without
		call.Body, _ = tidy(call.Body).(map[string]any)
	}
	for name := range call.Query {
		if !slices.Contains(takes(call.Op), growth.LowerCamel(name)) {
			return nil, growth.Refuse("%s takes no %s in its query.", call.Op.ID, growth.Line(name, 40))
		}
	}
	at := call.Path["accountsId"]
	if at == "" { // the list of all accounts, which is cut to the agent's
		return call, nil
	}
	if err := publisher.Hold(mine, call, at); err != nil {
		return nil, err
	}
	switch call.Op.ID {
	case mapsUnits:
		return call, units(call, at)
	case createsGroup, changesGroup:
		return call, whole(call, at)
	}
	return call, nil
}

// units holds each part of a batch to an ad unit of the account.
func units(call *growth.Call, at string) error {
	all, _ := call.Body["requests"].([]any)
	if len(all) == 0 || len(all) > 100 {
		return growth.Refuse("%s takes 1 to 100 requests in its body.", call.Op.ID)
	}
	one := regexp.MustCompile(`^accounts/` + regexp.QuoteMeta(at) + `/adUnits/[0-9]{1,20}$`)
	for i, v := range all {
		of, _ := v.(map[string]any)
		if parent, _ := of["parent"].(string); !one.MatchString(parent) {
			return growth.Refuse("requests[%d] has as its parent an ad unit of %s, written accounts/%s/adUnits/<number>.", i, at, at)
		}
	}
	return nil
}

// whole refuses a mediation group that says of itself something else than the call does, since
// one of the two is not what an administrator would read.
func whole(call *growth.Call, at string) error {
	lines, _ := call.Body[groupLines].(map[string]any)
	for key, v := range lines {
		of, _ := v.(map[string]any)
		if id, is := of["id"]; is && fmt.Sprint(id) != key {
			return growth.Refuse("The line %s says that its id is %v. Give it the same.", growth.Line(key, 40), id)
		}
		if of["experimentVariant"] != nil {
			return growth.Refuse("The line %s sets experimentVariant, which only Google does.", growth.Line(key, 40))
		}
	}
	group := call.Path["mediationGroupsId"]
	if group == "" {
		return nil
	}
	for field, want := range map[string]string{"mediationGroupId": group, "name": "accounts/" + at + "/mediationGroups/" + group} {
		if is := call.Body[field]; is != nil && is != any(want) {
			return growth.Refuse("The call changes the mediation group %s, and its body names %v.", group, is)
		}
	}
	return nil
}

// told is an answer of Google's to this call, as an agent reads it.
func told(err error, op growth.Operation) error {
	return product.Told(err, op, slices.Contains(limited, op.ID))
}

// answer makes a call that only reads.
func answer(ctx context.Context, run *module.Run, mine []string, call *growth.Call, from float64) (any, error) {
	r := growth.Reading{Call: call, From: from, Secrets: []string{secret}, Told: func(err error) error { return told(err, call.Op) }}
	if call.Path["accountsId"] == "" {
		r.Cut = func(all any) (any, error) {
			of, is := all.(map[string]any)
			if !is {
				return nil, errors.New("the list of accounts is no JSON object")
			}
			some, _ := of["account"].([]any)
			of["account"] = slices.DeleteFunc(some, func(v any) bool {
				one, _ := v.(map[string]any)
				id, _ := one["publisherId"].(string)
				return !slices.Contains(mine, id)
			})
			return of, nil
		}
	}
	return catalog.Read(ctx, run, r)
}

// read makes any call that only reads.
func read(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a growth.Asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	call, err := catalog.Call(a, q.Tool, q.Agent.Level)
	if call, err = made(q.Agent.Scope, call, err); err != nil {
		return nil, err
	}
	return answer(ctx, run, q.Agent.Scope, call, a.From)
}

// lists is the tool for one of Google's lists of an account.
func lists(id string) module.Tool {
	return func(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
		var a struct {
			Account string  `json:"account"`
			Filter  string  `json:"filter"`
			Page    string  `json:"page"`
			From    float64 `json:"from"`
		}
		if err := json.Unmarshal(q.Args, &a); err != nil {
			return nil, err
		}
		query := url.Values{"pageSize": {"100"}}
		if a.Page != "" {
			query.Set("pageToken", a.Page)
		}
		if a.Filter != "" {
			query.Set("filter", a.Filter)
		}
		call, err := catalog.New(id, map[string]string{"accountsId": a.Account}, query, nil)
		if call, err = made(q.Agent.Scope, call, err); err != nil {
			return nil, err
		}
		return answer(ctx, run, q.Agent.Scope, call, a.From)
	}
}

// accountsTool lists the agent's accounts. Each is read by its ID, since Google lists only the
// one that the person who signed in opened last.
func accountsTool(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	if len(q.Agent.Scope) == 0 {
		return nil, growth.Refuse("You have no account. An administrator gives you one on the Agents tab.")
	}
	op, _ := catalog.Find("admob.accounts.get")
	var out strings.Builder
	for _, id := range q.Agent.Scope {
		a, err := account(ctx, run.HTTP(publisher.Auth), id)
		switch {
		case growth.Came(err, module.OutcomeForbidden) || growth.Came(err, module.OutcomeGone):
			fmt.Fprintf(&out, "%s | the person who signed in for the company does not reach it\n", id)
		case err != nil:
			return nil, told(err, op)
		default:
			fmt.Fprintf(&out, "%s | money in %s | days of %s\n", id, growth.Line(a.Currency, 20), growth.Line(a.TimeZone, 60))
		}
	}
	return out.String(), nil
}

// before reads the mediation group that a call is about, as it is now. Google reads none by its
// ID alone, so this is its list with one in it.
func before(ctx context.Context, run *module.Run, call *growth.Call) error {
	id := call.Path["mediationGroupsId"]
	if id == "" {
		return nil
	}
	query := url.Values{"filter": {fmt.Sprintf("IN(MEDIATION_GROUP_ID, %q)", id)}, "pageSize": {"10"}}
	read, err := catalog.New(listsGroups, map[string]string{"accountsId": call.Path["accountsId"]}, query, nil)
	if err != nil {
		return err
	}
	var got struct {
		Groups []map[string]any `json:"mediationGroups"`
	}
	if err = growth.Do(ctx, run.HTTP(publisher.Auth), http.MethodGet, read.URL()+"?"+query.Encode(), nil, &got); err != nil {
		return told(err, read.Op)
	}
	for _, one := range got.Groups {
		if one["mediationGroupId"] == any(id) {
			call.Was = one
			return nil
		}
	}
	return growth.Refuse("%s has no mediation group %s that the company's sign-in can see.", call.Path["accountsId"], id)
}
