package ads

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const (
	// mostShown is how many things an administrator reads by themselves, and mostAsked how many
	// they are asked about at once: nine by themselves, and what one more has room for.
	mostShown = 10
	mostAsked = mostShown - 1 + 40

	mostPaused = 50
)

// pausable are the collections whose things have a status that stops them.
var pausable = []string{"campaigns", "adGroups", "adGroupAds", "adGroupCriteria", "assetGroups", "campaignCriteria",
	"adGroupAssets", "campaignAssets", "customerAssets", "assetGroupAssets"}

// pause stops things of one kind in one ad account.
func pause(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Resources []string `json:"resources"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	if len(a.Resources) == 0 || len(a.Resources) > mostPaused {
		return module.PlanAnswer{}, growth.Refuse("Name 1 to %d resources to pause.", mostPaused)
	}
	var in, of string
	var operations []any
	for _, name := range a.Resources {
		m := resource().FindStringSubmatch(name)
		switch {
		case m == nil || !slices.Contains(pausable, m[2]):
			return module.PlanAnswer{}, growth.Refuse("%q is nothing that can be paused. Name each as customers/<ad account>/<kind>/<id>, with one of these kinds: %s.",
				growth.Line(name, 120), strings.Join(pausable, ", "))
		case in != "" && (m[1] != in || m[2] != of):
			return module.PlanAnswer{}, growth.Refuse("Pause things of one kind in one ad account at a time.")
		}
		in, of = m[1], m[2]
		operations = append(operations, map[string]any{"update": map[string]any{"resourceName": name, "status": "PAUSED"}, "updateMask": "status"})
	}
	call, err := catalog.New(prefix+"customers."+of+".mutate", map[string]string{"customersId": in}, nil, map[string]any{"operations": operations})
	return planned(ctx, run, q, call, err)
}

// setBudget changes what a campaign budget gives a day.
func setBudget(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Budget string `json:"budget"`
		Amount string `json:"amount"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	in, kind, _ := kindOf(a.Budget)
	if kind != "campaign_budget" {
		return module.PlanAnswer{}, growth.Refuse("Name the budget as customers/<ad account>/campaignBudgets/<id>, which the query SELECT campaign.name, campaign.campaign_budget FROM campaign gives. %q is none.",
			growth.Line(a.Budget, 120))
	}
	amount, is := microsOf(a.Amount)
	if !is {
		return module.PlanAnswer{}, growth.Refuse("The amount is what the budget gives a day in the ad account's currency, such as 25.50. %q is none.", growth.Line(a.Amount, 40))
	}
	call, err := catalog.New(prefix+"customers.campaignBudgets.mutate", map[string]string{"customersId": in}, nil, map[string]any{
		"operations": []any{map[string]any{"update": map[string]any{"resourceName": a.Budget, "amountMicros": fmt.Sprint(amount)}, "updateMask": "amountMicros"}}})
	return planned(ctx, run, q, call, err)
}

// million is how many of Google's units an amount of 1 has.
var million = big.NewRat(1_000_000, 1)

// microsOf reads an amount such as 25.50, above 0 and with no more than six digits behind the
// point.
func microsOf(amount string) (int64, bool) {
	amount = strings.TrimSpace(amount)
	if amount == "" || strings.Trim(amount, "0123456789.") != "" {
		return 0, false
	}
	n, is := new(big.Rat).SetString(amount)
	if !is {
		return 0, false
	}
	n.Mul(n, million)
	return n.Num().Int64(), n.IsInt() && n.Num().IsInt64() && n.Sign() > 0
}

// change makes any other change of the tool's kind.
func change(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a growth.Asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	call, err := catalog.Call(a, q.Tool, q.Agent.Level)
	return planned(ctx, run, q, call, err)
}

// planned is the plan of a call in one of the agent's ad accounts, judged by what is there now.
func planned(ctx context.Context, run *module.Run, q module.PlanQuestion, call *growth.Call, err error) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	if err != nil {
		return none, err
	}
	d, err := deskOf(ctx, run, q.Question, q.Agent)
	if err != nil {
		return none, err
	}
	in, err := d.hold(call, q.Agent.Scope)
	if err != nil {
		return none, err
	}
	switch {
	case in == "":
		return none, fmt.Errorf("%s changes something in no ad account", call.Op.ID)
	case call.Field("validateOnly") == true:
		return none, growth.Refuse("With validateOnly nothing is changed, so there is nothing to ask for. Leave it out: whatever Google does not take, it says as the call is made.")
	}
	plan, err := d.plan(ctx, q, call, in)
	return plan, told(ctx, run, q.Agent.Agent, err)
}

