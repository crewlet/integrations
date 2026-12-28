package main

import (
	"slices"
	"testing"
	"time"

	"github.com/crewlet/integrations/modules/meta_ads/meta"
	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// META COUNTS SOME CURRENCIES IN THEIR WHOLE UNITS. Read in hundredths, a budget of 5,000 yen would
// be 50, and pass a limit a hundred times.
func TestEveryCurrencyIsReadInItsOwnUnits(t *testing.T) {
	for _, currency := range []string{"CLP", "COP", "CRC", "HUF", "ISK", "IDR", "JPY", "KRW", "PYG", "TWD", "VND"} {
		t.Run(currency, func(t *testing.T) {
			if n, err := millionths("5000", currency); err != nil || n != 5000*million {
				t.Errorf("it is %d: %v", n, err)
			}
			if u, err := units("5000", currency); err != nil || u != "5000" {
				t.Errorf("an agent's 5000 is %s: %v", u, err)
			}
			if u, err := units("5000.00", currency); err != nil || u != "5000" {
				t.Errorf("an agent's 5000.00 is %s: %v", u, err)
			}
			if _, err := units("5000.5", currency); err == nil {
				t.Error("it takes half a unit")
			}
			if is := amount("5000", currency); is != "5000 "+currency {
				t.Errorf("a person reads %s", is)
			}
		})
	}
	for _, currency := range cents {
		n, err := millionths("5000", currency)
		u, err2 := units("50", currency)
		if err != nil || err2 != nil || n != 50*million || u != "5000" || amount("5005", currency) != "50.05 "+currency {
			t.Errorf("%s is %d, %s and %s: %v, %v", currency, n, u, amount("5005", currency), err, err2)
		}
	}
	for _, currency := range []string{"", "XXX", "eur", "KWD"} {
		if _, err := millionths("1", currency); err == nil {
			t.Errorf("%q has an amount", currency)
		}
	}
}

// The yen's whole units, all the way to the company's limits.
func TestALimitHoldsInYen(t *testing.T) {
	s := newGraph(t)
	engine := acmes(t, s, "operate")
	engine.Agents["ada"].Scope = []string{other}
	engine.Spend = map[string]moduletest.Limits{other: {Currency: "JPY", PerChange: 1000 * million, Daily: 2000 * million}}
	plan, err := engine.Plan("ada", "set_budget", args{"level": "campaign", "id": "9", "amount": "1500"})
	if err != nil || plan.Money.Adds != 800*million || plan.Money.Daily != 700*million || plan.Money.Currency != "JPY" {
		t.Errorf("it is %+v: %v", plan.Money, err)
	}
	if _, err = engine.Plan("ada", "set_budget", args{"level": "campaign", "id": "9", "amount": "1701"}); err == nil {
		t.Error("1,001 yen more pass a limit of 1,000")
	}
}

// What a day comes to, campaign by campaign.
func TestWhatADayComesTo(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	const day = 24 * time.Hour
	for name, c := range map[string]struct {
		campaign budget
		sets     []budget
		want     int64
	}{
		"a daily budget":                     {budget{status: active, daily: 50}, []budget{{status: active, daily: 7}}, 50},
		"a campaign that is paused":          {budget{status: paused, daily: 50}, []budget{{status: active, daily: 7}}, 0},
		"a paused one with ad sets that run": {budget{status: paused}, []budget{{status: active, daily: 7}}, 0},
		"one that has ended":                 {budget{status: active, daily: 50, ends: now}, nil, 0},
		"its ad sets":                        {budget{status: active}, []budget{{status: active, daily: 7}, {status: paused, daily: 9}, {status: active, daily: 5}}, 12},
		"a rest over the days, rounded up":   {budget{status: active, lifetime: 900, left: 100, ends: now.Add(3 * day)}, nil, 34},
		"a rest over two days and an hour":   {budget{status: active, lifetime: 900, left: 100, ends: now.Add(2*day + time.Hour)}, nil, 50},
		"a rest over an hour less than two":  {budget{status: active, lifetime: 900, left: 100, ends: now.Add(2*day - time.Hour)}, nil, 100},
		"a rest up to the last second":       {budget{status: active, lifetime: 900, left: 900, starts: now.Add(12 * time.Hour), ends: now.Add(12*time.Hour + 3*day - time.Second)}, nil, 300},
		"a run that starts next year":        {budget{status: active, lifetime: 900, left: 900, starts: now.AddDate(1, 0, 0), ends: now.AddDate(1, 0, 3)}, nil, 300},
		"one that starts after it ends":      {budget{status: active, lifetime: 900, left: 900, starts: now.AddDate(1, 0, 0), ends: now.AddDate(0, 1, 0)}, nil, 900},
		"one that began":                     {budget{status: active, lifetime: 900, left: 90, starts: now.AddDate(0, -1, 0), ends: now.Add(3 * day)}, nil, 30},
		"a campaign's over its ad sets' run": {budget{status: active, lifetime: 900, left: 900, ends: now.Add(30 * day)},
			[]budget{{status: active, ends: now.Add(2 * day)}, {status: active, starts: now.Add(day), ends: now.Add(3 * day)}, {status: paused, ends: now.Add(20 * day)}}, 300},
		"where one of them has no end": {budget{status: active, lifetime: 900, left: 900, ends: now.Add(30 * day)},
			[]budget{{status: active, ends: now.Add(2 * day)}, {status: active}}, 30},
		"an ad set's within its campaign's":  {budget{status: active, starts: now.Add(day), ends: now.Add(3 * day)}, []budget{{status: active, lifetime: 80, left: 80, ends: now.Add(30 * day)}}, 40},
		"on some days of the week":           {budget{status: active}, []budget{{status: active, lifetime: 80, left: 80, ends: now.Add(28 * day), schedule: []time.Weekday{time.Monday}}}, 20},
		"on no day that anybody can read":    {budget{status: active}, []budget{{status: active, lifetime: 80, left: 80, ends: now.Add(28 * day), schedule: []time.Weekday{}}}, 80},
		"a campaign's on no day of those":    {budget{status: active, lifetime: 80, left: 80, ends: now.Add(28 * day)}, []budget{{status: active, schedule: []time.Weekday{}}}, 80},
		"a campaign's on some days of those": {budget{status: active, lifetime: 80, left: 80, ends: now.Add(28 * day)}, []budget{{status: active, schedule: []time.Weekday{time.Monday}}}, 20},
		"a rest on the last day":             {budget{status: active, lifetime: 900, left: 100, ends: now.Add(time.Hour)}, nil, 100},
		"a rest that nobody says an end of":  {budget{status: active, lifetime: 900, left: 100}, nil, 100},
		"an ad set's rest":                   {budget{status: active}, []budget{{status: active, lifetime: 80, left: 80, ends: now.Add(2 * day)}}, 40},
		"a status that nobody knows":         {budget{status: "IN_REVIEW", daily: 50}, nil, 50},
	} {
		b := &books{zone: time.UTC, now: now, campaigns: map[string]budget{"c": c.campaign}, adSets: map[string]budget{"else": {campaign: "x", status: active, daily: 1000}}}
		for i, set := range c.sets {
			set.campaign = "c"
			b.adSets[string(rune('a'+i))] = set
		}
		if got, err := daily(b.rates()); err != nil || got != c.want {
			t.Errorf("%s comes to %d, and not %d: %v", name, got, c.want, err)
		}
	}
}

// A number that is no day of the week shows no ads: cut to fewer bits, it could pass for one.
func TestAScheduleNamesDaysOfTheWeek(t *testing.T) {
	is, err := budgetOf(map[string]any{"adset_schedule": `[{"days":[0,6,7,-1,4294967297]}]`}, "EUR")
	if err != nil || !slices.Equal(is.schedule, []time.Weekday{time.Sunday, time.Saturday}) {
		t.Errorf("it is %v: %v", is.schedule, err)
	}
}

// A budget for as long as a campaign runs counts by the days that are left, from what Meta answers.
func TestALifetimeBudgetCountsByItsDays(t *testing.T) {
	s := newGraph(t)
	ends := time.Now().Add(10*24*time.Hour + time.Hour).UTC().Format("2006-01-02T15:04:05-0700")
	s.put("campaigns", "4", acme, obj{"name": "Sale", "status": paused, "lifetime_budget": "100000", "budget_remaining": "90001", "stop_time": ends})
	engine := acmes(t, s, "operate")
	plan, err := engine.Plan("ada", "enable", args{"level": "campaign", "ids": []string{"4"}})
	if err != nil || plan.Money.Adds != 90_001_000 {
		t.Errorf("900.01 over ten days are %+v: %v", plan.Money, err)
	}
	if plan, err = engine.Plan("ada", "set_budget", args{"level": "campaign", "id": "4", "amount": "900", "kind": "lifetime"}); err != nil || plan.Class != module.ClassOperate {
		t.Errorf("a lower one is %q: %v", plan.Class, err)
	}
	// One in place of a daily budget is all still there, whatever is left of the day's.
	s.put("campaigns", "5", acme, obj{"name": "Daily", "status": active, "daily_budget": "1000", "budget_remaining": "700", "stop_time": ends})
	if plan, err = engine.Plan("ada", "change", calls(campaignUpdate, "5", `{"lifetime_budget":20000}`)); err != nil || plan.Money.Adds != 10_000_000 {
		t.Errorf("200 over ten days in place of 10 a day are %+v: %v", plan.Money, err)
	}
	// What is spent of it counts for the new one too, so 100 more are spread over the days.
	s.things["4"]["status"] = active
	if plan, err = engine.Plan("ada", "set_budget", args{"level": "campaign", "id": "4", "amount": "1100", "kind": "lifetime"}); err != nil || plan.Money.Adds != 10_000_000 {
		t.Errorf("1,100 over ten days in place of 1,000 are %+v: %v", plan.Money, err)
	}
}

// CREWLET DROPS AN ADMINISTRATOR'S YES IF A CHANGE ADDS MORE BY THEN, and the ads go on spending
// while they read. So the figure is the same half an hour later, with some of the budget gone.
func TestWhatAChangeAddsStaysWhileSomebodyReadsIt(t *testing.T) {
	const day = 24 * time.Hour
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	at := func(in time.Duration) string { return now.Add(in).Format(time.RFC3339) }
	for name, c := range map[string]struct {
		with map[string]any
		want int64 // in cents
	}{
		"a higher budget":                 {map[string]any{"lifetime_budget": "11000"}, 100},
		"a higher one for a longer time":  {map[string]any{"lifetime_budget": "11000", "stop_time": at(20*day + 6*time.Hour)}, 50},
		"a longer time":                   {map[string]any{"stop_time": at(20*day + 6*time.Hour)}, 0},
		"a daily one in its place":        {map[string]any{"daily_budget": "500", "lifetime_budget": "0"}, 500},
		"a higher one for a shorter time": {map[string]any{"lifetime_budget": "11000", "stop_time": at(5*day + 6*time.Hour)}, 1000},
	} {
		of := func(now time.Time, left string) int64 {
			was := map[string]any{"status": active, "lifetime_budget": "10000", "budget_remaining": left, "stop_time": at(10*day + 6*time.Hour)}
			is, err := budgetOf(was, "EUR")
			if err != nil {
				t.Fatal(err)
			}
			b := &books{currency: "EUR", zone: time.UTC, now: now, campaigns: map[string]budget{"4": is}, adSets: map[string]budget{}}
			before := b.rates()
			if _, err = b.takes(&call{op: meta.Operation{ID: campaignUpdate}, id: "4", was: was, with: c.with}, "0"); err != nil {
				t.Fatal(err)
			}
			n, err := adds(before, b.rates())
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		first, later := of(now, "8000"), of(now.Add(30*time.Minute), "7777")
		if first != c.want*10_000 || later > first {
			t.Errorf("%s adds %d, and %d half an hour later", name, first, later)
		}
	}
}

// AN EARLIER END LETS A BUDGET FOR THE WHOLE RUN OUT IN FEWER DAYS, and so does a later start. The
// company's limit holds both, wherever the budget is.
func TestAShorterRunIsHeldToTheLimit(t *testing.T) {
	const day = 24 * time.Hour
	at := func(in time.Duration) string { return time.Now().Add(in).UTC().Format("2006-01-02T15:04:05-0700") }
	s := newGraph(t)
	s.put("campaigns", "4", acme, obj{"name": "Sale", "status": active, "lifetime_budget": "3000000", "budget_remaining": "3000000", "stop_time": at(300 * day)})
	s.put("adsets", "41", acme, obj{"name": "In the sale", "campaign_id": "4", "status": active, "end_time": at(300 * day)})
	s.put("ads", "411", acme, obj{"name": "On sale", "campaign_id": "4", "adset_id": "41", "status": active, "ad_schedule_end_time": at(200 * day)})
	s.put("campaigns", "5", acme, obj{"name": "Daily", "status": active, "daily_budget": "1000", "stop_time": at(300 * day)})
	s.put("adsets", "51", acme, obj{"name": "Oslo", "campaign_id": "5", "status": active, "end_time": at(300 * day)})
	s.put("ads", "511", acme, obj{"name": "Fjord", "campaign_id": "5", "adset_id": "51", "status": active, "ad_schedule_end_time": at(200 * day)})
	s.put("adsets", "33", acme, obj{"name": "Rome", "campaign_id": "3", "status": active, "lifetime_budget": "3000000", "budget_remaining": "3000000", "end_time": at(300 * day)})
	engine := acmes(t, s, "operate")
	engine.Spend[acme] = moduletest.Limits{Currency: "EUR", PerChange: 100_000 * million, Daily: 100_000 * million}
	for name, c := range map[string]struct {
		args  args
		class module.Class
		adds  int64 // in whole euros, about: some seconds pass
	}{
		"a campaign's end":                 {calls(campaignUpdate, "4", `{"stop_time":"`+at(day)+`"}`), module.ClassSpend, 29_900},
		"an ad set's":                      {calls(adSetUpdate, "33", `{"end_time":"`+at(day)+`"}`), module.ClassSpend, 29_900},
		"an ad set's below a whole budget": {calls(adSetUpdate, "41", `{"end_time":"`+at(day)+`"}`), module.ClassSpend, 29_900},
		"an ad's there":                    {calls(adUpdate, "411", `{"ad_schedule_end_time":"`+at(day)+`"}`), module.ClassSpend, 0},
		"with a lower whole budget":        {calls(adSetUpdate, "33", `{"end_time":"`+at(day)+`","lifetime_budget":2000000}`), module.ClassSpend, 19_900},
		"a later start":                    {calls(adSetUpdate, "33", `{"start_time":"`+at(299*day)+`"}`), module.ClassSpend, 29_900},
		"fewer days of the week":           {calls(adSetUpdate, "33", `{"adset_schedule":[{"start_minute":0,"end_minute":1440,"days":[1]}]}`), module.ClassSpend, 590},
		"an ad set with a run next year":   {calls(adSetCreate, "", `{"name":"x","campaign_id":"3","lifetime_budget":3000000,"start_time":"`+at(364*day)+`","end_time":"`+at(366*day)+`"}`), module.ClassSpend, 15_000},
		"a campaign's with a daily budget": {calls(campaignUpdate, "5", `{"stop_time":"`+at(day)+`"}`), module.ClassOperate, 0},
		"an ad set's below a daily budget": {calls(adSetUpdate, "51", `{"end_time":"`+at(day)+`"}`), module.ClassOperate, 0},
		"an ad's below a daily budget":     {calls(adUpdate, "511", `{"ad_schedule_end_time":"`+at(day)+`"}`), module.ClassOperate, 0},
	} {
		plan, err := engine.Plan("ada", "change", c.args)
		if err != nil || plan.Class != c.class {
			t.Errorf("%s is of the class %q: %v", name, plan.Class, err)
			continue
		}
		if m := plan.Money; m != nil && (m.Adds < (c.adds-1)*million || m.Adds > (c.adds+c.adds/20)*million) {
			t.Errorf("%s adds %d", name, m.Adds/million)
		}
	}
	engine = acmes(t, s, "operate")
	if _, err := engine.Plan("ada", "change", calls(adSetUpdate, "33", `{"end_time":"`+at(day)+`"}`)); err == nil {
		t.Error("a whole budget in one day passes the company's limit")
	}
	for _, name := range []string{"time_start", "time_stop"} {
		_, err := engine.Plan("ada", "change", calls(adSetUpdate, "33", `{"`+name+`":"`+at(day)+`"}`))
		refusal(t, err, "which is another name of it")
	}
}

// A list that breaks off, an amount that is none and a currency that nobody knows all keep money
// from being spent. So does an ad account that shows no ads.
func TestNoMoneyIsSpentThatNobodyCanCount(t *testing.T) {
	enable := args{"level": "campaign", "ids": []string{"2"}}
	for name, breaks := range map[string]func(*graph){
		"no list":          func(s *graph) { s.refuse["GET "+acme+"/adsets"] = "500 2 0 Down." },
		"no amount":        func(s *graph) { s.things["1"]["daily_budget"] = "a lot" },
		"another currency": func(s *graph) { s.things[acme]["currency"] = "KWD" },
		"a disabled one":   func(s *graph) { s.things[acme]["account_status"] = 2 },
	} {
		s := newGraph(t)
		breaks(s)
		if _, err := acmes(t, s, "operate").Plan("ada", "enable", enable); err == nil {
			t.Errorf("%s: it may be spent", name)
		}
	}
}
