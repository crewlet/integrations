package ads

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
	"testing"
	"time"
)

var today = time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC) // a Saturday

func dayOf(t *testing.T, b books) int64 {
	t.Helper()
	n, err := b.day()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// A DAY COUNTS THE BUDGET OF EVERY CAMPAIGN THAT IS ON AND HAS NOT ENDED, one that several share
// once, and of a total what is left for each day that is to come.
func TestWhatADayComesTo(t *testing.T) {
	b := books{now: today,
		budgets: map[string]budget{"shared": {daily: 10}, "off": {daily: 1000}, "total": {total: 100}, "over": {daily: 7}, "spent": {total: 5}, "open": {total: 9}},
		campaigns: map[string]campaign{
			"a": {status: "ENABLED", budget: "shared"}, "b": {status: "ENABLED", budget: "shared"},
			"c": {status: "PAUSED", budget: "off"},
			"d": {status: "ENABLED", budget: "total", ends: today.AddDate(0, 0, 3), spent: 70},
			"e": {status: "ENABLED", budget: "over", ends: today},
			"f": {status: "ENABLED", budget: "spent", ends: today.AddDate(0, 0, 1), spent: 8},
			"g": {status: "ENABLED", budget: "open", spent: 1},
		}}
	// 10 of the shared one, 30 left of 100 over three days, and all 8 of the one without an end.
	if got := dayOf(t, b); got != 10+10+8 {
		t.Errorf("a day comes to %d", got)
	}
	// Google takes the number of a status too: 2 is on.
	for _, status := range []any{"ENABLED", json.Number("2"), "2", nil} {
		on, err := b.after([]mutation{{of: "campaign", deed: update, name: "c", object: map[string]any{"status": status}, mask: []string{"status"}}})
		if err != nil || dayOf(t, on)-dayOf(t, b) != 1000 {
			t.Errorf("a campaign set to %v adds %d, %v", status, dayOf(t, on)-dayOf(t, b), err)
		}
	}
	for name, one := range map[string]mutation{
		"a campaign that goes": {of: "campaign", deed: remove, name: "d"}, "a budget that goes": {of: "campaign_budget", deed: remove, name: "total"},
	} {
		if less, err := b.after([]mutation{one}); err != nil || dayOf(t, less) != 18 {
			t.Errorf("without %s a day comes to %d, %v", name, dayOf(t, less), err)
		}
	}
}

// A TOTAL IS SPENT IN THE DAYS THAT THE CAMPAIGN RUNS, so one that starts later has fewer of them,
// and so has one that is made to start later or to end earlier.
func TestAShorterTimeSpendsMoreADay(t *testing.T) {
	b := books{now: today, budgets: map[string]budget{"total": {total: 100}},
		campaigns: map[string]campaign{"c": {status: "ENABLED", budget: "total", starts: today.AddDate(0, 0, -30), ends: today.AddDate(0, 0, 10)}}}
	set := func(field, to string) mutation {
		return mutation{of: "campaign", deed: update, name: "c", object: map[string]any{field: to}, mask: []string{field}}
	}
	starts := func(days int) mutation {
		return set("start_date_time", today.AddDate(0, 0, days).Format(time.DateTime))
	}
	ends := func(days int) mutation {
		return set("end_date_time", today.AddDate(0, 0, days).Format(time.DateOnly)+" 23:59:59")
	}
	for name, one := range map[string]struct {
		all  []mutation
		want int64
	}{
		"as it is":          {nil, 10},
		"an earlier end":    {[]mutation{ends(1)}, 50},
		"one by the day":    {[]mutation{set("end_date_time", today.AddDate(0, 0, 1).Format(time.DateOnly))}, 50},
		"one at midnight":   {[]mutation{set("end_date_time", today.AddDate(0, 0, 2).Format(time.DateTime))}, 50},
		"one at noon":       {[]mutation{set("end_date_time", today.Add(36*time.Hour).Format(time.DateTime))}, 100},
		"one far away":      {[]mutation{set("end_date_time", "9999-12-31 23:59:59")}, 1},
		"a later start":     {[]mutation{starts(5)}, 20},
		"both":              {[]mutation{starts(5), ends(5)}, 100},
		"a start long past": {[]mutation{starts(-5)}, 10},
		"no start":          {[]mutation{{of: "campaign", deed: update, name: "c", object: map[string]any{}, mask: []string{"start_date_time"}}}, 10},
	} {
		if after, err := b.after(one.all); err != nil || dayOf(t, after) != one.want {
			t.Errorf("%s: a day comes to %d, want %d, %v", name, dayOf(t, after), one.want, err)
		}
	}
	if _, err := b.after([]mutation{{of: "campaign", deed: update, name: "c", object: map[string]any{"start_date_time": "next year"}, mask: []string{"start_date_time"}}}); err == nil {
		t.Error("a start that nobody can read is counted")
	}
}

// What is left of a total is spread over the days that there are, and rounded up.
func TestWhatIsLeftForADay(t *testing.T) {
	for _, one := range []struct{ left, days, want int64 }{{10, 3, 4}, {9, 3, 3}, {1, 5, 1}, {0, 5, 0}, {-3, 5, 0}, {7, 1, 7}} {
		b := books{now: today, budgets: map[string]budget{"b": {total: 100}},
			campaigns: map[string]campaign{"c": {status: "ENABLED", budget: "b", spent: 100 - one.left, ends: today.AddDate(0, 0, int(one.days))}}}
		if got := dayOf(t, b); got != one.want {
			t.Errorf("%d over %d days is %d a day, want %d", one.left, one.days, got, one.want)
		}
	}
}

// WHAT A CHANGE ADDS NEVER GROWS WHILE THE ADS GO ON SPENDING, or a yes to it would be void before
// anybody gave it. Nor is it ever said to be less than it is.
func TestWhatAChangeAddsNeverGrowsAsTheAdsSpend(t *testing.T) {
	campaigns := func(object map[string]any) mutation {
		return mutation{of: "campaign", deed: update, name: "c", object: object, mask: slices.Collect(maps.Keys(object))}
	}
	total := func(object map[string]any) mutation {
		return mutation{of: "campaign_budget", deed: update, name: "total", object: object, mask: slices.Collect(maps.Keys(object))}
	}
	ends := func(days int) mutation {
		return campaigns(map[string]any{"end_date_time": today.AddDate(0, 0, days-1).Format(time.DateOnly)})
	}
	for name, one := range map[string]struct {
		all  []mutation
		want int64 // while nothing is spent
	}{
		"nothing":                       {nil, 0},
		"a higher total":                {[]mutation{total(map[string]any{"total_amount_micros": "1100"})}, 10},
		"one that is a little higher":   {[]mutation{total(map[string]any{"total_amount_micros": "1007"})}, 1},
		"a lower total":                 {[]mutation{total(map[string]any{"total_amount_micros": "500"})}, 0},
		"an earlier end":                {[]mutation{ends(3)}, 234},
		"a later end":                   {[]mutation{ends(20)}, 0},
		"a higher total, a later end":   {[]mutation{total(map[string]any{"total_amount_micros": "1100"}), ends(20)}, 5},
		"a higher total, earlier too":   {[]mutation{total(map[string]any{"total_amount_micros": "1100"}), ends(5)}, 120},
		"a lower total, an earlier end": {[]mutation{total(map[string]any{"total_amount_micros": "700"}), ends(5)}, 40},
		"so much for each day":          {[]mutation{total(map[string]any{"total_amount_micros": "0", "amount_micros": "70"})}, 70},
		"a daily budget instead":        {[]mutation{campaigns(map[string]any{"campaign_budget": "daily"})}, 30},
		"another total instead":         {[]mutation{campaigns(map[string]any{"campaign_budget": "another"})}, 30},
		"a pause":                       {[]mutation{campaigns(map[string]any{"status": "PAUSED"})}, 0},
		"no campaign":                   {[]mutation{{of: "campaign", deed: remove, name: "c"}}, 0},
	} {
		before := int64(math.MaxInt64)
		for spent := range int64(1200) {
			b := books{now: today, budgets: map[string]budget{"total": {total: 1000}, "another": {total: 300}, "daily": {daily: 30}},
				campaigns: map[string]campaign{"c": {status: "ENABLED", budget: "total", ends: today.AddDate(0, 0, 10), spent: spent}}}
			then, err := b.after(one.all)
			if err != nil {
				t.Fatal(err)
			}
			adds, err := b.more(then)
			if err != nil || spent == 0 && adds != one.want {
				t.Errorf("%s adds %d, want %d, %v", name, adds, one.want, err)
			}
			if net := dayOf(t, then) - dayOf(t, b); adds > before || adds < net {
				t.Fatalf("%s adds %d once %d is spent, %d a moment before, and is %d", name, adds, spent, before, net)
			}
			before = adds
		}
	}
}

// WHAT WAS SPENT COUNTS FOR A TOTAL THAT WAS ONE ALREADY, turned on again too, and of two campaigns
// the one that spent less says how much. A budget that becomes one now is all there.
func TestWhatIsSpentOfATotal(t *testing.T) {
	b := books{now: today, budgets: map[string]budget{"off": {total: 100}, "two": {total: 100}, "daily": {daily: 10}},
		campaigns: map[string]campaign{
			"a": {status: "PAUSED", budget: "off", spent: 60, ends: today.AddDate(0, 0, 10)},
			"b": {status: "ENABLED", budget: "two", spent: 90, ends: today.AddDate(0, 0, 9)}, "c": {status: "ENABLED", budget: "two", spent: 10, ends: today.AddDate(0, 0, 9)},
			"d": {status: "ENABLED", budget: "daily", spent: 500, ends: today.AddDate(0, 0, 10)},
		}}
	if got := dayOf(t, b); got != 10+10 {
		t.Errorf("a day comes to %d", got)
	}
	for name, one := range map[string]struct {
		all  mutation
		want int64
	}{
		"turned on again":     {mutation{of: "campaign", deed: update, name: "a", object: map[string]any{"status": "ENABLED"}, mask: []string{"status"}}, 4},
		"a total from now on": {mutation{of: "campaign_budget", deed: update, name: "daily", object: map[string]any{"total_amount_micros": "200"}, mask: []string{"total_amount_micros"}}, 10},
	} {
		then, err := b.after([]mutation{one.all})
		if err != nil {
			t.Fatal(err)
		}
		got, err := b.more(then)
		if err != nil || got != one.want {
			t.Errorf("%s adds %d, want %d, %v", name, got, one.want, err)
		}
	}
}

// THE FIGURE STANDS STILL UNTIL MIDNIGHT. A yes holds only while a change adds no more than what
// was read, so one that grew with every second would make each yes void. What is left of today
// doesn't count as a day, since a day would then come to more than is said.
func TestADaysFigureStandsStillUntilMidnight(t *testing.T) {
	c := campaign{ends: today.AddDate(0, 0, 10)}
	for at, want := range map[time.Duration]int64{0: 10, time.Second: 9, 12 * time.Hour: 9, 24*time.Hour - time.Second: 9, 24 * time.Hour: 9, 25 * time.Hour: 8, 9*24*time.Hour + time.Hour: 1, 11 * 24 * time.Hour: 1} {
		if got := (books{now: today.Add(at)}).days("c", c); got != want {
			t.Errorf("%s into the first day there are %d days left, want %d", at, got, want)
		}
	}
	c.starts = today.AddDate(0, 0, 4).Add(6 * time.Hour)
	if got := (books{now: today}).days("c", c); got != 5 {
		t.Errorf("from a start at six in the morning there are %d days, want 5", got)
	}
}

// A TOTAL GOES OUT ON THE DAYS THAT THE CAMPAIGN SHOWS ADS ON, so a schedule for Mondays puts all
// of it on Mondays.
func TestATotalGoesOutOnTheDaysOfTheSchedule(t *testing.T) {
	on := func(days ...string) map[string]slot {
		out := map[string]slot{"other": {campaign: "another", day: "FRIDAY"}}
		for i, day := range days {
			out[string(rune('a'+i))] = slot{campaign: "c", day: day}
		}
		return out
	}
	b := func(slots map[string]slot) books {
		return books{now: today, slots: slots, budgets: map[string]budget{"total": {total: 100}},
			campaigns: map[string]campaign{"c": {status: "ENABLED", budget: "total", ends: today.AddDate(0, 0, 10)}}} // to a Monday
	}
	for name, one := range map[string]struct {
		slots map[string]slot
		want  int64
	}{
		"no schedule":         {nil, 10},
		"another campaign's":  {on(), 10},
		"the weekends":        {on("SATURDAY", "SUNDAY"), 25},
		"Mondays":             {on("MONDAY"), 50},
		"Mondays, twice":      {on("MONDAY", "MONDAY"), 50},
		"Tuesdays":            {on("TUESDAY"), 100},
		"a day nobody knows":  {on("SOMEDAY"), 100},
		"one that is no name": {on(""), 100},
	} {
		if got := dayOf(t, b(one.slots)); got != one.want {
			t.Errorf("with %s a day comes to %d, want %d", name, got, one.want)
		}
	}
	monday := map[string]any{"campaign": "c", "ad_schedule": map[string]any{"day_of_week": "MONDAY"}}
	after, err := b(on("SUNDAY")).after([]mutation{{of: "campaign_criterion", deed: create, object: monday}, {of: "campaign_criterion", deed: remove, name: "a"}})
	if err != nil || dayOf(t, after) != 50 {
		t.Errorf("from Sundays to Mondays a day comes to %d, %v", dayOf(t, after), err)
	}
	before := b(on())
	if after, err = before.after([]mutation{{of: "campaign_criterion", deed: create, object: monday}}); err != nil || dayOf(t, after) != 50 || dayOf(t, before) != 10 {
		t.Errorf("with a new schedule a day comes to %d, and to %d without, %v", dayOf(t, after), dayOf(t, before), err)
	}
}

// AN AMOUNT IS READ AS THE RULES READ IT, OR REFUSED: read as nothing, it would pass every limit.
func TestAnAmountIsReadOrRefused(t *testing.T) {
	b := books{now: today, budgets: map[string]budget{"b": {daily: 10_000_000}}, campaigns: map[string]campaign{"c": {status: "ENABLED", budget: "b"}}}
	raise := func(object map[string]any) []mutation {
		return []mutation{{of: "campaign_budget", deed: update, name: "b", object: object, mask: []string{"amount_micros"}}}
	}
	for _, v := range []any{json.Number("900000000000"), "900000000000", " 900000000000 ", json.Number("9e11")} {
		if after, err := b.after(raise(map[string]any{"amount_micros": v})); err != nil || dayOf(t, after) != 900_000_000_000 {
			t.Errorf("with %#v a day comes to %d, %v", v, dayOf(t, after), err)
		}
	}
	for _, v := range []any{"lots", json.Number("9.5"), "9.5", "-1", true, nil, json.Number("1e30")} {
		if after, err := b.after(raise(map[string]any{"amount_micros": v})); err == nil {
			t.Errorf("with %#v a day comes to %d", v, dayOf(t, after))
		}
	}
	if _, err := b.after(raise(map[string]any{})); err == nil {
		t.Error("an amount that is taken away is counted")
	}
	b.budgets["b"], b.budgets["other"] = budget{daily: 1 << 62}, budget{daily: 1 << 62}
	b.campaigns["other"] = campaign{status: "ENABLED", budget: "other"}
	if n, err := b.day(); err == nil {
		t.Errorf("a day that nobody can count comes to %d", n)
	}
}

// A FIELD IS WHAT THE MASK SAYS OF IT, since Google passes over the rest: an end that the mask
// takes away is none, and a budget outside of it is not the one that the campaign gets.
func TestAFieldIsWhatTheMaskSaysOfIt(t *testing.T) {
	b := books{now: today, budgets: map[string]budget{"b": {daily: 100}, "less": {daily: 1}},
		campaigns: map[string]campaign{"c": {status: "ENABLED", budget: "b", ends: today.AddDate(-1, 0, 0)}}}
	for name, object := range map[string]map[string]any{"taken away": {}, "beside another budget": {"campaign_budget": "less"}} {
		after, err := b.after([]mutation{{of: "campaign", deed: update, name: "c", object: object, mask: []string{"end_date_time"}}})
		if err != nil || dayOf(t, b) != 0 || dayOf(t, after) != 100 {
			t.Errorf("an end %s: a day comes to %d, %v", name, dayOf(t, after), err)
		}
	}
}

// The budget and the campaign of one call are counted together, by the number below 0 that the
// call gives the budget.
func TestABudgetThatIsMadeInTheSameCall(t *testing.T) {
	after, err := books{now: today, budgets: map[string]budget{}, campaigns: map[string]campaign{}}.after([]mutation{
		{of: "campaign_budget", deed: create, object: map[string]any{"resource_name": "customers/1/campaignBudgets/-1", "amount_micros": "70"}},
		{of: "campaign", deed: create, object: map[string]any{"campaign_budget": "customers/1/campaignBudgets/-1"}},
	})
	if err != nil || dayOf(t, after) != 70 {
		t.Errorf("a day comes to %d, %v", dayOf(t, after), err)
	}
}