func (d *desk) plan(ctx context.Context, q module.PlanQuestion, call *growth.Call, in string) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	all, err := parse(call)
	if err != nil {
		return none, err
	}
	names, masks := comparing(call, all)
	l, err := d.look(ctx, in, names, masks)
	if err != nil {
		return none, err
	}
	more, err := d.look(ctx, in, around(call.Op, all, call.Body, l), nil)
	if err != nil {
		return none, err
	}
	maps.Copy(l, more)
	r, err := judge(call, all, l)
	switch {
	case err != nil:
		return none, err
	case r.class == read:
		return none, growth.Refuse("This changes nothing. An update names in its updateMask what it changes.")
	case r.class == admin && r.spends:
		return none, growth.Refuse("This can cost more, and does something besides that takes an administrator's word at the level administer. Make two calls of it, one for each.")
	case unchanged(all, l):
		return none, growth.Refuse("It is so already, and there is nothing to change.")
	case r.class > operate && len(all) > mostAsked:
		return none, growth.Refuse("An administrator is asked about %d changes at once at the most, and these are %d. Make several calls of them.", mostAsked, len(all))
	}
	act := growth.Act{Call: call, Class: r.class, Final: r.final, Account: module.PlanAccount{ID: in, Name: in}, Judged: l, Answer: answers(call, all)}
	of, err := d.itself(ctx, in)
	if err != nil {
		return none, err
	}
	if name := growth.Line(str(of["descriptive_name"]), 160); name != "" {
		act.Account.Name = name + " (" + in + ")"
	}
	if r.class == spend {
		if act.Money, err = d.money(ctx, in, of, r.all, q.Now); err != nil {
			return none, err
		}
	}
	w := wording{live: l, currency: str(of["currency_code"])}
	act.About, act.To = act.Account.Name, w.says(call, all)
	if len(all) > 0 {
		var more int
		if act.Changes, more = w.changes(all); more > 0 {
			act.Notes = append(act.Notes, fmt.Sprintf("%d more fields stand in the request alone.", more))
		}
		if len(all) == 1 {
			act.Target = all[0].name
		}
		if len(all) > mostAsked {
			act.Notes = append(act.Notes, fmt.Sprintf("%d more changes stand in the request alone.", len(all)-mostAsked))
		}
	} else if thing := subject(call); thing != "" {
		act.Target, act.About = thing, w.named(thing)
	}
	if n := shown(lookup(l[subject(call)], "metadata.operation_count")); call.Op.ID == runs && n != "" {
		act.Notes = append(act.Notes, "Changes in the job: "+n+".")
	}
	if call.Op.Why != "" {
		act.Notes = append(act.Notes, call.Op.Why)
	}
	return catalog.Plan(ctx, q.Tool, act)
}

// unchanged reports whether these set only what is so already. What nobody could read may differ.
func unchanged(all []mutation, l live) bool {
	return len(all) > 0 && !slices.ContainsFunc(all, func(m mutation) bool {
		is := l[m.name]
		return m.deed != update || is == nil || slices.ContainsFunc(m.mask, func(path string) bool {
			was, now := lookup(is, path), lookup(m.object, path)
			return was == nil && now != nil || shown(was) != shown(now)
		})
	})
}

// subject is the thing that the address of a method names below the ad account, as a resource, and
// empty for none.
func subject(call *growth.Call) string {
	_, rest, _ := strings.Cut(call.Op.URL, "/{customersId}/")
	collection, rest, deeper := strings.Cut(rest, "/{")
	name, _, _ := strings.Cut(rest, "}")
	if !deeper || collection == "operations" || call.Path[name] == "" {
		return ""
	}
	return "customers/" + call.Path["customersId"] + "/" + collection + "/" + call.Path[name]
}

// answers are what the agent reads of Google's answer. A service has a result for each operation,
// or one alone, and what takes any kind has each below a name of its kind.
func answers(call *growth.Call, all []mutation) map[string]string {
	switch {
	case call.Op.ID == prefix+"customers.batchJobs.addOperations":
		return map[string]string{"operations": "totalOperations", "sequence_token": "nextSequenceToken"}
	case ruleOf(call.Op.ID) == "mutate":
		out := map[string]string{"failed": "partialFailureError.message"}
		for _, m := range all {
			if len(out) < 12 {
				out[m.of] = "mutateOperationResponses[]." + growth.LowerCamel(m.of) + "Result.resourceName"
			}
		}
		return out
	case len(all) > 0 && call.Field("operations") == nil:
		return map[string]string{"name": "result.resourceName"}
	case len(all) > 0 || ruleOf(call.Op.ID) == "recommendation" || call.Op.ID == prefix+"customers.recommendations.dismiss":
		return map[string]string{"name": "results[].resourceName", "failed": "partialFailureError.message"}
	case strings.HasPrefix(call.Op.ID, prefix+"customers.upload"):
		return map[string]string{"failed": "partialFailureError.message", "job": "jobId"}
	}
	return map[string]string{"name": "resourceName", "operation": "name"}
}
