package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

// change plans a call that changes something, for the tools change and administer. What it
// comes to is the program's to say: what nobody outside the team sees is made at once, and
// an administrator allows the rest.
func change(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	var a asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return none, err
	}
	c, err := callOf(a)
	if err != nil {
		return none, err
	}
	if c.op.Class == apple.Read {
		return none, refuse("%s changes nothing. Make it with the tool read.", c.op.ID)
	}
	d := deskOf(ctx, run, q.Agent, q.Now)
	defer d.done(ctx)
	if err = d.may(c.op); err != nil {
		return none, err
	}
	if err = d.place(ctx, c); err != nil {
		return none, err
	}
	was, err := d.before(ctx, c)
	if err != nil {
		return none, err
	}
	write, err := c.write(ctx)
	if err != nil {
		return none, err
	}
	plan := module.PlanAnswer{
		Class: classes[d.class(ctx, c)], To: c.does(), Final: c.op.Final, Changes: c.shows(d, was),
		Judged: was.digest(), Writes: []module.PlanWrite{write},
	}
	if c.app.ID != "" {
		plan.Account = module.PlanAccount{ID: c.app.ID, Name: c.app.Name}
	}
	if of := c.target(); of.ID != "" && targetShape().MatchString(of.Type+"/"+of.ID) {
		plan.Target = of.Type + "/" + of.ID
	}
	if was.unseen {
		plan.Notes = append(plan.Notes, "Nobody can say what "+c.about()+" is now: Apple has no read of it for this key.")
	}
	if len(plan.Changes) > mostChanges {
		plan.Notes = append(plan.Notes, fmt.Sprintf("%d more changes stand in the request alone.", len(plan.Changes)-mostChanges))
		plan.Changes = plan.Changes[:mostChanges]
	}
	return plan, nil
}

// What the engine takes of a plan.
const (
	mostChanges = 10
	mostFields  = 40

	// long is from how many characters a text is shown whole, by itself, and not as the
	// value of a field.
	long = 200
)

var targetShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`) })

var classes = map[apple.Class]module.Class{
	apple.Operate: module.ClassOperate, apple.Public: module.ClassPublic, apple.Admin: module.ClassAdmin,
}

var verbs = map[string]string{"POST": "create", "PATCH": "change", "DELETE": "delete"}

// spaced is one of Apple's names in words: "app store version localizations".
func spaced(name string) string {
	var out strings.Builder
	was := ' '
	for i, r := range name {
		if i > 0 && unicode.IsUpper(r) && !unicode.IsUpper(was) {
			out.WriteByte(' ')
		}
		out.WriteRune(unicode.ToLower(r))
		was = r
	}
	return out.String()
}

// parts are what the path is about, and the relation below it where it has one.
func (c *call) parts() (of, relation string) {
	steps := strings.Split(c.op.Path, "/")
	if len(steps) > 4 {
		relation = spaced(steps[len(steps)-1])
	}
	return spaced(steps[2]), relation
}

// does is what the call does, as the middle of the question whether it may.
func (c *call) does() string {
	of, relation := c.parts()
	in := " for the whole team"
	if c.app.ID != "" {
		in = " in " + c.app.String()
	}
	what := verbs[c.op.Method] + " " + of
	if relation != "" {
		list, _ := c.body["data"].([]any)
		what = map[string]string{"POST": "add ", "PATCH": "set ", "DELETE": "remove "}[c.op.Method]
		if len(list) > 0 {
			what += strconv.Itoa(len(list)) + " "
		}
		what += relation + map[string]string{"POST": " to ", "PATCH": " of ", "DELETE": " from "}[c.op.Method] + of
	}
	return inLine(what, 158-utf8.RuneCountInString(in)) + in
}

// about is the thing that the call is about, in words.
func (c *call) about() string {
	of, _ := c.parts()
	if c.id == "" {
		return "new " + of
	}
	return of + " " + c.id
}

// before is what a call changes, as it is before it.
type before struct {
	attributes map[string]any

	// unseen is a thing that Apple shows nobody, or not to this key.
	unseen bool
}

func (d *desk) before(ctx context.Context, c *call) (before, error) {
	of := c.target()
	if of.ID == "" {
		return before{}, nil
	}
	it, err := d.look(ctx, c, of)
	if errors.Is(err, errUnseen) {
		return before{unseen: true}, nil
	}
	return before{attributes: it.Attributes}, told(err)
}

// digest is the same for as long as the thing is. Where its file is to go changes with every
// read, and is no state of it.
func (b before) digest() string {
	kept := maps.Clone(b.attributes)
	delete(kept, "uploadOperations")
	text, err := json.Marshal(kept)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:])
}

// write is the one request of the plan.
func (c *call) write(ctx context.Context) (module.PlanWrite, error) {
	body, err := c.sends()
	if err != nil {
		return module.PlanWrite{}, err
	}
	req, err := http.NewRequestWithContext(ctx, c.op.Method, origin+c.path(), bytes.NewReader(body))
	if err != nil {
		return module.PlanWrite{}, err
	}
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	w := module.PlanWrite{As: "agent", Request: req}
	if _, relation := c.parts(); relation == "" && c.op.Method != "DELETE" {
		w.Answer = map[string]string{"id": "data.id", "type": "data.type"}
	}
	return w, nil
}

// shows is what an administrator reads of the call: every value that it sets with the one
// before it, everything that it relates or removes, and how much it brings besides.
func (c *call) shows(d *desk, was before) []module.PlanChange {
	main := sheet{about: c.about()}
	var texts []module.PlanChange
	if list, ok := c.body["data"].([]any); ok {
		for i, one := range list {
			r, _ := one.(map[string]any)
			typ, _ := r["type"].(string)
			id, _ := r["id"].(string)
			name := d.called(ref{typ, id})
			if c.op.Method == "DELETE" {
				main.add(fmt.Sprintf("item_%d", i+1), spaced(typ), name, "")
			} else {
				main.add(fmt.Sprintf("item_%d", i+1), spaced(typ), "", name)
			}
		}
		return main.pages()
	}
	if c.op.Method == "DELETE" {
		// What goes is shown as it was, as far as that is short enough to read.
		for _, name := range slices.Sorted(maps.Keys(was.attributes)) {
			if text := inWords(was.attributes[name]); text != "" && !isLong(text) && len(main.fields) < mostChanges {
				main.add(name, name, text, "")
			}
		}
		return main.pages()
	}
	attributes, _ := c.data()["attributes"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(attributes)) {
		is, then := inWords(was.attributes[name]), inWords(attributes[name])
		if !isLong(then) {
			main.add(name, name, is, then)
			continue
		}
		own := sheet{about: c.about() + ", " + spaced(name)}
		if is != "" {
			own.add(name, "Now", is, "")
		}
		texts = append(texts, module.PlanChange{About: own.about, Fields: own.fields, Text: then})
	}
	related := c.relatedTo()
	for _, name := range slices.Sorted(maps.Keys(related)) {
		var to []string
		for _, r := range related[name] {
			if localShape().MatchString(r.ID) {
				continue // it is counted with what the call brings
			}
			to = append(to, spaced(r.Type)+" "+d.called(r))
		}
		if len(to) > 0 {
			main.add(name, name, "", strings.Join(to, ", "))
		}
	}
	brings, _ := c.body["included"].([]any)
	count := map[string]int{}
	for _, one := range brings {
		r, _ := one.(map[string]any)
		typ, _ := r["type"].(string)
		count[typ]++
	}
	for _, typ := range slices.Sorted(maps.Keys(count)) {
		main.add("with_"+typ, "With it, "+spaced(typ), "", strconv.Itoa(count[typ]))
	}
	return append(main.pages(), texts...)
}

// called is a resource's ID, with its name where it is one of the team's apps.
func (d *desk) called(r ref) string {
	d.listing.Lock()
	defer d.listing.Unlock()
	if i := slices.IndexFunc(d.listed, func(a app) bool { return a.ID == r.ID }); r.Type == "apps" && i >= 0 && d.listed[i].Name != "" {
		return d.listed[i].Name + " (" + r.ID + ")"
	}
	return r.ID
}

// sheet gathers the fields of one thing.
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

// pages are the fields as changes, each with as many as one can have.
func (s *sheet) pages() []module.PlanChange {
	out := []module.PlanChange{{About: s.about}}
	for i, fields := range slices.Collect(slices.Chunk(s.fields, mostFields)) {
		if i > 0 {
			out = append(out, module.PlanChange{About: s.about + ", part " + strconv.Itoa(i+1)})
		}
		out[i].Fields = fields
	}
	return out
}

// snake is one of Apple's names as the engine takes a field's: "marketing_url".
func snake(name string) string {
	var out strings.Builder
	for _, r := range strings.ReplaceAll(spaced(name), " ", "_") {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			out.WriteRune(r)
		}
	}
	text := strings.Trim(strings.Join(strings.FieldsFunc(out.String(), func(r rune) bool { return r == '_' }), "_"), "_")
	if text == "" || text[0] < 'a' {
		text = "x" + text
	}
	return strings.TrimRight(text[:min(len(text), 40)], "_")
}

func isLong(text string) bool {
	return utf8.RuneCountInString(text) > long || strings.Contains(text, "\n")
}

// inWords is a value as a person reads it.
func inWords(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	}
	text, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(text)
}
