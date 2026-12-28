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

	"github.com/crewlet/integrations/modules/apple_ads/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

// The updates that a tool of their own makes.
const (
	campaignPut = "campaignsIdPut"
	adGroupPut  = "adgroupsIdPut"
	keywordPut  = "keywordsIdPut"
	adPut       = "adsIdPut"
)

// updates are the operation that changes a thing of each level.
var updates = map[string]string{"campaign": campaignPut, "ad_group": adGroupPut, "keyword": keywordPut, "ad": adPut}

// mostAtOnce is how many things one call pauses or bids for. A plan has room for as many
// requests.
const mostAtOnce = 50

// change plans a call that changes something, for the tools change and administer.
func change(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	c, err := callOf(a)
	if err != nil {
		return module.PlanAnswer{}, err
	}
	if c.op.Class == apple.Read {
		return module.PlanAnswer{}, refuse("%s changes nothing. Make it with the tool read.", c.op.ID)
	}
	return planned(ctx, run, q, c.op, a.Account, func(*desk) ([]*call, error) { return []*call{c}, nil })
}

// pause plans the brake: it is made at once. EACH PAUSE STANDS BY ITSELF, so one that Apple
// does not take keeps no other from being made.
func pause(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Level   string   `json:"level"`
		IDs     []string `json:"ids"`
		Account string   `json:"account"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	op, _ := apple.Find(updates[a.Level])
	plan, err := planned(ctx, run, q, op, a.Account, func(*desk) ([]*call, error) {
		return updatesOf(op, a.IDs, func(int) any { return map[string]any{"status": apple.Paused} })
	})
	plan.Each = true
	return plan, err
}

// setBudget plans the daily budget of a campaign.
func setBudget(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Campaign string `json:"campaign"`
		Budget   string `json:"daily_budget"`
		Account  string `json:"account"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	op, _ := apple.Find(campaignPut)
	return planned(ctx, run, q, op, a.Account, func(d *desk) ([]*call, error) {
		sum, err := d.sum(ctx, a.Budget)
		if err != nil {
			return nil, err
		}
		return updatesOf(op, []string{a.Campaign}, func(int) any {
			return map[string]any{"dailyBudget": map[string]any{"value": sum}}
		})
	})
}

