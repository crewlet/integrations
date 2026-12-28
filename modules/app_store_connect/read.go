package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	// piece is how much of an answer an agent gets at once. The engine cuts one after 24,000
	// characters.
	piece = 22_000

	// mostDocument is how much of a JSON document is read. Taking one apart needs many times
	// its size, of the 64 MiB that a program has.
	mostDocument = 3 << 20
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
		if slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(in, w) }) || !isOf(op, a.Kind) {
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
		return "No operation has all of these words in its ID or path. Try one word, such as a resource's name.", nil
	case shown < found:
		return fmt.Sprintf("%d of %d. Give more words for the others.\n", shown, found) + out.String(), nil
	}
	return out.String(), nil
}

// isOf reports whether the tool of that name can make op. None is any.
func isOf(op apple.Operation, tool string) bool {
	switch tool {
	case "read":
		return op.Can(apple.Read)
	case "change":
		return op.Can(apple.Operate) || op.Can(apple.Public)
	case "administer":
		return op.Can(apple.Admin)
	}
	return true
}

// lineOf is an operation as an agent finds it: how it is called, which tool makes it, when
// an administrator is asked, and whose key it takes.
func lineOf(op apple.Operation, level string) string {
	parts := []string{op.ID, op.Method + " " + op.Path}
	tool, needs, asks := "read", "read", ""
	switch op.Class {
	case apple.Operate:
		tool, needs, asks = "change", "operate", "at once"
	case apple.Public:
		tool, needs, asks = "change", "operate", "asks"
	case apple.Admin:
		tool, needs, asks = "administer", "administer", "asks"
	}
	for _, rule := range op.States {
		switch rule.When {
		case apple.Draft:
			asks += ", at once on a draft"
		case apple.Internal:
			asks += ", at once for internal groups alone"
		case apple.Live:
			tool += ", or change where customers see it"
			needs = "operate"
		}
	}
	parts = append(parts, tool)
	if asks != "" {
		parts = append(parts, asks)
	}
	if op.Final {
		parts = append(parts, "can't be undone")
	}
	if takes := apple.Shapes()[op.ID].Required; len(takes) > 0 {
		parts = append(parts, "takes "+strings.Join(takes, ", "))
	}
	if roles := rolesOf(op); len(roles) > 0 {
		parts = append(parts, "key: "+names(roles, " or "))
	} else {
		parts = append(parts, "an Admin alone, in App Store Connect")
	}
	if slices.Index(levels, needs) > slices.Index(levels, level) {
		parts = append(parts, "needs the level "+needs)
	}
	return strings.Join(parts, " | ") + "\n"
}

// levels are the definition's, least first.
var levels = []string{"read", "operate", "administer"}

// read makes any read of the API, and is what of its answer is about the agent's apps.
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
		return nil, refuse("%s changes something. Make it with the tool change, or with administer where operations says so.", c.op.ID)
	}
	if limit := c.query.Get("limit"); limit != "" {
		if n, wrong := strconv.Atoi(limit); wrong != nil || n < 1 || n > apple.Page {
			return nil, refuse("limit is 1 to %d.", apple.Page)
		}
	}
	shape := apple.Shapes()[c.op.ID]
	for _, name := range shape.Required {
		if !c.query.Has(name) {
			return nil, refuse("%s takes %s in query.", c.op.ID, listed(shape.Required, " and "))
		}
	}
	d := deskOf(ctx, run, q.Agent, q.Now)
	defer d.done(ctx)
	if err = d.may(c.op); err != nil {
		return nil, err
	}
	if err = d.spare(ctx); err != nil {
		return nil, err
	}
	if err = d.place(ctx, c); err != nil {
		return nil, err
	}
	resp, err := d.open(ctx, c.path(), c.query, shape.Accept)
	if err != nil {
		return nil, told(err)
	}
	defer resp.Body.Close()
	out := &window{from: max(0, int(a.From))}
	cursor := ""
	switch accept := shape.Accept; {
	case accept == "" || accept == "application/json":
		cursor, err = d.cut(ctx, c, resp.Body, out)
	case accept == "application/a-gzip":
		err = d.cutReport(ctx, c, resp.Body, out)
	default:
		err = whole(c, resp.Body, out)
	}
	if err != nil {
		return nil, told(err)
	}
	return out.after(c.op.ID, cursor), nil
}

