package moduletest

import (
	"cmp"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	// spare is how long before its end the engine fetches another value, where a quarter of
	// its life is not shorter.
	spare = 2 * time.Minute

	// unsaid is how long one is used whose answer does not say its end.
	unsaid = time.Minute

	// fresh is how old one has to be that the vendor refuses, for something to be used up on
	// another. The request goes out once more with a younger one.
	fresh = 30 * time.Second

	// maxNo is the longest answer that a program reads as the vendor's no to a fetch.
	maxNo = 64 << 10
)

// issued is a value that a request fetches, as the definition writes that.
type issued struct {
	method               string
	at                   template
	as                   string // empty for the half that the value is in
	headers, query, form map[string]template
	json                 yaml.Node
	text                 template

	value   path            // of what it fetches
	parts   map[string]path // or of each part of that, which a place names after it
	expires path
	lasts   time.Duration

	// uses is the company's setting that the request uses up, and next where its answer has the
	// next one. Most use nothing up.
	uses string
	next path
}

func (r *issued) UnmarshalYAML(n *yaml.Node) error {
	var next map[string]path
	var writes bool // which one that fetches a value may do in any question
	into := map[string]any{
		"as": &r.as, "headers": &r.headers, "query": &r.query, "form": &r.form, "json": &r.json, "text": &r.text, "writes": &writes,
		"value": &r.value, "parts": &r.parts, "expires": &r.expires, "lasts": &r.lasts, "next": &next,
	}
	spends := false
	for i := 0; i+1 < len(n.Content); i += 2 {
		name, value := n.Content[i].Value, n.Content[i+1]
		spends = spends || name == "next"
		to, is := into[name]
		if !is {
			r.method, to = strings.ToUpper(name), &r.at
			if !slices.Contains(methods, r.method) {
				return fmt.Errorf("line %d: %q is nothing of a request that fetches a value", n.Content[i].Line, name)
			}
		}
		if err := value.Decode(to); err != nil {
			return err
		}
	}
	switch {
	case r.method == "":
		return fmt.Errorf("line %d: a request that fetches a value needs an address under its method", n.Line)
	case spends && len(next) != 1:
		return fmt.Errorf("line %d: next names one setting, which the request uses up", n.Line)
	}
	for uses, at := range next {
		r.uses, r.next = uses, at
	}
	return nil
}

// held is what the engine holds of a value that it fetches: one of the company's, or an
// agent's own. Beside one that uses something up is what the next is asked for with, and the
// engine keeps the two as one.
type held struct {
	by     *issued
	asking chan struct{} // holds one thing while somebody fetches it

	is         map[string]string // each part of the value, and all of it under ""
	nth        int               // which one it is
	from, ends time.Time
	refused    bool // whether the vendor did not take it

	asked map[string]string // what stood in each place when it was asked for, as a person gave it
	next  string            // what the next is asked for with
	spent map[string]bool   // what was used up
}

// takes keeps what the answer to a fetch brings. Where that used something up, an answer
// without the next one to ask with is no yes, since nobody could ask for the value after this.
func (w *held) takes(by *fetch, answer message) error {
	is, all := map[string]string{}, map[string]path{"": w.by.value}
	if len(w.by.parts) > 0 {
		all = w.by.parts
	}
	for _, part := range slices.Sorted(maps.Keys(all)) {
		got := all[part].values(answer)
		if len(got) == 0 || got[0] == "" {
			return fmt.Errorf("the answer has nothing at %s", all[part].text)
		}
		is[part] = got[0]
	}
	if w.by.uses != "" {
		next := w.by.next.values(answer)
		if len(next) == 0 || next[0] == "" {
			return fmt.Errorf("the answer has nothing at %s, where the next {company.%s} should be", w.by.next.text, w.by.uses)
		}
		if w.next = next[0]; w.next != by.with { // else it is good for the next as well
			w.spent[by.with] = true
		}
	}
	now, lasts := time.Now(), w.by.lasts
	if said := w.by.expires.values(answer); len(said) > 0 {
		if at, isTime := ends(said[0], now); isTime {
			lasts = at.Sub(now)
		}
	}
	if lasts <= 0 {
		lasts = unsaid
	}
	w.is, w.from, w.ends, w.refused, w.asked = is, now, now.Add(lasts), false, by.asked
	w.nth++
	return nil
}

