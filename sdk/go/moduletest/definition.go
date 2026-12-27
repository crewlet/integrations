package moduletest

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/crewlet/integrations/sdk/go/module"
)

// definition is what of a module.yaml says what the program is asked and what it may
// do. `crewlet module pack` holds the whole of a file to the format, and this does not.
type definition struct {
	Name    string
	Version string
	Hosts   []template
	Program *struct {
		Protocol int
		Reads    []reading
	}
	Company party
	Agent   party
	Auth    map[string]*auth
	Answers answers
	Tools   map[string]*tool
}

// byProgram is what a part of a definition says that the program does.
const byProgram = "program"

func readDefinition(file []byte) (*definition, error) {
	var d definition
	if err := yaml.Unmarshal(file, &d); err != nil {
		return nil, err
	}
	switch {
	case d.Program == nil:
		return nil, errors.New("it has no program")
	case d.Program.Protocol != protocol:
		return nil, fmt.Errorf("program.protocol is %d, and this kit plays %d", d.Program.Protocol, protocol)
	}
	return &d, nil
}

// half is the half of the definition that a place begins with, nil for a place in
// neither, and the place's name in it.
func (d *definition) half(place string) (of *party, name string) {
	switch half, name, _ := strings.Cut(place, "."); half {
	case "company":
		return &d.Company, name
	case "agent":
		return &d.Agent, name
	}
	return nil, ""
}

// secret is whether a place holds one.
func (d *definition) secret(place string) bool {
	of, name := d.half(place)
	return of != nil && of.secret(name)
}

// party is what a definition asks and keeps of the company, or of an agent.
type party struct {
	Settings map[string]setting
	Keeps    map[string]struct {
		Secret bool
		By     string
		Issued yaml.Node
	}
	Check struct{ By string }
}

// secret is whether a name of the party's holds one.
func (p *party) secret(name string) bool {
	return p.Settings[name].Kind == "secret" || p.Keeps[name].Secret
}

// secrets are those among what was given that the engine looks for in an answer. One of a
// few characters stands inside plain words, and what a vendor issues is far longer.
func (p *party) secrets(given module.Values) (all []string) {
	for name, v := range given {
		if s, isText := v.(string); isText && len(s) >= 8 && p.secret(name) {
			all = append(all, s)
		}
	}
	return all
}

type setting struct {
	Kind     string
	Default  string
	Optional bool
	Only     map[string]texts
	Options  []option
	Shape    *struct{ Pattern, Says string }
}

// shaped is an error where a typed answer does not look as it has to.
func (s *setting) shaped(name string, v any) error {
	if s.Shape == nil {
		return nil
	}
	all := module.Values{"": v}.List("")
	if one, isText := v.(string); isText {
		all = append(all, one)
	}
	for _, one := range all {
		fits, err := regexp.MatchString("^(?:"+s.Shape.Pattern+")$", one)
		if err != nil {
			return fmt.Errorf("%s.shape.pattern: %w", name, err)
		}
		if !fits {
			return fmt.Errorf("%s is %q, and has to be %s", name, one, s.Shape.Says)
		}
	}
	return nil
}

type option struct {
	Value string
	With  map[string]string
}

func (o *option) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		o.Value = n.Value
		return nil
	}
	type plain option
	return n.Decode((*plain)(o))
}

// asked is whether a setting is asked, by the answers to the others.
func (p *party) asked(name string, given module.Values) bool {
	for other, answers := range p.Settings[name].Only {
		v, err := p.value(other, given)
		if answer, _ := text(v); err != nil || !slices.Contains(answers, answer) {
			return false
		}
	}
	return true
}

