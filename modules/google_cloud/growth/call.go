package growth

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	mostBody  = 64 << 10
	mostValue = 2000 // of one value in an address, in bytes
)

var (
	inPath    = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\{([A-Za-z][A-Za-z0-9]*)\}`) })
	idShape   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9_.:~-]{1,200}$`) })
	nameShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]{0,80}$`) })
)

// IsID reports whether value is an ID, which is what most addresses take.
func IsID(value string) bool { return idShape().MatchString(value) }

// Asked is what an agent gives for a call of any method.
type Asked struct {
	Operation string   `json:"operation"`
	Path      []string `json:"path"`  // each as name=value
	Query     []string `json:"query"` // each as name=value
	Body      string   `json:"body"`
	From      float64  `json:"from"`
}

// Call is one request of an API.
type Call struct {
	Op    Operation
	Path  map[string]string
	Query url.Values
	Body  map[string]any // nil for none

	// File is the file that an [Operation.Upload] sends, and Place the argument that the agent
	// gave it for, such as args.picture. The engine reads it as it sends the call, so no program
	// can make such a call itself.
	File  *module.File
	Place string

	// Header is what else goes with it, such as the account that it goes through.
	Header http.Header

	// Was is what it changes as that is now, where the product has read it.
	Was map[string]any

	// Given are its changes where the product reads them itself, because a mask of its API names
	// what [Call.Changes] can't read, such as a map's key. Nil leaves them to that, and an empty
	// list says that the call changes nothing.
	Given []Change
}

// Call is the call that an agent at level asks one of these tools for.
func (c *Catalog) Call(q Asked, tool, level string) (*Call, error) {
	op, there := c.Find(q.Operation)
	switch {
	case !there:
		return nil, Refuse("There is no method %q. Find one with the tool operations.", Line(q.Operation, 80))
	case op.Class == Never:
		return nil, Refuse("%s is not offered: %s", op.ID, op.Why)
	case !op.takes(tool):
		return nil, Refuse("%s is not one of this tool's methods. Call it with the tool %s.", op.ID, op.Class.Tool())
	}
	if needs := c.lacks(op, level); needs != "" {
		return nil, Refuse("%s needs the level %s, and you have %s. An administrator gives it on the Agents tab.", op.ID, needs, level)
	}
	path, err := pairs(q.Path, "path")
	if err != nil {
		return nil, err
	}
	query, err := pairs(q.Query, "query")
	if err != nil {
		return nil, err
	}
	body, err := bodyOf(op, q.Body)
	if err != nil {
		return nil, err
	}
	one := map[string]string{}
	for name, values := range path {
		if len(values) > 1 {
			return nil, Refuse("The path has %s twice.", name)
		}
		one[name] = values[0]
	}
	return c.New(op.ID, one, query, body)
}

// New is a call of an operation, with what stands in its address and what it sends.
func (c *Catalog) New(id string, path map[string]string, query url.Values, body map[string]any) (*Call, error) {
	op, there := c.Find(id)
	if !there {
		return nil, fmt.Errorf("the table of %s has no method %s", c.At, id)
	}
	call := &Call{Op: op, Path: map[string]string{}, Query: url.Values{}, Body: body}
	names := map[string]bool{}
	for _, m := range inPath().FindAllStringSubmatch(op.URL, -1) {
		name := m[1]
		names[name] = true
		// One of dots alone would be a step in the address, up from what it names.
		if v := path[name]; v == "" || strings.Trim(v, ".") == "" || !c.valid(name, v) {
			return nil, Refuse("%s takes in path what stands for {%s} in %s, and %q is none.", op.ID, name, op.URL, Line(v, 80))
		}
		call.Path[name] = path[name]
	}
	for _, name := range slices.Sorted(maps.Keys(path)) {
		if !names[name] {
			return nil, Refuse("%s has no {%s} in its address, which is %s.", op.ID, Line(name, 40), op.URL)
		}
	}
	spelled := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(query)) {
		as := LowerCamel(name)
		if other, twice := spelled[as]; twice {
			return nil, Refuse("The query has %s twice, as %s too.", other, name)
		}
		spelled[as] = name
		if len(query[name]) > 1 && !slices.Contains(op.Repeats, as) {
			return nil, Refuse("The query has %s twice.", name)
		}
		call.Query[name] = slices.Clone(query[name])
	}
	return call, twice(body, "")
}

func (c *Catalog) valid(name, value string) bool {
	if c.Valid == nil {
		return IsID(value)
	}
	return c.Valid(name, value)
}

// pairs reads what an agent gives as a list of name=value.
func pairs(from []string, in string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, one := range from {
		name, value, valued := strings.Cut(one, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		switch {
		case !valued || !nameShape().MatchString(name):
			return nil, Refuse("In %s stands each as name=value, and %q is none.", in, Line(one, 80))
		case value == "" || len(value) > mostValue || strings.ContainsFunc(value, unicode.IsControl):
			return nil, Refuse("The %s's %s takes a text of 1 to %d bytes.", in, name, mostValue)
		}
		out[name] = append(out[name], value)
	}
	return out, nil
}

// bodyOf reads the JSON that a method takes, which a GET and a DELETE do not.
func bodyOf(op Operation, text string) (map[string]any, error) {
	text = strings.TrimSpace(text)
	switch {
	case op.Method == http.MethodGet || op.Method == http.MethodDelete:
		if text != "" && text != "{}" {
			return nil, Refuse("%s takes no body.", op.ID)
		}
		return nil, nil
	case op.Upload:
		if text != "" && text != "{}" {
			return nil, Refuse("%s takes a file, and no body.", op.ID)
		}
		return nil, nil
	case len(text) > mostBody:
		return nil, Refuse("The body has %d KiB, and %d are the most.", len(text)>>10, mostBody>>10)
	case text == "":
		return map[string]any{}, nil
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var body map[string]any
	if err := d.Decode(&body); err != nil || body == nil {
		return nil, Refuse("%s takes in body one JSON object, as Google's API does.", op.ID)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, Refuse("%s takes in body one JSON object and nothing behind it.", op.ID)
	}
	return body, nil
}

// twice refuses an object that has one field in both of the spellings that Google takes. Which
// of the two counts is Google's to decide, so nobody could be told what the call changes.
func twice(v any, at string) error {
	switch v := v.(type) {
	case []any:
		for i, one := range v {
			if err := twice(one, fmt.Sprintf("%s[%d]", at, i)); err != nil {
				return err
			}
		}
	case map[string]any:
		seen := map[string]string{}
		for _, name := range slices.Sorted(maps.Keys(v)) {
			as := LowerCamel(name)
			if other, is := seen[as]; is {
				return Refuse("The body has one field twice, as %s and as %s.", strings.TrimPrefix(at+"."+other, "."), name)
			}
			seen[as] = name
			if err := twice(v[name], strings.TrimPrefix(at+"."+name, ".")); err != nil {
				return err
			}
		}
	}
	return nil
}

// URL is where the call goes, without its query.
func (c *Call) URL() string {
	return inPath().ReplaceAllStringFunc(c.Op.URL, func(m string) string { return url.PathEscape(c.Path[m[1:len(m)-1]]) })
}

// verb is what stands behind the colon at the end of the method's address, and empty for none.
func (c *Call) verb() string {
	last := c.Op.URL[strings.LastIndexByte(c.Op.URL, '/')+1:]
	if i := strings.LastIndexByte(last, ':'); i >= 0 && !strings.Contains(last[i:], "}") {
		return last[i+1:]
	}
	return ""
}

// Resource is where the thing is read that the call changes, and empty for one that makes
// something, or that is about no one thing.
func (c *Call) Resource() string {
	verb := c.verb()
	at := strings.TrimSuffix(c.Op.URL, ":"+verb)
	if c.Op.Method == http.MethodPost && (verb == "" || !strings.HasSuffix(at, "}")) {
		return ""
	}
	// An ID may have a colon itself, so the verb is taken off what the table has.
	return (&Call{Op: Operation{URL: at}, Path: c.Path}).URL()
}

// Request is the call as it is sent, and nothing sends it. The engine signs it as [Operation.As].
func (c *Call) Request(ctx context.Context) (*http.Request, error) {
	at := c.URL()
	if len(c.Query) > 0 {
		at += "?" + c.Query.Encode()
	}
	var req *http.Request
	var err error
	switch {
	case c.Op.Upload != (c.File != nil):
		return nil, fmt.Errorf("%s: a file goes with an upload, and with nothing else", c.Op.ID)
	case c.File != nil:
		req, err = c.upload(ctx, at)
	case c.Body != nil:
		req, err = newRequest(ctx, c.Op.Method, at, c.Body)
	default:
		req, err = newRequest(ctx, c.Op.Method, at, nil)
	}
	if err != nil {
		return nil, err
	}
	for name, values := range c.Header {
		req.Header[name] = values
	}
	return req, nil
}

// upload is the request that sends the call's file to that address, whole and as it is.
func (c *Call) upload(ctx context.Context, at string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, c.Op.Method, at, strings.NewReader(module.FileBytes(c.Place)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", cmp.Or(c.File.Type, "application/octet-stream"))
	return req, nil
}

// Field is a dotted field of the body, in either spelling, and nil where there is none.
func (c *Call) Field(path string) any { return Lookup(c.Body, path) }

// Change is one field that a call changes.
type Change struct {
	Path     string // as the call has it
	Was, Now any
}

// keyOfMap is a map's key in a mask: the ["12"] of lines["12"].state.
var keyOfMap = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\["[^"\]]*"\]`) })

