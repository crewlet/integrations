package ads

import (
	"context"
	"maps"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// What an account can spend in a day is the daily budget of every campaign that is enabled and
// has not ended: one that several share once, and of a total budget what is left for each day that
// the campaign still shows ads on ([books.days]). A bid or a target adds nothing to a day, since the
// budget still caps it, and takes an administrator all the same.

type budget struct{ daily, total int64 }

type campaign struct {
	status, budget string
	starts, ends   time.Time // zero for before now, and for never
	spent          int64
}

// slot is one of the times of a week at which a campaign shows ads. One without any always does.
type slot struct{ campaign, day string }

// books are what of an account says what it can spend.
type books struct {
	campaigns map[string]campaign
	budgets   map[string]budget
	slots     map[string]slot
	now       time.Time // as clocks show it where the ad account is, like every time here
}

// flow is what one budget lets out: a daily one that much each day, and a total one what is left of
// it on so many days. The zero value lets out nothing.
type flow struct {
	budget
	days int64
}

// flows are those of the campaigns that are on and have not ended, by their budget's name.
func (b books) flows() map[string]flow {
	out := map[string]flow{}
	for _, name := range slices.Sorted(maps.Keys(b.campaigns)) {
		c := b.campaigns[name]
		// Google takes a status's number too, so whatever is not one of these by its name counts.
		if _, seen := out[c.budget]; seen || c.status == "PAUSED" || c.status == "REMOVED" || !c.ends.IsZero() && !c.ends.After(b.now) {
			continue
		}
		out[c.budget] = flow{budget: b.budgets[c.budget], days: b.days(name, c)}
	}
	return out
}

// day is what comes out in one, once this much of a total is spent.
func (f flow) day(spent int64) *big.Rat {
	switch {
	case f.days == 0:
		return new(big.Rat)
	case f.total == 0:
		return big.NewRat(f.daily, 1)
	}
	return big.NewRat(max(f.total-spent, 0), f.days)
}

// spent is what is gone of a total, and nothing of a budget that is none: nobody knows whether Google
// counts what a campaign spent before it had one. Of several campaigns the one that spent least says
// it, so that more is left.
func (b books) spent(of string) int64 {
	var all []int64
	for _, c := range b.campaigns {
		if c.budget == of {
			all = append(all, c.spent)
		}
	}
	if len(all) == 0 || b.budgets[of].total == 0 {
		return 0
	}
	return slices.Min(all)
}

// day is what the account can spend in one.
func (b books) day() (int64, error) {
	sum := new(big.Rat)
	for name, of := range b.flows() {
		sum.Add(sum, of.day(b.spent(name)))
	}
	return roundUp(sum)
}

// more is the most that a day can come to above what it does now, once the books are then. THE ADS GO
// ON SPENDING WHILE AN ADMINISTRATOR READS, which can widen the gap between a total as it is and as it
// would be: a yes to the gap of now would be void a moment later. So each budget counts by its widest
// one from now on, which can only shrink: that is the gap of now, or the one once all of the total that
// it has now is spent.
func (b books) more(then books) (int64, error) {
	is, gets := b.flows(), then.flows()
	names := maps.Clone(is)
	maps.Copy(names, gets)
	sum := new(big.Rat)
	for name := range names {
		now := b.spent(name)
		var widest *big.Rat
		for _, spent := range []int64{now, max(now, is[name].total)} {
			gap := new(big.Rat).Sub(gets[name].day(spent), is[name].day(spent))
			if widest == nil || gap.Cmp(widest) > 0 {
				widest = gap
			}
		}
		sum.Add(sum, widest)
	}
	return roundUp(sum)
}

// roundUp is an amount as a whole number. IT IS ROUNDED ONCE, of a sum: two amounts that are each rounded are
// now and then one further apart.
func roundUp(amount *big.Rat) (int64, error) {
	n := new(big.Int).Sub(amount.Denom(), big.NewInt(1))
	n.Add(n, amount.Num())
	if n.Div(n, amount.Denom()); !n.IsInt64() {
		return 0, tooMuch()
	}
	return n.Int64(), nil
}

func tooMuch() error { return growth.Refuse("The budgets come to more than anybody can count.") }

// days are the whole ones that a campaign still shows ads on, and never fewer than one. WHAT IS LEFT
// OF TODAY IS NOT AMONG THEM. So a day is never said to come to less than it can, and what a change
// adds is the same until midnight: a yes to it holds for that and no more. Without an end all may go
// on the first.
func (b books) days(name string, c campaign) int64 {
	if c.ends.IsZero() {
		return 1
	}
	var on []string
	for _, s := range b.slots {
		if s.campaign == name {
			on = append(on, s.day)
		}
	}
	const whole = 24 * time.Hour
	from := pick(c.starts.After(b.now), c.starts, b.now)
	at := from.Truncate(whole)
	if at.Before(from) {
		at = at.Add(whole)
	}
	all := max(int64(c.ends.Sub(at)/whole), 0)
	var n int64
	for i := range int64(7) {
		day := (at.Weekday() + time.Weekday(i)) % 7
		if len(on) == 0 || slices.Contains(on, strings.ToUpper(day.String())) {
			n += (all - i + 6) / 7 // how many of them are that day of the week
		}
	}
	return max(n, 1)
}

// after are the books once these mutations are made. An amount that is no whole number of micros is
// refused, since it would add nothing here, and nobody knows what Google makes of it.
func (b books) after(all []mutation) (books, error) {
	out := books{now: b.now, campaigns: maps.Clone(b.campaigns), budgets: maps.Clone(b.budgets), slots: map[string]slot{}}
	maps.Copy(out.slots, b.slots)
	for i, m := range all {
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
				is.ends = endOf(v)
			}
			out.campaigns[name] = is
		case m.of == "campaign_criterion" && m.deed == remove:
			delete(out.slots, name)
		case m.of == "campaign_criterion" && m.object["ad_schedule"] != nil:
			out.slots["new "+strconv.Itoa(i)] = slotOf(m.object)
		}
	}
	return out, nil
}