// setBids plans the bids of keywords, or the default bids of ad groups.
func setBids(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a struct {
		Level   string   `json:"level"`
		Bids    []string `json:"bids"`
		Account string   `json:"account"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	op, _ := apple.Find(updates[a.Level])
	return planned(ctx, run, q, op, a.Account, func(d *desk) ([]*call, error) {
		ids, sums := make([]string, len(a.Bids)), make([]map[string]any, len(a.Bids))
		for i, one := range a.Bids {
			id, bid, _ := strings.Cut(one, ":")
			sum, err := d.sum(ctx, bid)
			if err != nil {
				return nil, err
			}
			ids[i], sums[i] = strings.TrimSpace(id), sum
		}
		return updatesOf(op, ids, func(i int) any {
			if a.Level == "ad_group" {
				return map[string]any{"bidStrategy": map[string]any{"bid": sums[i]}}
			}
			return map[string]any{"bid": sums[i]}
		})
	})
}

// sum is an amount in the ad account's currency, as Apple takes it.
func (d *desk) sum(ctx context.Context, amount string) (map[string]any, error) {
	amount = strings.TrimSpace(amount)
	if _, err := millionths(amount); err != nil {
		return nil, refuse("%q is no amount. Give one such as 50.00, without a currency. A bid is written as ID: 1.25.", inLine(amount, 40))
	}
	of, err := d.details(ctx)
	if err != nil {
		return nil, told(err)
	}
	return map[string]any{"amount": amount, "currency": of.Currency}, nil
}

// updatesOf are updates of several things, each with a body of its own.
func updatesOf(op apple.Operation, ids []string, body func(i int) any) ([]*call, error) {
	if len(ids) == 0 || len(ids) > mostAtOnce {
		return nil, refuse("Give 1 to %d at once.", mostAtOnce)
	}
	calls := make([]*call, len(ids))
	for i, id := range ids {
		switch {
		case !digits().MatchString(id):
			return nil, refuse("%q is no ID at Apple Ads, which is digits alone.", inLine(id, 40))
		case slices.Contains(ids[:i], id):
			return nil, refuse("%s stands there twice.", id)
		}
		calls[i] = &call{op: op, id: id, body: body(i)}
	}
	return calls, nil
}

// planned is the plan of calls of one operation, in one ad account or about the organization.
// of makes them, once it is known where they are made.
func planned(ctx context.Context, run *module.Run, q module.PlanQuestion, op apple.Operation, in string, of func(*desk) ([]*call, error)) (module.PlanAnswer, error) {
	d := deskOf(run, q.Agent, q.Now)
	defer d.spent(ctx)
	var none module.PlanAnswer
	if err := d.enter(ctx, op, in); err != nil {
		return none, err
	}
	calls, err := of(d)
	if err != nil {
		return none, err
	}
	if err = each(len(calls), func(i int) error { return d.before(ctx, calls[i]) }); err != nil {
		return none, err
	}
	calls = slices.DeleteFunc(calls, func(c *call) bool { return (op.Method == http.MethodPut || op.Updates()) && len(c.changes()) == 0 })
	if len(calls) == 0 {
		return none, refuse("It is so already, and there is nothing to change.")
	}
	class := apple.Operate
	for _, c := range calls {
		class = max(class, d.class(ctx, c))
	}
	in = d.where()
	plan := module.PlanAnswer{Class: classes[class], To: inLine(does(calls, calls[0].verb()), 158-utf8.RuneCountInString(in)) + in, Final: op.Final(), Judged: judged(calls)}
	if d.at.ID != "" {
		plan.Account = module.PlanAccount{ID: d.at.ID, Name: d.at.Name}
	}
	if target := op.Kind() + "/" + calls[0].id; len(calls) == 1 && calls[0].id != "" && targetShape().MatchString(target) {
		plan.Target = target
	}
	if class == apple.Spend {
		if plan.Money, err = d.money(ctx, calls); err != nil {
			return none, err
		}
	}
	var all []sheet
	for _, c := range calls {
		all = append(all, d.shows(c)...)
		write, err := d.write(ctx, c)
		if err != nil {
			return none, err
		}
		if len(calls) > 1 {
			write.To = does([]*call{c}, c.verb())
		}
		plan.Writes = append(plan.Writes, write)
	}
	plan.Changes = pages(all, does(calls, ""))
	if more := len(plan.Changes) - mostChanges; more > 0 {
		plan.Changes = plan.Changes[:mostChanges]
		plan.Notes = append(plan.Notes, fmt.Sprintf("%d more parts of the change stand in the request alone.", more))
	}
	return plan, nil
}

// before looks at everything that the call names, and at what it changes or deletes.
func (d *desk) before(ctx context.Context, c *call) error {
	if c.op.Kind() == "ad-accounts" && c.op.Places() && c.id != d.at.ID {
		return refuse("%s is made in the ad account that account names, so its id is %s.", c.op.ID, d.at.ID)
	}
	if err := d.holds(ctx, c); err != nil {
		return err
	}
	if items := c.items(); items != nil {
		c.were = make([]map[string]any, len(items))
		return each(len(items), func(i int) (err error) {
			if path := c.itemPath(items[i]); path != "" {
				c.were[i], err = d.look(ctx, path)
			}
			return at("body, item "+strconv.Itoa(i+1), err)
		})
	}
	if c.op.Method != http.MethodPut && c.op.Method != http.MethodDelete {
		return nil
	}
	was, err := d.look(ctx, c.path())
	c.was = was
	return at("id, "+c.id, err)
}

var targetShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`) })

var classes = map[apple.Class]module.Class{
	apple.Operate: module.ClassOperate, apple.Public: module.ClassPublic, apple.Spend: module.ClassSpend, apple.Admin: module.ClassAdmin,
}

// nouns are what an operation's path is about, for people.
var nouns = map[string]string{
	"ad-accounts": "ad account", "adgroups": "ad group", "ads": "ad", "assets": "image", "campaigns": "campaign",
	"creatives": "creative", "keywords": "keyword", "location-groups": "location group", "negative-keywords": "negative keyword",
	"shared-budgets": "budget order",
}

