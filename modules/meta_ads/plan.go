package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/crewlet/integrations/modules/meta_ads/meta"
	"github.com/crewlet/integrations/sdk/go/module"
)

// The operations that a tool of their own makes, or that have a budget.
const (
	campaignUpdate   = "campaign.update"
	campaignCreate   = "ad_account.campaigns.create"
	campaignCopy     = "campaign.copies.update"
	campaignSchedule = "campaign.budget_schedules.create"
	adSetUpdate      = "ad_set.update"
	adSetCreate      = "ad_account.adsets.create"
	adSetCopy        = "ad_set.copies.update"
	adSetSchedule    = "ad_set.budget_schedules.create"
	adUpdate         = "ad.update"
	adCreate         = "ad_account.ads.create"
	creativeCreate   = "ad_account.adcreatives.create"
)

// change plans a call that changes something, for the tools change and administer.
func change(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	c, err := callOf(a)
	switch {
	case err != nil:
		return module.PlanAnswer{}, err
	case c.op.Class == meta.Read:
		return module.PlanAnswer{}, refuse("%s changes nothing. Make it with the tool read.", c.op.ID)
	case c.op.Class == meta.Admin && c.op.Eased() == "" && q.Tool == "change":
		return module.PlanAnswer{}, notHere(c, q.Agent.Level)
	}
	return planned(ctx, run, q, func(d *desk) ([]*call, error) {
		return []*call{c}, d.place(ctx, c, a.Account)
	})
}

// notHere is the refusal of what an administrator allows alone, in a tool that does not ask for it.
func notHere(c *call, level string) error {
	if level == "administer" {
		return refuse("This call of %s takes the tool administer, since nobody can undo it or it changes an account.", c.op.ID)
	}
	return refuse("This call of %s can't be undone or changes an account, and takes the level Administer. An administrator gives it on the connection's Agents tab.", c.op.ID)
}

// planned is the plan of calls in one ad account, or of one about the business portfolio. of makes
// them, and places them.
func planned(ctx context.Context, run *module.Run, q module.PlanQuestion, of func(*desk) ([]*call, error)) (module.PlanAnswer, error) {
	d := deskOf(run, q.Question, q.Agent)
	defer d.leave(ctx)
	var none module.PlanAnswer
	calls, err := of(d)
	if err != nil {
		return none, err
	}
	for _, c := range calls {
		if err = c.counted(); err != nil {
			return none, err
		}
	}
	if err = each(len(calls), func(i int) error { return d.before(ctx, calls[i]) }); err != nil {
		return none, err
	}
	calls = slices.DeleteFunc(calls, func(c *call) bool { return c.updates() && len(c.with) > 0 && len(c.changes()) == 0 })
	if len(calls) == 0 {
		return none, refuse("It is so already, and there is nothing to change.")
	}
	class, classOf := meta.Operate, make([]meta.Class, len(calls))
	for i, c := range calls {
		classOf[i] = d.class(ctx, c)
		class = max(class, classOf[i])
	}
	if class == meta.Admin && q.Tool != "administer" {
		return none, notHere(calls[0], q.Agent.Level)
	}
	plan := module.PlanAnswer{Class: classes[class], Judged: judged(calls), Final: slices.ContainsFunc(calls, (*call).final)}
	in := " in the business portfolio"
	if d.at != "" {
		account, no := d.details(ctx)
		if no != nil {
			return none, told(no)
		}
		plan.Account = module.PlanAccount{ID: d.at, Name: inLine(account.Name, 100)}
		in = " in " + account.String()
	}
	what := cmp.Or(d.title, does(calls))
	plan.To = inLine(what, 158-utf8.RuneCountInString(in)) + in
	if len(calls) == 1 && calls[0].id != "" && targetShape().MatchString(calls[0].id) && !calls[0].op.OfAccount() {
		plan.Target = calls[0].id
	}
	if class == meta.Spend {
		if d.at == "" {
			return none, refuse("Nobody can tell in which ad account %s spends, so no limit holds it. A person makes this in Ads Manager.", calls[0].op.ID)
		}
		if plan.Money, err = d.money(ctx, calls); err != nil {
			return none, err
		}
	}
	var all []sheet
	for i, c := range calls {
		s, err := d.sheet(ctx, c)
		if err != nil {
			return none, err
		}
		all = append(all, s)
		write, err := d.write(ctx, c, classOf[i])
		if err != nil {
			return none, err
		}
		if len(calls) > 1 {
			write.To = inLine(c.does(), 160)
		}
		plan.Writes = append(plan.Writes, write)
		if note := c.warns(); note != "" && !slices.Contains(plan.Notes, note) {
			plan.Notes = append(plan.Notes, note)
		}
	}
	plan.Changes = pages(all, what)
	if more := len(plan.Changes) - mostChanges; more > 0 {
		plan.Changes = plan.Changes[:mostChanges]
		plan.Notes = append(plan.Notes, fmt.Sprintf("%d more parts of the change stand in the request alone.", more))
	}
	return plan, nil
}

