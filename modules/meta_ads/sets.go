package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/crewlet/integrations/modules/meta_ads/meta"
	"github.com/crewlet/integrations/sdk/go/module"
)

// These tools make the calls that change makes too, so each is judged, held to the ad account and
// shown the same way. What they add is the words of what an agent does most.

// updatesOf are the operation that changes a thing of each level.
var updatesOf = map[string]string{"campaign": campaignUpdate, "ad_set": adSetUpdate, "ad": adUpdate}

// mostAtOnce is how many things one call pauses or enables. A plan has room for as many requests.
const mostAtOnce = 50

// update is a change of a thing of a level, in the agent's ad account that has it.
func (d *desk) update(ctx context.Context, level, id string, sets params) (*call, error) {
	id = strings.TrimSpace(id)
	if !digits().MatchString(id) {
		return nil, refuse("%q is no ID at Meta, which is digits alone.", inLine(id, 40))
	}
	op, _ := meta.Find(updatesOf[level])
	c := &call{op: op, id: id, with: sets}
	return c, d.place(ctx, c, "")
}

// add is a call that makes something in the ad account.
func (d *desk) add(operation string, sets params) *call {
	op, _ := meta.Find(operation)
	return &call{op: op, id: strings.TrimPrefix(d.at, "act_"), with: sets}
}

// setStatus plans the brake and its opposite. EACH PAUSE STANDS BY ITSELF, so one that Meta does
// not take keeps no other from being made.
func setStatus(status string) module.Plan {
	return func(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
		var a struct {
			Level string   `json:"level"`
			IDs   []string `json:"ids"`
		}
		if err := json.Unmarshal(q.Args, &a); err != nil {
			return module.PlanAnswer{}, err
		}
		if len(a.IDs) == 0 || len(a.IDs) > mostAtOnce {
			return module.PlanAnswer{}, refuse("Give 1 to %d at once.", mostAtOnce)
		}
		plan, err := planned(ctx, run, q, func(d *desk) ([]*call, error) {
			calls := make([]*call, len(a.IDs))
			for i, id := range a.IDs {
				if slices.Contains(a.IDs[:i], id) {
					return nil, refuse("%s stands there twice.", inLine(id, 40))
				}
				c, err := d.update(ctx, a.Level, id, params{"status": status})
				if err != nil {
					return nil, err
				}
				calls[i] = c
			}
			return calls, nil
		})
		plan.Each = status == paused && len(plan.Writes) > 1
		return plan, err
	}
}

// setBudget plans the budget of a campaign or an ad set. Meta keeps it in one of the two.
func setBudget(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Level  string `json:"level"`
		ID     string `json:"id"`
		Amount string `json:"amount"`
		Kind   string `json:"kind"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	field, other := "daily_budget", "lifetime_budget"
	if a.Kind == "lifetime" {
		field, other = other, field
	}
	return planned(ctx, run, q, func(d *desk) ([]*call, error) {
		c, err := d.update(ctx, a.Level, a.ID, params{})
		if err != nil {
			return nil, err
		}
		sum, err := d.sum(ctx, a.Amount, field == "daily_budget")
		if err != nil {
			return nil, err
		}
		is, err := d.look(ctx, c.id, "daily_budget", "lifetime_budget")
		if err != nil {
			return nil, told(err)
		}
		has := func(name string) bool { n, err := asInt(is[name]); return err == nil && n > 0 }
		switch {
		case !has(field) && has(other):
			return nil, refuse("The %s %s has a %s. Give that kind.", c.noun(), c.id, strings.ReplaceAll(other, "_", " "))
		case !has(field) && a.Level == "campaign":
			return nil, refuse("The campaign %s has no budget: its ad sets do. Set it there.", c.id)
		case !has(field):
			return nil, refuse("The ad set %s has no budget: its campaign does. Set it there.", c.id)
		}
		c.with[field] = sum
		return []*call{c}, nil
	})
}

// sum is an amount that an agent gives, in Meta's units of the ad account's currency. Meta takes no
// daily budget below the ad account's least.
func (d *desk) sum(ctx context.Context, given string, daily bool) (string, error) {
	of, err := d.details(ctx)
	if err != nil {
		return "", told(err)
	}
	sum, err := units(given, of.Currency)
	if err != nil {
		return "", err
	}
	n, _ := strconv.ParseInt(sum, 10, 64)
	if least, err := asInt(string(of.Least)); err == nil && daily && n < least {
		return "", refuse("%s is less than the least daily budget of the ad account, which is %s.", inLine(given, 40), amount(string(of.Least), of.Currency))
	}
	return sum, nil
}

// setBid plans the bid of an ad set or an ad, and an ad set's bid strategy.
func setBid(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Level    string `json:"level"`
		ID       string `json:"id"`
		Amount   string `json:"amount"`
		Strategy string `json:"strategy"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	switch {
	case a.Amount == "" && a.Strategy == "":
		return module.PlanAnswer{}, refuse("Give an amount, a strategy or both.")
	case a.Strategy != "" && a.Level != "ad_set":
		return module.PlanAnswer{}, refuse("Only an ad set has a bid strategy.")
	}
	return planned(ctx, run, q, func(d *desk) ([]*call, error) {
		c, err := d.update(ctx, a.Level, a.ID, params{})
		if err != nil {
			return nil, err
		}
		if a.Strategy != "" {
			c.with["bid_strategy"] = a.Strategy
		}
		if a.Amount != "" {
			if c.with["bid_amount"], err = d.sum(ctx, a.Amount, false); err != nil {
				return nil, err
			}
		}
		return []*call{c}, nil
	})
}

var countryShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Z]{2}$`) })

func countries(codes []string) ([]any, error) {
	var out []any
	for _, code := range codes {
		if !countryShape().MatchString(code) {
			return nil, refuse("%q is no country's code, which is two capital letters.", inLine(code, 40))
		}
		out = append(out, code)
	}
	return out, nil
}

// platforms are where Meta shows an ad.
var platforms = []string{"facebook", "instagram", "messenger", "audience_network"}

// changeTargeting plans whom an ad set reaches. Meta takes a targeting whole, so what the agent does
// not give is sent as it is.
func changeTargeting(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		AdSet     string   `json:"ad_set"`
		Countries []string `json:"countries"`
		Youngest  *float64 `json:"age_min"`
		Oldest    *float64 `json:"age_max"`
		Platforms []string `json:"platforms"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	sets := map[string]any{}
	for name, age := range map[string]*float64{"age_min": a.Youngest, "age_max": a.Oldest} {
		if age == nil {
			continue
		}
		if *age != float64(int(*age)) || *age < 13 || *age > 65 {
			return module.PlanAnswer{}, refuse("%s is a whole number from 13 to 65.", name)
		}
		sets[name] = int(*age)
	}
	anywhere := slices.Equal(a.Platforms, []string{"all"})
	if !anywhere && len(a.Platforms) > 0 {
		for _, one := range a.Platforms {
			if !slices.Contains(platforms, one) {
				return module.PlanAnswer{}, refuse("%q is not one of %s, or all alone.", inLine(one, 40), strings.Join(platforms, ", "))
			}
		}
		sets["publisher_platforms"] = a.Platforms
	}
	codes, err := countries(a.Countries)
	if err != nil {
		return module.PlanAnswer{}, err
	}
	if len(sets) == 0 && len(codes) == 0 && !anywhere {
		return module.PlanAnswer{}, refuse("Give what to change: countries, ages or platforms.")
	}
	return planned(ctx, run, q, func(d *desk) ([]*call, error) {
		c, err := d.update(ctx, "ad_set", a.AdSet, params{})
		if err != nil {
			return nil, err
		}
		is, err := d.look(ctx, c.id, "targeting")
		if err != nil {
			return nil, told(err)
		}
		was, _ := is["targeting"].(map[string]any)
		then := merged(was, sets)
		if anywhere {
			delete(then, "publisher_platforms")
		}
		if len(codes) > 0 {
			where, _ := then["geo_locations"].(map[string]any)
			then["geo_locations"] = merged(where, params{"countries": codes})
		}
		c.with["targeting"] = then
		return []*call{c}, nil
	})
}

