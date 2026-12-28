package ads

import (
	"context"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// What an account can spend in a day is the daily budget of every campaign that is enabled and
// has not ended: one that several share once, and of a total budget what is left for each day from
// its start, or from today, to its end. A bid or a target adds nothing to a day, since the budget still caps it, and takes an
// administrator all the same.

type budget struct{ daily, total int64 }

type campaign struct {
	status, budget string
	starts, ends   time.Time // zero for before today, and for never
	spent          int64
}

// from is the first day that the campaign can still spend on.
func (c campaign) from(today time.Time) time.Time {
	return pick(c.starts.After(today), c.starts, today)
}

// books are what of an account says what it can spend.
type books struct {
	campaigns map[string]campaign
	budgets   map[string]budget
	today     time.Time
}

// day is what the account can spend in one.
func (b books) day() (int64, error) {
	seen := map[string]bool{}
	var sum int64
	for _, name := range slices.Sorted(maps.Keys(b.campaigns)) {
		c := b.campaigns[name]
		// Google takes a status's number too, so whatever is not one of these by its name counts.
		if c.status == "PAUSED" || c.status == "REMOVED" || !c.ends.IsZero() && c.ends.Before(b.today) || seen[c.budget] {
			continue
		}
		seen[c.budget] = true
		of := b.budgets[c.budget]
		n := of.daily
		if of.total > 0 {
			n = perDay(of.total-c.spent, c.from(b.today), c.ends)
		}
		if n > 0 && sum > math.MaxInt64-n {
			return 0, growth.Refuse("The budgets come to more than anybody can count.")
		}
		sum += n
	}
	return sum, nil
}

// perDay is what is left for each day of a time, rounded up. Without an end all of it may go on the
// first.
func perDay(left int64, from, ends time.Time) int64 {
	switch {
	case left <= 0:
		return 0
	case ends.IsZero():
		return left
	}
	days := max(int64(ends.Sub(from).Hours()/24)+1, 1)
	return (left-1)/days + 1
}

// after are the books once these mutations are made. An amount that is no whole number of micros is
// refused, since it would add nothing here, and nobody knows what Google makes of it.
func (b books) after(all []mutation) (books, error) {
	out := books{today: b.today, campaigns: maps.Clone(b.campaigns), budgets: maps.Clone(b.budgets)}
	for _, m := range all {
		name := pick(m.deed == create, str(m.object["resource_name"]), m.name)
		switch {
		case m.of == "campaign_budget" && m.deed == remove:
			delete(out.budgets, name)
		case m.of == "campaign_budget":
			is := out.budgets[name]
			daily, err := m.amount("amount_micros", is.daily)
			if err != nil {
				return out, err
			}
			total, err := m.amount("total_amount_micros", is.total)
			if err != nil {
				return out, err
			}
			out.budgets[name] = budget{daily: daily, total: total}
		case m.of == "campaign" && m.deed == remove:
			delete(out.campaigns, name)
		case m.of == "campaign":
			is := out.campaigns[name]
			if m.deed == create {
				is.status = "ENABLED"
			}
			if v, set := m.sets("status"); set {
				is.status = str(v)
			}
			if v, set := m.sets("campaign_budget"); set && str(v) != "" {
				is.budget = str(v)
			}
			if v, set := m.sets("start_date_time"); set {
				from, read := when(v)
				if !read && str(v) != "" {
					return out, growth.Refuse("The start %q is no time as Google Ads writes one, such as \"2027-01-31 00:00:00\", so nobody can tell what a day comes to.", growth.Line(shown(v), 40))
				}
				is.starts = from
			}
			if v, set := m.sets("end_date_time"); set {
				is.ends, _ = when(v)
			}
			out.campaigns[name] = is
		}
	}
	return out, nil
}

// amount is what a budget's field becomes, which is as it was where m does not set it.
func (m mutation) amount(field string, was int64) (int64, error) {
	v, set := m.sets(field)
	if !set {
		return was, nil
	}
	n, whole := micros(v)
	if !whole || n < 0 {
		return 0, growth.Refuse("%s of a budget is a whole number of millionths, such as \"25000000\" for 25.00, and not %q.", field, growth.Line(shown(v), 40))
	}
	return n, nil
}

// booksOf reads an account's, with these budgets beside those that its campaigns have. THEY ARE
// WHOLE, OR THERE ARE NONE: an amount that can't be read is an error, and never nothing.
func (d *desk) booksOf(ctx context.Context, customer string, budgets []string, today time.Time) (books, error) {
	out := books{campaigns: map[string]campaign{}, budgets: map[string]budget{}, today: today}
	found, err := d.search(ctx, customer, "SELECT campaign.resource_name, campaign.status, campaign.start_date_time, campaign.end_date_time, campaign.campaign_budget, "+
		"campaign_budget.resource_name, campaign_budget.amount_micros, campaign_budget.total_amount_micros, metrics.cost_micros "+
		"FROM campaign WHERE campaign.status != 'REMOVED'")
	if err != nil {
		return out, err
	}
	for _, row := range found {
		of := object(row["campaign"])
		starts, _ := when(of["start_date_time"])
		ends, _ := when(of["end_date_time"])
		var spent int64
		if spent, err = amount(row, "metrics.cost_micros"); err != nil {
			return out, err
		}
		out.campaigns[str(of["resource_name"])] = campaign{status: str(of["status"]), budget: str(of["campaign_budget"]), starts: starts, ends: ends, spent: spent}
		if err = out.keep(row); err != nil {
			return out, err
		}
	}
	budgets = slices.DeleteFunc(slices.Clone(budgets), func(name string) bool {
		_, seen := out.budgets[name]
		return seen
	})
	if len(budgets) == 0 {
		return out, nil
	}
	found, err = d.search(ctx, customer, "SELECT campaign_budget.resource_name, campaign_budget.amount_micros, campaign_budget.total_amount_micros "+
		"FROM campaign_budget WHERE campaign_budget.resource_name IN ("+quoted(budgets)+")")
	if err != nil {
		return out, err
	}
	for _, row := range found {
		if err = out.keep(row); err != nil {
			return out, err
		}
	}
	return out, nil
}

// keep takes the budget of a row into the books.
func (b books) keep(row map[string]any) error {
	daily, err := amount(row, "campaign_budget.amount_micros")
	if err != nil {
		return err
	}
	total, err := amount(row, "campaign_budget.total_amount_micros")
	b.budgets[str(lookup(row, "campaign_budget.resource_name"))] = budget{daily: daily, total: total}
	return err
}

// amount is one of Google's, and 0 for one that is not there.
func amount(row map[string]any, field string) (int64, error) {
	v := lookup(row, field)
	if v == nil {
		return 0, nil
	}
	n, whole := micros(v)
	if !whole {
		return 0, growth.Refuse("Google says that %s is %q, which is no amount, so nobody can tell what a day comes to.", field, growth.Line(shown(v), 40))
	}
	return n, nil
}

// touched are the budgets of an account that these change or give to a campaign, but for those
// that they make.
func touched(customer string, all []mutation) []string {
	var out []string
	for _, m := range all {
		name := m.name
		if m.of == "campaign" {
			name = str(m.object["campaign_budget"])
		}
		if owner, kind, is := kindOf(name); is && owner == customer && kind == "campaign_budget" && !strings.Contains(name, "/-") && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// itself is an ad account as it is now.
func (d *desk) itself(ctx context.Context, customer string) (map[string]any, error) {
	found, err := d.search(ctx, customer, "SELECT customer.descriptive_name, customer.currency_code, customer.time_zone, customer.status FROM customer")
	if err != nil {
		return nil, err
	}
	if len(found) != 1 {
		return nil, growth.Refuse("Google says nothing of the ad account %s, so nobody can tell what this would change.", customer)
	}
	return object(found[0]["customer"]), nil
}

// money is what these mutations add to what an ad account can spend in a day, and what that is
// without them.
func (d *desk) money(ctx context.Context, customer string, of map[string]any, all []mutation, now time.Time) (*module.Money, error) {
	zone, err := time.LoadLocation(str(of["time_zone"]))
	if err != nil || str(of["time_zone"]) == "" {
		return nil, growth.Refuse("Google says that the account %s has the time zone %q, which Crewlet does not know, so it can't tell which day it is there.", customer, growth.Line(str(of["time_zone"]), 60))
	}
	there := now.In(zone)
	was, err := d.booksOf(ctx, customer, touched(customer, all), time.Date(there.Year(), there.Month(), there.Day(), 0, 0, 0, 0, time.UTC))
	if err != nil {
		return nil, err
	}
	then, err := was.after(all)
	if err != nil {
		return nil, err
	}
	before, err := was.day()
	if err != nil {
		return nil, err
	}
	after, err := then.day()
	if err != nil {
		return nil, err
	}
	status := str(of["status"])
	return &module.Money{Currency: str(of["currency_code"]), Adds: after - before, Daily: before, Serves: status == "ENABLED", State: status}, nil
}
