package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/crewlet/integrations/modules/meta_ads/meta"
	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	// piece is how much of an answer an agent gets at once, in bytes. A tool's answer has at
	// most 24,000 characters.
	piece = 22_000

	// mostDocument is how much of an answer is read. Taking one apart needs many times its
	// size, of the 64 MiB that a program has.
	mostDocument = 4 << 20
)

// operations finds the API's operations by words in their ID, path and purpose.
func operations(_ context.Context, _ *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		Text string `json:"text"`
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	words := strings.Fields(strings.ToLower(a.Text))
	var out strings.Builder
	found, shown := 0, 0
	for _, op := range meta.Operations() {
		in := strings.ToLower(op.ID + " " + op.Path + " " + op.About)
		if slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(in, w) }) || a.Kind != "" && a.Kind != toolOf(op) {
			continue
		}
		found++
		if line := lineOf(op, q.Agent.Level); out.Len()+len(line) <= piece {
			out.WriteString(line)
			shown++
		}
	}
	switch {
	case found == 0:
		return "No operation has all of these words in its ID, path or purpose. Try one word, such as campaign.", nil
	case shown < found:
		return fmt.Sprintf("%d of %d. Give more words for the others.\n", shown, found) + out.String(), nil
	}
	return out.String(), nil
}

// toolOf is the tool that makes an operation, and empty for one that no agent makes.
func toolOf(op meta.Operation) string {
	switch op.Class {
	case meta.Read:
		return "read"
	case meta.Admin:
		return "administer"
	case meta.Never:
		return ""
	}
	return "change"
}

// levels are the definition's, least first, and tools the one from which each tool is there.
var (
	levels = []string{"read", "operate", "administer"}
	tools  = map[string]string{"read": "read", "change": "operate", "administer": "administer"}
)

// states are what a call comes to less in, for people.
var states = map[meta.State]string{
	meta.Daily: "where the budget is a daily one", meta.Draft: "for one that is not published", meta.Inactive: "on a paused ad", meta.New: "for a new flow", meta.Paused: "where all of it is made PAUSED",
	meta.PausesOnly: "for a rule that only pauses or tells", meta.TestEvents: "for test events", meta.Unpublished: "where published is false",
	meta.Unused: "while no ad can use it",
}

// lineOf is an operation as an agent finds it: which tool makes it, when an administrator is asked,
// and what it takes at Meta.
func lineOf(op meta.Operation, level string) string {
	parts := []string{op.ID, op.Method + " " + op.Path, op.About}
	if op.Class == meta.Never {
		return strings.Join(append(parts, "no agent makes it: "+op.Why), " | ") + "\n"
	}
	tool := toolOf(op)
	parts = append(parts, tool)
	switch free := freeOf(op); {
	case op.Class == meta.Read:
	case op.Class == meta.Operate:
		parts = append(parts, "at once")
	case free != "":
		parts = append(parts, "at once "+free+", and asks for all else")
	default:
		parts = append(parts, "asks")
	}
	if op.Class == meta.Admin && op.Eased() != "" {
		parts = append(parts, "make what is at once with the tool change")
	}
	if op.Final {
		parts = append(parts, "can't be undone")
	}
	if !op.OfAccount() && !op.OfThing() {
		parts = append(parts, "what no ad account owns")
	}
	if len(op.Permissions) > 0 {
		parts = append(parts, "permission: "+strings.Join(op.Permissions, " and "))
	}
	if len(op.Tasks) > 0 {
		var names []string
		for _, t := range op.Tasks {
			names = append(names, meta.Tasks[t])
		}
		parts = append(parts, "task: "+strings.Join(names, " or "))
	}
	if needs := tools[tool]; slices.Index(levels, needs) > slices.Index(levels, level) {
		parts = append(parts, "needs the level "+needs)
	}
	return strings.Join(parts, " | ") + "\n"
}

// freeOf is what an operation does at once although it can come to more, and empty for nothing.
func freeOf(op meta.Operation) string {
	var free, lower, state []string
	for _, r := range op.Rules() {
		switch {
		case r.Class <= meta.Operate:
			if r.Class == meta.Operate {
				free = append(free, r.Field)
			}
		case r.Lower && r.Within != "":
			state = append(state, "an earlier "+r.Field+" "+states[r.Within])
		case r.Lower:
			lower = append(lower, r.Field)
		case len(r.Safe) > 0:
			var values []string
			for _, v := range r.Safe {
				if v == "" {
					v = "cleared"
				}
				values = append(values, v)
			}
			free = append(free, r.Field+" "+strings.Join(values, " or "))
		case r.While != "":
			state = append(state, r.Field+" "+states[r.While])
		}
	}
	var out []string
	if s := states[op.Eased()]; s != "" {
		out = append(out, s)
	}
	if len(free) > 0 {
		out = append(out, "for "+strings.Join(free, ", "))
	}
	if len(lower) > 0 {
		out = append(out, "for a lower "+strings.Join(lower, ", "))
	}
	if len(state) > 0 {
		out = append(out, "for "+strings.Join(state, ", "))
	}
	return strings.Join(out, ", ")
}