// value is what a name of the party's holds, by what was answered and kept. It is nil
// where that is nothing.
func (p *party) value(name string, given module.Values) (any, error) {
	name, further, isFurther := strings.Cut(name, ".")
	s, is := p.Settings[name]
	if !is {
		return given[name], nil
	}
	if !p.asked(name, given) {
		return nil, nil
	}
	v := given[name]
	if v == nil || v == "" {
		v = s.Default
	}
	switch {
	case s.Kind == "toggle":
		return v == true || v == "true", nil
	case v == "", s.Kind == "list" && len(module.Values{"": v}.List("")) == 0:
		return nil, nil
	case s.Kind != "choice":
		return v, nil
	}
	i := slices.IndexFunc(s.Options, func(o option) bool { return o.Value == v })
	if i < 0 {
		return nil, fmt.Errorf("%s is %v, which is none of its options", name, v)
	}
	if !isFurther {
		return v, nil
	}
	if w, there := s.Options[i].With[further]; there {
		return w, nil
	}
	return nil, nil
}

// told are the values as a question has them: a secret is only ever true, and a choice's
// further values stand beside it.
func (p *party) told(given module.Values) (module.Values, error) {
	told := module.Values{}
	put := func(name string, secret bool) error {
		v, err := p.value(name, given)
		if v == nil || err != nil {
			return err
		}
		if told[name] = v; secret {
			told[name] = true
		}
		return nil
	}
	var all []error
	for name, s := range p.Settings {
		all = append(all, put(name, s.Kind == "secret"))
		for _, o := range s.Options {
			for further := range o.With {
				all = append(all, put(name+"."+further, false))
			}
		}
	}
	for name, k := range p.Keeps {
		if k.Issued.IsZero() { // else it is fetched when a request needs it
			all = append(all, put(name, k.Secret))
		}
	}
	return told, errors.Join(all...)
}

// amiss is why the engine would ask nothing yet, with what a test gives.
func (p *party) amiss(given module.Values) error {
	var all []error
	for _, name := range slices.Sorted(maps.Keys(given)) {
		_, asked := p.Settings[name]
		if _, kept := p.Keeps[name]; !asked && !kept {
			all = append(all, fmt.Errorf("%s is no name of the definition's", name))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.Settings)) {
		s := p.Settings[name]
		v, err := p.value(name, given)
		_, isText := v.(string)
		switch {
		case err != nil:
			all = append(all, err)
		case v == nil && !s.Optional && p.asked(name, given):
			all = append(all, fmt.Errorf("%s has no answer", name))
		case v != nil && !isText && s.Kind != "toggle" && s.Kind != "list":
			all = append(all, fmt.Errorf("%s is %v, where a text goes", name, v))
		default:
			all = append(all, s.shaped(name, v))
		}
	}
	return errors.Join(all...)
}

// tool is one that an agent may call.
type tool struct {
	By     string
	Writes bool
	Args   map[string]struct {
		Kind     string
		Options  []string
		Optional bool
	}
}

// amiss is why the engine would not take a call of the tool with these arguments, which
// are as encoding/json reads them.
func (t *tool) amiss(args map[string]any) error {
	var all []error
	for _, name := range slices.Sorted(maps.Keys(args)) {
		if _, is := t.Args[name]; !is {
			all = append(all, fmt.Errorf("%s is none of its arguments", name))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(t.Args)) {
		arg := t.Args[name]
		v, given := args[name]
		if !given {
			if !arg.Optional {
				all = append(all, fmt.Errorf("%s is missing", name))
			}
			continue
		}
		fits := false
		switch v := v.(type) {
		case string:
			fits = (arg.Kind == "" || arg.Kind == "text") && (arg.Options == nil || slices.Contains(arg.Options, v))
		case float64:
			fits = arg.Kind == "number"
		case bool:
			fits = arg.Kind == "toggle"
		case []any:
			fits = arg.Kind == "list" && !slices.ContainsFunc(v, func(one any) bool { _, is := one.(string); return !is })
		}
		if !fits {
			all = append(all, fmt.Errorf("%s is %v, which the definition does not take", name, v))
		}
	}
	return errors.Join(all...)
}

// reaches is whether a request may go to u: to one of the definition's hosts.
func (d *definition) reaches(u *url.URL, from values) bool {
	return slices.ContainsFunc(d.Hosts, func(h template) bool {
		if h.alone() == "" {
			h = append(template{{words: "https://"}}, h...)
		}
		// Nothing goes to one whose place is not filled yet.
		at, err := h.address(from)
		return err == nil && origin(at) == origin(u)
	})
}

// methods are those a request may have.
var methods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}

