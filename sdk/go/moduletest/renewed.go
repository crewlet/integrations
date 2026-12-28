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
	"reflect"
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

	// fresh is how old one has to be that the vendor refuses, for another to be fetched. The
	// request goes out once more with a younger one.
	fresh = 30 * time.Second
)

// renewal is a request that the definition writes and that uses up what it asks with: a
// secret of the company's, for which its answer brings the next.
type renewal struct {
	method               string
	at                   template
	as                   string
	headers, query, form map[string]template
	json                 yaml.Node
	text                 template

	value   path            // of what it fetches
	parts   map[string]path // or of each part of that
	expires path
	lasts   time.Duration
	uses    string // the setting that it uses up
	next    path   // where the answer has the next one
}

func (r *renewal) UnmarshalYAML(n *yaml.Node) error {
	r.as = "company"
	var next map[string]path
	var writes bool // which one that uses something up does
	into := map[string]any{
		"as": &r.as, "headers": &r.headers, "query": &r.query, "form": &r.form, "json": &r.json, "text": &r.text, "writes": &writes,
		"value": &r.value, "parts": &r.parts, "expires": &r.expires, "lasts": &r.lasts, "next": &next,
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		name, value := n.Content[i].Value, n.Content[i+1]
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
	if len(next) != 1 {
		return fmt.Errorf("line %d: next names one setting, which the request uses up", n.Line)
	}
	for uses, at := range next {
		r.uses, r.next = uses, at
	}
	return nil
}

// renewed is a value of the company's that the engine renews, and what the next is asked for
// with. The engine keeps the two as one.
type renewed struct {
	by     *renewal
	asking chan struct{} // holds one thing while somebody fetches it

	is         map[string]string // each part of the value, and all of it under ""
	from, ends time.Time
	refused    bool // whether the vendor did not take it

	asked map[string]any  // what stood in each place when it was asked for, as a person gave it
	next  string          // what the next is asked for with
	spent map[string]bool // what was used up
}

// takes keeps what the answer to a fetch brings. Without the next one to ask with it is no
// yes, since nobody could ask for the value after this one.
func (w *renewed) takes(by *fetch, answer message) error {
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
	next := w.by.next.values(answer)
	if len(next) == 0 || next[0] == "" {
		return fmt.Errorf("the answer has nothing at %s, where the next {company.%s} should be", w.by.next.text, w.by.uses)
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
	w.is, w.from, w.ends, w.refused = is, now, now.Add(lasts), false
	w.asked, w.next = by.asked, next[0]
	if w.next != by.with { // else it is good for the next as well
		w.spent[by.with] = true
	}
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
	uses, with string         // the place of what it uses up, and what stands there
	asked      map[string]any // what a person gave, for that place and every other
}

// unfetched is the place of a value that the engine fetches before the request goes out.
type unfetched string

func (u unfetched) Error() string { return "{" + string(u) + "} is to be fetched" }

// unissued is the vendor's clear no to what a value is fetched with. The request that needs
// the value is not sent, and the program reads this in place of its answer.
type unissued struct {
	words string
	reads result
}

func (u *unissued) Error() string { return u.words }

// gave is whether a test gave a value of the company's itself, or a part of it.
func (e *Engine) gave(name string) bool {
	for given := range e.Given {
		if whole, _, _ := strings.Cut(given, "."); whole == name {
			return true
		}
	}
	return false
}

// holder is the turn at the connection that has the value at a place: this one, or for one
// of the base's a turn there, which signs with nothing of an agent's.
func (t *turn) holder(place string) *turn {
	if !strings.HasPrefix(place, "base.") {
		return t
	}
	return &turn{run: &run{Engine: t.base, do: t.do, within: t.within, memory: t.memory}}
}

// renewed is what stands in a place of the company's whose value the engine renews, and
// false for any other place. What a test gave is used as it is.
func (t *turn) renewed(place string) (v any, is bool, err error) {
	half, name, _ := strings.Cut(place, ".")
	name, part, _ := strings.Cut(name, ".")
	at := t.holder(place)
	w := at.renews[name]
	if w == nil || at.gave(name) {
		return nil, false, nil
	}
	whole := half + "." + name
	if !t.fetched[whole] && !at.serves(w) {
		return nil, true, unfetched(whole)
	}
	if t.signed == nil {
		t.signed = map[string]time.Time{}
	}
	t.signed[whole] = w.from
	if v, there := w.is[part]; there {
		return v, true, nil
	}
	return nil, true, nil
}

// serves is whether a request goes out with w's value: until shortly before its end, and as
// long as a person has changed nothing of what it was asked with.
func (t *turn) serves(w *renewed) bool {
	for place, was := range w.asked {
		if is, _ := t.place(place); !reflect.DeepEqual(is, was) {
			return false
		}
	}
	return w.is != nil && !w.refused && time.Until(w.ends) > min(spare, w.ends.Sub(w.from)/4)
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
	_, name, _ := strings.Cut(place, ".")
	at := t.holder(place)
	w := at.renews[name]
	select { // and no mutex, at which the clock of a test's bubble would stand still
	case w.asking <- struct{}{}:
		defer func() { <-w.asking }()
	case <-ctx.Done():
		return ctx.Err()
	}
	by := &turn{run: at.run, asking: append(slices.Clone(at.asking), "company."+name)}
	o, err := by.ready(ctx, func() (*outgoing, error) { return by.asksFor(w) })
	if err == nil && o == nil {
		return nil
	}
	if err == nil {
		err = by.brings(ctx, o, w)
	}
	if err != nil {
		return fmt.Errorf("{%s} is not fetched: %w", place, err)
	}
	if t.fetched == nil {
		t.fetched = map[string]bool{}
	}
	t.fetched[place] = true
	return nil
}

// asksFor is the request that brings w's next value, and nil where that is there by now.
func (t *turn) asksFor(w *renewed) (*outgoing, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.fetch = nil; t.serves(w) {
		return nil, nil
	}
	uses := "company." + w.by.uses
	pasted, err := t.place(uses)
	if err != nil {
		return nil, err
	}
	with, _ := pasted.(string)
	if w.next != "" && w.asked[uses] == pasted {
		with = w.next
	}
	switch {
	case with == "":
		return nil, refuse("{%s} has no value yet, and nothing is fetched without it", uses)
	case w.spent[with]:
		const again = "what stands in {%s} was used up already, and works once"
		t.t.Errorf(again, uses)
		return nil, refuse(again, uses)
	}
	t.fetch = &fetch{uses: uses, with: with, asked: map[string]any{uses: pasted}}
	o, err := t.written(w.by)
	if err == nil {
		o.signed(with)
	}
	return o, err
}

// brings has w take what the vendor answers to o.
func (t *turn) brings(ctx context.Context, o *outgoing, w *renewed) error {
	status, headers, body, err := t.goes(ctx, o)
	if err != nil {
		return err
	}
	answer := read(headers, body)
	means := t.def.Answers.outcome(status, answer)
	if means == module.OutcomeYes {
		t.mu.Lock()
		defer t.mu.Unlock()
		return w.takes(t.fetch, answer)
	}
	shows := t.shows(o)
	no := shows(t.def.Answers.no(status, means, answer))
	switch means {
	case module.OutcomeRefused, module.OutcomeForbidden, module.OutcomeGone:
		reads := result{Status: http.StatusUnauthorized, Outcome: module.OutcomeRefused, Headers: map[string]string{}, body: []byte(shows(string(body)))}
		if kind := headers.Get("Content-Type"); kind != "" {
			reads.Headers["content-type"] = kind
		}
		return &unissued{words: no, reads: reads}
	}
	return errors.New(no)
}

// again is whether a request that the vendor refused goes out once more: where a value signed
// it that the engine renews.
func (t *turn) again() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for place, from := range t.signed {
		// Another may be there by now, and one that has only come was refused for a reason
		// that the next would not change.
		_, name, _ := strings.Cut(place, ".")
		if w := t.holder(place).renews[name]; w.from.Equal(from) && time.Since(from) >= fresh {
			w.refused = true
			delete(t.fetched, place)
		}
	}
	return len(t.signed) > 0
}

// tries has each value fetched that the engine renews, as it does once a person has saved what
// works once: no test of the form can.
func (r *run) tries() error {
	if errors.Join(r.def.Company.wrong(r.Given), r.def.Company.unanswered(r.Given)) != nil {
		return nil // which [run.ask] says
	}
	r.def.Company.makes(r.Given)
	ctx, cancel := context.WithTimeout(r.t.Context(), r.within)
	defer cancel()
	for _, name := range slices.Sorted(maps.Keys(r.renews)) {
		if r.gave(name) {
			continue
		}
		if err := (&turn{run: r}).fetches(ctx, "company."+name); err != nil {
			return err
		}
	}
	return nil
}

// written is a request as the definition writes it, with what stands in its places, signed.
func (t *turn) written(w *renewal) (*outgoing, error) {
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
	a := cmp.Or(t.def.Auth[w.as], &auth{})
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
	if err := t.signs(o, a, w.as); err != nil {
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
