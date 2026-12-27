package moduletest_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// most is what the tests' company lets its agents spend: 50 EUR for a call, 500 for a day.
var most = moduletest.Limits{Currency: "EUR", PerChange: 50_000_000, Daily: 500_000_000}

// raise is a plan that adds this much to a day of act_7, which has so much already.
func raise(adds, daily int64) module.PlanAnswer {
	return module.PlanAnswer{
		Class: module.ClassSpend, To: "raise the budget of Summer", Account: module.PlanAccount{ID: "act_7", Name: "Acme"},
		Money:   &module.Money{Currency: "EUR", Adds: adds, Daily: daily, Serves: true},
		Changes: []module.PlanChange{{About: "Summer", Fields: []module.PlanField{{Name: "budget", Before: "40 EUR", After: "50 EUR"}}}},
		Writes:  []module.PlanWrite{write("", "POST", "campaigns/77", `{"budget":5000}`)},
	}
}

// WHAT A CALL SPENDS IS HELD TO THE COMPANY'S LIMITS for the account, both of them, and
// nothing is sent of a call that goes past one. What adds nothing goes past none.
func TestACallThatSpendsIsHeldToTheLimits(t *testing.T) {
	const refuses = "the engine refuses the call, and asks nobody: "
	off := raise(1, 0)
	off.Money.Serves, off.Money.State = false, "DISABLED"
	silent := raise(1, 0)
	silent.Money.Serves = false
	for name, c := range map[string]struct {
		limits moduletest.Limits
		plan   module.PlanAnswer
		want   string
	}{
		"up to both":             {most, raise(50_000_000, 450_000_000), ""},
		"past one call":          {most, raise(50_500_000, 0), "one call may add 50 EUR to a day of act_7, and this one adds 50.5 EUR"},
		"past a day":             {most, raise(50_000_000, 450_000_001), "a day of act_7 may come to 500 EUR, and this call makes it 500.000001 EUR"},
		"nothing added":          {most, raise(0, 900_000_000), ""},
		"something taken off":    {most, raise(-1, 900_000_000), ""},
		"no limit for a day":     {moduletest.Limits{Currency: "EUR", PerChange: 1}, raise(0, 0), "the company has not said what agents may spend in act_7: it takes both limits (Engine.Spend)"},
		"no limit for a call":    {moduletest.Limits{Currency: "EUR", Daily: 1}, raise(0, 0), "the company has not said what agents may spend in act_7: it takes both limits (Engine.Spend)"},
		"another currency":       {moduletest.Limits{Currency: "USD", PerChange: 9, Daily: 9}, raise(0, 0), "the limits for act_7 are in USD, and the account has EUR"},
		"a limit in no currency": {moduletest.Limits{PerChange: 9, Daily: 9}, raise(0, 0), "the limits for act_7 are in no currency, and the account has EUR"},
		"an account that is off": {most, off, "the vendor shows no ads of act_7 now: DISABLED"},
		"off without a word":     {most, silent, "the vendor shows no ads of act_7 now: it is not said why"},
	} {
		sent := 0
		engine := opens(t, always(c.plan), func(http.ResponseWriter, *http.Request) { sent++ })
		engine.Spend["act_7"] = c.limits
		for call, does := range map[string]func() error{
			"planned": func() error { _, err := engine.Plan("ada", "buy", nil); return err },
			"allowed": func() error { _, err := engine.Allow("ada", "buy", nil); return err },
		} {
			if err := does(); (err == nil) != (c.want == "") || err != nil && err.Error() != refuses+c.want {
				t.Errorf("%s, %s: %v, want %s", name, call, err, c.want)
			}
		}
		if made := c.want == ""; (sent == 1) != made || sent > 1 {
			t.Errorf("%s: the vendor is sent %d requests", name, sent)
		}
	}
	if _, err := opens(t, always(raise(0, 0)), nobody).Plan("ada", "buy", nil); err == nil || !strings.HasPrefix(err.Error(), refuses+"the company has not said") {
		t.Errorf("an account that the company does not name: %v", err)
	}
}

