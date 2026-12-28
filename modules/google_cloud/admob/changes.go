package admob

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const (
	groupLines = "mediationGroupLines"
	mappings   = "adUnitMappings"
	secret     = "adUnitConfigurations"
)

// keyed are the fields whose value is a map: its keys are IDs, or names that another network
// gave, and none is a field.
var keyed = []string{groupLines, mappings, secret}

// tidy is v with every field in lowerCamel, as Google's JSON has them, so that whatever is
// looked for below stands in one spelling. The keys of a map stay as they are.
func tidy(v any) any {
	switch v := v.(type) {
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = tidy(v[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, one := range v {
			name = growth.LowerCamel(name)
			of, is := one.(map[string]any)
			if !is || !slices.Contains(keyed, name) {
				out[name] = tidy(one)
				continue
			}
			by := make(map[string]any, len(of))
			for key, value := range of {
				by[key] = tidy(value)
			}
			out[name] = by
		}
		return out
	}
	return v
}

// hidden is v as anybody may read it: of what an ad unit is mapped with only the names.
func hidden(v any) any {
	switch v := v.(type) {
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = hidden(v[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, one := range v {
			if of, is := one.(map[string]any); is && name == secret {
				out[name] = "not shown: " + strings.Join(slices.Sorted(maps.Keys(of)), ", ")
				continue
			}
			out[name] = hidden(one)
		}
		return out
	}
	return v
}

// step is a part of a mask's path: a field, and a key where it is one of a map's.
type step struct{ name, key string }

func (s step) String() string {
	if s.key == "" {
		return s.name
	}
	return fmt.Sprintf("%s[%q]", s.name, s.key)
}

var (
	oneStep = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9_]*)(?:\["([^"\\]*)"\])?(?:\.|$)`)
	})
	lineID = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^-?[0-9]{1,20}$`) })
	unitID = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^ca-app-pub-[0-9]{16}/[0-9]{1,20}$`) })
)

// steps takes a path of a mask apart, and is nil for one that is written otherwise.
func steps(path string) []step {
	if strings.HasSuffix(path, ".") {
		return nil
	}
	var out []step
	for path != "" {
		m := oneStep().FindStringSubmatch(path)
		if m == nil || strings.Contains(m[0], "[") && m[2] == "" {
			return nil
		}
		out = append(out, step{growth.LowerCamel(m[1]), m[2]})
		path = path[len(m[0]):]
	}
	return out
}

// alone are the fields of a line that a mask can name.
var alone = []string{"cpmMicros", "cpmMode", "state", "displayName"}

// known reports whether Google documents the path for a mediation group.
func known(at []step) bool {
	switch {
	case len(at) == 0 || len(at) > 2:
		return false
	case at[0] == step{name: "targeting"}:
		return len(at) == 2 && at[1] == step{name: "adUnitIds"}
	case at[0].name != groupLines || !lineID().MatchString(at[0].key):
		return false
	case len(at) == 1:
		return true
	case at[1].name == mappings:
		return unitID().MatchString(at[1].key)
	}
	return at[1].key == "" && slices.Contains(alone, at[1].name)
}

// value is what stands there in v, and nil for nothing.
func value(v any, at []step) any {
	for _, s := range at {
		of, _ := v.(map[string]any)
		if v = of[s.name]; s.key != "" {
			by, _ := v.(map[string]any)
			v = by[s.key]
		}
	}
	return v
}

// changes are what a call changes, each as it is now and as it will be.
func changes(call *growth.Call) ([]growth.Change, error) {
	if call.Op.ID != changesGroup {
		out := leaves("", hidden(call.Body))
		if len(out) == 0 {
			return nil, growth.Refuse("%s takes in body what it is to do, as Google's API does.", call.Op.ID)
		}
		return out, nil
	}
	var out []growth.Change
	seen := map[string]bool{}
	for _, values := range call.Query { // the mask alone: made refuses any other
		for _, path := range strings.Split(strings.Join(values, ","), ",") {
			at := steps(strings.TrimSpace(path))
			if !known(at) {
				return nil, growth.Refuse(`updateMask names each field that changes, and %q is none that Google documents. `+
					`They are mediation_group_lines["<line>"], or of that .state, .cpm_micros, .cpm_mode, .display_name or `+
					`.ad_unit_mappings["<ad unit>"], and targeting.ad_unit_ids.`, growth.Line(path, 80))
			}
			now := value(call.Body, at)
			if line, _ := now.(map[string]any); now == nil || len(at) == 1 && line["state"] == nil {
				return nil, growth.Refuse("updateMask names %s, so the body has to say what it will be. A line that is named whole has its state there too.", growth.Line(path, 80))
			}
			for _, c := range under(at, value(call.Was, at), now) {
				if !seen[c.Path] {
					seen[c.Path] = true
					out = append(out, c)
				}
			}
		}
	}
	if len(out) == 0 {
		out = []growth.Change{} // none, and not one that nobody looked for
	}
	return out, nil
}

// under is what changes at one path. Google puts a line that is named whole in the place of the
// one that was, so a field that the new one leaves out is taken away.
func under(at []step, was, now any) []growth.Change {
	names := make([]string, len(at))
	for i, s := range at {
		names[i] = s.String()
	}
	path := strings.Join(names, ".")
	if len(at) == 2 {
		return []growth.Change{{Path: path, Was: was, Now: now}}
	}
	before, _ := was.(map[string]any)
	after, _ := now.(map[string]any)
	all := maps.Clone(after)
	for name, v := range before {
		if all[name] == nil && v != nil {
			all[name] = nil
		}
	}
	var out []growth.Change
	for _, name := range slices.Sorted(maps.Keys(all)) {
		if name != "id" && name != "experimentVariant" { // the key again, and Google's own to set
			out = append(out, growth.Change{Path: path + "." + name, Was: before[name], Now: after[name]})
		}
	}
	return out
}

// leaves is every value that an object sets, by its path. A list is one value.
func leaves(at string, v any) []growth.Change {
	of, is := v.(map[string]any)
	if !is {
		if v == nil {
			return nil
		}
		return []growth.Change{{Path: at, Now: v}}
	}
	parent := at[strings.LastIndexByte(at, '.')+1:]
	var out []growth.Change
	for _, name := range slices.Sorted(maps.Keys(of)) {
		path := name
		switch {
		case slices.Contains(keyed, parent):
			path = at + step{key: name}.String()
		case at != "":
			path = at + "." + name
		}
		out = append(out, leaves(path, of[name])...)
	}
	return out
}
