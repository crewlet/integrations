package moduletest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// message is what a path reads: a vendor's answer, or a request of the program's.
type message struct {
	body          any // decoded JSON, or an [xmlBody]
	header, query func(name string) (string, bool)
}

// decoded is text as JSON, and nil where it is none.
func decoded(text []byte) any {
	d := json.NewDecoder(strings.NewReader(string(text)))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return nil
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil
	}
	return v
}

// path is where a value stands in a message: `data.items[].id`, `header.X-Id` or
// `query.page`.
type path struct {
	in    string // header, query, or empty for the body
	steps []step
	text  string // as it was written
}

func (p *path) UnmarshalYAML(n *yaml.Node) (err error) {
	if *p, err = parsePath(n.Value); err != nil {
		err = fmt.Errorf("line %d: %w", n.Line, err)
	}
	return err
}

// step goes to a key, to an item, or to every item.
type step struct {
	key  string
	item int // everyItem for all
}

const (
	aKey      = -1
	everyItem = -2
)

func parsePath(s string) (path, error) {
	wrong := func(why string) (path, error) { return path{}, fmt.Errorf("%q is no path: it %s", s, why) }
	for _, in := range []string{"header", "query"} {
		if name, is := strings.CutPrefix(s, in+"."); is {
			if name == "" || strings.ContainsAny(name, " []\"") {
				return wrong("names no " + in)
			}
			return path{in: in, steps: []step{{key: name, item: aKey}}, text: s}, nil
		}
	}
	rest := s
	if after, is := strings.CutPrefix(s, "body"); is && after != "" && (after[0] == '.' || after[0] == '[') {
		rest = strings.TrimPrefix(after, ".")
	}
	p := path{text: s}
	for begins := true; rest != ""; begins = false {
		next := step{item: aKey}
		switch {
		case strings.HasPrefix(rest, `["`):
			key, after, closed := strings.Cut(rest[2:], `"]`)
			if !closed || key == "" {
				return wrong(`opens [" and does not close it`)
			}
			next.key, rest = key, after
		case rest[0] == '[':
			inside, after, closed := strings.Cut(rest[1:], "]")
			n, err := strconv.ParseUint(inside, 10, 16)
			if !closed || err != nil && inside != "" {
				return wrong("has a bracket that holds no number")
			}
			if next.item = int(n); inside == "" {
				next.item = everyItem
			}
			rest = after
		default:
			if !begins {
				if rest[0] != '.' {
					return wrong("needs a dot between two keys")
				}
				rest = rest[1:]
			}
			end := strings.IndexAny(rest, ".[")
			if end < 0 {
				end = len(rest)
			}
			next.key, rest = rest[:end], rest[end:]
			if next.key == "" || strings.ContainsFunc(next.key, func(r rune) bool {
				return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' && r != '$'
			}) {
				return wrong(`has a key that needs ["…"] around it`)
			}
		}
		p.steps = append(p.steps, next)
	}
	if n := len(p.steps); n == 0 || n > 16 {
		return wrong("has no step, or more than 16")
	}
	return p, nil
}

// values are the texts at the path, in order. An object, a list and null are none.
func (p path) values(m message) []string {
	if p.in != "" {
		read := map[string]func(string) (string, bool){"header": m.header, "query": m.query}[p.in]
		if read != nil {
			if v, there := read(p.steps[0].key); there {
				return []string{v}
			}
		}
		return nil
	}
	var texts []string
	for _, v := range p.leadsTo(m.body) {
		if s, is := text(v); is {
			texts = append(texts, s)
		}
	}
	return texts
}

// there is whether the path leads to anything: a text, or an object or a list that is
// not empty.
func (p path) there(m message) bool {
	return len(p.values(m)) > 0 || p.in == "" && slices.ContainsFunc(p.leadsTo(m.body), func(v any) bool {
		object, _ := v.(map[string]any)
		list, _ := v.([]any)
		return len(object)+len(list) > 0
	})
}

// leadsTo is all that stands at the path in a body, in order.
func (p path) leadsTo(body any) []any {
	document, isXML := body.(xmlBody)
	if isXML {
		body = map[string]any(document)
	}
	at := []any{body}
	for _, s := range p.steps {
		var next []any
		for _, v := range at {
			if _, isList := v.([]any); isXML && !isList && s.item != aKey {
				v = []any{v} // XML has no lists: a single element is all there was to list
			}
			switch v := v.(type) {
			case map[string]any:
				if inner, there := v[s.key]; there && s.item == aKey {
					next = append(next, inner)
				}
			case []any:
				if s.item == everyItem {
					next = append(next, v...)
				} else if s.item >= 0 && s.item < len(v) {
					next = append(next, v[s.item])
				}
			}
		}
		at = next
	}
	return at
}

// condition is what has to hold of a message, every part of it.
type condition []func(message) bool

func (c *condition) UnmarshalYAML(n *yaml.Node) error {
	for i := 0; i+1 < len(n.Content); i += 2 {
		at, err := parsePath(n.Content[i].Value)
		if err != nil {
			return fmt.Errorf("line %d: %w", n.Content[i].Line, err)
		}
		part, err := asks(at, n.Content[i+1])
		if err != nil {
			return err
		}
		*c = append(*c, part)
	}
	return nil
}

// asks is what a condition asks of what a path leads to.
func asks(at path, n *yaml.Node) (func(message) bool, error) {
	if n.Kind != yaml.MappingNode {
		var is texts
		err := n.Decode(&is)
		return func(m message) bool { return is.any(at.values(m)) }, err
	}
	var other struct {
		Not, Has texts
		Present  *bool
	}
	if err := n.Decode(&other); err != nil {
		return nil, err
	}
	switch {
	case other.Present != nil:
		return func(m message) bool { return at.there(m) == *other.Present }, nil
	case other.Has != nil:
		return func(m message) bool {
			all := strings.ToLower(strings.Join(at.values(m), "\n"))
			return slices.ContainsFunc(other.Has, func(words string) bool { return strings.Contains(all, strings.ToLower(words)) })
		}, nil
	}
	return func(m message) bool { return !other.Not.any(at.values(m)) }, nil
}

func (c condition) holds(m message) bool {
	return !slices.ContainsFunc(c, func(part func(message) bool) bool { return !part(m) })
}
