package moduletest

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// host is one of the definition's hosts. A program may choose a part of its name between
// two dots where the file says under `where` what may stand there.
type host struct {
	template
	where map[string]hostPart
}

// hostPart is what may stand at such a part: one of some words, or what a pattern takes. An
// auth has such words too ([auth.takes]).
type hostPart struct {
	words   []string
	pattern *regexp.Regexp
}

func (l *hostPart) UnmarshalYAML(n *yaml.Node) (err error) {
	if n.Kind == yaml.SequenceNode {
		return n.Decode(&l.words)
	}
	if l.pattern, err = regexp.Compile(`\A(?:` + n.Value + `)\z`); err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	return nil
}

// allows is whether v may stand there.
func (l *hostPart) allows(v string) bool {
	return slices.Contains(l.words, v) || l.pattern != nil && l.pattern.MatchString(v)
}

func (h *host) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return h.template.UnmarshalYAML(n)
	}
	var parts struct {
		Host  template
		Where map[string]hostPart
	}
	if err := n.Decode(&parts); err != nil {
		return err
	}
	h.template, h.where = parts.Host, parts.Where
	return nil
}

// part is a part of a host's name.
var plainPart = regexp.MustCompile("^[a-z0-9]([a-z0-9-]*[a-z0-9])?$")

// at is whether u is there, with what stands at each part that a program chose.
func (h *host) at(u *url.URL, from values) (chosen map[string]string, is bool) {
	t := h.template
	if t.alone() == "" {
		t = append(template{{words: "https://"}}, t...)
	}
	// Each part that is chosen stands for itself until what is there is looked at.
	const mark = "0-chosen-"
	at, err := t.address(func(place string) (any, error) {
		if _, own := h.where[place]; own {
			return mark + strings.ReplaceAll(place, "_", "-"), nil
		}
		return from(place)
	})
	if err != nil {
		return nil, false // nothing goes to one whose place is not filled yet
	}
	if len(h.where) == 0 {
		return nil, origin(at) == origin(u)
	}
	want, got := strings.Split(origin(at), "."), strings.Split(origin(u), ".")
	if len(want) != len(got) {
		return nil, false
	}
	chosen = map[string]string{}
	for i := range want {
		scheme, own := "", ""
		if i == 0 {
			scheme = "https://"
		}
		for name := range h.where {
			if want[i] == scheme+mark+strings.ReplaceAll(name, "_", "-") {
				own = name
			}
		}
		if own == "" {
			if want[i] != got[i] {
				return nil, false
			}
			continue
		}
		v := strings.TrimPrefix(got[i], scheme) // which another scheme keeps, and is no name with
		l := h.where[own]
		if !plainPart.MatchString(v) || !l.allows(v) {
			return nil, false
		}
		chosen[own] = v
	}
	return chosen, true
}

// chosen is what a program chose of the name of u's host, and whether that is one of the
// definition's at all.
func (d *definition) chosen(u *url.URL, from values) (chosen map[string]string, is bool) {
	for i := range d.Hosts {
		if chosen, is = d.Hosts[i].at(u, from); is {
			return chosen, true
		}
	}
	return nil, false
}

// reaches is whether a request may go to u: to one of the definition's hosts.
func (d *definition) reaches(u *url.URL, from values) bool {
	_, is := d.chosen(u, from)
	return is
}
