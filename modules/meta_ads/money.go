package main

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// What an ad account can spend in a day is the daily budget of every campaign that is active and
// has not ended or, where a campaign has none, those of its active ad sets. A budget for as long as
// something runs counts with what is left of it over the days that are left. A bid, an audience or
// another ad adds nothing to a day, since the budget still caps it, and takes an administrator all
// the same.

const million = 1_000_000

// whole are the currencies whose amounts Meta counts in their whole units, and cents those that it
// counts in hundredths, also where the currency itself has other parts. ANY OTHER IS AN ERROR: an
// amount that is a hundred times too low would pass every limit.
var (
	whole = []string{"CLP", "COP", "CRC", "HUF", "ISK", "IDR", "JPY", "KRW", "PYG", "TWD", "VND"}
	cents = []string{
		"DZD", "ARS", "AUD", "BHD", "BDT", "BOB", "BGN", "BRL", "GBP", "CAD", "CNY", "HRK", "CZK", "DKK", "EGP", "EUR", "GTQ", "HNL", "HKD",
		"INR", "ILS", "JOD", "KES", "LVL", "LTL", "MOP", "MYR", "MXN", "NZD", "NIO", "NGN", "NOK", "PKR", "PEN", "PHP", "PLN", "QAR", "RON",
		"RUB", "SAR", "RSD", "SGD", "SKK", "ZAR", "SEK", "CHF", "THB", "TRY", "AED", "UAH", "USD", "UYU", "VEF", "VES",
	}
)

// unit is how many millionths one of Meta's units of a currency has.
func unit(currency string) (int64, error) {
	switch {
	case slices.Contains(whole, currency):
		return million, nil
	case slices.Contains(cents, currency):
		return million / 100, nil
	}
	return 0, refuse("Meta's list of currencies does not have %q, so nobody can tell what an amount of it is.", inLine(currency, 10))
}

// millionths is an amount of Meta's in a currency. Nothing at all is none.
func millionths(v any, currency string) (int64, error) {
	if scalar(v) == "" && !isObject(v) {
		return 0, nil
	}
	n, err := asInt(v)
	if err != nil {
		return 0, refuse("%q is no amount as Meta writes one, which is a whole number.", inLine(valueOf(v), 40))
	}
	per, err := unit(currency)
	if err != nil {
		return 0, err
	}
	if n > math.MaxInt64/per || n < math.MinInt64/per {
		return 0, errTooMuch
	}
	return n * per, nil
}

var errTooMuch = refuse("The budgets come to more than anybody can count.")

// units is what an agent writes as an amount, such as 50.00, in Meta's units of a currency.
func units(amount, currency string) (string, error) {
	per, err := unit(currency)
	if err != nil {
		return "", err
	}
	places := 0
	if per < million {
		places = 2
	}
	amount = strings.TrimSpace(amount)
	before, after, point := strings.Cut(amount, ".")
	if before == "" || point && after == "" || strings.Trim(before+after, "0123456789") != "" {
		return "", refuse("%q is no amount. Give one such as 50.00, without a currency.", inLine(amount, 40))
	}
	if len(strings.TrimRight(after, "0")) > places {
		return "", refuse("%s is finer than %s goes at Meta, which has %d places behind the point.", inLine(amount, 40), currency, places)
	}
	after = (after + "00")[:places]
	n, err := strconv.ParseInt(before+after, 10, 64)
	if err != nil {
		return "", errTooMuch
	}
	return strconv.FormatInt(n, 10), nil
}

// amount is one of Meta's as people read it, with the currency, and as it is where it is none.
func amount(v any, currency string) string {
	n, err := millionths(v, currency)
	if err != nil || scalar(v) == "" {
		return valueOf(v)
	}
	per, _ := unit(currency)
	is := strconv.FormatInt(n/million, 10)
	if per < million {
		if n < 0 && n > -million {
			is = "-" + is
		}
		is += "." + strconv.FormatInt(100+max(n%million, -(n%million))/per, 10)[1:]
	}
	return is + " " + currency
}