// window keeps the piece of a text that an agent asked for, and counts the rest.
type window struct {
	from, size int
	kept       []byte
}

func (w *window) Write(text []byte) (int, error) {
	// A few bytes more than a piece, so its end can go back to where a character begins.
	first, last := max(w.from-w.size, 0), min(w.from+piece+utf8.UTFMax-w.size, len(text))
	if first < last {
		w.kept = append(w.kept, text[first:last]...)
	}
	w.size += len(text)
	return len(text), nil
}

// after is the piece, below a line that says what it is and how to go on.
func (w *window) after(operation, cursor string) string {
	head := []string{operation}
	text := w.kept
	for len(text) > 0 && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	skipped := len(w.kept) - len(text)
	if end := piece - skipped; len(text) > end {
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end]
	}
	switch goes := w.from + skipped + len(text); {
	case w.from > 0 && len(text) == 0:
		head = append(head, fmt.Sprintf("there is nothing from %d on: the answer has %d", w.from, w.size))
	case goes < w.size:
		head = append(head, fmt.Sprintf("this is %d to %d of %d: go on with from %d", w.from, goes, w.size, goes))
	case w.from > 0:
		head = append(head, fmt.Sprintf("this is %d to %d, the end", w.from, w.size))
	}
	if cursor != "" {
		head = append(head, "there is another page: add cursor="+cursor+" to the query")
	}
	return strings.Join(head, "; ") + "\n" + string(text)
}

// cut writes a JSON:API document with the agent's apps alone, and without the links that
// stand all over it. It is the cursor of the next page, where there is one.
//
// WHAT IS NOT ROOTED IN AN APP CAN SHOW ANOTHER APP'S, such as a tester's beta groups. So it
// is shown only to an agent that has all of the team's apps.
func (d *desk) cut(ctx context.Context, c *call, from io.Reader, to io.Writer) (cursor string, err error) {
	text, err := io.ReadAll(io.LimitReader(from, mostDocument+1))
	if err != nil {
		return "", err
	}
	if len(text) > mostDocument {
		return "", refuse("The answer has more than %d MiB. Ask for fewer with limit, or for less of each with fields[…].", mostDocument>>20)
	}
	if len(bytes.TrimSpace(text)) == 0 {
		return "", nil
	}
	var doc document
	if err = json.Unmarshal(text, &doc); err != nil {
		return "", fmt.Errorf("reading Apple's answer to %s: %w", c.op.ID, err)
	}
	if doc.rooted(c) {
		for _, r := range append(slices.Clone(doc.Data.all), doc.Included...) {
			d.found.put(r.ref, c.app.ID)
		}
	} else if doc.owned() {
		every, unknown := d.everything(ctx)
		if unknown != nil {
			return "", unknown
		}
		if !every {
			return "", refuse("%s shows what belongs to the team's apps, and you have not all of those. Read it through one of yours.", c.op.ID)
		}
	}
	other := func(r ref) bool { return r.Type == "apps" && !slices.Contains(d.scope, r.ID) }
	doc.Data.all = without(doc.Data.all, other)
	doc.Included = without(doc.Included, other)
	cursor = doc.Links.cursor()
	doc.Links = next{}
	out, err := plainly(doc)
	if err == nil {
		_, err = to.Write(out)
	}
	return cursor, err
}

// plainly writes v with < and & as they are. No browser reads it.
func plainly(v any) ([]byte, error) {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	err := e.Encode(v)
	return bytes.TrimSpace(out.Bytes()), err
}

// document is a JSON:API one. A number in it stays as Apple wrote it.
type document struct {
	Data     content         `json:"data"`
	Included []resource      `json:"included,omitempty"`
	Meta     json.RawMessage `json:"meta,omitempty"`
	Links    next            `json:"links,omitzero"`
}

// content is one resource, a list of them or null.
type content struct {
	many bool
	all  []resource
}

func (c *content) UnmarshalJSON(text []byte) error {
	if len(text) > 0 && text[0] == '[' {
		c.many = true
		return json.Unmarshal(text, &c.all)
	}
	var one *resource
	err := json.Unmarshal(text, &one)
	if one != nil {
		c.all = []resource{*one}
	}
	return err
}

