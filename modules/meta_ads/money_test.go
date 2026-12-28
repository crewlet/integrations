package main

import (
	"testing"
	"time"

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
		"a rest over the days, rounded up":   {budget{status: active, lifetime: 900, left: 100, ends: now.Add(2*day + time.Hour)}, nil, 34},
		"a rest on the last day":             {budget{status: active, lifetime: 900, left: 100, ends: now.Add(time.Hour)}, nil, 100},
		"a rest that nobody says an end of":  {budget{status: active, lifetime: 900, left: 100}, nil, 100},
		"an ad set's rest":                   {budget{status: active}, []budget{{status: active, lifetime: 80, left: 80, ends: now.Add(day + time.Hour)}}, 40},
		"a status that nobody knows":         {budget{status: "IN_REVIEW", daily: 50}, nil, 50},
	} {
		b := &books{zone: time.UTC, now: now, campaigns: map[string]budget{"c": c.campaign}, adSets: map[string]budget{"else": {campaign: "x", status: active, daily: 1000}}}
		for i, set := range c.sets {
			set.campaign = "c"
			b.adSets[string(rune('a'+i))] = set
		}
		if got, err := b.daily(); err != nil || got != c.want {
			t.Errorf("%s comes to %d, and not %d: %v", name, got, c.want, err)
		}
	}
}

// A budget for as long as a campaign runs counts by the days that are left, from what Meta answers.
func TestALifetimeBudgetCountsByItsDays(t *testing.T) {
	s := newGraph(t)
	ends := time.Now().Add(9*24*time.Hour + time.Hour).UTC().Format("2006-01-02T15:04:05-0700")
	s.put("campaigns", "4", acme, obj{"name": "Sale", "status": paused, "lifetime_budget": "100000", "budget_remaining": "90001", "stop_time": ends})
	engine := acmes(t, s, "operate")
	plan, err := engine.Plan("ada", "enable", args{"level": "campaign", "ids": []string{"4"}})
	if err != nil || plan.Money.Adds != 90_001_000 {
		t.Errorf("900.01 over ten days are %+v: %v", plan.Money, err)
	}
	if plan, err = engine.Plan("ada", "set_budget", args{"level": "campaign", "id": "4", "amount": "900", "kind": "lifetime"}); err != nil || plan.Class != module.ClassOperate {
		t.Errorf("a lower one is %q: %v", plan.Class, err)
	}
	// Nobody knows how much of a new one Meta counts as spent, so all of it counts as left.
	s.things["4"]["status"] = active
	if plan, err = engine.Plan("ada", "set_budget", args{"level": "campaign", "id": "4", "amount": "1100", "kind": "lifetime"}); err != nil || plan.Money.Adds != 19_999_000 {
		t.Errorf("1,100 over ten days in place of 900.01 are %+v: %v", plan.Money, err)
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