// read makes any read of the API, and is what of its answer is in the agent's ad accounts.
func read(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	op, _ := meta.Find(a.Operation)
	if a.Body = ""; op.Class != meta.Read && toolOf(op) != "" {
		return nil, refuse("%s changes something. Make it with the tool %s.", op.ID, toolOf(op))
	}
	c, err := callOf(a)
	if err != nil {
		return nil, err
	}
	d := deskOf(run, q.Question, q.Agent)
	defer d.leave(ctx)
	if err = d.place(ctx, c, a.Account); err != nil {
		return nil, err
	}
	if err = d.spare(ctx, d.at); err != nil {
		return nil, err
	}
	if err = d.before(ctx, c); err != nil {
		return nil, err
	}
	answer, err := d.answer(ctx, c)
	if err != nil {
		return nil, err
	}
	return window(c.op.ID, answer, max(0, int(a.From))), nil
}

// answer is what Meta says to a read, with the agent's ad accounts alone and without a credential.
func (d *desk) answer(ctx context.Context, c *call) ([]byte, error) {
	if c.op.Held {
		// Each item has to say whose it is, or nobody can tell whether the agent may read it.
		c.with["fields"] = strings.TrimPrefix(scalar(c.with["fields"])+",account_id", ",")
	}
	as, err := d.as(ctx, meta.Read, c.op.Permissions)
	if err != nil {
		return nil, told(err)
	}
	resp, err := d.open(ctx, as, c.op.Method, c.path(), c.with)
	if err != nil {
		return nil, told(err)
	}
	defer resp.Body.Close()
	if c.op.Method == http.MethodHead {
		return []byte("Meta says yes, and no more than that."), nil
	}
	from, err := io.ReadAll(io.LimitReader(resp.Body, mostDocument+1))
	if err != nil {
		return nil, err
	}
	if len(from) > mostDocument {
		return nil, refuse("The answer has more than %d MiB. Ask for a smaller limit, or for fewer fields.", mostDocument>>20)
	}
	var whole any
	if err = decode(strings.NewReader(string(from)), &whole); err != nil {
		return nil, fmt.Errorf("reading Meta's answer to %s: %w", c.op.ID, err)
	}
	answer, _ := whole.(map[string]any)
	if answer == nil {
		return plainly(clean(whole))
	}
	var goesOn struct {
		Paging paging `json:"paging"`
	}
	_ = json.Unmarshal(from, &goesOn) // a list without one ends here
	withheld := 0
	if list, listed := answer["data"].([]any); listed && c.op.Held {
		answer["data"], withheld = d.cut(list)
	} else if c.op.Held && !listed && d.within(accountID(scalar(answer["account_id"]))) != nil {
		return nil, refuse("What %s shows is in no ad account of yours.", c.op.ID)
	}
	out, _ := clean(answer).(map[string]any)
	if after := goesOn.Paging.after(); after != "" {
		out["after"] = after
	}
	if withheld > 0 {
		out["withheld"] = fmt.Sprintf("%d more are in ad accounts that are not yours.", withheld)
	}
	return plainly(out)
}

// cut is a list without what is in an ad account that the agent does not have, and how many those
// were. What does not say where it is counts as one.
func (d *desk) cut(list []any) (mine []any, withheld int) {
	mine = []any{}
	for _, one := range list {
		of, _ := one.(map[string]any)
		if in := accountID(scalar(of["account_id"])); in != "" && slices.Contains(d.scope, in) {
			mine = append(mine, one)
		} else {
			withheld++
		}
	}
	return mine, withheld
}

// clean is an answer without what an agent has no use for and must not have: a Page's own token,
// which Meta gives beside its name, and the links to other pages, which have the company's in them.
func clean(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, one := range v {
			name := strings.ToLower(k)
			if name == "paging" || strings.Contains(name, "access_token") || strings.Contains(name, "secret") {
				continue
			}
			out[k] = clean(one)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, one := range v {
			out[i] = clean(one)
		}
		return out
	case string:
		if strings.Contains(strings.ToLower(v), "access_token=") {
			return "[withheld]"
		}
	}
	return v
}

// window is the piece of an answer that begins there, below a line that says what it is and
// how to go on.
func window(operation string, answer []byte, from int) string {
	head := []string{operation}
	first := min(from, len(answer))
	for first < len(answer) && !utf8.RuneStart(answer[first]) {
		first++
	}
	last := min(first+piece, len(answer))
	for last < len(answer) && !utf8.RuneStart(answer[last]) {
		last--
	}
	switch {
	case from > 0 && first == len(answer):
		head = append(head, fmt.Sprintf("there is nothing from %d on: the answer has %d", from, len(answer)))
	case last < len(answer):
		head = append(head, fmt.Sprintf("this is %d to %d of %d: go on with from %d", first, last, len(answer), last))
	case from > 0:
		head = append(head, fmt.Sprintf("this is %d to %d, the end", first, last))
	}
	return strings.Join(head, "; ") + "\n" + string(answer[first:last])
}
