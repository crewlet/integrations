package ads

import (
	"encoding/json"
	"testing"
	"time"
)

var today = time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)

func dayOf(t *testing.T, b books) int64 {
	t.Helper()
	n, err := b.day()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// A DAY COUNTS THE BUDGET OF EVERY CAMPAIGN THAT IS ON AND HAS NOT ENDED, one that several share
// once, and of a total what is left for each day to its end.
func TestWhatADayComesTo(t *testing.T) {
	b := books{today: today,
		budgets: map[string]budget{"shared": {daily: 10}, "off": {daily: 1000}, "total": {total: 100}, "over": {daily: 7}, "spent": {total: 5}, "open": {total: 9}},
		campaigns: map[string]campaign{
			"a": {status: "ENABLED", budget: "shared"}, "b": {status: "ENABLED", budget: "shared"},
			"c": {status: "PAUSED", budget: "off"},
			"d": {status: "ENABLED", budget: "total", ends: today.AddDate(0, 0, 2), spent: 70},
			"e": {status: "ENABLED", budget: "over", ends: today.AddDate(0, 0, -1)},
			"f": {status: "ENABLED", budget: "spent", ends: today, spent: 8},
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
	b := books{today: today, budgets: map[string]budget{"total": {total: 100}},
		campaigns: map[string]campaign{"c": {status: "ENABLED", budget: "total", starts: today.AddDate(0, 0, -30), ends: today.AddDate(0, 0, 9)}}}
	moved := func(field string, days int) mutation {
		return mutation{of: "campaign", deed: update, name: "c", object: map[string]any{field: today.AddDate(0, 0, days).Format(time.DateTime)}, mask: []string{field}}
	}
	for name, one := range map[string]struct {
		all  []mutation
		want int64
	}{
		"as it is":          {nil, 10},
		"an earlier end":    {[]mutation{moved("end_date_time", 1)}, 50},
		"a later start":     {[]mutation{moved("start_date_time", 5)}, 20},
		"both":              {[]mutation{moved("start_date_time", 5), moved("end_date_time", 5)}, 100},
		"a start long past": {[]mutation{moved("start_date_time", -5)}, 10},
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

// What is left of a total is spread over the days to its end, and rounded up.
func TestWhatIsLeftForADay(t *testing.T) {
	for _, one := range []struct{ left, days, want int64 }{{10, 3, 4}, {9, 3, 3}, {1, 5, 1}, {0, 5, 0}, {-3, 5, 0}, {7, 1, 7}} {
		if got := perDay(one.left, today, today.AddDate(0, 0, int(one.days)-1)); got != one.want {
			t.Errorf("%d over %d days is %d a day, want %d", one.left, one.days, got, one.want)
		}
	}
}

// AN AMOUNT IS READ AS THE RULES READ IT, OR REFUSED: read as nothing, it would pass every limit.
func TestAnAmountIsReadOrRefused(t *testing.T) {
	b := books{today: today, budgets: map[string]budget{"b": {daily: 10_000_000}}, campaigns: map[string]campaign{"c": {status: "ENABLED", budget: "b"}}}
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
	b := books{today: today, budgets: map[string]budget{"b": {daily: 100}, "less": {daily: 1}},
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
	after, err := books{today: today, budgets: map[string]budget{}, campaigns: map[string]campaign{}}.after([]mutation{
		{of: "campaign_budget", deed: create, object: map[string]any{"resource_name": "customers/1/campaignBudgets/-1", "amount_micros": "70"}},
		{of: "campaign", deed: create, object: map[string]any{"campaign_budget": "customers/1/campaignBudgets/-1"}},
	})
	if err != nil || dayOf(t, after) != 70 {
		t.Errorf("a day comes to %d, %v", dayOf(t, after), err)
	}
}
