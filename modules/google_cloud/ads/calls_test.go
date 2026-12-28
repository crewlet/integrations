package ads

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// A PAUSE AND A LOWER BUDGET ARE MADE AT ONCE, through the manager account that the agent reaches
// the ad account by.
func TestWhatIsHarmlessIsMadeAtOnce(t *testing.T) {
	e, g := working(t, "operate")
	pause := map[string]any{"resources": []any{running}}
	plan, err := e.Plan("ada", "pause", pause)
	if err != nil || plan.Class != module.ClassOperate || plan.To != "pause the campaign Spring" || plan.Account != (module.PlanAccount{ID: shop, Name: "Shop (" + shop + ")"}) || plan.Target != running || plan.Money != nil {
		t.Fatalf("a pause is planned as %+v, %v", plan, err)
	}
	g.forget()
	to := "POST " + at + "/" + shop + "/campaigns:mutate"
	g.Answers[to] = obj{"results": []any{obj{"resourceName": running}}}
	told, err := e.Allow("ada", "pause", pause)
	if err != nil || told[0].Outcome != moduletest.Made || told[0].Answer["name"] != `["`+running+`"]` && told[0].Answer["name"] != running {
		t.Fatalf("a pause comes to %+v, %v", told, err)
	}
	if !slices.Equal(g.sent(), []string{to}) || g.Signed[len(g.Signed)-1] != "ada-"+signed {
		t.Errorf("Google was sent %v as %v", g.sent(), g.Signed)
	}
	if one := g.Bodies[to]["operations"].([]any)[0].(obj); one["updateMask"] != "status" || growth.Lookup(one, "update.status") != "PAUSED" {
		t.Errorf("Google was sent %v", one)
	}
	if slices.ContainsFunc(g.through, func(id string) bool { return id != manager }) {
		t.Errorf("the calls went through %v", g.through)
	}

	plan, err = e.Plan("ada", "set_budget", map[string]any{"budget": large, "amount": "80"})
	if err != nil || plan.Class != module.ClassOperate || plan.Money != nil {
		t.Errorf("a lower budget is planned as %+v, %v", plan, err)
	}
	_, err = e.Plan("ada", "set_budget", map[string]any{"budget": large, "amount": "100.00"})
	growthtest.Refused(t, err, "It is so already")
}

// WHAT CAN COST MORE IS ASKED WITH WHAT IT ADDS TO A DAY, and what the day comes to without it.
func TestWhatCostsMoreSaysHowMuch(t *testing.T) {
	e, g := working(t, "operate")
	plan, err := e.Plan("ada", "set_budget", map[string]any{"budget": large, "amount": "120.50"})
	if err != nil {
		t.Fatal(err)
	}
	if want := (module.Money{Currency: "EUR", Adds: 20_500_000, Daily: 100_000_000, Serves: true, State: "ENABLED"}); plan.Class != module.ClassSpend || plan.Money == nil || *plan.Money != want {
		t.Errorf("a higher budget is planned as %+v with %+v", plan, plan.Money)
	}
	if f := plan.Changes[0].Fields; plan.To != "change the budget Spring" || plan.Changes[0].About != "Budget Spring" || len(f) != 1 || f[0].Before != "100.00 EUR" || f[0].After != "120.50 EUR" {
		t.Errorf("an administrator reads %q and %+v", plan.To, plan.Changes)
	}

	on := mutate("campaigns", updating(stopped, "status", `"status": "ENABLED"`))
	plan, err = e.Plan("ada", "change", on)
	if err != nil || plan.Class != module.ClassSpend || plan.Money == nil || plan.Money.Adds != 30_000_000 || plan.To != "turn on the campaign Summer" {
		t.Errorf("a campaign turned on is planned as %+v, %v", plan, err)
	}

	// A bid adds nothing to a day, since the budget caps it, and is asked about all the same.
	plan, err = e.Plan("ada", "change", mutate("adGroups", updating(group, "cpcBidMicros", `"cpcBidMicros": "900000"`)))
	if err != nil || plan.Class != module.ClassSpend || plan.Money == nil || plan.Money.Adds != 0 {
		t.Errorf("a higher bid is planned as %+v, %v", plan, err)
	}

	// A budget that no campaign has yet is counted once one has it.
	starts := mutate("campaigns", making(`"name": "Autumn", "status": "ENABLED", "campaignBudget": "`+idle+`"`))
	if plan, err = e.Plan("ada", "change", starts); err != nil || plan.Money == nil || plan.Money.Adds != 40_000_000 {
		t.Errorf("a campaign on a budget of its own is planned as %+v, %v", plan, err)
	}
	moves := mutate("campaigns", updating(running, "campaignBudget", `"campaignBudget": "`+idle+`"`))
	if plan, err = e.Plan("ada", "change", moves); err != nil || plan.Class != module.ClassOperate {
		t.Errorf("a move to a lower budget is planned as %+v, %v", plan, err)
	}

	g.has(large, obj{"name": "Spring", "amountMicros": "180000000"})
	if _, err = e.Plan("ada", "change", on); err == nil {
		t.Error("a day past the company's limit is planned")
	}
}