// OF TWO CALLS THAT EACH FIT, THE SECOND IS REFUSED once the first is made: the program reads
// the account anew for each, and the day has no room for both.
func TestTheSecondOfTwoCallsNoLongerFits(t *testing.T) {
	budgets := map[string]int64{"summer": 200, "winter": 200} // in EUR
	vendor := http.NewServeMux()
	vendor.HandleFunc("GET api.shop.example.com/v1/campaigns", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(budgets)
	})
	vendor.HandleFunc("POST api.shop.example.com/v1/campaigns/{name}", func(_ http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&budgets)
	})
	more := func(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
		var args struct{ Campaign string }
		if err := json.Unmarshal(q.Args, &args); err != nil {
			return module.PlanAnswer{}, err
		}
		resp, err := run.HTTP("key").Get(api + "campaigns")
		if err != nil {
			return module.PlanAnswer{}, err
		}
		defer resp.Body.Close()
		var now map[string]int64
		if err := json.NewDecoder(resp.Body).Decode(&now); err != nil {
			return module.PlanAnswer{}, err
		}
		day := int64(0)
		for budget := range maps.Values(now) {
			day += budget * 1_000_000
		}
		plan := raise(50_000_000, day)
		plan.Writes = []module.PlanWrite{write("", "POST", "campaigns/"+args.Campaign, fmt.Sprintf(`{%q:%d}`, args.Campaign, now[args.Campaign]+50))}
		return plan, nil
	}
	engine := opens(t, plans(more), vendor.ServeHTTP)
	engine.Spend["act_7"] = moduletest.Limits{Currency: "EUR", PerChange: 50_000_000, Daily: 480_000_000}
	summer, winter := map[string]any{"campaign": "summer"}, map[string]any{"campaign": "winter"}
	for _, args := range []map[string]any{summer, winter} {
		if plan, err := engine.Plan("ada", "buy", args); err != nil || *plan.Money != (module.Money{Currency: "EUR", Adds: 50_000_000, Daily: 400_000_000, Serves: true}) {
			t.Fatalf("%v by itself is planned as %+v, %v", args, plan.Money, err)
		}
	}
	if told, err := engine.Allow("ada", "buy", summer); err != nil || told[0].Outcome != moduletest.Made {
		t.Fatalf("the first is %+v, %v", told, err)
	}
	const want = "the engine refuses the call, and asks nobody: a day of act_7 may come to 480 EUR, and this call makes it 500 EUR"
	if _, err := engine.Allow("ada", "buy", winter); err == nil || err.Error() != want {
		t.Errorf("the second is %v, want %s", err, want)
	}
	if budgets["summer"] != 250 || budgets["winter"] != 200 {
		t.Errorf("the vendor has %v", budgets)
	}
}

// ONCE A CALL IS ALLOWED IT MAY ADD LESS, AND NEVER MORE, and the day may be another: others
// work in the account too. The limits are held to what the engine is told then.
func TestWhatMayMoveOnceACallIsAllowed(t *testing.T) {
	const different = "the plan came out different when the engine asked again, and then it sends nothing: "
	money := func(change func(*module.Money)) module.Money {
		m := module.Money{Currency: "EUR", Adds: 10_000_000, Daily: 40_000_000, Serves: true}
		change(&m)
		return m
	}
	for name, c := range map[string]struct {
		then module.Money
		want string
	}{
		"nothing moved":     {money(func(*module.Money) {}), ""},
		"another day":       {money(func(m *module.Money) { m.Daily = 490_000_000 }), ""},
		"it adds less":      {money(func(m *module.Money) { m.Adds = 9_999_999 }), ""},
		"it takes some off": {money(func(m *module.Money) { m.Adds = -1 }), ""},
		"it adds more": {money(func(m *module.Money) { m.Adds = 10_000_001 }),
			different + "money.adds was 10000000, and is 10000001: it may be less by then, and never more"},
		"no room is left": {money(func(m *module.Money) { m.Daily = 490_000_001 }),
			"the engine does not make the call that was allowed: a day of act_7 may come to 500 EUR, and this call makes it 500.000001 EUR"},
		"the account is off": {money(func(m *module.Money) { m.Serves, m.State = false, "PAUSED" }),
			"the engine does not make the call that was allowed: the vendor shows no ads of act_7 now: PAUSED"},
		"less than nothing": {money(func(m *module.Money) { m.Daily = -1 }),
			"the engine does not take the plan when it asks again: money.daily is -1 and money.adds 10000000, and no account spends less than nothing in a day"},
		"another currency": {money(func(m *module.Money) { m.Currency = "USD" }),
			"the engine does not make the call that was allowed: the limits for act_7 are in EUR, and the account has USD"},
		"more, past a limit": {money(func(m *module.Money) { m.Adds = 50_000_001 }),
			"the engine does not make the call that was allowed: one call may add 50 EUR to a day of act_7, and this one adds 50.000001 EUR"},
	} {
		asked := 0
		engine := opens(t, plans(func(context.Context, *module.Run, module.PlanQuestion) (module.PlanAnswer, error) {
			plan := raise(10_000_000, 40_000_000)
			if asked++; asked > 1 {
				plan.Money = &c.then
			}
			return plan, nil
		}), func(http.ResponseWriter, *http.Request) {})
		engine.Spend["act_7"] = most
		if _, err := engine.Allow("ada", "buy", nil); (err == nil) != (c.want == "") || err != nil && err.Error() != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}

	// ANOTHER CURRENCY IS ANOTHER CALL, also where the company has its limits in that by then.
	asked := 0
	var engine *moduletest.Engine
	engine = opens(t, plans(func(context.Context, *module.Run, module.PlanQuestion) (module.PlanAnswer, error) {
		plan := raise(10_000_000, 40_000_000)
		if asked++; asked > 1 {
			plan.Money.Currency = "USD"
			engine.Spend["act_7"] = moduletest.Limits{Currency: "USD", PerChange: 50_000_000, Daily: 500_000_000}
		}
		return plan, nil
	}), nobody)
	engine.Spend["act_7"] = most
	if _, err := engine.Allow("ada", "buy", nil); err == nil || err.Error() != different+`money.currency was "EUR", and is "USD"` {
		t.Errorf("in a currency that nobody allowed: %v", err)
	}
}

