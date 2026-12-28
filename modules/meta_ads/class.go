package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/modules/meta_ads/meta"
)

// The statuses of a campaign, an ad set or an ad that this program tells apart.
const (
	active = "ACTIVE"
	paused = "PAUSED"
)

// titled are the kinds of things that have a name and a status to show.
var titled = []string{"campaign", "ad_set", "ad", "ad_creative", "ad_rule"}

// before looks at everything that the call names, and at what it changes as that is now.
func (d *desk) before(ctx context.Context, c *call) error {
	if err := d.holds(ctx, c); err != nil {
		return err
	}
	if c.op.Class == meta.Read || c.op.OfAccount() {
		return nil
	}
	named := slices.Contains(titled, c.op.Kind())
	if !c.ofNode() {
		if named {
			// The call makes something of this or below it, so people read which it is.
			of, err := d.look(ctx, c.id, "name")
			if err != nil {
				return told(err)
			}
			c.title = scalar(of["name"])
		}
		return nil
	}
	fields := []string{"id"}
	add := func(names ...string) {
		for _, name := range names {
			if !slices.Contains(fields, name) {
				fields = append(fields, name)
			}
		}
	}
	if named {
		add("name", "status")
	}
	for _, r := range c.op.Rules() {
		_, sets := c.with[r.Field]
		if !r.Unread && (sets || slices.Contains([]string{"name", "status", "execution_spec", "is_published"}, r.Field)) {
			add(r.Field)
		}
	}
	add(budgetFields[c.op.ID]...)
	was, err := d.look(ctx, c.id, fields...)
	c.was, c.title = was, scalar(was["name"])
	if err != nil {
		return told(err)
	}
	return nil
}

// budgetFields are what says how much an ad account can spend in a day, of what an update changes.
var budgetFields = map[string][]string{
	campaignUpdate: {"daily_budget", "lifetime_budget", "budget_remaining", "start_time", "stop_time"},
	adSetUpdate:    {"daily_budget", "lifetime_budget", "budget_remaining", "start_time", "end_time", "adset_schedule", "campaign_id"},
}

// edit is one parameter that a call sets to something else than it is.
type edit struct {
	field   string
	is, now any
}

// changes are the parameters that the call changes. All that it sets are, where it makes something
// and where Meta does not show how it is.
func (c *call) changes() []edit {
	var out []edit
	for _, name := range slices.Sorted(maps.Keys(c.with)) {
		is, now := c.was[name], c.with[name]
		if r, ruled := c.op.Rule(name); ruled && !r.Unread && c.was != nil && same(is, now) {
			continue
		}
		out = append(out, edit{name, is, now})
	}
	return out
}

// same reports whether two values are one, a time whatever zone it is written in.
func same(a, b any) bool {
	if x, ok := timeOf(a); ok {
		if y, ok := timeOf(b); ok {
			return x.Equal(y)
		}
	}
	return valueOf(a) == valueOf(b)
}

// valueOf is a value as the table names it: a text as it is, all else as JSON, and nothing for a
// field that is cleared.
func valueOf(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case []any:
		if len(v) == 0 {
			return ""
		}
	case map[string]any:
		if len(v) == 0 {
			return ""
		}
	}
	from, err := plainly(v)
	if err != nil {
		return ""
	}
	return string(from)
}