// WHAT GOOGLE DOES NOT SAY IS NO FIGURE: without a day, or without an amount, nobody could compare
// a limit with anything.
func TestWhatGoogleDoesNotSayIsNoFigure(t *testing.T) {
	raise := map[string]any{"budget": large, "amount": "120"}
	for name, one := range map[string]struct {
		breaks func(g *google)
		says   string
	}{
		"no time zone":        {func(g *google) { delete(g.things["customers/"+shop], "timeZone") }, "time zone"},
		"an account at rest":  {func(g *google) { g.things["customers/"+shop]["status"] = "SUSPENDED" }, "SUSPENDED"},
		"a zone of nowhere":   {func(g *google) { g.things["customers/"+shop]["timeZone"] = "Mars/Olympus" }, "Mars/Olympus"},
		"no amount":           {func(g *google) { g.things[small]["amountMicros"] = "lots" }, "is no amount"},
		"nothing of a budget": {func(g *google) { g.unread["customer"] = 503 }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e, g := working(t, "operate")
			one.breaks(g)
			_, err := e.Plan("ada", "set_budget", raise)
			growthtest.Refused(t, err, one.says)
		})
	}
}

// A DAY IS THE AD ACCOUNT'S OWN. In Los Angeles it is still the last day of the campaign that has
// ended in London.
func TestADayIsTheAccountsOwn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // which begins at midnight in London, on 1 January 2000
		e, g := working(t, "operate")
		g.things[stopped]["status"], g.things[stopped]["endDateTime"] = "ENABLED", "1999-12-31 23:59:59"
		for zone, daily := range map[string]int64{"America/Los_Angeles": 130_000_000, "Europe/London": 100_000_000} {
			g.things["customers/"+shop]["timeZone"] = zone
			plan, err := e.Plan("ada", "set_budget", map[string]any{"budget": large, "amount": "101"})
			if err != nil || plan.Money == nil || plan.Money.Daily != daily {
				t.Errorf("in %s it is planned with %+v, %v", zone, plan.Money, err)
			}
		}
	})
}