// ends is when something ends, as a vendor says it: a date and time, a number since 1970 in
// seconds or any thousandth of them, or how many seconds from now.
func ends(said string, now time.Time) (time.Time, bool) {
	const billion = 1e9 // seconds: a day of 2001, or thirty years from now, which nothing lasts
	if n, err := strconv.ParseFloat(said, 64); err == nil && n > 0 {
		if n < billion {
			return now.Add(time.Duration(n * float64(time.Second))), true
		}
		for n >= 100*billion {
			n /= 1000
		}
		return time.UnixMilli(int64(n * 1000)).UTC(), true
	}
	for _, layout := range []string{
		time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05 UTC", time.DateTime, http.TimeFormat, time.DateOnly,
	} {
		if at, err := time.Parse(layout, said); err == nil {
			return at.UTC(), true
		}
	}
	return time.Time{}, false
}

// fetch is what the request for such a value is filled with.
type fetch struct {
	uses, with string            // the place of what it uses up, and what stands there
	asked      map[string]string // what a person gave, for that place and every other
}

// unfetched is the place of a value that the engine fetches before the request goes out.
type unfetched string

func (u unfetched) Error() string { return "{" + string(u) + "} is to be fetched" }

// unissued is a fetch that brought nothing by what the vendor said to it. The request that
// needs the value is not sent.
type unissued struct {
	words string

	// reads is what the program reads in place of an answer, and nil where the vendor said
	// no clear no: one that failed, or that does not take the request.
	reads *result

	// early is that the no may be none in a moment, for an agent that is not set up there yet.
	early bool
}

func (u *unissued) Error() string { return u.words }

// nothing is why a fetch brought nothing, and what it was asked for with. It answers the rest
// of the question too: ten requests with a dead key are one fetch.
type nothing struct {
	why   error
	asked map[string]string
}

// gave is whether a test gave a value itself, or a part of it.
func gave(given module.Values, name string) bool {
	for is := range given {
		if whole, _, _ := strings.Cut(is, "."); whole == name {
			return true
		}
	}
	return false
}

// holder is the turn at the connection that has the value at a place, and the place as that
// one's definition has it: this turn, or for one of the base's a turn there, which signs with
// nothing of an agent's.
func (t *turn) holder(place string) (*turn, string) {
	name, isBase := strings.CutPrefix(place, "base.")
	if !isBase || t.base == nil {
		return t, place
	}
	return &turn{run: &run{Engine: t.base, do: t.do, within: t.within, memory: t.memory, nothing: t.nothing}}, "company." + name
}

// holds is what the engine holds for a place whose value a request fetches, nil for any other
// place. An agent's is held for it alone. t.mu is held.
func (t *turn) holds(place string) *held {
	of, name := t.def.half(place)
	if of == nil || of.Keeps[name].Issued == nil {
		return nil
	}
	if of == &t.def.Agent {
		place = t.agent + " " + place
	}
	w := t.held[place]
	if w == nil {
		w = &held{by: of.Keeps[name].Issued, asking: make(chan struct{}, 1), spent: map[string]bool{}}
		t.held[place] = w
	}
	return w
}

