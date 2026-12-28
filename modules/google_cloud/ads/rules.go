package ads

import (
	"encoding/json"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// The classes, short, for the rules.
const (
	read    = growth.Read
	operate = growth.Operate
	public  = growth.Public
	spend   = growth.Spend
	admin   = growth.Admin
)

// deed is what one operation of a mutate does.
type deed string

const (
	create deed = "create"
	update deed = "update"
	remove deed = "remove"
)

// mutation is one operation of a mutate, its fields in the snake_case that GAQL has them in.
type mutation struct {
	// of is its kind as GoogleAdsService.Mutate names it, without `_operation`: campaign,
	// ad_group_ad.
	of   string
	deed deed

	object map[string]any // what a create or an update sets
	mask   []string       // an update's fields, each to a value of the object
	name   string         // the resource that an update or a remove is of

	// exempt says that it asks to show what Google's policies flagged.
	exempt bool
}

// live is what the rules compare with, by its resource name. What could not be read is not in it,
// and a change of that is of the highest class that it may be.
type live map[string]map[string]any

// how is how a rule compares a field as it is with what it becomes.
type how int

const (
	always  how = iota // hi for any change
	raise              // hi for a larger number or a cleared one, lo for a smaller
	lower              // hi for a smaller number or a cleared one: a target ROAS bids more the lower it is
	on                 // hi for false to true
	off                // hi for true to false
	toward             // lo for one of lows, by its name, and hi for any other
	earlier            // hi for an earlier time
	later              // hi for a later time or none
	grows              // lo where a list only gains, since each entry narrows
	optsIn             // hi where an asset automation is turned on
)

// rule is the class of changing one field.
type rule struct {
	path   string // in snake_case, dotted, and of the fields below it too
	how    how
	hi, lo growth.Class
	lows   []string

	// unbounded says that there is no limit where the field is not there, so that setting one
	// narrows: a ceiling, or a target CPA or ROAS. An absent bid is one that Google inherits.
	unbounded bool
}

// family is what the mutations of one kind come to.
type family struct {
	create, remove func(m mutation, l live) growth.Class
	fields         []rule

	// other is the class of a field that no rule names: the highest that the family has.
	other growth.Class

	// update is what no field alone can say, such as another bidding strategy. Nil leaves all to
	// the fields.
	update func(m mutation, l live) growth.Class
}

// classOf is what m comes to, and whether any of it can cost more: a budget that is raised beside
// a field that takes an administrator's level still does.
func (f family) classOf(m mutation, l live) (class growth.Class, spends bool) {
	switch m.deed {
	case create:
		class = f.create(m, l)
		return class, class == spend
	case remove:
		class = f.remove(m, l)
		return class, class == spend
	}
	if f.update != nil {
		class = f.update(m, l)
		spends = class == spend
	}
	before := l[m.name]
	for _, path := range m.mask {
		c := f.other
		if r, is := f.ruleFor(path); is {
			c = r.classOf(lookup(before, path), lookup(m.object, path), before == nil)
		}
		class, spends = max(class, c), spends || c == spend
	}
	return class, spends
}

// ruleFor is a field's own rule, or the nearest above it.
func (f family) ruleFor(path string) (rule, bool) {
	best, found := rule{}, false
	for _, r := range f.fields {
		if (path == r.path || strings.HasPrefix(path, r.path+".")) && len(r.path) >= len(best.path) {
			best, found = r, true
		}
	}
	return best, found
}

// classOf is the class of a change from before to after. unread says that nobody knows before, and
// a rule that compares is at its highest then.
func (r rule) classOf(before, after any, unread bool) growth.Class {
	switch r.how {
	case always:
		return r.hi
	case toward:
		// ONLY A NAME LOWERS. Google takes an enum's number as well, so any other value may be the
		// one that costs more.
		s, is := after.(string)
		return pick(is && slices.Contains(r.lows, s), r.lo, r.hi)
	case optsIn:
		return pick(optedIn(before, after), r.hi, r.lo)
	}
	if unread {
		return r.hi
	}
	switch r.how {
	case raise, lower:
		b, okB := number(before)
		a, okA := number(after)
		switch {
		case !okA:
			return r.hi // cleared, or no number
		case !okB:
			return pick(before == nil && r.unbounded, r.lo, r.hi)
		}
		return pick(r.how == raise && a.Cmp(b) > 0 || r.how == lower && a.Cmp(b) < 0, r.hi, r.lo)
	case on:
		// Only false turns nothing on: a cleared value is Google's default, which may be true.
		set, is := after.(bool)
		return pick((!is || set) && !truthy(before), r.hi, r.lo)
	case off:
		return pick(truthy(before) && !truthy(after), r.hi, r.lo)
	case earlier, later:
		b, okB := when(before)
		a, okA := when(after)
		switch {
		case okA && before == nil && r.how == later:
			return r.lo // it had no end
		case !okA || !okB:
			return r.hi
		}
		return pick(r.how == earlier && a.Before(b) || r.how == later && a.After(b), r.hi, r.lo)
	case grows:
		return pick(onlyGains(before, after), r.lo, r.hi)
	}
	return r.hi
}

// optedIn reports whether a list of asset automations may turn one on that was off. One that the
// list leaves out takes Google's default, and any status but OPTED_OUT by its name may be on.
func optedIn(before, after any) bool {
	items, is := after.([]any)
	if !is {
		return true
	}
	statuses := func(entries []any) map[string]string {
		out := map[string]string{}
		for _, e := range entries {
			out[str(object(e)["asset_automation_type"])] = str(object(e)["asset_automation_status"])
		}
		return out
	}
	was, now := statuses(list(before)), statuses(items)
	for _, e := range items {
		if str(object(e)["asset_automation_status"]) != "OPTED_OUT" && was[str(object(e)["asset_automation_type"])] != "OPTED_IN" {
			return true
		}
	}
	for kind, status := range was {
		if _, kept := now[kind]; !kept && status != "OPTED_IN" {
			return true
		}
	}
	return false
}

// onlyGains reports whether after has every entry of before, and more.
func onlyGains(before, after any) bool {
	b, a := list(before), list(after)
	return len(a) > len(b) && !slices.ContainsFunc(b, func(e any) bool {
		return !slices.ContainsFunc(a, func(x any) bool { return reflect.DeepEqual(x, e) })
	})
}

// made is the class of making something that is enabled unless it says PAUSED.
func made(enabled growth.Class) func(mutation, live) growth.Class {
	return func(m mutation, _ live) growth.Class {
		return pick(str(m.object["status"]) == "PAUSED", operate, enabled)
	}
}

func fixed(c growth.Class) func(mutation, live) growth.Class {
	return func(mutation, live) growth.Class { return c }
}

// statusRule is that a status of PAUSED stops something, and any other is this class.
func statusRule(enabled growth.Class) rule {
	return rule{path: "status", how: toward, hi: enabled, lo: operate, lows: []string{"PAUSED"}}
}

// classed is one class for any change of these fields.
func classed(c growth.Class, paths ...string) []rule {
	out := make([]rule, 0, len(paths))
	for _, p := range paths {
		out = append(out, rule{path: p, how: always, hi: c})
	}
	return out
}

// compared is that these fields can cost more one way, and not the other.
func compared(h how, paths ...string) []rule {
	out := make([]rule, 0, len(paths))
	for _, p := range paths {
		out = append(out, rule{path: p, how: h, hi: spend, lo: operate})
	}
	return out
}

func operates(paths ...string) []rule { return classed(operate, paths...) }
func raises(paths ...string) []rule   { return compared(raise, paths...) }
func turnsOn(paths ...string) []rule  { return compared(on, paths...) }

// limits is [compared] for what is no limit where it is not there.
func limits(h how, paths ...string) []rule {
	out := compared(h, paths...)
	for i := range out {
		out[i].unbounded = true
	}
	return out
}

// pick is a when cond holds, else b.
func pick[T any](cond bool, a, b T) T {
	if cond {
		return a
	}
	return b
}

// lookup is a dotted field of an object, and nil where there is none.
func lookup(m map[string]any, path string) any {
	var at any = m
	for _, part := range strings.Split(path, ".") {
		of, is := at.(map[string]any)
		if !is {
			return nil
		}
		at = of[part]
	}
	return at
}

// number reads a JSON number, or a text with one, as an int64 travels.
func number(v any) (*big.Rat, bool) {
	switch v := v.(type) {
	case string:
		return new(big.Rat).SetString(strings.TrimSpace(v))
	case json.Number:
		return new(big.Rat).SetString(v.String())
	}
	return nil, false
}

// micros reads a whole number of millionths.
func micros(v any) (int64, bool) {
	n, is := number(v)
	if !is || !n.IsInt() || !n.Num().IsInt64() {
		return 0, false
	}
	return n.Num().Int64(), true
}

func truthy(v any) bool { b, _ := v.(bool); return b }
func str(v any) string  { s, _ := v.(string); return s }
func list(v any) []any  { l, _ := v.([]any); return l }

// object is a JSON object, and an empty one where it is none.
func object(v any) map[string]any {
	if m, is := v.(map[string]any); is {
		return m
	}
	return map[string]any{}
}

// when reads a time of Google Ads: 2026-11-21 00:00:00, or a day alone.
func when(v any) (time.Time, bool) {
	for _, layout := range []string{time.DateTime, time.DateOnly} {
		if t, err := time.Parse(layout, str(v)); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