// AN AMOUNT IS A TEXT, AND A WHOLE NUMBER, as a program in another language writes it. What is
// missing is not taken for nothing, and money stands beside no other class.
func TestMoneyAsTheProtocolHasIt(t *testing.T) {
	const (
		amount = ", and an amount is a whole number of millionths as a text, up to a trillion of the currency"
		none   = "and no account spends less than nothing in a day"
	)
	adds := func(text string) string {
		return `{"currency":"EUR","adds":` + text + `,"daily":"7","serves":true,"state":""}`
	}
	in := func(currency string) string {
		return `{"currency":"` + currency + `","adds":"0","daily":"0","serves":true,"state":""}`
	}
	for name, c := range map[string]struct {
		class, account, money string
		want                  string
	}{
		"as it is":                {"spend", "act_7", adds(`"0"`), ""},
		"the most there is":       {"spend", "act_7", adds(`"1000000000000000000"`), ""},
		"more than that":          {"spend", "act_7", adds(`"1000000000000000001"`), `money.adds is "1000000000000000001"` + amount},
		"less than can be":        {"spend", "act_7", adds(fmt.Sprintf(`"%d"`, math.MinInt64)), `money.adds is "-9223372036854775808"` + amount},
		"a fraction":              {"spend", "act_7", adds(`"1.5"`), `money.adds is "1.5"` + amount},
		"a sign":                  {"spend", "act_7", adds(`"+1"`), `money.adds is "+1"` + amount},
		"no number":               {"spend", "act_7", adds(`"1 EUR"`), `money.adds is "1 EUR"` + amount},
		"none":                    {"spend", "act_7", `{"currency":"EUR","daily":"0","serves":true}`, `money.adds is ""` + amount},
		"no day":                  {"spend", "act_7", `{"currency":"EUR","adds":"0","serves":true}`, `money.daily is ""` + amount},
		"more off than there is":  {"spend", "act_7", adds(`"-8"`), "money.daily is 7 and money.adds -8, " + none},
		"a currency in words":     {"spend", "act_7", in("euro"), `money.currency is "euro", and one is three capital letters`},
		"no currency":             {"spend", "act_7", in(""), `money.currency is "", and one is three capital letters`},
		"no money":                {"spend", "act_7", "null", "money is not there, and the class is spend: the engine has to know what the call adds to a day"},
		"money of another class":  {"public", "act_7", in("EUR"), "money is there, and the class is public: only a plan that is of the class spend has it"},
		"no account":              {"spend", "", in("EUR"), "account.id is empty, and says which account the company has limited"},
		"an account of a shape":   {"spend", "act-7", in("EUR"), `account.id is "act-7", and has to be act_ and digits`},
		"two of these":            {"spend", "7", in(""), "account.id is \"7\", and has to be act_ and digits\nmoney.currency is \"\", and one is three capital letters"},
		"a word about an account": {"spend", "act_7", `{"currency":"EUR","adds":"0","daily":"0","serves":true,"state":"ACTIVE"}`, ""},
	} {
		about := ""
		if c.account != "" {
			about = `"account":{"id":"` + c.account + `"},`
		}
		answer := `{"answer":{"class":"` + c.class + `","to":"raise it",` + about + `"money":` + c.money +
			`,"changes":[{"about":"Summer"}],"writes":[{"method":"POST","url":"` + api + `budget","as":"key"}]}}`
		engine := opens(t, script(answer), nobody)
		engine.Spend["act_7"] = moduletest.Limits{Currency: "EUR", PerChange: math.MaxInt64, Daily: math.MaxInt64}
		tool := "buy"
		if c.class == "public" {
			tool = "publish"
		}
		_, err := engine.Plan("ada", tool, nil)
		if want := "the engine does not take the plan: " + c.want; (err == nil) != (c.want == "") || err != nil && err.Error() != want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
	number := opens(t, script(`{"answer":{"class":"spend","to":"raise it","account":{"id":"act_7"},"money":`+adds("5")+`}}`), nobody)
	if _, err := number.Plan("ada", "buy", nil); err == nil || !strings.HasPrefix(err.Error(), "the engine does not take the answer: ") {
		t.Errorf("an amount that is no text: %v", err)
	}
}

// ONLY A DEFINITION WITH `spend` has accounts to limit. Without one, a tool that asks for more
// than the class spend has no plan that is of it.
func TestSpendingWithoutAccountsToLimit(t *testing.T) {
	at := definedFrom(t, definedFrom(t, shop, "\nspend:\n", "\nx-spend:\n"), "asks: {for: spend}", "asks: {for: admin}")
	p := always(raise(0, 0))
	engine := moduletest.New(t, at, module.Program{Tools: p.Tools, Plans: p.Plans}, nil)
	engine.Given["key"] = "the-shops-key"
	engine.Agents["ada"] = &moduletest.Agent{Access: module.Access{Level: "manage"}, Given: module.Values{"token": "adas-token"}}
	const want = "the engine does not take the plan: class is spend, and the definition has no spend, which says of what accounts the company limits that"
	if _, err := engine.Plan("ada", "buy", nil); err == nil || err.Error() != want {
		t.Errorf("it is %v, want %s", err, want)
	}
}

// THE ACCOUNTS THAT A COMPANY CAN LIMIT are such as a plan can name, each of them once.
func TestTheAccountsThatACompanyCanLimit(t *testing.T) {
	lists := func(all ...module.SpendAccount) (module.OptionsAnswer, error) {
		p := always(raise(0, 0))
		p.Options = func(context.Context, *module.Run, module.OptionsQuestion) (module.OptionsAnswer, error) {
			return module.OptionsAnswer{Spend: all}, nil
		}
		return opens(t, p, nobody).Options()
	}
	got, err := lists(module.SpendAccount{ID: "act_7", Name: " Acme\nGmbH ", Currency: "EUR"}, module.SpendAccount{ID: "act_8"})
	if want := []module.SpendAccount{{ID: "act_7", Name: "Acme GmbH", Currency: "EUR"}, {ID: "act_8"}}; err != nil || !slices.Equal(got.Spend, want) {
		t.Errorf("the company picks from %+v, %v", got.Spend, err)
	}
	for want, all := range map[string][]module.SpendAccount{
		"it offers 501 of one thing, and the most is 500":                                         make([]module.SpendAccount, 501),
		`it offers the account "", which is no name`:                                              {{Name: "Acme"}},
		`it offers the account "act_7" twice`:                                                     {{ID: "act_7"}, {ID: "act_7"}},
		`the account is "7", and has to be act_ and digits`:                                       {{ID: "7"}},
		`it offers the account "act_7" with the currency "eur", and one is three capital letters`: {{ID: "act_7", Currency: "eur"}},
	} {
		if _, err := lists(all...); err == nil || err.Error() != "the engine does not take the answer: "+want {
			t.Errorf("it is %v, want %s", err, want)
		}
	}
	// THE ACCESS LOG HAS TO HOLD IT TOO, whatever the definition's shape lets through.
	p := always(raise(0, 0))
	p.Options = func(context.Context, *module.Run, module.OptionsQuestion) (module.OptionsAnswer, error) {
		return module.OptionsAnswer{Spend: []module.SpendAccount{{ID: "act 7"}}}, nil
	}
	engine := moduletest.New(t, definedFrom(t, shop, `{pattern: "act_[0-9]{1,18}", says: act_ and digits}`, `{pattern: ".+", says: anything}`), p, nil)
	engine.Given["key"] = "the-shops-key"
	if _, err := engine.Options(); err == nil || !strings.HasPrefix(err.Error(), `the engine does not take the answer: it offers the account "act 7", which is `) {
		t.Errorf("an account that the log cannot hold: %v", err)
	}
}