// budget is what of a campaign or an ad set says what it can spend in a day.
type budget struct {
	campaign string // of an ad set
	status   string
	daily    int64
	lifetime int64
	left     int64
	ends     time.Time
}

// budgetOf reads one. An amount that can't be read is an error, and never nothing.
func budgetOf(of map[string]any, currency string) (budget, error) {
	b := budget{campaign: scalar(of["campaign_id"]), status: scalar(of["status"])}
	if to, ok := of["campaign_id"].(brought); ok {
		b.campaign = string(to)
	}
	var err1, err2, err3 error
	b.daily, err1 = millionths(of["daily_budget"], currency)
	b.lifetime, err2 = millionths(of["lifetime_budget"], currency)
	b.left, err3 = millionths(of["budget_remaining"], currency)
	if of["budget_remaining"] == nil {
		b.left = b.lifetime
	}
	for _, name := range []string{"stop_time", "end_time"} {
		if v := scalar(of[name]); v != "" && v != "0" {
			b.ends = endOf(of[name])
		}
	}
	return b, errors.Join(err1, err2, err3)
}

// endOf is when something ends. One that can't be read never does.
func endOf(v any) time.Time {
	if t, ok := timeOf(v); ok {
		return t
	}
	if n, err := asInt(v); err == nil && n > 0 {
		return time.Unix(n, 0)
	}
	return time.Time{}
}

// books are the campaigns and ad sets of an ad account, by their IDs.
type books struct {
	currency  string
	zone      *time.Location
	now       time.Time
	campaigns map[string]budget
	adSets    map[string]budget
}

func (b *books) ended(of budget) bool { return !of.ends.IsZero() && !of.ends.After(b.now) }

// off are the statuses in which something spends nothing. ANY OTHER COUNTS AS ACTIVE, also one that
// an agent wrote and nobody knows.
var off = []string{paused, "ARCHIVED", "DELETED"}

func (of budget) runs() bool { return !slices.Contains(off, of.status) }

// share is what one budget is in a day.
func (b *books) share(of budget) int64 {
	switch {
	case !of.runs() || b.ended(of):
		return 0
	case of.daily > 0:
		return of.daily
	case of.ends.IsZero():
		return of.left
	}
	days := int64(of.ends.In(b.zone).Sub(b.now).Hours()/24) + 1
	return (of.left + days - 1) / days
}

// daily is what the ad account can spend in a day.
func (b *books) daily() (int64, error) {
	below := map[string][]budget{}
	for _, set := range b.adSets {
		below[set.campaign] = append(below[set.campaign], set)
	}
	var sum int64
	for id, c := range b.campaigns {
		if !c.runs() || b.ended(c) {
			continue
		}
		counts := []budget{c}
		if c.daily <= 0 && c.lifetime <= 0 {
			counts = below[id]
		}
		for _, one := range counts {
			n := b.share(one)
			if n > math.MaxInt64-sum {
				return 0, errTooMuch
			}
			sum += n
		}
	}
	return sum, nil
}

// mostBooked is how many pages of campaigns, and of ad sets, are read: 10,000 of each.
const mostBooked = 50

// booked reads the books of the ad account. THEY ARE WHOLE, OR THERE ARE NONE: a list that breaks
// off is an error.
func (d *desk) booked(ctx context.Context, of account) (*books, error) {
	zone, err := time.LoadLocation(of.Zone)
	if err != nil {
		zone = time.UTC
	}
	b := &books{currency: of.Currency, zone: zone, now: d.now, campaigns: map[string]budget{}, adSets: map[string]budget{}}
	for _, list := range []struct {
		edge, fields string
		into         map[string]budget
	}{
		{"campaigns", "id,status,daily_budget,lifetime_budget,budget_remaining,stop_time", b.campaigns},
		{"adsets", "id,campaign_id,status,daily_budget,lifetime_budget,budget_remaining,end_time", b.adSets},
	} {
		more, err := every(ctx, d.api, at(d.at, list.edge), params{"fields": list.fields, "limit": 200}, mostBooked, func(one map[string]any) (bool, error) {
			is, err := budgetOf(one, of.Currency)
			list.into[scalar(one["id"])] = is
			return true, err
		})
		if err != nil {
			return nil, err
		}
		if more {
			return nil, refuse("The ad account has more than %d campaigns or ad sets, too many to tell what a day comes to.", mostBooked*200)
		}
	}
	return b, nil
}