// A CAMPAIGN WITH A TOTAL BUDGET SPENDS MORE A DAY WHERE IT RUNS FOR LESS TIME, and the company's
// limit holds that. One with a budget for each day does not, and is changed at once.
func TestLessTimeForATotalBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // which begins on 1 January 2000
		e, g := working(t, "operate")
		g.things["customers/"+shop]["timeZone"] = "UTC"
		g.things[running]["startDateTime"], g.things[running]["endDateTime"] = "2000-01-01 00:00:00", "2000-01-10 23:59:59"
		ends := func(day string) map[string]any {
			return mutate("campaigns", updating(running, "endDateTime", `"endDateTime": "2000-01-`+day+` 23:59:59"`))
		}
		plan, err := e.Plan("ada", "change", ends("02"))
		if err != nil || plan.Class != module.ClassOperate || plan.Money != nil {
			t.Errorf("with a daily budget an earlier end is planned as %+v, %v", plan, err)
		}
		g.has(large, obj{"name": "Spring", "totalAmountMicros": "100000000", "referenceCount": "1"})
		plan, err = e.Plan("ada", "change", ends("02"))
		if err != nil || plan.Class != module.ClassSpend || plan.Money == nil || plan.Money.Daily != 10_000_000 || plan.Money.Adds != 40_000_000 {
			t.Errorf("with a total budget an earlier end is planned as %+v with %+v, %v", plan, plan.Money, err)
		}
		if _, err = e.Plan("ada", "change", ends("01")); err == nil {
			t.Error("a day past the company's limit is planned")
		}
		g.things[running]["startDateTime"] = "2000-01-06 00:00:00"
		plan, err = e.Plan("ada", "change", ends("09"))
		if err != nil || plan.Money == nil || plan.Money.Daily != 20_000_000 || plan.Money.Adds != 5_000_000 {
			t.Errorf("one that starts later is planned with %+v, %v", plan.Money, err)
		}
		// Of these five days one is a Friday and one a Saturday.
		g.has("customers/"+shop+"/campaignCriteria/5~1", obj{"campaign": running, "type": "AD_SCHEDULE", "adSchedule": obj{"dayOfWeek": "SATURDAY"}})
		g.has("customers/"+shop+"/campaignCriteria/5~2", obj{"campaign": running, "type": "LOCATION"})
		plan, err = e.Plan("ada", "change", mutate("campaignCriteria", making(`"campaign": "`+running+`", "adSchedule": {"dayOfWeek": "FRIDAY", "startHour": 0, "endHour": 24}`)))
		if err != nil || plan.Class != module.ClassSpend || plan.Money == nil || plan.Money.Daily != 100_000_000 || plan.Money.Adds != 0 {
			t.Errorf("a second day for its ads is planned as %+v with %+v, %v", plan, plan.Money, err)
		}
	})
}

// A budget that becomes a total one in this call goes out on the days of the campaign's schedule
// too, which nothing in the account asked for before.
func TestABudgetThatBecomesATotalOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // which begins on 1 January 2000, a Saturday
		e, g := working(t, "operate")
		g.things["customers/"+shop]["timeZone"] = "UTC"
		g.things[running]["endDateTime"] = "2000-01-10 23:59:59"
		g.has("customers/"+shop+"/campaignCriteria/5~1", obj{"campaign": running, "type": "AD_SCHEDULE", "adSchedule": obj{"dayOfWeek": "SATURDAY"}})
		plan, err := e.Plan("ada", "change", mutate("campaignBudgets", updating(large, "totalAmountMicros", `"totalAmountMicros": "240000000"`)))
		if err != nil || plan.Money == nil || plan.Money.Daily != 100_000_000 || plan.Money.Adds != 20_000_000 {
			t.Errorf("it is planned as %+v with %+v, %v", plan, plan.Money, err)
		}
	})
}

// What nobody can count is refused, before it wraps around to less than nothing and passes every limit.
func TestMoreThanAnybodyCanCount(t *testing.T) {
	e, g := working(t, "operate")
	g.has(large, obj{"name": "Spring", "totalAmountMicros": "100000000", "referenceCount": "1"})
	_, err := e.Plan("ada", "change", mutate("campaignBudgets", updating(large, "totalAmountMicros,amountMicros", `"totalAmountMicros": "0", "amountMicros": "9223372036854775807"`)))
	growthtest.Refused(t, err, "more than anybody can count")
}