// createAd plans an ad from a creative, or first a creative from an image and a text and then the ad
// from that.
func createAd(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		AdSet    string `json:"ad_set"`
		Name     string `json:"name"`
		Creative string `json:"creative"`
		Image    string `json:"image_hash"`
		Page     string `json:"page"`
		Message  string `json:"message"`
		Headline string `json:"headline"`
		Link     string `json:"link"`
		Paused   bool   `json:"paused"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	fresh := a.Image + a.Page + a.Message + a.Headline + a.Link
	switch {
	case strings.TrimSpace(a.Name) == "":
		return module.PlanAnswer{}, refuse("Give the ad a name.")
	case a.Creative != "" && fresh != "":
		return module.PlanAnswer{}, refuse("Give a creative that is there, or what a new one has, and not both.")
	case a.Creative != "" && !digits().MatchString(a.Creative), a.Page != "" && !digits().MatchString(a.Page), !digits().MatchString(a.AdSet):
		return module.PlanAnswer{}, refuse("The ad set, the creative and the page are IDs at Meta, which are digits alone.")
	case a.Creative == "" && (a.Image == "" || a.Page == "" || strings.TrimSpace(a.Message) == "" || !isAddress(a.Link)):
		return module.PlanAnswer{}, refuse("Without a creative, give image_hash, page, message and link, which is an https address.")
	}
	plan, err := planned(ctx, run, q, func(d *desk) ([]*call, error) {
		in, err := d.owner(ctx, a.AdSet)
		if errors.Is(err, errNobodys) {
			return nil, refuse("Meta knows no ad set %s in an ad account of yours.", a.AdSet)
		}
		if err != nil {
			return nil, told(err)
		}
		if err = d.enter(in); err != nil {
			return nil, err
		}
		ad := params{"name": a.Name, "adset_id": a.AdSet, "status": active}
		if a.Paused {
			ad["status"] = paused
		}
		if a.Creative != "" {
			ad["creative"] = map[string]any{"creative_id": a.Creative}
			return []*call{d.add(adCreate, ad)}, nil
		}
		link := map[string]any{"image_hash": a.Image, "message": a.Message, "link": a.Link}
		if a.Headline != "" {
			link["name"] = a.Headline
		}
		creative := d.add(creativeCreate, params{"name": a.Name, "object_story_spec": map[string]any{"page_id": a.Page, "link_data": link}})
		creative.name = "creative"
		d.title = "create an ad and its creative: " + inLine(a.Name, 60)
		ad["creative"] = map[string]any{"creative_id": brought("creative.id")}
		return []*call{creative, d.add(adCreate, ad)}, nil
	})
	if err == nil && len(plan.Writes) > 1 {
		plan.Notes = append(plan.Notes, "Where Meta doesn't take the ad, the creative is there all the same, and nobody sees it.")
	}
	return plan, err
}

func isAddress(link string) bool {
	u, err := url.Parse(link)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

// mostAds is how many ads an app campaign begins with.
const mostAds = 10

// createAppCampaign plans a campaign for app installs, its ad set and its ads, each in the one made
// before it. ALL OF IT IS PAUSED: where a later request fails, what is there shows and costs
// nothing.
func createAppCampaign(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Name      string   `json:"name"`
		App       string   `json:"app"`
		Store     string   `json:"store_url"`
		Budget    string   `json:"daily_budget"`
		Countries []string `json:"countries"`
		Creatives []string `json:"creatives"`
		Account   string   `json:"account"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	codes, err := countries(a.Countries)
	switch {
	case err != nil:
		return module.PlanAnswer{}, err
	case strings.TrimSpace(a.Name) == "", !digits().MatchString(a.App), !isAddress(a.Store):
		return module.PlanAnswer{}, refuse("Give a name, the app's ID at Meta, which is digits alone, and its https address in a store.")
	case len(codes) == 0, len(a.Creatives) == 0, len(a.Creatives) > mostAds:
		return module.PlanAnswer{}, refuse("Give a country or more, and 1 to %d creatives.", mostAds)
	}
	for _, id := range a.Creatives {
		if !digits().MatchString(id) {
			return module.PlanAnswer{}, refuse("%q is no creative's ID, which is digits alone.", inLine(id, 40))
		}
	}
	plan, err := planned(ctx, run, q, func(d *desk) ([]*call, error) {
		in, no := d.mine(a.Account)
		if no != nil {
			return nil, no
		}
		if no = d.enter(in); no != nil {
			return nil, no
		}
		budget, no := d.sum(ctx, a.Budget, true)
		if no != nil {
			return nil, no
		}
		campaign := d.add(campaignCreate, params{"name": a.Name, "objective": "OUTCOME_APP_PROMOTION", "special_ad_categories": []any{},
			"daily_budget": budget, "bid_strategy": "LOWEST_COST_WITHOUT_CAP", "status": paused})
		campaign.name = "campaign"
		d.title = "create a paused app campaign with its ads: " + inLine(a.Name, 60)
		set := d.add(adSetCreate, params{"name": a.Name + " ad set", "campaign_id": brought("campaign.id"), "optimization_goal": "APP_INSTALLS",
			"billing_event": "IMPRESSIONS", "status": paused, "promoted_object": map[string]any{"application_id": a.App, "object_store_url": a.Store},
			"targeting": map[string]any{"geo_locations": map[string]any{"countries": codes}}})
		set.name = "ad_set"
		calls := []*call{campaign, set}
		for i, id := range a.Creatives {
			calls = append(calls, d.add(adCreate, params{"name": a.Name + " ad " + strconv.Itoa(i+1), "adset_id": brought("ad_set.id"), "status": paused,
				"creative": map[string]any{"creative_id": id}}))
		}
		return calls, nil
	})
	if err == nil {
		plan.Notes = append(plan.Notes, "Where Meta doesn't take a part, what was made before it stays there, paused.")
	}
	return plan, err
}

func sortedBy[M ~map[string]any](m M) []string { return slices.Sorted(maps.Keys(m)) }