// field is the path of the [Field] that the change is of.
func (c Change) field() string { return LowerCamel(keyOfMap().ReplaceAllString(c.Path, "")) }

// Changes are the fields that the call changes: those that its update mask names, or all of its
// body where it has none. A mask that is a * puts the body in the place of all there was, so what
// the body leaves out is taken away. What the product gives itself goes before both.
func (c *Call) Changes() []Change {
	if c.Given != nil {
		return slices.Clone(c.Given)
	}
	fields, masked := c.mask()
	if whole := slices.Contains(fields, "*"); whole || !masked {
		fields = slices.Collect(maps.Keys(c.Body))
		for name := range c.Was {
			if whole && Lookup(c.Body, name) == nil {
				fields = append(fields, name)
			}
		}
	}
	slices.Sort(fields)
	var out []Change
	for _, f := range slices.Compact(fields) {
		out = append(out, Change{Path: f, Was: Lookup(c.Was, f), Now: c.Field(f)})
	}
	return out
}

// mask is what the call's update masks name, and whether it has one.
func (c *Call) mask() (fields []string, masked bool) {
	for name, values := range c.Query {
		if as := LowerCamel(name); as != "updateMask" && !strings.HasPrefix(as, "updateMask.") {
			continue
		}
		for _, f := range strings.Split(strings.Join(values, ","), ",") {
			if f = strings.TrimSpace(f); f != "" {
				fields = append(fields, f)
			}
		}
	}
	return fields, len(fields) > 0
}

// Class is what the call comes to, on what it changes as that is now.
func (c *Call) Class() Class { return c.Op.judge(c.Changes()) }

// LowerCamel is a dotted field in the spelling of Google's JSON: daily_export_enabled is
// dailyExportEnabled.
func LowerCamel(path string) string {
	var out strings.Builder
	up, first := false, true
	for _, r := range path {
		switch {
		case r == '.':
			up, first = false, true
			out.WriteRune(r)
			continue
		case r == '_' && !first:
			up = true
			continue
		case up:
			r = unicode.ToUpper(r)
		}
		up, first = false, false
		out.WriteRune(r)
	}
	return out.String()
}

// Lookup is a dotted field of a JSON object, in either spelling, and nil where there is none.
func Lookup(in map[string]any, path string) any {
	var at any = in
	for _, part := range strings.Split(LowerCamel(path), ".") {
		of, is := at.(map[string]any)
		if !is {
			return nil
		}
		at = nil
		for name, v := range of {
			if LowerCamel(name) == part {
				at = v
			}
		}
	}
	return at
}