// reading is a kind of request that only reads, though it is no GET.
type reading struct {
	method string
	at     template
	when   condition
}

func (r *reading) UnmarshalYAML(n *yaml.Node) error {
	var parts map[string]yaml.Node
	if err := n.Decode(&parts); err != nil {
		return err
	}
	for name, value := range parts {
		var err error
		if name == "when" {
			err = value.Decode(&r.when)
		} else if r.method = strings.ToUpper(name); slices.Contains(methods, r.method) {
			err = value.Decode(&r.at)
		} else {
			err = fmt.Errorf("line %d: %q is no method", n.Line, name)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// writes is whether a request may change something at the vendor: any may that is no GET
// and no HEAD, and that no line of `program.reads` fits.
func (d *definition) writes(method string, u *url.URL, body []byte, from values) bool {
	return method != "GET" && method != "HEAD" && !slices.ContainsFunc(d.Program.Reads, func(r reading) bool {
		at, err := r.at.address(from)
		return err == nil && r.method == method && origin(at) == origin(u) &&
			slices.EqualFunc(strings.Split(at.EscapedPath(), "/"), strings.Split(u.EscapedPath(), "/"), func(want, got string) bool {
				return want == got || want == "*" && got != ""
			}) && r.when.holds(asMessage(u, body))
	})
}

// asMessage is a request as `reads` tells one from another. A field that is there twice
// has no value: which of the two counts is the vendor's to decide.
func asMessage(u *url.URL, body []byte) message {
	inside := map[string]any{}
	if form, err := url.ParseQuery(string(body)); err == nil {
		fields := map[string]any{}
		for name, all := range form {
			if len(all) == 1 {
				fields[name] = all[0]
			}
		}
		inside["form"] = fields
	}
	if jsontext.Value(body).IsValid() { // one with a name that is there twice is not
		inside["json"] = decoded(body)
	}
	query := u.Query()
	return message{body: inside, query: func(name string) (string, bool) { return query.Get(name), len(query[name]) == 1 }}
}

// answers is how the vendor says yes and no, where that is not what HTTP says.
type answers struct {
	ok    condition
	rules []rule
}

type rule struct {
	means  module.Outcome
	Status texts
	When   condition
}

func (a *answers) UnmarshalYAML(n *yaml.Node) error {
	for i := 0; i+1 < len(n.Content); i += 2 {
		name, value := n.Content[i].Value, n.Content[i+1]
		switch name {
		case "ok":
			if err := value.Decode(&a.ok); err != nil {
				return err
			}
			continue
		case "says", "wait": // what the engine tells a person, and how long it waits
			continue
		}
		all := []*yaml.Node{value}
		if value.Kind == yaml.SequenceNode {
			all = value.Content
		}
		for _, one := range all {
			r := rule{means: module.Outcome(name)}
			if err := one.Decode(&r); err != nil {
				return err
			}
			a.rules = append(a.rules, r)
		}
	}
	return nil
}

// outcome is what an answer means. The file's rules come before what HTTP says.
func (a *answers) outcome(status int, m message) module.Outcome {
	for _, r := range a.rules {
		if (r.Status == nil || slices.Contains(r.Status, strconv.Itoa(status))) && r.When.holds(m) {
			return r.means
		}
	}
	switch {
	case status >= 200 && status < 300 && a.ok.holds(m):
		return module.OutcomeYes
	case status == 401:
		return module.OutcomeRefused
	case status == 403:
		return module.OutcomeForbidden
	case status == 404, status == 410:
		return module.OutcomeGone
	case status == 429:
		return module.OutcomeBusy
	case status >= 500:
		return module.OutcomeDown
	}
	return module.OutcomeWrong
}