// fetched is what stands in a place whose value a request fetches, and false for any other
// place. What a test gave is used as it is.
func (t *turn) fetched(place string) (v any, is bool, err error) {
	half, name, _ := strings.Cut(place, ".")
	name, part, _ := strings.Cut(name, ".")
	whole := half + "." + name
	at, there := t.holder(whole)
	w := at.holds(there)
	if w == nil {
		return nil, false, nil
	}
	if of, _ := at.def.half(there); gave(at.given(of), name) {
		return nil, false, nil
	}
	if !t.brings[whole] && !at.serves(w) {
		return nil, true, unfetched(whole)
	}
	if t.signed == nil {
		t.signed = map[string]int{}
	}
	t.signed[whole] = w.nth
	if t.fetch != nil {
		// What is fetched with this one is told apart by what this one was asked for with.
		for asked, was := range w.asked {
			if at != t {
				asked = "base." + strings.TrimPrefix(asked, "company.")
			}
			t.fetch.asked[asked] = was
		}
	}
	if v, has := w.is[part]; has {
		return v, true, nil
	}
	return nil, true, nil
}

// serves is whether a request goes out with w's value: until shortly before its end, and as
// long as a person has changed nothing of what it was asked with.
func (t *turn) serves(w *held) bool {
	return w.is != nil && !w.refused && time.Until(w.ends) > min(spare, w.ends.Sub(w.from)/4) && t.still(w.asked)
}

// still is whether there stands in each place what stood there when something was asked for.
func (t *turn) still(asked map[string]string) bool {
	for place, was := range asked {
		if is, err := t.stands(place); err != nil || fmt.Sprint(is) != was {
			return false
		}
	}
	return true
}

// ready is the request that makes makes, once each value that is to sign it is there.
func (t *turn) ready(ctx context.Context, makes func() (*outgoing, error)) (*outgoing, error) {
	for {
		o, err := makes()
		name, is := errors.AsType[unfetched](err)
		if !is {
			return o, err
		}
		if err = t.fetches(ctx, string(name)); err != nil {
			return nil, err
		}
	}
}

// fetches has the vendor asked for the value at that place, unless somebody else's request
// brought it meanwhile.
func (t *turn) fetches(ctx context.Context, place string) error {
	if slices.Contains(t.asking, place) {
		return fmt.Errorf("{%s} is fetched with itself", place)
	}
	t.mu.Lock()
	if t.nothing == nil {
		t.nothing = map[*held]nothing{}
	}
	at, there := t.holder(place)
	w := at.holds(there)
	t.mu.Unlock()
	select { // and no mutex, at which the clock of a test's bubble would stand still
	case w.asking <- struct{}{}:
		defer func() { <-w.asking }()
	case <-ctx.Done():
		return ctx.Err()
	}
	by := &turn{run: at.run, asking: append(slices.Clone(at.asking), there)}
	half, _, _ := strings.Cut(there, ".")
	if half == "agent" {
		by.agent = at.agent
	}
	if err := by.gets(ctx, w, half); err != nil {
		return fmt.Errorf("{%s} is not fetched: %w", place, err)
	}
	if t.brings == nil {
		t.brings = map[string]bool{}
	}
	t.brings[place] = true
	return nil
}

// gets has w hold its next value, where half is the one of the definition that it is in.
func (t *turn) gets(ctx context.Context, w *held, half string) error {
	for more := false; ; more = true {
		o, err := t.ready(ctx, func() (*outgoing, error) { return t.asksFor(w, half) })
		if o == nil || err != nil {
			return t.judges(err)
		}
		status, headers, body, err := t.goes(ctx, o)
		if err != nil {
			return err
		}
		answer := read(headers, body)
		means := t.def.Answers.outcome(status, answer)
		if means == module.OutcomeRefused && !more && t.again() {
			continue
		}
		if means != module.OutcomeYes {
			err = t.judges(t.no(o, status, means, headers, body))
		}
		return t.settles(w, means, answer, err)
	}
}

// settles has w hold what an answer brings, or the rest of the question hear why it brought
// nothing. A vendor that failed or is busy may be there for the next request.
func (t *turn) settles(w *held, means module.Outcome, answer message, no error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if means == module.OutcomeYes {
		no = w.takes(t.fetch, answer)
	}
	if no != nil && means != module.OutcomeDown && means != module.OutcomeBusy {
		t.nothing[w] = nothing{why: no, asked: t.fetch.asked}
	}
	return no
}

