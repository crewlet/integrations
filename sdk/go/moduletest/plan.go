package moduletest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/crewlet/integrations/sdk/go/module"
)

// The most that the engine takes of a plan.
const (
	maxDoes    = 160 // of what a call does, in characters
	maxChanges = 10
	maxFields  = 40 // of one change
	maxNotes   = 10
	maxWrites  = 50
	maxWritten = 256 << 10 // of the addresses and bodies of all writes, in bytes
	maxJudged  = 64 << 10  // of what else the plan rests on, as JSON
	maxText    = 64 << 10  // of one text that is published, in bytes
	maxChosen  = 40        // of a name that the plan makes up, in characters

	// What a card has room for of a value that changes, and of what a text answers.
	maxBefore  = 2000
	maxExcerpt = 1000

	// maxMaking is how long the engine takes for all the writes of a plan.
	maxMaking = 2 * time.Minute
)

// classes are those that a call can be of, each above the ones before it.
var classes = []module.Class{module.ClassOperate, module.ClassPublic, module.ClassSpend, module.ClassAdmin}

var (
	// recorded is how an id looks that the access log takes.
	recorded = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`)

	// chosen is how a name looks that the plan makes up, as those in a definition do.
	chosen = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
)

// Outcome is what came of one request of a plan.
type Outcome string

// Every outcome.
const (
	Made    Outcome = "made"
	Refused Outcome = "refused" // the vendor said no
	Unknown Outcome = "unknown" // it may have been done: no answer came that can be read, or the vendor is down
	NotSent Outcome = "not_sent"
)

// Told is what the engine tells the agent of one request of its call.
type Told struct {
	// To is what the request does, in the plan's words.
	To string

	Outcome Outcome

	// Answer is what the plan lists of the vendor's answer, by its names: a value as a text,
	// and several as a JSON list of them. What the answer does not have is not here, and
	// neither is an object, a whole list or anything of a request that was not made.
	Answer map[string]string

	// Why is why it was not made, or why nobody knows.
	Why string
}

// Plan is an agent's call of a tool that has `asks` in the definition: what the call would
// change, and the requests that do it. The program is asked twice, as the engine asks it
// again before it sends anything, and a plan that comes out different is an error that says
// where. So is one that the engine would not take, with a request that it would not send, and
// one that spends more than the company lets it ([Engine.Spend]).
//
// What is given back has the words as the administrator reads them, and each request as the
// program wrote it, with the content of each file in its place and without what signs it. An
// id that an earlier write brings stands there by its name: {edit.id}, also in the Path of a
// request's URL.
func (e *Engine) Plan(agent, tool string, args map[string]any) (module.PlanAnswer, error) {
	e.t.Helper()
	p, err := e.plan(agent, tool, args)
	if err != nil {
		return module.PlanAnswer{}, err
	}
	return p.PlanAnswer, nil
}

// Allow is such a call that an administrator allows: it is planned as by [Engine.Plan], and
// its requests are then sent to the vendor, signed and in their order. What the engine tells
// the agent of each is given back. The first that is not made stops the rest, unless the
// plan says that each stands by itself.
//
// Of a plan that is Staged the agent reads less than this: that it was done, that nothing was
// changed, or that it may have been done. Where the engine sends its Undo, what came of that
// stands last. Have the vendor fail at each of the writes to see it.
//
// The engine makes a call of [module.ClassOperate] without asking anybody, and in the same way.
func (e *Engine) Allow(agent, tool string, args map[string]any) ([]Told, error) {
	e.t.Helper()
	p, err := e.plan(agent, tool, args)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(e.t.Context(), maxMaking)
	defer cancel()
	r := e.making(p.signs, p.files)
	all := make([]Told, 0, len(p.writes))
	ids, stops, unsaid := map[string]string{}, false, ""
	for _, w := range p.writes {
		told := Told{To: cmp.Or(w.To, p.To), Outcome: NotSent}
		switch {
		case stops:
			told.Why = "one before it was not made"
		case unsaid != "":
			told.Why = unsaid
		case ctx.Err() != nil:
			told.Why = fmt.Sprintf("the %s that the engine takes for all of them were over", maxMaking)
		default:
			r.makes(ctx, w, ids, &told)
			unsaid = p.learns(&w, told, ids)
		}
		stops = stops || told.Outcome != Made && !p.Each
		all = append(all, told)
	}
	return r.undoes(ctx, p, all, ids), nil
}

// making is the engine making an agent's call itself, which gave these files.
func (e *Engine) making(signs []string, files map[string]File) *run {
	return &run{Engine: e, do: "plan", about: signs, writes: true, files: files, memory: &e.memory}
}

// makes sends one request of a plan, with these ids in it, and says what came of it.
func (r *run) makes(ctx context.Context, w planWrite, ids map[string]string, told *Told) {
	out, _, err := r.answered(ctx, w.request(func(of string) string { return ids[of] }), func(int) bool { return true })
	no, isRefusal := errors.AsType[refusal](err)
	header := func(name string) (string, bool) {
		value, there := out.Headers[strings.ToLower(name)]
		return value, there
	}
	answer := message{body: answered(out.body), header: header}
	switch {
	case isRefusal: // by the engine: what signs it, for one, was there for the plan and is no longer
		told.Why = string(no)
	case ctx.Err() != nil:
		told.Outcome, told.Why = Unknown, fmt.Sprintf("the %s that the engine takes for all of them were over before its answer", maxMaking)
	case err != nil:
		told.Outcome, told.Why = Unknown, err.Error()
	case out.Outcome != module.OutcomeYes:
		told.Outcome, told.Why = Refused, r.shown(r.def.Answers.no(out.Status, out.Outcome, answer), maxSaid)
		if out.Outcome == module.OutcomeDown { // which it can have become after it did this
			told.Outcome = Unknown
		}
	default:
		told.Outcome, told.Answer = Made, map[string]string{}
		for _, name := range slices.Sorted(maps.Keys(w.Answer)) {
			from, _ := parsePath(w.Answer[name])
			if value, there := from.reads(answer); there {
				told.Answer[name] = value
			} else {
				r.t.Logf("the agent reads no %s: at %s the vendor's answer has nothing, or an object or a list", name, w.Answer[name])
			}
		}
	}
}

// no is how the engine words a vendor's refusal: by the status, what the definition makes
// of it, and the vendor's own words.
func (a *answers) no(status int, means module.Outcome, m message) string {
	words := fmt.Sprintf("the vendor answered %d (%s)", status, means)
	for _, at := range a.says {
		if said := at.values(m); len(said) > 0 && said[0] != "" {
			return words + ": " + said[0]
		}
	}
	return words
}

// reads is what an agent reads at the path, as at one under a tool's `answer` in the
// definition: the value, or a list where there are several.
func (p path) reads(m message) (said string, there bool) {
	all := p.values(m)
	if len(all) > 1 {
		return asJSON(all), true
	}
	return strings.Join(all, ""), len(all) > 0
}

// planned is a plan as a program answers it.
type planned struct {
	module.PlanAnswer
	Money   *money          `json:"money"`
	Judged  jsontext.Value  `json:"judged"`
	Writes  jsontext.Value  `json:"writes"`
	Undo    *planWrite      `json:"undo"`
	Refused *module.Refused `json:"refused"`

	writes []planWrite
	files  map[string]File // that the call gives
	signs  []string        // whose own its requests may be signed with
	text   jsontext.Value  // all of it
}

// planWrite is one request of a plan. It has nothing else that a request of the program's
// own can have, so whatever else stands there is not taken.
type planWrite struct {
	Name    string            `json:"name"`
	To      string            `json:"to"`
	Method  string            `json:"method"`
	URL     whither           `json:"url"`
	As      string            `json:"as"`
	Where   map[string]string `json:"where"`
	Headers map[string]string `json:"headers"`
	Body    []piece           `json:"body"`
	Answer  map[string]string `json:"answer"`
}

// request is the write with an id wherever it needs one.
func (w *planWrite) request(id func(of string) string) request {
	body := slices.Clone(w.Body)
	for i, p := range body {
		if p.from != "" {
			body[i] = piece{text: []byte(id(p.from))}
		}
	}
	return request{Method: w.Method, URL: w.URL.with(id), As: w.As, Where: w.Where, Headers: w.Headers, Body: body}
}

// body is what the write sends, but for what signs it. A file is left out that is not in files,
// and an id stands there by its name.
func (w *planWrite) body(files map[string]File) (all []byte) {
	for _, p := range w.Body {
		all = append(append(all, p.text...), files[strings.TrimPrefix(p.file, "args.")].Bytes...)
		if p.from != "" {
			all = append(all, gap(p.from)...)
		}
	}
	return all
}

// plan is an agent's call planned as the engine takes it.
func (e *Engine) plan(agent, tool string, args map[string]any) (*planned, error) {
	e.t.Helper()
	question, signs, files, err := e.calls(agent, tool, args, true)
	if err != nil {
		return nil, err
	}
	p, err := e.asksPlan(signs, question)
	if err != nil {
		return nil, err
	}
	if err = e.above(agent, tool, p.Class); err != nil {
		return nil, err
	}
	p.files, p.signs = files, signs
	if err = e.making(signs, files).takesPlan(p); err != nil {
		return nil, fmt.Errorf("the engine does not take the plan: %w", err)
	}
	if err = e.within(p); err != nil {
		return nil, fmt.Errorf("the engine refuses the call, and asks nobody: %w", err)
	}
	again, err := e.asksPlan(signs, question)
	if err != nil {
		return nil, fmt.Errorf("the program planned the call, and did not when the engine asked again: %w", err)
	}
	if err = e.spendsNow(again, signs); err != nil {
		return nil, err
	}
	if moved := p.moved(again); len(moved) > 0 {
		return nil, fmt.Errorf("the plan came out different when the engine asked again, and then it sends nothing: %s", strings.Join(moved, "; "))
	}
	return p, nil
}

// asksPlan asks the program for a plan once.
func (e *Engine) asksPlan(signs []string, question map[string]any) (*planned, error) {
	e.t.Helper()
	r := &run{Engine: e, do: "plan", about: signs, within: time.Minute, memory: &e.memory}
	p := &planned{}
	if err := r.ask(question, &p.text); err != nil {
		return nil, err
	}
	if err := jsonv2.Unmarshal(p.text, p, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("the engine does not take the answer: %w", plain(err))
	}
	if len(p.Writes) > 0 {
		if err := jsonv2.Unmarshal(p.Writes, &p.writes, jsonv2.RejectUnknownMembers(true)); err != nil {
			return nil, fmt.Errorf("the engine does not take the writes of the answer: %w", plain(err))
		}
	}
	if p.Refused != nil {
		return nil, e.refused(p.Refused)
	}
	return p, nil
}

// above is an error where a call comes to more than its tool asks for, with the tool that
// does ask for it, where the agent has one.
func (e *Engine) above(agent, tool string, class module.Class) error {
	asks, is := e.def.Tools[tool].Asks.For, slices.Index(classes, class)
	if is <= slices.Index(classes, asks) {
		return nil
	}
	var other string
	for _, name := range slices.Sorted(maps.Keys(e.def.Tools)) {
		t := e.def.Tools[name]
		if t.By != byProgram || t.Asks == nil || slices.Index(classes, t.Asks.For) < is || !e.has(e.Agents[agent], t) {
			continue
		}
		// Of several it is the one that asks for the least.
		if other == "" || slices.Index(classes, t.Asks.For) < slices.Index(classes, e.def.Tools[other].Asks.For) {
			other = name
		}
	}
	why := fmt.Sprintf("the engine does not make this call: it comes to %s, and the tool %q asks for %s at the most", class, tool, asks)
	if other == "" {
		return fmt.Errorf("%s. %s has no tool for it", why, agent)
	}
	return fmt.Errorf("%s. The tool for it is %q", why, other)
}

// takesPlan holds a plan to what the engine takes, and leaves of its words what an
// administrator reads. Whatever is wrong is said at once, each by its place in the answer.
func (r *run) takesPlan(p *planned) error {
	var all []error
	amiss := func(is bool, format string, args ...any) {
		if is {
			all = append(all, fmt.Errorf(format, args...))
		}
	}
	amiss(!slices.Contains(classes, p.Class), "class is %q, and one is operate, public, spend or admin", p.Class)
	all = append(all, inQuestion("to", p.To))
	amiss(p.Account != (module.PlanAccount{}) && !recorded.MatchString(p.Account.ID), "account.id is %q, which is %s", p.Account.ID, notRecorded)
	amiss(p.Target != "" && !recorded.MatchString(p.Target), "target is %q, which is %s", p.Target, notRecorded)
	p.Account.Name = r.shown(p.Account.Name, maxFact)
	all = append(all, r.takesMoney(p))

	amiss(len(p.Changes) == 0 && p.Class != module.ClassOperate, "there are no changes, which are what the administrator reads")
	amiss(len(p.Changes) > maxChanges, "there are %d changes, and the most is %d", len(p.Changes), maxChanges)
	for i := range p.Changes {
		all = append(all, r.takesChange(fmt.Sprintf("changes[%d]", i), &p.Changes[i]))
	}
	amiss(len(p.Notes) > maxNotes, "there are %d notes, and the most is %d", len(p.Notes), maxNotes)
	for i := range p.Notes {
		p.Notes[i] = r.shown(p.Notes[i], maxSaid)
	}
	amiss(len(p.Judged) > maxJudged, "judged is %d bytes long, and the most is %d", len(p.Judged), maxJudged)
	p.PlanAnswer.Judged = decoded(p.Judged)

	amiss(len(p.writes) == 0, "there are no writes, which are what the engine sends")
	amiss(len(p.writes) > maxWrites, "there are %d writes, and the most is %d", len(p.writes), maxWrites)
	written := 0
	for i := range p.writes {
		w := &p.writes[i]
		write, err := r.takesWrite(fmt.Sprintf("writes[%d]", i), w, len(p.writes) > 1)
		all, p.PlanAnswer.Writes = append(all, err), append(p.PlanAnswer.Writes, write)
		written += len(w.URL.with(gap)) + len(w.body(nil))
	}
	if p.Undo != nil {
		undo, err := r.takesWrite("undo", p.Undo, true)
		all, p.PlanAnswer.Undo = append(all, err), &undo
		written += len(p.Undo.URL.with(gap)) + len(p.Undo.body(nil))
	}
	all = append(all, p.takesChain())
	amiss(written > maxWritten, "the addresses and bodies of the writes are %d bytes long together, and the most is %d", written, maxWritten)
	return errors.Join(all...)
}

const notRecorded = `no id for the access log: at most 128 letters, digits and "_.:/-", and first a letter or a digit`

// takesChange does so with one change, which stands at this place.
func (r *run) takesChange(at string, c *module.PlanChange) error {
	var all []error
	if c.About = r.shown(c.About, maxFact); c.About == "" {
		all = append(all, fmt.Errorf("%s.about is empty, and says of what it is", at))
	}
	if c.To != "" {
		all = append(all, inQuestion(at+".to", c.To))
	}
	if len(c.Fields) > maxFields {
		all = append(all, fmt.Errorf("%s has %d fields, and the most is %d", at, len(c.Fields), maxFields))
	}
	for i := range c.Fields {
		f := &c.Fields[i]
		all = append(all, asChosen(fmt.Sprintf("%s.fields[%d].name", at, i), f.Name))
		f.Label, f.Before, f.After = r.shown(f.Label, maxTitle), r.shown(f.Before, maxBefore), r.shown(f.After, maxBefore)
	}
	if len(c.Text) > maxText {
		all = append(all, fmt.Errorf("%s.text is %d bytes long, and the most is %d", at, len(c.Text), maxText))
	}
	if n := utf8.RuneCountInString(c.Text); c.AtMost < 0 || c.AtMost > 0 && n > c.AtMost {
		all = append(all, fmt.Errorf("%s.text is %d characters long, and its at_most is %d", at, n, c.AtMost))
	}
	c.Answers.Excerpt, c.Answers.Author = r.shown(c.Answers.Excerpt, maxExcerpt), r.shown(c.Answers.Author, maxFact)
	return errors.Join(all...)
}

// takesWrite judges one request as it is judged before it is sent, and is that request for
// whoever reads the plan. several is whether it is one of them.
func (r *run) takesWrite(at string, w *planWrite, several bool) (module.PlanWrite, error) {
	var all []error
	if w.To != "" || several {
		all = append(all, inQuestion(at+".to", w.To))
	}
	for _, name := range slices.Sorted(maps.Keys(w.Answer)) {
		all = append(all, asChosen("a name in "+at+".answer", name))
		if _, err := parsePath(w.Answer[name]); err != nil {
			all = append(all, fmt.Errorf("%s.answer.%s: %w", at, name, err))
		}
	}
	write := module.PlanWrite{Name: w.Name, To: w.To, As: w.As, Where: w.Where, Answer: w.Answer}
	if err := w.URL.takes(); err != nil {
		return write, errors.Join(append(all, fmt.Errorf("%s: %w", at, err))...)
	}
	// Nobody knows its ids yet, and "0" is one that is a number too.
	agent, err := r.whose("")
	if err == nil {
		_, err = (&turn{run: r, agent: agent}).allows(w.request(func(string) string { return "0" }))
	}
	if _, is := errors.AsType[unfetched](err); err != nil && !is { // which waits until it is allowed
		return write, errors.Join(append(all, fmt.Errorf("%s: %w", at, err))...)
	}
	req, err := http.NewRequestWithContext(r.t.Context(), w.Method, w.URL.with(gap), bytes.NewReader(w.body(r.files)))
	if err != nil {
		return write, err // which can't be, of an address and a method that the engine sends
	}
	for name, value := range w.Headers {
		req.Header.Set(name, value)
	}
	write.Request = req
	return write, errors.Join(all...)
}

// asChosen is an error where a name is not written as those in a definition are.
func asChosen(at, name string) error {
	if len(name) <= maxChosen && chosen.MatchString(name) {
		return nil
	}
	return fmt.Errorf("%s is %q, and a name is small letters and digits with single underscores between them, a letter first, and at most %d characters", at, name, maxChosen)
}

// inQuestion is an error where words can't stand in the middle of the question "May Ada …
// at Acme?".
func inQuestion(at, to string) error {
	n := utf8.RuneCountInString(to)
	switch said := strings.TrimSpace(to); {
	case said == "":
		return fmt.Errorf("%s is empty, and says what is done", at)
	case n > maxDoes:
		return fmt.Errorf("%s is %d characters long, and the most is %d", at, n, maxDoes)
	case strings.ContainsFunc(to, func(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Zl, unicode.Zp) }):
		return fmt.Errorf("%s is one line, and %q has a line break or another control character", at, to)
	case strings.HasSuffix(said, "."), strings.HasSuffix(said, "?"):
		return fmt.Errorf("%s stands in the middle of a question, and %q ends in a full stop or a question mark", at, to)
	}
	return nil
}

// moved is where a plan that is made again is not what an administrator allowed. What a call
// adds to a day may be less by then.
func (p *planned) moved(again *planned) []string {
	all := differs("", p.allowed(), again.allowed())
	if was, is := p.PlanAnswer.Money, again.PlanAnswer.Money; was != nil && is != nil && is.Adds > was.Adds {
		all = append(all, fmt.Sprintf("money.adds was %d, and is %d: it may be less by then, and never more", was.Adds, is.Adds))
	}
	return all
}

// allowed is the part of a plan that has to be the same once an administrator allowed it: all
// of it but the notes, and of money the currency alone.
func (p *planned) allowed() any {
	all, _ := decoded(p.text).(map[string]any)
	delete(all, "notes")
	if m, is := all["money"].(map[string]any); is {
		all["money"] = map[string]any{"currency": m["currency"]}
	}
	return all
}

// differs is where two JSON values differ, each place with what stood there and what stands
// there now.
func differs(at string, was, is any) (all []string) {
	switch was := was.(type) {
	case map[string]any:
		if is, same := is.(map[string]any); same {
			for _, name := range slices.Sorted(maps.Keys(both(was, is))) {
				all = append(all, differs(strings.TrimPrefix(at+"."+name, "."), was[name], is[name])...)
			}
			return all
		}
	case []any:
		if is, same := is.([]any); same && len(was) == len(is) {
			for i := range was {
				all = append(all, differs(fmt.Sprintf("%s[%d]", at, i), was[i], is[i])...)
			}
			return all
		}
	}
	if reflect.DeepEqual(was, is) {
		return nil
	}
	before, after := apart(inWords(was), inWords(is))
	return []string{fmt.Sprintf("%s was %s, and is %s", at, before, after)}
}

func both(a, b map[string]any) map[string]any {
	all := maps.Clone(a)
	maps.Copy(all, b)
	return all
}

// inWords is a JSON value for a person who looks for what moved.
func inWords(v any) string {
	switch v := v.(type) {
	case nil:
		return "nothing"
	case string:
		return fmt.Sprintf("%q", v)
	}
	return asJSON(v)
}

func asJSON(v any) string {
	text, err := jsonv2.Marshal(v, jsonv2.Deterministic(true))
	if err != nil {
		panic(err) // it was read from JSON
	}
	return string(text)
}

// apart are two texts from just before where they part, so that what differs in two long
// ones is seen.
func apart(was, is string) (string, string) {
	a, b := []rune(was), []rune(is)
	from := 0
	for from < min(len(a), len(b)) && a[from] == b[from] {
		from++
	}
	from = max(0, from-20)
	short := func(all []rune) string {
		words := string(all[from:min(len(all), from+100)])
		if from > 0 {
			words = "…" + words
		}
		if len(all) > from+100 {
			words += "…"
		}
		return words
	}
	return short(a), short(b)
}