// warns is what an administrator should know beside what changes.
func (c *call) warns() string {
	switch kind := c.op.Kind(); {
	case c.tries():
		return "Meta only checks this call, and makes nothing of it."
	case (kind == "ad_rule" || strings.Contains(c.op.Path, "adrules_library")) && !c.op.Final && valueOf(c.with["status"]) != "DISABLED":
		return "A rule works at Meta by itself from then on. What it changes later is not held to the company's limits."
	}
	return ""
}

var targetShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`) })

var classes = map[meta.Class]module.Class{
	meta.Operate: module.ClassOperate, meta.Public: module.ClassPublic, meta.Spend: module.ClassSpend, meta.Admin: module.ClassAdmin,
}

// noun is what the operation's path is about, for people.
func (c *call) noun() string { return strings.ReplaceAll(c.op.Kind(), "_", " ") }

// verbs are what an update does that sets a status alone.
var verbs = map[string]string{paused: "pause", active: "enable", "ARCHIVED": "archive", "DELETED": "delete"}

// verb is what a change of a campaign, an ad set or an ad does.
func (c *call) verb() string {
	if all := c.changes(); len(all) == 1 && all[0].field == "status" {
		if verb := verbs[valueOf(all[0].now)]; verb != "" {
			return verb
		}
	}
	return "change"
}

// does is what the call does, as the middle of the question whether it may.
func (c *call) does() string {
	var does string
	switch {
	case c.op.ID == campaignUpdate, c.op.ID == adSetUpdate, c.op.ID == adUpdate:
		does = c.verb() + " the " + c.noun() + " " + called(c.title, c.id)
	default:
		// The table says what each other operation does, and more of it in parentheses.
		about, _, _ := strings.Cut(c.op.About, " (")
		first, size := utf8.DecodeRuneInString(about)
		if does = string(unicode.ToLower(first)) + about[size:]; !c.op.OfAccount() && c.id != "" {
			does += ": " + called(c.title, c.id)
		} else if name := inLine(scalar(c.with["name"]), 60); name != "" {
			does += ": " + name
		}
	}
	if c.tries() {
		does = "try, and not make: " + does
	}
	return does
}

// does is what several calls do.
func does(calls []*call) string {
	c, n := calls[0], len(calls)
	if n == 1 {
		return c.does()
	}
	return c.verb() + " " + strconv.Itoa(n) + " " + c.noun() + "s"
}

// called is a thing's name with its ID.
func called(title, id string) string {
	if name := inLine(title, 60); name != "" {
		return name + " (" + id + ")"
	}
	return id
}

// judged is the same for as long as what the calls change is: what they set, whether it is on, and
// how the things are called. What moves by itself, such as the rest of a budget, is not among it.
func judged(calls []*call) string {
	all := make([]any, 0, len(calls))
	for _, c := range calls {
		is := map[string]any{"path": c.path(), "status": c.was["status"], "name": c.was["name"]}
		for field := range c.with {
			is["is "+field] = c.was[field]
		}
		all = append(all, is)
	}
	from, err := json.Marshal(all)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(from)
	return hex.EncodeToString(sum[:])
}

// write is the request that the engine sends for a call.
func (d *desk) write(ctx context.Context, c *call, class meta.Class) (module.PlanWrite, error) {
	as, err := d.as(ctx, class, c.op.Permissions)
	if err != nil {
		return module.PlanWrite{}, told(err)
	}
	req, err := request(ctx, c.op.Method, c.path(), c.with)
	if err != nil {
		return module.PlanWrite{}, err
	}
	w := module.PlanWrite{Name: c.name, As: as, Request: req}
	switch {
	case strings.HasSuffix(c.op.Path, "/copies"):
		w.Answer = map[string]string{"campaign": "copied_campaign_id", "ad_set": "copied_adset_id", "ad": "copied_ad_id"}
	case c.op.Method != http.MethodDelete:
		w.Answer = map[string]string{"id": "id", "success": "success"}
	}
	return w, nil
}

// What the engine takes of a plan.
const (
	mostChanges = 10
	mostShown   = 40 // fields of one change
)

// sheet is one thing with the fields of it that change, and the text that customers read.
type sheet struct {
	about, text string
	fields      []module.PlanField
}

func (s *sheet) add(name, label, before, after string) {
	name = snake(name)
	for n, of := 2, name; slices.ContainsFunc(s.fields, func(f module.PlanField) bool { return f.Name == name }); n++ {
		name = strings.TrimRight(of[:min(len(of), 36)], "_") + "_" + strconv.Itoa(n)
	}
	s.fields = append(s.fields, module.PlanField{Name: name, Label: inLine(label, 80), Before: before, After: after})
}

// labels are the parameters that people read most, as Ads Manager calls them.
var labels = map[string]string{
	"status": "Status", "status_option": "Status of the copy", "name": "Name", "daily_budget": "Daily budget", "lifetime_budget": "Lifetime budget",
	"bid_amount": "Bid", "bid_strategy": "Bid strategy", "targeting": "Targeting", "end_time": "End", "stop_time": "End",
	"start_time": "Start", "creative": "Creative", "message": "Primary text", "object_story_spec": "What the ad shows", "spend_cap": "Spending limit",
	"adset_id": "Ad set", "campaign_id": "Campaign", "promoted_object": "What it promotes", "objective": "Objective",
	"optimization_goal": "Optimized for", "billing_event": "Billed for", "special_ad_categories": "Special ad categories",
	"budget_value": "Raise a day", "execution_spec": "What the rule does",
}

// sums are the parameters that hold an amount.
var sums = []string{
	"daily_budget", "lifetime_budget", "bid_amount", "spend_cap", "daily_spend_cap", "lifetime_spend_cap", "daily_min_spend_target",
	"lifetime_min_spend_target", "budget_value",
}

// sheet is what a call changes, each parameter with the value before it.
func (d *desk) sheet(ctx context.Context, c *call) (sheet, error) {
	s := sheet{about: c.noun() + " " + called(c.title, c.id), text: c.says()}
	if c.was == nil {
		s.about, _, _ = strings.Cut(c.op.About, " (")
	}
	if len(c.with) == 0 {
		for _, name := range []string{"name", "status"} {
			if is := valueOf(c.was[name]); is != "" {
				s.add(name, labels[name], is, "")
			}
		}
		return s, nil
	}
	currency := ""
	if d.at != "" {
		of, err := d.details(ctx)
		if err != nil {
			return s, told(err)
		}
		currency = of.Currency
	}
	for _, one := range c.changes() {
		shown := func(v any) string {
			if slices.Contains(sums, one.field) && currency != "" {
				return amount(v, currency)
			}
			return valueOf(named(v))
		}
		s.add(one.field, cmp.Or(labels[one.field], one.field), shown(one.is), shown(one.now))
	}
	return s, nil
}

// named is a value with the ids that the plan brings itself as people read them.
func named(v any) any {
	switch v := v.(type) {
	case brought:
		return "{" + string(v) + "}"
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, one := range v {
			out[k] = named(one)
		}
		return out
	}
	return v
}

// seen are the parts of a call whose texts customers see, and heard how each text is called.
var (
	seen  = []string{"object_story_spec", "asset_feed_spec", "creative", "ad_specs"}
	heard = map[string]string{
		"message": "Text", "headline": "Headline", "name": "Headline", "body": "Text", "text": "Text", "title": "Headline",
		"description": "Description", "caption": "Caption", "link": "Link", "link_url": "Link", "website_url": "Link",
	}
)

// says is every text of the call that customers read, whole.
func (c *call) says() string {
	var out []string
	var walk func(key string, v any)
	walk = func(key string, v any) {
		switch v := opened(v).(type) {
		case []any:
			for _, one := range v {
				walk(key, one)
			}
		case map[string]any:
			for _, k := range sortedBy(v) {
				if k != "adlabels" {
					walk(k, v[k])
				}
			}
		default:
			if label, text := heard[key], scalar(v); label != "" && text != "" {
				out = append(out, label+": "+text)
			}
		}
	}
	for _, name := range sortedBy(c.with) {
		switch {
		case slices.Contains(seen, name) && isObject(opened(c.with[name])):
			walk("", c.with[name])
		case c.op.Class == meta.Public && name != "name":
			walk(name, c.with[name])
		}
	}
	return strings.Join(out, "\n")
}

// pages are sheets as the changes of a plan. Where there are more than it takes, they share some,
// and each value says whose it is.
func pages(all []sheet, about string) []module.PlanChange {
	if len(all) > mostChanges {
		one := sheet{about: about}
		var texts []string
		for _, s := range all {
			for _, f := range s.fields {
				one.add(f.Name, inLine(s.about, 55)+", "+cmp.Or(f.Label, f.Name), f.Before, f.After)
			}
			if s.text != "" {
				texts = append(texts, s.text)
			}
		}
		one.text = strings.Join(texts, "\n\n")
		all = []sheet{one}
	}
	var out []module.PlanChange
	for _, s := range all {
		parts := slices.Collect(slices.Chunk(s.fields, mostShown))
		for i := range max(1, len(parts)) {
			c := module.PlanChange{About: s.about}
			if i == 0 {
				c.Text = s.text
			} else {
				c.About += ", part " + strconv.Itoa(i+1)
			}
			if i < len(parts) {
				c.Fields = parts[i]
			}
			out = append(out, c)
		}
	}
	return out
}

// snake is a parameter's name as the engine takes a field's.
func snake(name string) string {
	var out strings.Builder
	was := '_'
	for _, r := range name {
		if unicode.IsUpper(r) && !unicode.IsUpper(was) {
			out.WriteByte('_')
		}
		was = r
		if r = unicode.ToLower(r); r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			out.WriteRune(r)
		} else {
			out.WriteByte('_')
		}
	}
	short := strings.Join(strings.FieldsFunc(out.String(), func(r rune) bool { return r == '_' }), "_")
	if short == "" || short[0] < 'a' {
		short = "x" + short
	}
	return strings.TrimRight(short[:min(len(short), 40)], "_")
}