// A YES HOLDS WHILE A CHANGE ADDS NO MORE THAN WHAT WAS READ, so what it adds is the same some
// hours later, though the campaign has less time by then and has spent some of its budget.
func TestWhatIsAddedIsTheSameUntilMidnight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // which begins on 1 January 2000, and at one in the morning in Berlin
		e, g := working(t, "operate")
		g.things[running]["startDateTime"], g.things[running]["endDateTime"] = "2000-01-01 00:00:00", "2000-01-10 23:59:59"
		g.has(large, obj{"name": "Spring", "totalAmountMicros": "100000000", "referenceCount": "1"})
		adds := func() int64 {
			plan, err := e.Plan("ada", "change", mutate("campaignBudgets", updating(large, "totalAmountMicros", `"totalAmountMicros": "145000000"`)))
			if err != nil || plan.Money == nil {
				t.Fatalf("it is planned as %+v, %v", plan, err)
			}
			return plan.Money.Adds
		}
		first := adds()
		time.Sleep(22 * time.Hour)
		g.things[running]["spent"] = "33333333"
		if later := adds(); first != 5_000_000 || later != first {
			t.Errorf("it adds %d, and %d some hours later", first, later)
		}
	})
}

// WHAT AN AGENT IS GIVEN AND LOSES COUNTS AT ONCE, though the ways to its ad accounts are
// remembered.
func TestTheAccountsThatAnAgentHasNow(t *testing.T) {
	e, _ := working(t, "read", shop)
	lists := func(id string) error {
		_, err := e.Tool("ada", "read", map[string]any{"operation": prefix + "customers.invoices.list", "path": []any{"customersId=" + id}})
		return err
	}
	if err := lists(shop); err != nil {
		t.Fatal(err)
	}
	e.Agents["ada"].Scope = []string{shop, blog}
	if err := lists(blog); err != nil {
		t.Errorf("an ad account that was added: %v", err)
	}
	_, err := e.Tool("ada", "read", map[string]any{"operation": prefix + "customers.generateReachForecast", "path": []any{"customersId=" + shop}, "body": `{"customerId": "` + blog + `"}`})
	growthtest.Refused(t, err, "The body's customerId is the ad account that the call acts in")
	e.Agents["ada"].Scope = []string{shop}
	growthtest.Refused(t, lists(blog), "is not one of yours")
}

