package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
)

const (
	// mostBody has room for a subscription's price in each of Apple's 175 territories, which
	// is about 75 KiB, and for longer texts beside them.
	mostBody = 128 << 10

	// mostNamed is how many resources of a call can be looked up: two prices in each
	// territory are 350.
	mostNamed = 400

	// mostValue is how long a parameter of a read can be.
	mostValue = 1000
)

var (
	idShape    = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9._~:-]{1,128}$`) })
	typeShape  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9]{1,128}$`) })
	queryShape = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,40}(\[[A-Za-z0-9_.]{1,60}\])?$`)
	})

	// localShape is how a body names what it creates itself, such as Apple's ${new-price}.
	localShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\$\{[^{}]{1,128}\}$`) })
)

// isID reports whether v can be a resource's ID. One of dots alone would be a step in a path.
func isID(v string) bool { return idShape().MatchString(v) && strings.Trim(v, ".") != "" }

// call is one call of the API.
type call struct {
	op    apple.Operation
	id    string // what stands for {id}
	query url.Values
	body  map[string]any

	// removes is what the body lists, for a delete that takes a list.
	removes []ref

	// app is the one that the call is made in, and empty for a call for the whole team.
	app app
}

func (c *call) path() string { return fill(c.op.Path, c.id) }

// target is the type of what the path is about, and its ID where the path has one.
func (c *call) target() ref { return ref{strings.Split(c.op.Path, "/")[2], c.id} }

// asked is what an agent gives for a call.
type asked struct {
	Operation string   `json:"operation"`
	ID        string   `json:"id"`
	Query     []string `json:"query"`
	Body      string   `json:"body"`
	From      float64  `json:"from"`
}