// slotOf reads one off a campaign's criterion. One whose day nobody can read shows no ads on any.
func slotOf(criterion map[string]any) slot {
	return slot{campaign: str(criterion["campaign"]), day: str(lookup(criterion, "ad_schedule.day_of_week"))}
}

// endOf is the moment after a campaign's last one, since Google counts the second or the day that it
// names. What nobody can read is no end.
func endOf(v any) time.Time {
	last, read := when(v)
	switch {
	case !read:
		return time.Time{}
	case len(str(v)) == len(time.DateOnly):
		return last.AddDate(0, 0, 1)
	}
	return last.Add(time.Second)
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
func (d *desk) booksOf(ctx context.Context, customer string, budgets []string, now time.Time) (books, error) {
	out := books{campaigns: map[string]campaign{}, budgets: map[string]budget{}, slots: map[string]slot{}, now: now}
	found, err := d.search(ctx, customer, "SELECT campaign.resource_name, campaign.status, campaign.start_date_time, campaign.end_date_time, campaign.campaign_budget, "+
		"campaign_budget.resource_name, campaign_budget.amount_micros, campaign_budget.total_amount_micros, metrics.cost_micros "+
		"FROM campaign WHERE campaign.status != 'REMOVED'")
	if err != nil {
		return out, err
	}
	for _, row := range found {
		of := object(row["campaign"])
		starts, _ := when(of["start_date_time"])
		var spent int64
		if spent, err = amount(row, "metrics.cost_micros"); err != nil {
			return out, err
		}
		out.campaigns[str(of["resource_name"])] = campaign{status: str(of["status"]), budget: str(of["campaign_budget"]), starts: starts, ends: endOf(of["end_date_time"]), spent: spent}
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

// hasTotal reports whether a budget is a total one, as it is or as these mutations make it.
func (b books) hasTotal(all []mutation) bool {
	for _, of := range b.budgets {
		if of.total > 0 {
			return true
		}
	}
	return slices.ContainsFunc(all, func(m mutation) bool { return m.object["total_amount_micros"] != nil })
}

// schedules reads into the books when the account's campaigns show ads. A total budget goes out on
// those days alone.
func (d *desk) schedules(ctx context.Context, customer string, into books) error {
	found, err := d.search(ctx, customer, "SELECT campaign_criterion.resource_name, campaign_criterion.campaign, campaign_criterion.ad_schedule.day_of_week "+
		"FROM campaign_criterion WHERE campaign_criterion.type = 'AD_SCHEDULE' AND campaign.status != 'REMOVED'")
	for _, row := range found {
		of := object(row["campaign_criterion"])
		into.slots[str(of["resource_name"])] = slotOf(of)
	}
	return err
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
	was, err := d.booksOf(ctx, customer, touched(customer, all), time.Date(there.Year(), there.Month(), there.Day(), there.Hour(), there.Minute(), there.Second(), 0, time.UTC))
	if err != nil {
		return nil, err
	}
	if was.hasTotal(all) {
		if err = d.schedules(ctx, customer, was); err != nil {
			return nil, err
		}
	}
	then, err := was.after(all)
	if err != nil {
		return nil, err
	}
	day, err := was.day()
	if err != nil {
		return nil, err
	}
	more, err := was.more(then)
	if err != nil {
		return nil, err
	}
	if more > math.MaxInt64-day {
		return nil, tooMuch()
	}
	status := str(of["status"])
	return &module.Money{Currency: str(of["currency_code"]), Adds: more, Daily: day, Serves: status == "ENABLED", State: status}, nil
}