// A CALL STAYS IN THE AGENT'S AD ACCOUNTS, though its account at Google reaches others: in its
// address, in its body, and in every name in there, but for the field that is there to name
// another ad account.
func TestACallStaysInTheAgentsAccounts(t *testing.T) {
	e, g := working(t, "administer")
	g.below[manager] = append(g.below[manager], theirs)
	in := func(id string) []any { return []any{"customersId=" + id} }
	for name, args := range map[string]map[string]any{
		"a list of another's":     {"operation": "googleads.customers.invoices.list", "path": in(theirs)},
		"the sister's":            {"operation": "googleads.customers.invoices.list", "path": in(blog)},
		"another's user lists":    {"operation": "googleads.listPlannableUserLists", "body": `{"customer_id": "` + theirs + `"}`},
		"two accounts":            {"operation": "googleads.customers.generateReachForecast", "path": in(shop), "body": `{"customerId": "` + theirs + `"}`},
		"an account that is none": {"operation": "googleads.listPlannableUserLists", "body": `{"customerId": 1234567890}`},
		"another's in no account": {"operation": "googleads.geoTargetConstants.suggest", "body": `{"campaign": "customers/` + theirs + `/campaigns/7"}`},
		"a step up":               {"operation": "googleads.customers.invoices.list", "path": in("..")},
	} {
		if text, err := e.Tool("ada", "read", args); err == nil {
			t.Errorf("%s: it reads %q", name, text)
		}
	}
	if _, err := e.Tool("ada", "query", map[string]any{"account": theirs, "query": "SELECT campaign.name FROM campaign"}); err == nil {
		t.Error("another's ad account is queried")
	}
	for name, args := range map[string]map[string]any{
		"another's campaign":       mutate("adGroups", making(`"campaign": "customers/`+theirs+`/campaigns/7", "status": "PAUSED"`)),
		"another's recommendation": {"operation": prefix + applies, "path": in(shop), "body": `{"operations": [{"resource_name": "customers/` + theirs + `/recommendations/7"}]}`},
		"another ad account":       {"operation": prefix + "customers.mutate", "path": in(shop), "body": `{"operation": {"update": {"resourceName": "customers/` + theirs + `", "descriptiveName": "x"}, "updateMask": "descriptiveName"}}`},
		"another beside the field": {"operation": prefix + "customers.customerClientLinks.mutate", "path": in(shop), "body": `{"operation": {"create": {"clientCustomer": "customers/1", "hidden": "customers/` + theirs + `"}}}`},
		"a piece too many":         {"operation": prefix + campaigns, "path": []any{"customersId=" + shop, "campaignsId=1"}, "body": removing(running)},
	} {
		tool := "administer"
		if strings.Contains(name, "campaign") {
			tool = "change"
		}
		if plan, err := e.Plan("ada", tool, args); err == nil {
			t.Errorf("%s: it is planned as %+v", name, plan)
		}
	}
	if _, err := e.Plan("ada", "pause", map[string]any{"resources": []any{"customers/" + theirs + "/campaigns/7"}}); err == nil {
		t.Error("another's campaign is paused")
	}
	for _, to := range slices.Concat(g.Reads, g.Writes) {
		if strings.Contains(to, theirs) || strings.Contains(to, blog) || !strings.Contains(to, "listAccessible") && !strings.HasSuffix(to, "/"+manager+"/googleAds:search") {
			t.Errorf("Google was asked %s", to)
		}
	}

	for name, args := range map[string]map[string]any{
		"a client that is linked": {"operation": prefix + "customers.customerClientLinks.mutate", "path": in(shop), "body": `{"operation": {"create": {"clientCustomer": "customers/` + theirs + `"}}}`},
		"another manager":         {"operation": prefix + "customers.customerManagerLinks.moveManagerLink", "path": in(shop), "body": `{"customerId": "` + shop + `", "newManager": "customers/` + theirs + `"}`},
	} {
		if plan, err := e.Plan("ada", "administer", args); err != nil || plan.Class != module.ClassAdmin {
			t.Errorf("%s is planned as %+v, %v", name, plan, err)
		}
	}
	g.forget()
	if _, err := e.Tool("ada", "read", map[string]any{"operation": "googleads.listPlannableUserLists", "body": `{"customerId": "` + shop + `"}`}); err != nil || !slices.Equal(g.through, []string{manager}) {
		t.Errorf("a call that names the ad account in its body goes through %v, %v", g.through, err)
	}
}

// A CHANGE IS JUDGED AS GOOGLE READS IT, whatever else stands in the call.
func TestAChangeIsJudgedAsGoogleReadsIt(t *testing.T) {
	e, _ := working(t, "operate")
	one := func(fields, mask string) string {
		return `{"update": {"resourceName": "` + stopped + `", ` + fields + `}, ` + mask + `}`
	}
	for name, body := range map[string]string{
		"a status by its number": `{"operations": [` + one(`"status": 2`, `"updateMask": "status"`) + `]}`,
		"a list beside its own":  `{"mutateOperations": [{"campaignOperation": ` + one(`"status": "PAUSED"`, `"updateMask": "status"`) + `}], "operations": [` + one(`"status": "ENABLED"`, `"updateMask": "status"`) + `]}`,
		"a mask in snake case":   `{"operations": [{"update": {"resource_name": "` + stopped + `", "status": "ENABLED"}, "update_mask": "status"}]}`,
	} {
		if plan, err := e.Plan("ada", "change", mutate("campaigns", body)); err != nil || plan.Class != module.ClassSpend {
			t.Errorf("%s is planned as %v, %v", name, plan.Class, err)
		}
	}
	_, err := e.Plan("ada", "change", mutate("campaigns", `{"operations": [`+one(`"status": "ENABLED"`, `"updateMask": "status", "update_mask": "name"`)+`]}`))
	growthtest.Refused(t, err, "one field twice")
	_, err = e.Plan("ada", "change", mutate("campaigns", `{"validateOnly": true, "operations": [`+one(`"status": "ENABLED"`, `"updateMask": "status"`)+`]}`))
	growthtest.Refused(t, err, "With validateOnly nothing is changed")
	_, err = e.Plan("ada", "change", mutate("campaigns", updating(stopped, "", "")))
	growthtest.Refused(t, err, "This changes nothing")
}

