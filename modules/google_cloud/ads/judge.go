package ads

import (
	"slices"
	"strings"
	"sync"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// graduates and runs are methods whose own body or job says what they do.
const (
	graduates = prefix + "customers.experiments.graduateExperiment"
	runs      = prefix + "customers.batchJobs.run"
)

// kinds are what each kind of mutation comes to: a rule by its name, or the one class that its
// service has.
var kinds = sync.OnceValue(func() map[string]row {
	out := map[string]row{
		// A booking commits the company to what its quote says, which no limit holds.
		"book_campaigns": {least: admin}, "quote_campaigns": {least: read},
	}
	for _, r := range methods() {
		if of, is := mutates(prefix + r.id); is && r.rule != "mutate" && r.rule != "batch" {
			out[of] = r
		}
	}
	return out
})

// ruled is what a call comes to.
type ruled struct {
	class growth.Class
	all   []mutation // as the day's money counts them

	// spends says that some of it can cost more, whatever its class.
	spends bool
	final  bool
}

// judge is what a call comes to, by what is there now. A mutate is of the highest class that any
// of its mutations comes to.
func judge(call *growth.Call, all []mutation, l live) (ruled, error) {
	op := call.Op
	removes := slices.ContainsFunc(all, func(m mutation) bool { return m.deed == remove })
	switch rule := ruleOf(op.ID); {
	case op.ID == graduates:
		serves, err := graduated(call.Body)
		return ruled{class: spend, all: serves, spends: true}, err
	case rule == "":
		return ruled{class: op.Class, final: removes}, nil
	case rule == "recommendation":
		return applied(call, l)
	case rule == "batch":
		return ruled{class: pick(removes, admin, operate), all: all, final: removes}, nil
	}
	fams := families()
	out := ruled{class: read, all: all, final: removes}
	for _, m := range all {
		kind, known := kinds()[m.of]
		if !known {
			return out, growth.Refuse("%s has a %sOperation in it, which Crewlet does not know, so it does not send it.", op.ID, growth.LowerCamel(m.of))
		}
		class, spends := kind.least, kind.least == spend
		if kind.rule != "" {
			class, spends = fams[kind.rule].classOf(m, l)
		}
		if m.exempt {
			class = max(class, public)
		}
		out.class, out.spends = max(out.class, class), out.spends || spends
	}
	return out, nil
}

// graduated is what an experiment that becomes campaigns of their own adds: each runs on the budget
// that the body gives it.
func graduated(body map[string]any) ([]mutation, error) {
	var out []mutation
	for _, item := range list(object(snaked(body))["campaign_budget_mappings"]) {
		name, budget := str(object(item)["experiment_campaign"]), str(object(item)["campaign_budget"])
		_, of, _ := kindOf(name)
		_, by, _ := kindOf(budget)
		if of != "campaign" || by != "campaign_budget" {
			return nil, growth.Refuse("Each of the campaignBudgetMappings names an experimentCampaign and its campaignBudget, as customers/<id>/campaigns/<id> and customers/<id>/campaignBudgets/<id>.")
		}
		out = append(out, mutation{of: "campaign", deed: update, name: name, mask: []string{"campaign_budget", "status"},
			object: map[string]any{"campaign_budget": budget, "status": "ENABLED"}})
	}
	if len(out) == 0 {
		return nil, growth.Refuse("%s takes campaignBudgetMappings, which say what budget each campaign gets.", graduates)
	}
	return out, nil
}

// applied is what recommendations come to that are applied: the class of each one's type. One that
// can set a budget is held to the amount that its parameters name, and takes an administrator's
// level where they name none, since Google picks the amount then.
func applied(call *growth.Call, l live) (ruled, error) {
	items := list(object(snaked(call.Body))["operations"])
	if len(items) == 0 {
		return ruled{}, growth.Refuse("%s takes operations, each with the resourceName of a recommendation.", call.Op.ID)
	}
	out := ruled{class: read}
	for _, item := range items {
		one := object(item)
		is := l[str(one["resource_name"])]
		kind, budgets := str(is["type"]), slices.DeleteFunc(leaves(one, ""), func(path string) bool { return !strings.Contains(path, "budget") })
		class := recommendationClass(kind)
		switch {
		case is == nil:
			class = admin
		case class != spend && len(budgets) == 0:
		case len(budgets) == 0 && slices.Contains(unbudgetedRecommendations, kind):
			out.spends = true
		case len(budgets) == 1 && slices.Contains(newBudgets, budgets[0]) && str(is["campaign_budget"]) != "":
			m := mutation{of: "campaign_budget", deed: update, name: str(is["campaign_budget"]), mask: []string{"amount_micros"},
				object: map[string]any{"amount_micros": lookup(one, budgets[0])}}
			of, spends := budgetFamily().classOf(m, l)
			if strings.Contains(kind, "BUDGET") {
				class = of // the amount is all that it does
			} else {
				class = max(class, of)
			}
			out.all, out.spends = append(out.all, m), out.spends || spends
		default:
			class = admin
		}
		out.class = max(out.class, class)
	}
	return out, nil
}

// newBudgets are the parameters that give the budget of a recommendation another amount.
var newBudgets = []string{"campaign_budget.new_budget_amount_micros", "raise_budget_performance_too_low.new_budget_amount_micros"}

// recommendations are those that the body of an apply names.
func recommendations(body map[string]any) []string {
	var out []string
	for _, item := range list(object(snaked(body))["operations"]) {
		if name := str(object(item)["resource_name"]); name != "" {
			out = append(out, name)
		}
	}
	return out
}
