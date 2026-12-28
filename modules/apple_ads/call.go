package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
)

const (
	mostBody  = 64 << 10
	mostValue = 1000 // of a parameter of a read, in bytes

	// mostNamed is how many things a call can name beside its path. Each is read before the
	// call is made.
	mostNamed = 200
)

var (
	idShape    = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9._~:-]{1,128}$`) })
	digits     = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[0-9]{1,20}$`) })
	queryShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,40}$`) })
)

// isID reports whether v can be a thing's ID. One of dots alone would be a step in a path.
func isID(v string) bool { return idShape().MatchString(v) && strings.Trim(v, ".") != "" }

// asked is what an agent gives for a call.
type asked struct {
	Operation string   `json:"operation"`
	ID        string   `json:"id"`
	Query     []string `json:"query"`
	Body      string   `json:"body"`
	Account   string   `json:"account"`
	From      float64  `json:"from"`
}

// call is one request of the API.
type call struct {
	op    apple.Operation
	id    string // what stands in the path's place for one
	query url.Values
	body  any // an object or a list, and nil for none

	// was is what an update or a delete is made to, as it is now, and were is that for each of
	// the call's items: nil for one that the call makes.
	was  map[string]any
	were []map[string]any
}

func (c *call) path() string { return c.op.At(c.id) }

// callOf is the call that an agent asks for.
func callOf(q asked) (*call, error) {
	op, ok := apple.Find(q.Operation)
	switch {
	case !ok:
		return nil, refuse("There is no operation %q. Find one with the tool operations.", inLine(q.Operation, 80))
	case op.ID == upload:
		return nil, refuse("%s takes an image. Make it with the tool upload_image.", op.ID)
	case op.Places() && !isID(q.ID):
		return nil, refuse("%s takes in id what stands in its path %s: letters, digits and . _ ~ : - alone.", op.ID, op.Path)
	case !op.Places() && q.ID != "":
		return nil, refuse("%s takes no id: its path is %s.", op.ID, op.Path)
	case len(q.Query) > 0 && op.Method != http.MethodGet:
		return nil, refuse("%s takes no query. What it takes stands in body.", op.ID)
	}
	c := &call{op: op, id: q.ID, query: url.Values{}}
	for _, parameter := range q.Query {
		name, value, valued := strings.Cut(parameter, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		switch {
		case !valued || !queryShape().MatchString(name):
			return nil, refuse("The query takes name=value, such as resourceType=BUSINESS_BRAND, and %q is none.", inLine(parameter, 80))
		case value == "" || len(value) > mostValue || strings.ContainsFunc(value, unicode.IsControl):
			return nil, refuse("The query's %s takes a text of 1 to %d bytes.", name, mostValue)
		case c.query.Has(name):
			return nil, refuse("The query has %s twice.", name)
		}
		c.query.Set(name, value)
	}
	return c, c.takes(q.Body)
}

// upload is the one operation that takes no JSON.
const upload = "uploadAsset"

// takes reads the body, which a POST and a PUT have.
func (c *call) takes(text string) error {
	text = strings.TrimSpace(text)
	if c.op.Method != http.MethodPost && c.op.Method != http.MethodPut {
		if text != "" && text != "{}" {
			return refuse("%s takes no body.", c.op.ID)
		}
		return nil
	}
	if len(text) > mostBody {
		return refuse("The body has %d KiB, and %d are the most.", len(text)>>10, mostBody>>10)
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber() // a float would round an ID past 2^53
	err := d.Decode(&c.body)
	if err != nil || !isObject(c.body) || d.More() {
		return refuse("%s takes in body one JSON object or list, as Apple's API does.", c.op.ID)
	}
	if items := c.items(); items != nil && (len(items) == 0 || len(items) > mostNamed) {
		return refuse("%s takes 1 to %d things at once.", c.op.ID, mostNamed)
	}
	return nil
}

// items are the things that the call makes, changes or removes where its body lists them, and
// nil where it is about one.
func (c *call) items() []map[string]any {
	list, listed := c.body.([]any)
	if body, ok := c.body.(map[string]any); ok && strings.Contains(c.op.Path, "/bulk-") {
		list, listed = body["items"].([]any)
	}
	if !listed {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, one := range list {
		item, _ := one.(map[string]any)
		if data, ok := item["data"].(map[string]any); ok && strings.Contains(c.op.Path, "/bulk-") {
			item = data
		}
		out = append(out, item)
	}
	return out
}

// itemPath is where an item of a list is read that is there already, and empty for one that
// the call makes, or that Apple has no read of.
func (c *call) itemPath(item map[string]any) string {
	if id := scalar(item["id"]); id != "" && strings.Contains(c.op.Path, "/bulk-") {
		return "/v1/" + c.op.Kind() + "/" + id
	}
	return ""
}

// reference is something that a call names, by where it is read and where it stands.
type reference struct{ path, at string }

// names are the things of an ad account that a call names beside its path. It is an error to
// name another ad account than the one it is made in.
func (d *desk) names(c *call) ([]reference, error) {
	var out []reference
	seen := map[string]bool{}
	add := func(prefix, at string, v any) error {
		for _, one := range several(v) {
			id := scalar(one)
			switch {
			case one == nil || id == "" && !isObject(one):
				continue
			case !isID(id):
				return refuse("At %s stands no ID: letters, digits and . _ ~ : - alone.", at)
			case seen[prefix+id]:
				continue
			}
			seen[prefix+id] = true
			out = append(out, reference{prefix + id, at})
		}
		return nil
	}
	var walk func(at, parent string, v any) error
	walk = func(at, parent string, v any) error {
		switch v := v.(type) {
		case []any:
			for i, one := range v {
				if err := walk(at+"["+strconv.Itoa(i)+"]", parent, one); err != nil {
					return err
				}
			}
		case map[string]any:
			for _, k := range slices.Sorted(maps.Keys(v)) {
				here := strings.TrimPrefix(at+"."+k, ".")
				var err error
				switch prefix := apple.Reference(k); {
				case strings.EqualFold(k, "adAccountId") || strings.EqualFold(k, "adAccountIds"):
					err = d.within(here, v[k])
				case prefix != "":
					err = add(prefix, here, v[k])
				case parent == "locationGroup" && (k == "include" || k == "exclude"):
					err = add("/v1/location-groups/", here, v[k])
				case parent == "data" && k == "id" && strings.Contains(c.op.Path, "/bulk-"):
					err = add("/v1/"+c.op.Kind()+"/", here, v[k])
				default:
					err = walk(here, k, v[k])
				}
				if err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk("", "", c.body); err != nil {
		return nil, err
	}
	// What the path goes through on its way is named by it, and the thing at its end is held
	// once it is read.
	if steps := strings.Split(c.op.Path, "/"); len(steps) > 4 && strings.HasPrefix(steps[3], "{") && apple.Held(steps[2]) {
		if err := add("/v1/"+steps[2]+"/", "id", c.id); err != nil {
			return nil, err
		}
	}
	if len(out) > mostNamed {
		return nil, refuse("The call names %d things of the ad account, and %d are the most: each is looked at before.", len(out), mostNamed)
	}
	return out, nil
}

// within is an error where ad accounts stand in a body that the call is not made in, or, for
// one that is about the organization, that the agent does not have.
func (d *desk) within(at string, v any) error {
	for _, one := range several(v) {
		id := scalar(one)
		if ours := id != "" && (id == d.at.ID || d.at.ID == "" && slices.Contains(d.scope, id)); one != nil && !ours {
			return refuse("At %s stands the ad account %s, and the call is not made in that one.", at, inLine(id, 40))
		}
	}
	return nil
}

func several(v any) []any {
	if list, ok := v.([]any); ok {
		return list
	}
	return []any{v}
}

func isObject(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

// holds is an error where the call names something that is not in its ad account. It looks at
// each before the call is made.
func (d *desk) holds(ctx context.Context, c *call) error {
	all, err := d.names(c)
	if err != nil {
		return err
	}
	return each(len(all), func(i int) error {
		_, err := d.look(ctx, all[i].path)
		return at(all[i].at, err)
	})
}

// at says where in a call stands what could not be looked at, or is somewhere else.
func at(place string, err error) error {
	f, ok := errors.AsType[*fault](err)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errElsewhere):
		return refuse("What stands at %s is in an ad account that the call is not made in.", place)
	case ok && !f.down() && !f.token && f.status != http.StatusUnauthorized:
		return refuse("Nobody can tell in which ad account the thing at %s is. Apple says: %s", place, reason(f))
	}
	return told(err)
}

// reason is why Apple did not answer, in its own words where it has any.
func reason(f *fault) string {
	if f.said != "" {
		return f.said
	}
	return fmt.Sprintf("%d %s", f.status, http.StatusText(f.status))
}