func (c *call) noun() string {
	switch {
	case strings.Contains(c.op.Path, "/daily-budgets/"):
		return "daily budget recommendation"
	case strings.Contains(c.op.Path, "/target-cpas/"):
		return "target CPA recommendation"
	}
	return cmp.Or(nouns[c.op.Kind()], strings.ReplaceAll(c.op.Kind(), "-", " "))
}

// verb is what the call does.
func (c *call) verb() string {
	switch last := c.op.Path[strings.LastIndexByte(c.op.Path, '/')+1:]; {
	case c.op.Final():
		return "delete"
	case last == "apply" || last == "dismiss":
		return last
	case last == "bulk-update":
		return "change"
	case c.op.Method == http.MethodPost:
		return "add"
	}
	if all := c.changes(); len(all) == 1 && all[0].path == "status" {
		switch scalar(all[0].now) {
		case apple.Paused:
			return "pause"
		case apple.Enabled:
			return "enable"
		}
	}
	return "change"
}

// does is what calls of one kind do, as the middle of the question whether they may.
func does(calls []*call, verb string) string {
	c, n := calls[0], len(calls)
	var what string
	items := c.items()
	if items != nil {
		n = len(items)
	}
	switch {
	case n != 1 || items != nil:
		if what = strconv.Itoa(n) + " " + c.noun(); n != 1 {
			what += "s"
		}
	case c.was != nil:
		what = "the " + c.noun() + " " + called(c.was, c.id)
	default:
		what = strings.TrimSpace("the new " + c.noun() + " " + called(c.body, ""))
	}
	return strings.TrimSpace(verb + " " + what)
}

// where is the ad account of the call, as the end of the same question.
func (d *desk) where() string {
	if d.at.ID == "" {
		return " for the whole organization"
	}
	return " in " + d.at.String()
}

// called is a thing's name with its ID.
func called(v any, id string) string {
	of, _ := v.(map[string]any)
	name := inLine(cmp.Or(scalar(of["name"]), scalar(of["text"])), 60)
	switch {
	case name == "":
		return id
	case id == "":
		return name
	}
	return name + " (" + id + ")"
}

// judged is the same for as long as what the calls change is: what they set, whether it is on
// or gone, and when somebody changed it last.
func judged(calls []*call) string {
	all := make([]any, 0, len(calls))
	for _, c := range calls {
		is := map[string]any{"path": c.path()}
		leaves := map[string]any{}
		flatten("", c.body, leaves)
		for path := range leaves {
			is["is "+path] = lookup(c.was, path)
		}
		all = append(all, is)
		for _, was := range append([]map[string]any{c.was}, c.were...) {
			has := map[string]any{}
			for _, k := range []string{"status", "deleted", "modificationTime", "adAccountIds", "name"} {
				has[k] = was[k]
			}
			all = append(all, has)
		}
	}
	from, err := json.Marshal(all)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(from)
	return hex.EncodeToString(sum[:])
}

// write is the request that the engine sends for a call.
func (d *desk) write(ctx context.Context, c *call) (module.PlanWrite, error) {
	req, err := requestTo(ctx, c.op.Method, c.path(), nil, d.at.ID, c.body)
	if err != nil {
		return module.PlanWrite{}, err
	}
	w := module.PlanWrite{As: "company", Request: req}
	switch {
	case strings.Contains(c.op.Path, "/bulk-"):
		// Apple can take some of them and not the others, and says so for each.
		w.Answer = map[string]string{"ids": "result[].result.id", "taken": "result[].success", "why_not": "result[].error.message"}
	case c.items() != nil:
		w.Answer = map[string]string{"ids": "result[].id"}
	case c.op.Method != http.MethodDelete:
		w.Answer = map[string]string{"id": "result.id", "status": "result.status"}
	}
	return w, nil
}

// What the engine takes of a plan.
const (
	mostChanges = 10
	mostFields  = 40
)

// sheet is one thing with the fields of it that change.
type sheet struct {
	about  string
	fields []module.PlanField
}