// WHAT IS REMOVED IS ASKED AT THE LEVEL ADMINISTER, and nobody can undo it. What can cost more has
// limits of its own, so it can't be asked for along with it.
func TestWhatTakesTheLevelAdminister(t *testing.T) {
	e, g := working(t, "administer")
	gone := mutate("campaigns", removing(running))
	_, err := e.Plan("ada", "change", gone)
	growthtest.Refused(t, err, "Call it with the tool administer")
	plan, err := e.Plan("ada", "administer", gone)
	if err != nil || plan.Class != module.ClassAdmin || !plan.Final || plan.To != "remove the campaign Spring" || plan.Money != nil {
		t.Errorf("a removal is planned as %+v, %v", plan, err)
	}
	both := map[string]any{"operation": prefix + anything, "path": []any{"customersId=" + shop}, "body": `{"mutateOperations": [
		{"campaignBudgetOperation": {"update": {"resourceName": "` + large + `", "amountMicros": "120000000"}, "updateMask": "amountMicros"}}, {"adGroupOperation": {"remove": "` + group + `"}}]}`}
	_, err = e.Plan("ada", "administer", both)
	growthtest.Refused(t, err, "Make two calls of it")
	alone := mutate("campaigns", updating(running, "containsEuPoliticalAdvertising", `"containsEuPoliticalAdvertising": "DOES_NOT_CONTAIN_EU_POLITICAL_ADVERTISING"`))
	if plan, err = e.Plan("ada", "administer", alone); err != nil || plan.Class != module.ClassAdmin || plan.Final || plan.Money != nil {
		t.Errorf("what costs nothing and takes an administrator is planned as %+v, %v", plan, err)
	}

	low, _ := working(t, "operate")
	if _, err = low.Plan("ada", "administer", gone); err == nil {
		t.Error("an agent of the level operate asks for a removal")
	}

	user := "customers/" + shop + "/customerUserAccesses/77"
	g.has(user, obj{"emailAddress": "jane@example.com", "accessRole": "STANDARD"})
	plan, err = e.Plan("ada", "administer", mutate("customerUserAccesses", `{"operation": {"remove": "`+user+`"}}`))
	if err != nil || plan.To != "remove the access jane@example.com" || !plan.Final {
		t.Errorf("taking somebody's access is planned as %+v, %v", plan, err)
	}

	job := "customers/" + shop + "/batchJobs/6"
	g.has(job, obj{"status": "PENDING", "metadata": obj{"operationCount": "12"}})
	runs := map[string]any{"operation": prefix + "customers.batchJobs.run", "path": []any{"customersId=" + shop, "batchJobsId=6"}}
	first, err := e.Plan("ada", "administer", runs)
	if err != nil || !first.Final || first.Target != job || !slices.Contains(first.Notes, "Changes in the job: 12.") {
		t.Fatalf("a batch job is planned as %+v, %v", first, err)
	}
	g.has(job, obj{"status": "PENDING", "metadata": obj{"operationCount": "13"}})
	if then, planned := e.Plan("ada", "administer", runs); planned != nil || then.Judged == first.Judged {
		t.Errorf("one more change in the job goes unseen: %+v, %v", then, planned)
	}
}