func (c content) MarshalJSON() ([]byte, error) {
	switch {
	case c.many:
		return plainly(append([]resource{}, c.all...))
	case len(c.all) == 0:
		return []byte("null"), nil
	}
	return plainly(c.all[0])
}

type resource struct {
	ref
	Attributes    json.RawMessage     `json:"attributes,omitempty"`
	Relationships map[string]relation `json:"relationships,omitempty"`
}

type relation struct {
	Data *linked         `json:"data,omitempty"`
	Meta json.RawMessage `json:"meta,omitempty"`
}

// linked is what a relation leads to.
type linked struct {
	many bool
	refs refs
}

func (l *linked) UnmarshalJSON(text []byte) error {
	l.many = len(text) > 0 && text[0] == '['
	return l.refs.UnmarshalJSON(text)
}

func (l linked) MarshalJSON() ([]byte, error) {
	switch {
	case l.many:
		return plainly(append([]ref{}, l.refs...))
	case len(l.refs) == 0:
		return []byte("null"), nil
	}
	return plainly(l.refs[0])
}

// without leaves out the resources that are other's, and what leads to them. A relation that
// says nothing but where to read it goes too.
func without(all []resource, other func(ref) bool) []resource {
	all = slices.DeleteFunc(all, func(r resource) bool { return other(r.ref) })
	for _, r := range all {
		for name, to := range r.Relationships {
			if to.Data == nil {
				delete(r.Relationships, name)
				continue
			}
			to.Data.refs = slices.DeleteFunc(to.Data.refs, other)
		}
	}
	return all
}

// rooted reports whether all that the document has is of the call's app: its path begins at
// that, or at something in it, and every resource is one that an app owns.
func (doc *document) rooted(c *call) bool {
	of, owned := c.target(), apple.Topology().Owned
	if c.app.ID == "" || of.ID == "" || of.Type != "apps" && !owned[of.Type] {
		return false
	}
	return !slices.ContainsFunc(doc.Data.all, func(r resource) bool { return r.Type != "apps" && !owned[r.Type] })
}

// owned reports whether the document has anything that belongs to an app, or leads to it.
func (doc *document) owned() bool {
	owned := apple.Topology().Owned
	return slices.ContainsFunc(append(slices.Clone(doc.Data.all), doc.Included...), func(r resource) bool {
		if owned[r.Type] {
			return true
		}
		for _, to := range r.Relationships {
			if to.Data != nil && slices.ContainsFunc(to.Data.refs, func(r ref) bool { return owned[r.Type] }) {
				return true
			}
		}
		return false
	})
}

// whole writes an answer that can't be cut to an app, such as metrics or offer codes. It is
// shown where it is about one app or something in it, which has been held to the agent's.
func whole(c *call, from io.Reader, to io.Writer) error {
	if of := c.target(); of.ID == "" || of.Type != "apps" && !apple.Topology().Owned[of.Type] {
		return refuse("%s answers for more than one app at once, and can't be cut to yours.", c.op.ID)
	}
	_, err := io.Copy(to, from)
	return err
}

// The columns by which a report says whose a row is.
const (
	appColumn    = "App Apple ID"
	itemColumn   = "Apple Identifier"
	parentColumn = "Parent Identifier"
)

// cutReport writes a report's rows about the agent's apps, below its header.
func (d *desk) cutReport(ctx context.Context, c *call, from io.Reader, to io.Writer) error {
	r, err := openReport(from)
	if err != nil {
		return err
	}
	var whose func() (string, bool)
	switch {
	case r.has(appColumn):
		whose = func() (string, bool) { return r.get(appColumn), slices.Contains(d.scope, r.get(appColumn)) }
	case r.has(itemColumn) && r.has(parentColumn):
		if whose, err = d.sold(ctx, r); err != nil {
			return err
		}
	default:
		return refuse("%s answered a report without a column that says which app a row is about (%s, or %s and %s), so it can't be cut to yours.",
			c.op.ID, appColumn, itemColumn, parentColumn)
	}
	if _, err := io.WriteString(to, r.header+"\n"); err != nil {
		return err
	}
	for r.next() {
		if _, mine := whose(); mine {
			if _, err := io.WriteString(to, r.line+"\n"); err != nil {
				return err
			}
		}
	}
	return r.err()
}