func (s *sheet) add(name, label, before, after string) {
	name = snake(name)
	for n, of := 2, name; slices.ContainsFunc(s.fields, func(f module.PlanField) bool { return f.Name == name }); n++ {
		name = strings.TrimRight(of[:min(len(of), 36)], "_") + "_" + strconv.Itoa(n)
	}
	s.fields = append(s.fields, module.PlanField{Name: name, Label: inLine(label, 80), Before: before, After: after})
}

// labels are the fields that people read most, as Apple Ads calls them.
var labels = map[string]string{
	apple.DailyBudget: "Daily budget", "status": "Status", "name": "Name", "text": "Text", "bid.amount": "Bid",
	"bidStrategy.bid.amount": "Default bid", "cpaCap.value.amount": "Target CPA", "value.amount": "Amount",
	"adAccountIds": "Ad accounts", "matchType": "Match type", "appliedDailyBudget.amount": "Daily budget", "appliedTargetCPA.amount": "Target CPA",
}

// goes are the fields of what is deleted that are shown. None moves by itself, or the call
// would be another one each time it is looked at.
var goes = []string{"name", "text", "matchType", "status", apple.DailyBudget, "bid.amount", "bidStrategy.bid.amount", "value.amount", "adAccountIds"}

// shows are the things that a call changes, each with every value that it sets and the one
// before it.
func (d *desk) shows(c *call) []sheet {
	items := c.items()
	if items == nil {
		return []sheet{d.sheet(c, c.id, c.was, c.body)}
	}
	out := make([]sheet, len(items))
	for i, item := range items {
		out[i] = d.sheet(c, scalar(item["id"]), c.were[i], item)
	}
	return out
}

// sheet is one thing. It has an ID, or a name alone where the call makes it.
func (d *desk) sheet(c *call, id string, was map[string]any, sets any) sheet {
	s := sheet{about: c.noun() + " " + called(was, id)}
	if id == "" {
		s.about = strings.TrimSpace("new " + c.noun() + " " + called(sets, ""))
	}
	if c.op.Final() {
		for _, path := range goes {
			if v := d.shown(path, lookup(was, path), was); v != "" {
				s.add(path, cmp.Or(labels[path], path), v, "")
			}
		}
		return s
	}
	all := changesOf(sets, was)
	of, _ := sets.(map[string]any)
	for _, one := range all {
		// An amount is shown with its currency.
		if in, ok := strings.CutSuffix(one.path, ".currency"); ok && slices.ContainsFunc(all, func(o edit) bool { return o.path == in+".amount" }) {
			continue
		}
		s.add(one.path, cmp.Or(labels[one.path], one.path), d.shown(one.path, one.is, was), d.shown(one.path, one.now, of))
	}
	return s
}

// shown is a value as a person reads it: an amount with the currency beside it, and a list or
// an object as JSON.
func (d *desk) shown(path string, v any, beside map[string]any) string {
	if isObject(v) {
		from, err := plainly(v)
		if err != nil {
			return ""
		}
		return string(from)
	}
	is := scalar(v)
	if is != "" && amount(path) {
		return strings.TrimSpace(is + " " + cmp.Or(scalar(lookup(beside, strings.TrimSuffix(path, "amount")+"currency")), d.known.Currency))
	}
	return is
}

// pages are sheets as the changes of a plan. Where there are more than it takes, they share
// some, and each value says whose it is.
func pages(all []sheet, about string) []module.PlanChange {
	if len(all) > mostChanges {
		one := sheet{about: about}
		for _, s := range all {
			for _, f := range s.fields {
				one.add(f.Name, inLine(s.about, 55)+", "+cmp.Or(f.Label, f.Name), f.Before, f.After)
			}
		}
		all = []sheet{one}
	}
	var out []module.PlanChange
	for _, s := range all {
		parts := slices.Collect(slices.Chunk(s.fields, mostFields))
		for i := range max(1, len(parts)) {
			c := module.PlanChange{About: s.about}
			if i > 0 {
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

// snake is one of Apple's names as the engine takes a field's: "daily_budget_value_amount".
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