// asksFor is the request that brings w's next value, and nil where that is there by now.
func (t *turn) asksFor(w *held, half string) (*outgoing, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.fetch = nil; t.serves(w) {
		return nil, nil
	}
	if last, is := t.nothing[w]; is && t.still(last.asked) {
		return nil, last.why
	}
	t.fetch = &fetch{asked: map[string]string{}}
	if w.by.uses != "" {
		if err := t.spends(w); err != nil {
			return nil, err
		}
	}
	o, err := t.written(w.by, cmp.Or(w.by.as, half))
	if lacks, is := errors.AsType[missing](err); is {
		return nil, refuse("%v yet, and nothing is fetched without it", lacks)
	}
	if err == nil {
		o.signed(t.fetch.with)
	}
	return o, err
}

// spends has the fetch use up what the last one brought for it, or what a person pasted since.
func (t *turn) spends(w *held) error {
	uses := "company." + w.by.uses
	pasted, err := t.stands(uses)
	if err != nil {
		return err
	}
	with, _ := pasted.(string)
	if w.next != "" && w.asked[uses] == with {
		with = w.next
	}
	switch {
	case with == "":
		return refuse("{%s} has no value yet, and nothing is fetched without it", uses)
	case w.spent[with]:
		const again = "what stands in {%s} was used up already, and works once"
		t.t.Errorf(again, uses)
		return refuse(again, uses)
	}
	t.fetch.uses, t.fetch.with, t.fetch.asked[uses] = uses, with, fmt.Sprint(pasted)
	return nil
}

// no is what the vendor's answer to o comes to, which was no yes. A PAGE IS NO VENDOR'S WORD
// whatever its status, since a proxy on the way answers with one, and an app's API does not.
func (t *turn) no(o *outgoing, status int, means module.Outcome, headers http.Header, body []byte) error {
	shows, kind := t.shows(o), headers.Get("Content-Type")
	no := &unissued{words: shows(t.def.Answers.no(status, means, read(headers, body)))}
	switch means {
	case module.OutcomeRefused, module.OutcomeForbidden, module.OutcomeGone:
		if isPage(kind, string(body)) {
			break
		}
		no.reads = &result{Status: http.StatusUnauthorized, Outcome: module.OutcomeRefused, Headers: map[string]string{}}
		if kind != "" {
			no.reads.Headers["content-type"] = kind
		}
		if len(body) <= maxNo {
			no.reads.body = []byte(shows(string(body)))
		}
	}
	return no
}

// isPage is whether an answer is one for a browser.
func isPage(kind, body string) bool {
	body = strings.ToLower(strings.TrimSpace(body))
	return strings.Contains(strings.ToLower(kind), "html") || strings.HasPrefix(body, "<!doctype html") || strings.HasPrefix(body, "<html")
}

// judges is err with a clear no to an agent's own told apart from one that says nothing yet:
// the vendor is still at work on a change, or nobody has said which account is the agent's.
func (t *turn) judges(err error) error {
	no, is := errors.AsType[*unissued](err)
	if !is || no.reads == nil || no.early || t.agent == "" {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if a := t.Agents[t.agent]; a != nil && !time.Now().Before(a.settled) && (a.Account != nil || !t.def.saysWho()) {
		return err
	}
	return &unissued{words: err.Error() + " (the agent may not be set up there yet)", reads: no.reads, early: true}
}

// again is whether a request that the vendor refused goes out once more: where a value signed
// it that the engine fetches.
func (t *turn) again() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for place, nth := range t.signed {
		// Another may be there by now. And one that uses something up has only come: it was
		// refused for a reason that the next would not change.
		at, there := t.holder(place)
		if w := at.holds(there); w.nth == nth && (w.by.uses == "" || time.Since(w.from) >= fresh) {
			w.refused = true
			delete(t.brings, place)
		}
	}
	return len(t.signed) > 0
}