// A RECOMMENDATION'S BUDGET is held to the company's limits as any other is.
func TestARecommendationIsHeldToTheLimits(t *testing.T) {
	e, g := working(t, "administer")
	one := "customers/" + shop + "/recommendations/abc"
	g.has(one, obj{"type": "CAMPAIGN_BUDGET", "campaignBudget": large})
	apply := func(params string) map[string]any {
		return map[string]any{"operation": prefix + applies, "path": []any{"customersId=" + shop}, "body": `{"operations": [{"resourceName": "` + one + `"` + params + `}]}`}
	}
	plan, err := e.Plan("ada", "change", apply(`, "campaignBudget": {"newBudgetAmountMicros": "120000000"}`))
	if err != nil || plan.Class != module.ClassSpend || plan.Money == nil || plan.Money.Adds != 20_000_000 || plan.To != "apply 1 recommendation of Google's" {
		t.Errorf("a higher budget is planned as %+v, %v", plan, err)
	}
	if _, err = e.Plan("ada", "change", apply(`, "campaignBudget": {"newBudgetAmountMicros": "900000000000"}`)); err == nil {
		t.Error("a budget past the limit is planned")
	}
	if plan, err = e.Plan("ada", "change", apply(`, "campaignBudget": {"newBudgetAmountMicros": "50000000"}`)); err != nil || plan.Class != module.ClassOperate {
		t.Errorf("a lower budget is planned as %+v, %v", plan, err)
	}
	if plan, err = e.Plan("ada", "administer", apply("")); err != nil || plan.Class != module.ClassAdmin {
		t.Errorf("Google's own amount is planned as %+v, %v", plan, err)
	}
}

// WHAT NOBODY CAN READ COUNTS AS THE HIGHEST THAT IT MAY BE. Where Google only does not answer now,
// nothing is asked of anybody.
func TestWhatCanNotBeRead(t *testing.T) {
	e, g := working(t, "operate")
	lower := mutate("adGroups", updating(group, "cpcBidMicros", `"cpcBidMicros": "1"`))
	if plan, err := e.Plan("ada", "change", lower); err != nil || plan.Class != module.ClassOperate {
		t.Fatalf("a lower bid is planned as %+v, %v", plan, err)
	}
	g.unread["ad_group"] = 400
	if plan, err := e.Plan("ada", "change", lower); err != nil || plan.Class != module.ClassSpend {
		t.Errorf("a bid that nobody can compare is planned as %+v, %v", plan, err)
	}
	g.unread["ad_group"] = 503
	if plan, err := e.Plan("ada", "change", lower); err == nil {
		t.Errorf("while Google is down it is planned as %+v", plan)
	}
	delete(g.unread, "ad_group")
	_, err := e.Plan("ada", "change", mutate("adGroups", updating("customers/"+shop+"/adGroups/5", "name", `"name": "x"`)))
	growthtest.Refused(t, err, "has no customers/"+shop+"/adGroups/5")
}

// MANY CHANGES ARE READ BY THEMSELVES, up to ten, and then as one line each. More than an
// administrator would read can't be asked for at once, and harmless ones can.
func TestManyChanges(t *testing.T) {
	e, g := working(t, "operate")
	all := func(n int, status string) map[string]any {
		var each []string
		for i := range n {
			name := fmt.Sprintf("customers/%s/adGroups/%d", shop, 100+i)
			g.has(name, obj{"name": fmt.Sprintf("Group %d", i+1), "status": map[string]string{"PAUSED": "ENABLED", "ENABLED": "PAUSED"}[status]})
			each = append(each, `{"update": {"resourceName": "`+name+`", "status": "`+status+`"}, "updateMask": "status"}`)
		}
		return mutate("adGroups", `{"operations": [`+strings.Join(each, ", ")+`]}`)
	}
	plan, err := e.Plan("ada", "change", all(10, "ENABLED"))
	if err != nil || len(plan.Changes) != 10 || plan.Changes[9].About != "Ad group Group 10" || plan.To != "turn on 10 ad groups" {
		t.Errorf("ten are planned as %+v, %v", plan, err)
	}
	plan, err = e.Plan("ada", "change", all(mostAsked, "ENABLED"))
	if err != nil || len(plan.Changes) != 10 || plan.Changes[9].About != "40 more" || len(plan.Changes[9].Fields) != 40 || plan.Changes[9].Fields[0].Label != "Ad group Group 10" || plan.Changes[9].Fields[0].After != "turn on; status: ENABLED" {
		t.Errorf("forty-nine are planned as %+v, %v", plan, err)
	}
	_, err = e.Plan("ada", "change", all(mostAsked+1, "ENABLED"))
	growthtest.Refused(t, err, "is asked about 49 changes at once at the most, and these are 50")
	plan, err = e.Plan("ada", "change", all(mostAsked+3, "PAUSED"))
	if err != nil || plan.Class != module.ClassOperate || !slices.Contains(plan.Notes, "3 more changes stand in the request alone.") {
		t.Errorf("harmless ones are planned as %+v, %v", plan.Notes, err)
	}
}

