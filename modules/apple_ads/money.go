package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

// What an ad account can spend in a day is the daily budget of every campaign that is enabled
// and has not ended, whether it shows ads now or waits for something: one that waits spends
// as soon as that is over, with no call for anybody to allow. A bid or a target adds nothing
// to a day, since the daily budget still caps it, and takes an administrator all the same.

const million = 1_000_000

var errNoAmount = errors.New("it is no amount, such as 50.00")

// millionths is an amount of Apple's in whole numbers: digits, and at most six more behind a
// point.
func millionths(v any) (int64, error) {
	whole, part, point := strings.Cut(strings.TrimSpace(scalar(v)), ".")
	if whole == "" || point && part == "" || len(part) > 6 || strings.Trim(whole+part, "0123456789") != "" {
		return 0, errNoAmount
	}
	n, err := strconv.ParseInt(whole+part+strings.Repeat("0", 6-len(part)), 10, 64)
	if err != nil {
		return 0, errNoAmount
	}
	return n, nil
}

// details are what an ad account says of itself.
type details struct {
	ID       text     `json:"id"`
	Name     string   `json:"name"`
	Zone     string   `json:"timezone"`
	Currency string   `json:"currency"`
	Status   string   `json:"systemStatus"`
	Reasons  []string `json:"systemStatusReasons"`
}

// details reads the ad account that the call is made in, once in a run.
func (d *desk) details(ctx context.Context) (details, error) {
	if d.known.ID != "" {
		return d.known, nil
	}
	of, err := d.api.details(ctx, d.at.ID)
	d.known = of
	return of, err
}

func (a *api) details(ctx context.Context, id string) (details, error) {
	var answer struct {
		Result details `json:"result"`
	}
	if err := a.get(ctx, "/v1/ad-accounts/"+id, id, &answer); err != nil {
		return details{}, err
	}
	if is := string(answer.Result.ID); is != id {
		return details{}, fmt.Errorf("the answer is about the ad account %q, and not about %s", is, id)
	}
	return answer.Result, nil
}

// campaign is what of one says what it can spend in a day.
type campaign struct {
	ID      text   `json:"id"`
	In      text   `json:"adAccountId"`
	Status  string `json:"status"`
	Deleted bool   `json:"deleted"`
	Ends    string `json:"endTime"`
	Budget  struct {
		Value struct {
			Amount   text   `json:"amount"`
			Currency string `json:"currency"`
		} `json:"value"`
	} `json:"dailyBudget"`
}

// behind is how far the last place on earth is behind UTC. Apple does not say in which zone a
// campaign's end is, so it has ended once it has everywhere.
const behind = 12 * time.Hour

// day is what the campaign can spend in one. A budget that can't be read is an error, and
// never nothing.
func (c campaign) day(now time.Time, currency string) (int64, error) {
	if c.Status != apple.Enabled || c.Deleted {
		return 0, nil
	}
	if ends, err := time.Parse("2006-01-02T15:04:05", c.Ends); err == nil && ends.Add(behind).Before(now) {
		return 0, nil
	}
	of := c.Budget.Value
	n, err := millionths(string(of.Amount))
	if err != nil {
		return 0, refuse("The daily budget %q of the campaign %s is no amount, so nobody can tell what a day comes to.", inLine(string(of.Amount), 40), named(c.ID))
	}
	if of.Currency != "" && of.Currency != currency {
		return 0, refuse("The daily budget of the campaign %s is in %s, and the ad account has %s.", named(c.ID), inLine(of.Currency, 10), currency)
	}
	return n, nil
}

// named is a campaign's ID, or what it is where it has none yet.
func named(id text) string {
	return cmp.Or(string(id), "that the call makes")
}

// campaignOf is a campaign as a JSON object has it.
func campaignOf(thing map[string]any) (c campaign, err error) {
	from, err := json.Marshal(thing)
	if err == nil {
		err = json.Unmarshal(from, &c)
	}
	return c, err
}

// mostCampaigns is how many pages of an ad account's enabled campaigns are read: 50,000.
const mostCampaigns = 50