// tries has each value fetched that uses something up, as the engine does once a person has
// saved what works once: no test of the form can.
func (r *run) tries() error {
	if errors.Join(r.def.Company.wrong(r.Given), r.def.Company.unanswered(r.Given)) != nil {
		return nil // which [run.ask] says
	}
	r.def.Company.makes(r.Given)
	ctx, cancel := context.WithTimeout(r.t.Context(), r.within)
	defer cancel()
	for _, name := range r.def.spends() {
		if gave(r.Given, name) {
			continue
		}
		if err := (&turn{run: r}).fetches(ctx, "company."+name); err != nil {
			return err
		}
	}
	return nil
}

// written is a request as the definition writes it, with what stands in its places, signed.
func (t *turn) written(w *issued, as string) (*outgoing, error) {
	u, err := w.at.address(t.place)
	if err != nil {
		return nil, err
	}
	o := &outgoing{method: w.method, url: u, header: http.Header{"Accept": {"application/json"}}, writes: true}
	for name, value := range w.headers {
		s, there, err := value.text(t.place)
		if err != nil {
			return nil, err
		}
		if there {
			o.header.Set(name, s)
		}
	}
	query, form := url.Values{}, url.Values{}
	for _, part := range []struct {
		fields map[string]template
		into   url.Values
	}{{w.query, query}, {w.form, form}} {
		for name, value := range part.fields {
			all, err := value.all(t.place)
			if err != nil {
				return nil, err
			}
			if len(all) > 0 {
				part.into[name] = all
			}
		}
	}
	if more := query.Encode(); more != "" {
		u.RawQuery = strings.TrimPrefix(u.RawQuery+"&"+more, "&")
	}
	a := cmp.Or(t.def.Auth[as], &auth{})
	kind := ""
	switch {
	case !w.json.IsZero():
		body, _, err := filled(&w.json, t.place)
		if err != nil {
			return nil, err
		}
		if o.body, err = jsonv2.Marshal(body, jsonv2.Deterministic(true)); err != nil {
			return nil, err
		}
		kind = "application/json"
	case len(a.JSON) > 0:
		kind = "application/json"
	case len(form) > 0, len(a.Form) > 0:
		o.body, kind = []byte(form.Encode()), "application/x-www-form-urlencoded"
	case w.text != nil:
		s, _, err := w.text.text(t.place)
		if err != nil {
			return nil, err
		}
		o.body, kind = []byte(s), "text/plain; charset=utf-8"
	}
	if kind != "" && o.header.Get("Content-Type") == "" {
		o.header.Set("Content-Type", kind)
	}
	if err := t.signs(o, a, as); err != nil {
		return nil, err
	}
	o.header.Set("User-Agent", userAgent)
	return o, nil
}

// filled is a body as the file writes it, with what stands in its places, and false where that
// is nothing: a key is left out whose place has nothing in it. A place alone keeps the type of
// what stands there.
func filled(n *yaml.Node, from values) (any, bool, error) {
	switch n.Kind {
	case yaml.MappingNode:
		object := map[string]any{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			value, there, err := filled(n.Content[i+1], from)
			if err != nil {
				return nil, false, err
			}
			if there {
				object[n.Content[i].Value] = value
			}
		}
		return object, true, nil
	case yaml.SequenceNode:
		list := []any{}
		for _, item := range n.Content {
			value, there, err := filled(item, from)
			if err != nil {
				return nil, false, err
			}
			if there {
				list = append(list, value)
			}
		}
		return list, true, nil
	}
	if n.Tag != "!!str" {
		var v any
		err := n.Decode(&v)
		return v, true, err
	}
	var t template
	if err := n.Decode(&t); err != nil {
		return nil, false, err
	}
	if place := t.alone(); place != "" {
		v, err := from(place)
		return v, v != nil, err
	}
	s, _, err := t.text(from)
	return s, true, err
}