// timeOf reads a time of Meta's: with a zone, in Meta's own form of that, or as Unix seconds.
func timeOf(v any) (time.Time, bool) {
	s := scalar(v)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05-0700"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// number is a number that a rule compares: an amount, or a time in Unix seconds.
func number(v any) (*big.Rat, bool) {
	if t, ok := timeOf(v); ok {
		return new(big.Rat).SetInt64(t.Unix()), true
	}
	s := scalar(v)
	if s == "" || strings.Trim(s, "0123456789.-") != "" {
		return nil, false
	}
	return new(big.Rat).SetString(s)
}

// tries reports whether Meta only checks the call and makes nothing. IT HAS TO STAND IN A LIST, as
// Meta takes it: what Meta does not read as that would be made.
func (c *call) tries() bool {
	if _, ok := c.op.Rule("execution_options"); !ok {
		return false
	}
	all, _ := c.with["execution_options"].([]any)
	return slices.Contains(all, any("validate_only"))
}

// class is what the call comes to, on what it changes as that is now. What can't be read keeps the
// class that asks for more.
func (d *desk) class(ctx context.Context, c *call) meta.Class {
	if c.tries() {
		return meta.Operate
	}
	states := map[meta.State]bool{}
	in := func(s meta.State) bool {
		if s == "" {
			return false
		}
		holds, known := states[s]
		if !known {
			holds = d.is(ctx, c, s)
			states[s] = holds
		}
		return holds
	}
	base, rules := c.op.Class, c.op.Rules()
	eased := in(c.op.Eased())
	if eased {
		base = meta.Operate
	}
	changes := c.changes()
	if len(changes) == 0 || len(rules) == 0 {
		return base
	}
	unruled := base
	if !eased {
		for _, r := range rules {
			unruled = max(unruled, r.Class)
		}
	}
	class := meta.Read
	for _, one := range changes {
		of := unruled
		if r, ok := c.op.Rule(one.field); ok {
			of = classOf(r, one, in)
		}
		class = max(class, of)
	}
	return max(class, meta.Operate)
}

// classOf is what one change comes to.
func classOf(r meta.Rule, one edit, in func(meta.State) bool) meta.Class {
	now := valueOf(one.now)
	switch {
	case slices.Contains(r.Admin, now):
		return meta.Admin
	case slices.Contains(r.Safe, now):
		return meta.Operate
	case slices.Contains(r.Unlimited, now):
		return r.Class
	}
	if r.Lower && (r.Within == "" || in(r.Within)) {
		is, ok1 := number(one.is)
		then, ok2 := number(one.now)
		if ok1 && ok2 && then.Cmp(is) < 0 {
			return meta.Operate
		}
	}
	if in(r.While) {
		return meta.Operate
	}
	return r.Class
}

// spendsDaily reports whether what a campaign, an ad set or an ad spends is a daily budget: its own,
// or that of what it is in. AN EARLIER END THEN COSTS LESS. A budget for the whole run goes out all
// the same, in fewer days. What a campaign's ad sets each have is not looked at, and counts as that.
func (d *desk) spendsDaily(ctx context.Context, c *call) bool {
	id := c.id
	above := map[string]string{"ad": "adset_id", "ad_set": "campaign_id"}
	for kind := c.op.Kind(); ; kind = map[string]string{"ad": "ad_set", "ad_set": "campaign"}[kind] {
		fields := []string{"daily_budget", "lifetime_budget"}
		if kind == "ad" {
			fields = nil
		}
		if above[kind] != "" {
			fields = append(fields, above[kind])
		}
		is, err := d.look(ctx, id, fields...)
		if err != nil {
			return false
		}
		sum := func(name string) (int64, error) {
			if is[name] == nil {
				return 0, nil
			}
			return asInt(is[name])
		}
		daily, err1 := sum("daily_budget")
		whole, err2 := sum("lifetime_budget")
		if id = scalar(is[above[kind]]); err1 != nil || err2 != nil || whole > 0 || daily > 0 || id == "" {
			return err1 == nil && err2 == nil && whole == 0 && daily > 0
		}
	}
}

// pausing are what an automated rule does that costs nothing more.
var pausing = []string{"PAUSE", "NOTIFICATION", "PING_ENDPOINT"}

// is reports whether the call, or what it is made to, is in that state. What can't be read is not.
func (d *desk) is(ctx context.Context, c *call, state meta.State) bool {
	sets := func(name string) string { return valueOf(c.with[name]) }
	switch state {
	case meta.Paused:
		if specs, several := c.with["ad_specs"].([]any); several {
			return len(specs) > 0 && !slices.ContainsFunc(specs, func(v any) bool {
				spec, _ := opened(v).(map[string]any)
				return spec["status"] != any(paused)
			})
		}
		if _, copies := c.with["status_option"]; copies {
			return sets("status_option") == paused
		}
		return sets("status") == paused
	case meta.Daily:
		return d.spendsDaily(ctx, c)
	case meta.Inactive:
		return c.was["status"] == any(paused)
	case meta.Unused:
		return d.unused(ctx, c.id)
	case meta.PausesOnly:
		spec, there := c.with["execution_spec"]
		if !there {
			spec = c.was["execution_spec"]
		}
		of, _ := opened(spec).(map[string]any)
		return slices.Contains(pausing, valueOf(of["execution_type"]))
	case meta.Draft:
		if c.was != nil {
			return valueOf(c.was["is_published"]) == "false"
		}
		return sets("is_published") == "false"
	case meta.New:
		return sets("flow_id") == ""
	case meta.TestEvents:
		return sets("test_event_code") != ""
	case meta.Unpublished:
		return sets("published") == "false"
	}
	return false
}

// still are the states of an ad that shows nothing, and will not until somebody changes something.
var still = []string{"PAUSED", "CAMPAIGN_PAUSED", "ADSET_PAUSED", "ARCHIVED", "DELETED"}

// mostUsers is how many pages of an audience's ads are looked through for one that uses it. Where
// there are more, it counts as used.
const mostUsers = 5

// unused reports whether no ad can show itself to the audience, and no other audience is made after
// it.
func (d *desk) unused(ctx context.Context, audience string) bool {
	is, err := d.look(ctx, audience, "lookalike_audience_ids")
	if err != nil {
		return false
	}
	if like, _ := is["lookalike_audience_ids"].([]any); len(like) > 0 {
		return false
	}
	used := false
	more, err := every(ctx, d.api, at(audience, "ads"), params{"fields": "effective_status", "limit": 100}, mostUsers, func(ad struct {
		Status string `json:"effective_status"`
	}) (bool, error) {
		used = !slices.Contains(still, ad.Status)
		return !used, nil
	})
	return err == nil && !more && !used
}

// final reports whether nobody can undo the call. Meta brings nothing back that is archived.
func (c *call) final() bool {
	return c.op.Final || !c.tries() && slices.ContainsFunc(c.changes(), func(one edit) bool {
		r, ok := c.op.Rule(one.field)
		return ok && slices.Contains(r.Admin, valueOf(one.now))
	})
}

// uncounted are the parameters that make or change a budget beside what the call is about. NOBODY
// COULD TELL WHAT A DAY COMES TO AFTER THEM, so each of those is a call of its own.
var uncounted = map[string]string{
	"adset_spec": "an ad set", "campaign_spec": "a campaign", "campaign_group_spec": "a campaign", "adset_budgets": "ad sets' budgets",
	"budget_schedule_specs": "a raise for some days, with ad_set.budget_schedules.create or campaign.budget_schedules.create",
}

// counted is an error for a call with one of those in it.
func (c *call) counted() error {
	for name, is := range map[string]string{"time_start": "start_time", "time_stop": "end_time"} {
		if _, sets := c.with[name]; sets && (c.op.ID == adSetUpdate || c.op.ID == adSetCreate) {
			return refuse("Give %s in place of %s, which is another name of it.", is, name)
		}
	}
	var walk func(v any) error
	walk = func(v any) error {
		switch v := opened(v).(type) {
		case params:
			return walk(map[string]any(v))
		case map[string]any:
			for _, k := range slices.Sorted(maps.Keys(v)) {
				if what := uncounted[k]; what != "" && valueOf(v[k]) != "" {
					return refuse("Nobody could tell what %s adds to a day. Make %s by itself, in a call of its own.", k, what)
				}
				if err := walk(v[k]); err != nil {
					return err
				}
			}
		case []any:
			for _, one := range v {
				if err := walk(one); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(c.with)
}

// asInt is a number without a fraction.
func asInt(v any) (int64, error) {
	if n, ok := v.(json.Number); ok {
		v = n.String()
	}
	n, err := strconv.ParseInt(scalar(v), 10, 64)
	if err != nil {
		return 0, errors.New("it is no whole number")
	}
	return n, nil
}