// callOf is the call that an agent asks for.
func callOf(q asked) (*call, error) {
	op, ok := apple.Find(q.Operation)
	if !ok {
		return nil, refuse("There is no operation %q. Find one with the tool operations.", inLine(q.Operation, 80))
	}
	c := &call{op: op, id: q.ID, query: url.Values{}}
	switch takes := strings.Contains(op.Path, "{id}"); {
	case takes && !isID(q.ID):
		return nil, refuse("%s takes in id the resource's ID: letters, digits and . _ ~ : - alone.", op.ID)
	case !takes && q.ID != "":
		return nil, refuse("%s takes no id: its path is %s.", op.ID, op.Path)
	}
	for _, parameter := range q.Query {
		name, value, _ := strings.Cut(parameter, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		switch {
		case !queryShape().MatchString(name):
			return nil, refuse("The query takes name=value, with a name such as filter[platform], fields[builds], include, sort or "+
				"limit, and %q has none.", inLine(parameter, 80))
		case value == "" || len(value) > mostValue || strings.ContainsFunc(value, unicode.IsControl):
			return nil, refuse("The query's %s takes a text of 1 to %d bytes.", name, mostValue)
		case c.query.Has(name):
			return nil, refuse("The query has %s twice. Give its values together, with commas between them.", name)
		}
		c.query.Set(name, value)
	}
	return c, c.takes(q.Body)
}

// takes reads the body, of which a read takes none and a delete the list of what it removes
// or none.
func (c *call) takes(text string) error {
	removes := apple.Removes(c.op.ID)
	if c.op.Method == "GET" || c.op.Method == "DELETE" && removes == "" {
		if text = strings.TrimSpace(text); text != "" && text != "{}" {
			return refuse("%s takes no body.", c.op.ID)
		}
		return nil
	}
	if len(text) > mostBody {
		return refuse("The body has %d KiB, and %d are the most.", len(text)>>10, mostBody>>10)
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber() // a float would round an ID or a size past 2^53
	if err := d.Decode(&c.body); err != nil || c.body == nil || d.More() {
		return refuse("%s takes in body one JSON object: {\"data\": …}.", c.op.ID)
	}
	if removes == "" {
		return nil
	}
	// NOTHING BUT THE LIST, so what an administrator reads is all that is sent.
	list, _ := c.body["data"].([]any)
	if len(list) == 0 || len(list) > mostNamed || len(c.body) != 1 {
		return refuse("%s takes in body the 1 to %d that it removes, and nothing beside them: {\"data\": [{\"type\": %q, \"id\": \"…\"}]}.",
			c.op.ID, mostNamed, removes)
	}
	for i, one := range list {
		r, _ := one.(map[string]any)
		typ, _ := r["type"].(string)
		id, _ := r["id"].(string)
		if typ != removes || !isID(id) || len(r) != 2 {
			return at(fmt.Sprintf("data[%d]", i), refuse("%s removes %s, each with its type and its ID alone.", c.op.ID, removes))
		}
		c.removes = append(c.removes, ref{typ, id})
	}
	return nil
}

// sends is the body as it is sent: the same for the same call.
func (c *call) sends() ([]byte, error) {
	if c.body == nil {
		return nil, nil
	}
	return plainly(c.body)
}

// named is a resource that a call names, and where that is in its body. It is nowhere there
// for one of the path or the query.
type named struct {
	ref
	at string
}

// names is every resource that the call names, each once.
func (c *call) names() ([]named, error) {
	var (
		out  []named
		seen = map[ref]bool{}
		look int
	)
	add := func(n named) error {
		switch {
		case !typeShape().MatchString(n.Type) || misspelt(n.Type):
			// One with another case would pass for something of the team's.
			return at(n.at, refuse("App Store Connect has no type %q.", inLine(n.Type, 80)))
		case n.at != "" && localShape().MatchString(n.ID):
			return nil
		case !isID(n.ID):
			return at(n.at, refuse("%q is no ID of App Store Connect's.", inLine(n.ID, 80)))
		case !seen[n.ref]:
			out, seen[n.ref] = append(out, n), true
			if apple.Topology().Owned[n.Type] {
				look++
			}
		}
		return nil
	}
	if of := c.target(); of.ID != "" {
		if err := add(named{ref: of}); err != nil {
			return nil, err
		}
	}
	for _, parameter := range slices.Sorted(maps.Keys(c.query)) {
		name, ok := strings.CutPrefix(parameter, "filter[")
		typ := apple.Filter(c.op.Path, strings.TrimSuffix(name, "]"))
		if !ok || typ == "" {
			continue
		}
		for id := range strings.SplitSeq(c.query.Get(parameter), ",") {
			if err := add(named{ref: ref{typ, strings.TrimSpace(id)}}); err != nil {
				return nil, err
			}
		}
	}
	in, err := c.inBody()
	if err != nil {
		return nil, err
	}
	for _, n := range in {
		if err := add(n); err != nil {
			return nil, err
		}
	}
	if look > mostNamed {
		// It never says to split the call: Apple doesn't say whether a second list of prices
		// takes the place of the first.
		return nil, refuse("The call names %d resources whose app has to be found first, and %d are the most.", look, mostNamed)
	}
	return out, nil
}

// misspelt reports whether typ is one that belongs to an app, but for its case.
func misspelt(typ string) bool {
	owned := apple.Topology().Owned
	if typ == "apps" || owned[typ] {
		return false
	}
	return strings.EqualFold(typ, "apps") || slices.ContainsFunc(slices.Collect(maps.Keys(owned)), func(t string) bool { return strings.EqualFold(t, typ) })
}

// inBody is every resource in the body, WHEREVER IT STANDS: the data, what is included, the
// relationships of either, and the attributes that name one. Anything else with an ID is a
// resource too, since no attribute of Apple's has one. What can't be read as a type and an
// ID is refused, for it can't be placed.
func (c *call) inBody() ([]named, error) {
	var out []named
	var walk func(where string, v any) error
	walk = func(where string, v any) error {
		switch v := v.(type) {
		case []any:
			for i, item := range v {
				if err := walk(where+"["+strconv.Itoa(i)+"]", item); err != nil {
					return err
				}
			}
		case map[string]any:
			if v["id"] != nil {
				typ, _ := v["type"].(string)
				id, _ := v["id"].(string)
				if typ == "" || id == "" {
					return at(where, refuse("A resource has a type and an ID, each a text."))
				}
				out = append(out, named{ref{typ, id}, where})
			}
			for _, key := range slices.Sorted(maps.Keys(v)) {
				inner := strings.TrimPrefix(where+"."+key, ".")
				// A relationship can have an attribute's name, such as a profile's bundleId.
				_, object := v[key].(map[string]any)
				related := object && strings.HasSuffix(where, ".relationships")
				if typ := apple.Attribute(c.op.Path, key); typ != "" && !related {
					ids, ok := textsOf(v[key])
					if !ok {
						return at(inner, refuse("A resource's ID is a text, or a list of texts."))
					}
					for _, id := range ids {
						out = append(out, named{ref{typ, id}, inner})
					}
				}
				if err := walk(inner, v[key]); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if c.body == nil {
		return nil, nil
	}
	return out, walk("", c.body)
}

// textsOf is v as texts, one or a list of them and none for null, and whether it is that.
func textsOf(v any) ([]string, bool) {
	switch v := v.(type) {
	case nil:
		return nil, true
	case string:
		return []string{v}, v != ""
	case []any:
		out := make([]string, len(v))
		for i, item := range v {
			if out[i], _ = item.(string); out[i] == "" {
				return nil, false
			}
		}
		return out, true
	}
	return nil, false
}

// data is the body's data where that is one resource.
func (c *call) data() map[string]any {
	data, _ := c.body["data"].(map[string]any)
	return data
}

// relatedTo is what the body's data stands in relation to, by the relation's name.
func (c *call) relatedTo() map[string][]ref {
	relations, _ := c.data()["relationships"].(map[string]any)
	out := map[string][]ref{}
	for name, v := range relations {
		relation, _ := v.(map[string]any)
		all, many := relation["data"].([]any)
		if !many {
			all = []any{relation["data"]}
		}
		for _, one := range all {
			r, _ := one.(map[string]any)
			typ, _ := r["type"].(string)
			id, _ := r["id"].(string)
			if typ != "" && id != "" {
				out[name] = append(out[name], ref{typ, id})
			}
		}
	}
	return out
}