// money is what the calls add to what their ad account can spend in a day, and what that is without
// them.
func (d *desk) money(ctx context.Context, calls []*call) (*module.Money, error) {
	of, err := d.details(ctx)
	if err != nil {
		return nil, told(err)
	}
	b, err := d.booked(ctx, of)
	if err != nil {
		return nil, told(err)
	}
	m := &module.Money{Currency: of.Currency, Serves: slices.Contains(serving, of.Status), State: of.state()}
	if m.Daily, err = b.daily(); err != nil {
		return nil, err
	}
	var more int64 // of a day, beside the budgets
	for i, c := range calls {
		n, no := b.takes(c, strconv.Itoa(i))
		if no != nil {
			return nil, no
		}
		if n > math.MaxInt64-more {
			return nil, errTooMuch
		}
		more += n
	}
	then, err := b.daily()
	if err != nil {
		return nil, err
	}
	if then > math.MaxInt64-more {
		return nil, errTooMuch
	}
	m.Adds = then - m.Daily + more
	return m, nil
}

// takes enters what a call makes of a budget, as Meta would. n is what it adds to some days alone.
func (b *books) takes(c *call, new string) (n int64, err error) {
	set := func(into map[string]budget, id string, was map[string]any) error {
		is, err := budgetOf(merged(was, c.with), b.currency)
		if is.lifetime > 0 && valueOf(c.with["lifetime_budget"]) != "" {
			is.left = is.lifetime // nobody knows how much of it is spent
			if valueOf(c.with["daily_budget"]) == "" {
				is.daily = 0 // it takes the place of that
			}
		}
		into[id] = is
		return err
	}
	named := "new " + new
	if c.name != "" {
		named = c.name + ".id"
	}
	switch c.op.ID {
	case campaignUpdate:
		return 0, set(b.campaigns, c.id, c.was)
	case adSetUpdate:
		return 0, set(b.adSets, c.id, c.was)
	case campaignCreate:
		return 0, set(b.campaigns, named, map[string]any{"status": active})
	case adSetCreate:
		return 0, set(b.adSets, named, map[string]any{"status": active})
	case campaignCopy, adSetCopy:
		b.copies(c, "copy "+new)
	case campaignSchedule, adSetSchedule:
		if kind := scalar(c.with["budget_value_type"]); kind != "ABSOLUTE" {
			return 0, refuse("Nobody could tell what this adds to a day. Give budget_value_type ABSOLUTE, with the amount in budget_value.")
		}
		return millionths(c.with["budget_value"], b.currency)
	}
	return 0, nil
}

// copies enters the copy of a campaign with its ad sets, or that of an ad set. Meta makes one
// paused, unless the call says otherwise.
func (b *books) copies(c *call, id string) {
	as := func(of budget) budget {
		switch status := scalar(c.with["status_option"]); status {
		case "INHERITED_FROM_SOURCE":
		case "":
			of.status = paused
		default:
			of.status = status
		}
		// The copy has all of its budget before it, and may run on for longer.
		of.left = of.lifetime
		if v := scalar(c.with["end_time"]); v != "" && v != "0" {
			of.ends = endOf(c.with["end_time"])
		}
		return of
	}
	if c.op.ID == adSetCopy {
		of := as(b.adSets[c.id])
		if into := scalar(c.with["campaign_id"]); into != "" {
			of.campaign = into
		}
		b.adSets[id] = of
		return
	}
	b.campaigns[id] = as(b.campaigns[c.id])
	if valueOf(c.with["deep_copy"]) != "true" {
		return
	}
	below := map[string]budget{}
	for of, set := range b.adSets {
		if set.campaign == c.id {
			set = as(set)
			set.campaign = id
			below[id+"/"+of] = set
		}
	}
	for of, set := range below {
		b.adSets[of] = set
	}
}