// AN ADMINISTRATOR READS WHAT CUSTOMERS WILL: the texts of an ad, and where it leads.
func TestTheWordsOfAnAd(t *testing.T) {
	e, _ := working(t, "operate")
	plan, err := e.Plan("ada", "change", mutate("ads", updating("customers/"+shop+"/ads/6", "responsiveSearchAd.headlines,finalUrls,name",
		`"name": "Boots", "responsiveSearchAd": {"headlines": [{"text": "Warm boots"}, {"text": "Free returns"}]}, "finalUrls": ["https://example.com/boots"]`)))
	if err == nil {
		t.Fatalf("an ad that is not there is planned as %+v", plan)
	}
	e, g := working(t, "operate")
	g.has("customers/"+shop+"/ads/6", obj{"name": "Shoes", "responsiveSearchAd": obj{"headlines": []any{obj{"text": "Shoes"}}}})
	plan, err = e.Plan("ada", "change", mutate("ads", updating("customers/"+shop+"/ads/6", "responsiveSearchAd.headlines,finalUrls,name",
		`"name": "Boots", "responsiveSearchAd": {"headlines": [{"text": "Warm boots"}, {"text": "Free returns"}]}, "finalUrls": ["https://example.com/boots"]`)))
	if err != nil || plan.Class != module.ClassPublic || len(plan.Changes) != 1 {
		t.Fatalf("an ad is planned as %+v, %v", plan, err)
	}
	if one := plan.Changes[0]; one.Text != "Headline: Warm boots\nHeadline: Free returns\nFinal url: https://example.com/boots" || len(one.Fields) != 2 || one.Fields[0].Before != "Headline: Shoes" || one.Fields[1].After != "Boots" {
		t.Errorf("an administrator reads %+v", one)
	}
}

func TestWhatThePauseTakes(t *testing.T) {
	e, _ := working(t, "operate")
	for name, resources := range map[string][]any{
		"nothing": {}, "a budget": {large}, "two kinds": {running, group}, "two ad accounts": {running, "customers/" + blog + "/campaigns/1"},
		"no resource": {"Spring"}, "too many": slices.Repeat([]any{running}, mostPaused+1),
	} {
		if _, err := e.Plan("ada", "pause", map[string]any{"resources": resources}); err == nil {
			t.Errorf("%s is paused", name)
		}
	}
	for amount, want := range map[string]int64{"25.50": 25_500_000, " 7 ": 7_000_000, "0.000001": 1, "0": 0, "-5": 0, "1e3": 0, "1/2": 0, "": 0, "0.0000001": 0, "1,5": 0, "99999999999999": 0, ".": 0} {
		if n, is := microsOf(amount); is != (want > 0) || is && n != want {
			t.Errorf("%q is %d, %v", amount, n, is)
		}
	}
	for name, args := range map[string]map[string]any{"a campaign": {"budget": running, "amount": "5"}, "no amount": {"budget": large, "amount": "much"}} {
		if _, err := e.Plan("ada", "set_budget", args); err == nil {
			t.Errorf("%s is set", name)
		}
	}
}
