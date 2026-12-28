package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	// piece is how much of an answer an agent gets at once. The engine cuts one after 24,000
	// characters.
	piece = 22_000

	// mostDocument is how much of an answer is read. Taking one apart needs many times its
	// size, of the 64 MiB that a program has.
	mostDocument = 4 << 20
)

// operations finds the API's operations by words in their ID and path.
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
	for _, op := range apple.Operations() {
		in := strings.ToLower(op.ID + " " + op.Path)
		if slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(in, w) }) || a.Kind != "" && a.Kind != kindOf(op) {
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
		return "No operation has all of these words in its ID or path. Try one word, such as campaigns.", nil
	case shown < found:
		return fmt.Sprintf("%d of %d. Give more words for the others.\n", shown, found) + out.String(), nil
	}
	return out.String(), nil
}

// toolOf is the tool that makes an operation.
func toolOf(op apple.Operation) string {
	if op.ID == upload {
		return "upload_image"
	}
	return kindOf(op)
}

// kindOf is what an operation does, by the tool that makes most of that kind.
func kindOf(op apple.Operation) string {
	switch op.Class {
	case apple.Read:
		return "read"
	case apple.Admin:
		return "administer"
	}
	return "change"
}

// levels are the definition's, least first, and tools the one from which each tool is there.
var (
	levels = []string{"read", "operate", "administer"}
	tools  = map[string]string{"read": "read", "change": "operate", "administer": "administer"}
)

// lineOf is an operation as an agent finds it: which tool makes it, when an administrator is
// asked, and which roles may make it at Apple.
func lineOf(op apple.Operation, level string) string {
	tool, asks := toolOf(op), ""
	switch {
	case op.Class == apple.Operate:
		asks = "at once"
	case len(op.One().Fields) > 0:
		var free []string
		for _, f := range op.One().Fields {
			switch name := f.Path; {
			case f.Any:
				free = append(free, "a new "+name)
			case f.Lower:
				free = append(free, "a lower "+name)
			default:
				free = append(free, name+" "+f.Safe)
			}
		}
		if asks = "at once for " + strings.Join(free, ", ") + ", and asks for all else"; op.Updates() {
			asks += ", then for all of them together"
		}
	case op.Unused:
		asks = "at once while no ad uses it, and asks after that"
	case op.Class != apple.Read:
		asks = "asks"
	}
	parts := []string{op.ID, op.Method + " " + op.Path, tool}
	if asks != "" {
		parts = append(parts, asks)
	}
	if op.Final() {
		parts = append(parts, "can't be undone")
	}
	if op.OfAll() {
		parts = append(parts, "takes no account")
	}
	parts = append(parts, "role: "+strings.Join(op.Roles, " or "))
	if needs := tools[kindOf(op)]; slices.Index(levels, needs) > slices.Index(levels, level) {
		parts = append(parts, "needs the level "+needs)
	}
	return strings.Join(parts, " | ") + "\n"
}

// read makes any read of the API, and is what of its answer is in the agent's ad accounts.
func read(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	c, err := callOf(a)
	if err != nil {
		return nil, err
	}
	if c.op.Class != apple.Read {
		return nil, refuse("%s changes something. Make it with the tool %s.", c.op.ID, toolOf(c.op))
	}
	d := deskOf(run, q.Agent, q.Now)
	defer d.spent(ctx)
	if err = d.spare(ctx); err != nil {
		return nil, err
	}
	if err = d.enter(ctx, c.op, a.Account); err != nil {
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

// answer is what Apple says to a read, with the agent's ad accounts alone.
func (d *desk) answer(ctx context.Context, c *call) ([]byte, error) {
	resp, err := d.open(ctx, c.op.Method, c.path(), c.query, d.at.ID, c.body)
	if err != nil {
		return nil, told(err)
	}
	defer resp.Body.Close()
	from, err := io.ReadAll(io.LimitReader(resp.Body, mostDocument+1))
	if err != nil {
		return nil, err
	}
	if len(from) > mostDocument {
		return nil, refuse("The answer has more than %d MiB. Ask for a smaller pageSize, or filter for less.", mostDocument>>20)
	}
	answer := map[string]json.RawMessage{}
	if err = json.Unmarshal(from, &answer); err != nil {
		return nil, fmt.Errorf("reading Apple's answer to %s: %w", c.op.ID, err)
	}
	cut, err := d.cut(answer["result"])
	if errors.Is(err, errElsewhere) {
		return nil, refuse("What %s shows is in an ad account that the call is not made in.", c.op.ID)
	}
	if err != nil {
		return nil, fmt.Errorf("reading Apple's answer to %s: %w", c.op.ID, err)
	}
	if cut != nil {
		answer["result"] = cut
	}
	return plainly(answer)
}

// cut is a result without what is in another ad account. One thing alone that is, is an
// error.
func (d *desk) cut(result json.RawMessage) (json.RawMessage, error) {
	if len(result) == 0 {
		return nil, nil
	}
	if result[0] == '[' {
		return d.cutList(result, "")
	}
	if result[0] != '{' {
		return result, nil
	}
	of := map[string]json.RawMessage{}
	if err := json.Unmarshal(result, &of); err != nil {
		return nil, err
	}
	for list, says := range map[string]string{"acls": "", "rows": "metadata"} {
		if from := of[list]; len(from) > 0 && from[0] == '[' {
			cut, err := d.cutList(from, says)
			if err != nil {
				return nil, err
			}
			of[list] = cut
			return plainly(of)
		}
	}
	var o owner
	if err := json.Unmarshal(result, &o); err != nil {
		return nil, err
	}
	return result, d.owns(o)
}

// cutList is a list without what is in another ad account, which each says itself, or in the
// part of it under that name.
func (d *desk) cutList(list json.RawMessage, says string) (json.RawMessage, error) {
	var all []json.RawMessage
	if err := json.Unmarshal(list, &all); err != nil {
		return nil, err
	}
	mine := all[:0]
	for _, one := range all {
		from := one
		if says != "" {
			of := map[string]json.RawMessage{}
			if err := json.Unmarshal(one, &of); err != nil {
				return nil, err
			}
			from = of[says]
		}
		var o owner
		if len(from) > 0 && from[0] == '{' {
			if err := json.Unmarshal(from, &o); err != nil {
				return nil, err
			}
		}
		if d.owns(o) == nil {
			mine = append(mine, one)
		}
	}
	return plainly(mine)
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
