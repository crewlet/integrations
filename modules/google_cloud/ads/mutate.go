package ads

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

var (
	// resource is customers/{id}/{collection}/{id}, and account customers/{id}.
	resource = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^customers/([0-9]{1,20})/([A-Za-z]{1,80})/([A-Za-z0-9_~-]{1,200})$`)
	})
	account   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^customers/([0-9]{1,20})$`) })
	maskShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`) })
)

// snake is a name of Google's JSON as GAQL has it: campaignBudget is campaign_budget.
func snake(s string) string {
	var out strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				out.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		out.WriteRune(r)
	}
	return out.String()
}

// snaked is a JSON value with every field in snake_case, as the rules and GAQL name them.
func snaked(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, inner := range v {
			out[snake(name)] = snaked(inner)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, inner := range v {
			out[i] = snaked(inner)
		}
		return out
	}
	return v
}

// singular is a collection's kind: campaignBudgets is campaign_budget, and adGroupCriteria
// ad_group_criterion.
func singular(collection string) string {
	s := snake(collection)
	switch {
	case strings.HasSuffix(s, "criteria"):
		return strings.TrimSuffix(s, "criteria") + "criterion"
	case strings.HasSuffix(s, "strategies"):
		return strings.TrimSuffix(s, "ies") + "y"
	case strings.HasSuffix(s, "accesses"):
		return strings.TrimSuffix(s, "es")
	}
	return strings.TrimSuffix(s, "s")
}

// kindOf is whose a resource is, and its kind as GAQL has it.
func kindOf(name string) (customer, kind string, is bool) {
	m := resource().FindStringSubmatch(name)
	if m == nil {
		return "", "", false
	}
	return m[1], singular(m[2]), true
}

// mutates is the kind of thing that a service's mutate is of, as GoogleAdsService.Mutate names it.
func mutates(id string) (string, bool) {
	if id == prefix+"customers.mutate" {
		return "customer", true
	}
	rest, is := strings.CutPrefix(id, prefix+"customers.")
	collection, verb, dotted := strings.Cut(rest, ".")
	if !is || !dotted || !strings.HasPrefix(verb, "mutate") || strings.Contains(verb, ".") {
		return "", false
	}
	return singular(collection), true
}

// parse is every mutation in the body of a call, and none where its method takes none. A service
// has them under `operations`, or one under `operation`, and what takes any kind under
// `mutateOperations`.
func parse(call *growth.Call) ([]mutation, error) {
	op, m := call.Op, object(snaked(call.Body))
	of, is := mutates(op.ID)
	var out []mutation
	switch {
	case ruleOf(op.ID) == "mutate":
		for _, item := range list(m["mutate_operations"]) {
			for name, inner := range object(item) {
				one, err := mutationOf(strings.TrimSuffix(name, "_operation"), inner)
				if err != nil {
					return nil, err
				}
				out = append(out, one)
			}
		}
	case !is:
		return nil, nil
	default:
		raw := list(m["operations"])
		if one, alone := m["operation"]; alone && raw == nil {
			raw = []any{one}
		}
		for _, item := range raw {
			one, err := mutationOf(of, item)
			if err != nil {
				return nil, err
			}
			out = append(out, one)
		}
	}
	if len(out) == 0 {
		return nil, growth.Refuse("%s takes operations in its body, each a create, an update with its updateMask, or a remove.", op.ID)
	}
	return out, nil
}

// mutationOf reads one operation. Whatever it does not know it refuses: nobody could say what that
// changes.
func mutationOf(of string, raw any) (mutation, error) {
	o := object(raw)
	m := mutation{of: of, exempt: o["exempt_policy_violation_keys"] != nil || o["policy_validation_parameter"] != nil}
	switch {
	case o["create"] != nil && o["update"] == nil && o["remove"] == nil:
		m.deed, m.object = create, object(o["create"])
	case o["update"] != nil && o["create"] == nil && o["remove"] == nil:
		m.deed, m.object = update, object(o["update"])
		m.name = str(m.object["resource_name"])
		for _, path := range strings.Split(str(o["update_mask"]), ",") {
			path = snake(strings.TrimSpace(path))
			switch {
			case path == "":
			case !maskShape().MatchString(path):
				return m, growth.Refuse("An updateMask names each field by itself, such as amount_micros or manual_cpc.enhanced_cpc_enabled, and %q is none.", growth.Line(path, 80))
			default:
				m.mask = append(m.mask, path)
			}
		}
		if len(m.mask) == 0 {
			m.mask = leaves(m.object, "") // Google changes all that the object has then
		}
	case o["remove"] != nil && o["create"] == nil && o["update"] == nil:
		m.deed, m.name = remove, str(o["remove"])
	case of == "book_campaigns" || of == "quote_campaigns":
		m.deed, m.object = create, o
	default:
		return m, growth.Refuse("Each operation is one create, one update or one remove.")
	}
	return m, nil
}

// leaves are the paths of all values of m, but for its name.
func leaves(m map[string]any, under string) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(m)) {
		inner, is := m[name].(map[string]any)
		switch {
		case under == "" && name == "resource_name":
		case is && len(inner) > 0:
			out = append(out, leaves(inner, under+name+".")...)
		default:
			out = append(out, under+name)
		}
	}
	return out
}

// sets is what m sets a field to, and whether it does. An update sets what its mask names, and
// takes away what the mask names and the object does not have.
func (m mutation) sets(field string) (any, bool) {
	if m.deed == create {
		v, is := m.object[field]
		return v, is
	}
	return lookup(m.object, field), slices.Contains(m.mask, field)
}

// named is a resource, or an account, that a body names, and where: a list's items share the
// list's path.
type named struct{ path, name string }

// namesIn is every resource and every account that v names, at any depth.
func namesIn(v any, path string) []named {
	var out []named
	switch v := v.(type) {
	case string:
		if ownerOf(v) != "" {
			out = append(out, named{path, v})
		}
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(v)) {
			out = append(out, namesIn(v[name], strings.TrimPrefix(path+"."+snake(name), "."))...)
		}
	case []any:
		for _, inner := range v {
			out = append(out, namesIn(inner, path)...)
		}
	}
	return out
}

// ownerOf is the account that a resource is in, or that is named itself, and empty for neither.
func ownerOf(name string) string {
	if owner, _, is := kindOf(name); is {
		return owner
	}
	if m := account().FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return ""
}