// money is what the calls add to what their ad account can spend in a day, and what that is
// without them. IT IS WHOLE, OR THERE IS NONE: a list of campaigns that breaks off is an error.
func (d *desk) money(ctx context.Context, calls []*call) (*module.Money, error) {
	of, err := d.details(ctx)
	if err != nil {
		return nil, told(err)
	}
	m := &module.Money{Currency: of.Currency, Serves: of.Status == "ACTIVE", State: strings.Join(append([]string{of.Status}, of.Reasons...), ", ")}
	more, err := every(ctx, d.api, "/v1/campaigns/query", d.at.ID, []any{equals("status", apple.Enabled)}, mostCampaigns, func(c campaign) (bool, error) {
		if c.In != "" && string(c.In) != d.at.ID {
			return true, nil // it is no matter of this ad account's
		}
		n, no := c.day(d.now, of.Currency)
		if no == nil {
			m.Daily, no = plus(m.Daily, n)
		}
		return true, no
	})
	if err != nil {
		return nil, told(err)
	}
	if more {
		return nil, refuse("The ad account has more than %d campaigns, too many to tell what a day comes to.", mostCampaigns*page)
	}
	for _, c := range calls {
		adds, err := d.adds(ctx, c, of.Currency)
		if err != nil {
			return nil, told(err)
		}
		if m.Adds, err = plus(m.Adds, adds); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// plus is a sum that a day can come to.
func plus(a, b int64) (int64, error) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, refuse("The daily budgets come to more than anybody can count.")
	}
	return a + b, nil
}

// adds is what one call adds to a day.
func (d *desk) adds(ctx context.Context, c *call, currency string) (int64, error) {
	body, _ := c.body.(map[string]any)
	switch {
	case c.op.ID == campaignPut:
		was, err := campaignOf(c.was)
		if err != nil {
			return 0, err
		}
		then, err := campaignOf(merged(c.was, body))
		if err != nil {
			return 0, refuse("The body is no change of a campaign that Apple takes: %s", err)
		}
		before, err := was.day(d.now, currency)
		if err != nil {
			return 0, err
		}
		after, err := then.day(d.now, currency)
		return after - before, err
	case c.op.ID == "campaignsPost":
		made, err := campaignOf(merged(map[string]any{"status": apple.Enabled}, body))
		if err != nil {
			return 0, refuse("The body is no campaign that Apple takes: %s", err)
		}
		return made.day(d.now, currency)
	case c.op.ID == "applyDailyBudgetRecommendations":
		return d.recommended(ctx, c, currency)
	}
	return 0, nil
}

// merged is what Apple makes of a thing with some of its fields set: an object field by field,
// and a list or a value whole.
func merged(was, sets map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range was {
		out[k] = v
	}
	for k, v := range sets {
		if of, ok := v.(map[string]any); ok {
			before, _ := out[k].(map[string]any)
			v = merged(before, of)
		}
		out[k] = v
	}
	return out
}

// recommendation is what Apple proposes for the daily budget of a campaign.
type recommendation struct {
	ID        text `json:"id"`
	In        text `json:"adAccountId"`
	Suggested struct {
		Amount text `json:"amount"`
	} `json:"suggestedDailyBudgetAmount"`
	Is struct {
		Amount   text   `json:"amount"`
		Currency string `json:"currency"`
	} `json:"dailyBudget"`
}

// recommended is what daily budgets add that Apple proposed. Each has to be among the ad
// account's, or nobody knows what it adds.
func (d *desk) recommended(ctx context.Context, c *call, currency string) (int64, error) {
	var sum int64
	for _, item := range c.items() {
		id := scalar(item["id"])
		filters := []any{equals("promotedObjectId", []string{scalar(item["promotedObjectId"])}), equals("promotedObjectType", []string{scalar(item["promotedObjectType"])})}
		var all []recommendation
		if _, err := every(ctx, d.api, "/v1/recommendations/daily-budgets/query", d.at.ID, filters, mostPages, func(r recommendation) (bool, error) {
			if string(r.ID) == id && id != "" && (r.In == "" || string(r.In) == d.at.ID) {
				all = append(all, r)
			}
			return len(all) == 0, nil
		}); err != nil {
			return 0, err
		}
		if len(all) == 0 {
			return 0, refuse("The recommendation %q is not among those for a daily budget in this ad account, so nobody can tell what it adds.", inLine(id, 60))
		}
		then, in := string(all[0].Suggested.Amount), currency
		if given, ok := item["appliedDailyBudget"].(map[string]any); ok {
			then = scalar(given["amount"])
			if of := scalar(given["currency"]); of != "" {
				in = of
			}
		}
		after, err1 := millionths(then)
		before, err2 := millionths(string(all[0].Is.Amount))
		if err1 != nil || err2 != nil || slices.ContainsFunc([]string{in, all[0].Is.Currency}, func(of string) bool { return of != "" && of != currency }) {
			return 0, refuse("The budgets of the recommendation %s are no amounts in %s.", id, currency)
		}
		var err error
		if sum, err = plus(sum, after-before); err != nil {
			return 0, err
		}
	}
	return sum, nil
}
