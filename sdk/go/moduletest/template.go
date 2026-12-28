package moduletest

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/crewlet/integrations/sdk/go/module"
)

// template is a text with places in braces: `Bearer {agent.token}`.
type template []part

// part is words as they are, or a place.
type part struct{ words, place string }

func (t *template) UnmarshalYAML(n *yaml.Node) error {
	words := ""
	ends := func(next part) {
		if words != "" {
			*t = append(*t, part{words: words})
		}
		if words = ""; next.place != "" {
			*t = append(*t, next)
		}
	}
	for s := n.Value; s != ""; {
		switch {
		case strings.HasPrefix(s, "{{"), strings.HasPrefix(s, "}}"):
			words, s = words+s[:1], s[2:]
		case s[0] == '{':
			place, rest, closed := strings.Cut(s[1:], "}")
			if !closed || place == "" || strings.ContainsAny(place, "{ \t\n\"") {
				return fmt.Errorf("line %d: %q has a brace that holds no place", n.Line, n.Value)
			}
			ends(part{place: place})
			s = rest
		case s[0] == '}':
			return fmt.Errorf("line %d: %q closes a brace it did not open", n.Line, n.Value)
		default:
			words, s = words+s[:1], s[1:]
		}
	}
	ends(part{})
	return nil
}

// values gives what stands in a place, nil for nothing.
type values func(place string) (any, error)

// missing is a place that has to hold something and holds nothing.
type missing string

func (m missing) Error() string { return "{" + string(m) + "} has no value" }

// alone is the one place that the template is, and empty for any other.
func (t template) alone() string {
	if len(t) == 1 {
		return t[0].place
	}
	return ""
}

// fill is the template with its places filled. as is what a value reads after what
// stands before it.
func (t template) fill(from values, as func(before, value string) (string, error)) (string, error) {
	filled := ""
	for _, p := range t {
		if p.place == "" {
			filled += p.words
			continue
		}
		v, err := from(p.place)
		if err != nil {
			return "", err
		}
		s, plain := text(v)
		switch {
		case v == nil:
			return "", missing(p.place)
		case !plain:
			return "", fmt.Errorf("{%s} is a list, where one value goes", p.place)
		}
		if s, err = as(filled, s); err != nil {
			return "", fmt.Errorf("{%s} %w", p.place, err)
		}
		filled += s
	}
	return filled, nil
}

// text is the template filled, and false where it is a place alone with nothing in it.
func (t template) text(from values) (string, bool, error) {
	s, err := t.fill(from, func(_, v string) (string, error) { return v, nil })
	if m, is := errors.AsType[missing](err); is && t.alone() == string(m) {
		return "", false, nil
	}
	return s, err == nil, err
}

// all is the template filled, with each text of a list where it is the place of one, and none
// where it is a place alone with nothing in it.
func (t template) all(from values) ([]string, error) {
	if place := t.alone(); place != "" {
		v, err := from(place)
		if list := (module.Values{"": v}).List(""); err != nil || list != nil {
			return list, err
		}
	}
	s, there, err := t.text(from)
	if !there {
		return nil, err
	}
	return []string{s}, nil
}

// filled is the text of a template that nothing is signed without, so it can't be empty.
func (t template) filled(from values) (string, error) {
	switch s, _, err := t.text(from); {
	case err != nil:
		return "", err
	case s == "":
		return "", missing(t.alone())
	default:
		return s, nil
	}
}

// address is the template as one. A value in it is a part of a host's name or one part
// of the path, so it leads nowhere else than the template says.
func (t template) address(from values) (*url.URL, error) {
	s, err := t.fill(from, func(before, v string) (string, error) {
		host, inPath := strings.CutPrefix(before, "https://")
		switch {
		case before == "": // a person gave the whole of it
			return strings.TrimRight(v, "/"), nil
		case inPath && strings.Contains(host, "/"):
			return url.PathEscape(v), nil
		}
		if v = strings.ToLower(v); v == "" || strings.ContainsFunc(v, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '.'
		}) {
			return "", errors.New("is no part of a host's name")
		}
		return v, nil
	})
	if err != nil {
		return nil, err
	}
	return url.Parse(s)
}

// host is the template of an address up to where its path begins.
func (t template) host() (host template) {
	for i, p := range t {
		words, scheme := p.words, ""
		if after, is := strings.CutPrefix(words, "https://"); is && i == 0 {
			words, scheme = after, "https://"
		}
		if end := strings.IndexAny(words, "/?#"); end >= 0 {
			return append(host, part{words: scheme + words[:end]})
		}
		host = append(host, p)
	}
	return host
}

// origin is what of an address says where it goes.
func origin(u *url.URL) string {
	return u.Scheme + "://" + strings.TrimSuffix(strings.ToLower(u.Host), usualPort(u))
}

// usualPort is the port that u has anyway, as a host would name it.
func usualPort(u *url.URL) string {
	return map[string]string{"https": ":443", "http": ":80"}[u.Scheme]
}

// text is one plain value as a text.
func text(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case bool:
		return strconv.FormatBool(v), true
	case fmt.Stringer: // a number, as encoding/json has it
		return v.String(), true
	}
	return "", false
}

// texts are one text, or a list of them.
type texts []string

func (t *texts) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.SequenceNode {
		*t = texts{n.Value}
		return nil
	}
	return n.Decode((*[]string)(t))
}

// any is whether one of got is one of them.
func (t texts) any(got []string) bool {
	return slices.ContainsFunc(got, func(v string) bool { return slices.Contains(t, v) })
}
