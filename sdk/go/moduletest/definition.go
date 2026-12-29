package moduletest

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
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
	Hosts   []host
	Pages   map[string]struct{ URL template }
	Program *program
	Company party
	Agent   party
	Webhook webhook
	Auth    map[string]*auth
	Answers answers
	Checks  map[string]*check
	Atlas   struct {
		Vendor  string
		Account template
		Parts   map[string]*atlasPart
	}
	Tools map[string]*tool
	Spend *spends
	Jobs  jobs

	// Products are the names of the module's, each with a definition of its own in products.
	// That one has the module's as its base.
	Products []string
	products map[string]*definition
	base     *definition
}

// program is what a definition says of the module's program.
type program struct {
	Protocol int
	Reads    []reading
	LooksAs  string `yaml:"looks_as"` // "agents", or nothing for the company
}

// webhook is how the vendor sends its events.
type webhook struct {
	Address  texts // "company", "agent" where each has one of its own, or both
	Steps    byHand
	Register struct{ By string }
	Proof    struct {
		Header string
		Secret byAddress
	}
	Missed struct{ By string }
	Events []event

	reads []string // the headers that the definition reads
}

// byAddress is what proves an event, by whose address it comes to. One for all is under "".
type byAddress map[string]template

func (b *byAddress) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.MappingNode {
		return n.Decode((*map[string]template)(b))
	}
	var all template
	err := n.Decode(&all)
	*b = byAddress{"": all}
	return err
}

// byHand are whose addresses a person gives the vendor, beside those that the program
// registers. Steps that are the same for every address stand beside no `register`.
type byHand []string

func (b *byHand) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(n.Content); i += 2 {
		*b = append(*b, n.Content[i].Value)
	}
	return nil
}

// at is the place of the secret for the address of the company, or of an agent.
func (b byAddress) at(whose string) string {
	if one, is := b[whose]; is {
		return one.alone()
	}
	return b[""].alone()
}

// byProgram is what a part of a definition says that the program does.
const byProgram = "program"

// readModule reads the module.yaml at path, and the file of each product that it names.
func readModule(path string) (*definition, error) {
	file, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	d, err := readDefinition(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	d.products = map[string]*definition{}
	for _, name := range d.Products {
		of := filepath.Join(filepath.Dir(path), "products", name+".yaml")
		if file, err = os.ReadFile(of); err != nil {
			return nil, fmt.Errorf("%s names a product %q: %w", path, name, err)
		}
		if d.products[name], err = d.product(name, file); err != nil {
			return nil, fmt.Errorf("%s: %w", of, err)
		}
	}
	return d, nil
}

// product reads the file of a product of d's. It is a definition like any other, and what
// it leaves to its module is its name, its version and the program that answers for it.
func (d *definition) product(name string, file []byte) (*definition, error) {
	of := &definition{}
	if err := yaml.Unmarshal(file, of); err != nil {
		return nil, err
	}
	if of.Program == nil {
		of.Program = &program{}
	}
	switch {
	case of.Name != "" || of.Version != "" || of.Program.Protocol != 0:
		return nil, errors.New("it has a name, a version or a program.protocol, which are the module's to say")
	case len(of.Products) > 0:
		return nil, errors.New("it has products, and only the module has any")
	}
	of.Name, of.Version, of.base = name, d.Version, d
	return of, of.settled()
}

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
	return &d, d.settled()
}

// maxListed is the most characters that a harness lists a tool with: the module's name twice,
// and the tool's own. The engine bounds the name as an agent calls it too, which no tool
// reaches first whose names are as [asChosen] has them.
const maxListed = 56

// misnamed is why the engine would not take a name that the definition chooses: for how it is
// written, or for a tool's length beside the module's. THE KIT SAYS SO BEFORE `crewlet module
// pack` DOES: by then the name stands in the program, in its tests and in what agents read.
func (d *definition) misnamed() error {
	if d.Name != "" { // `crewlet module pack` says that there is none
		if err := asChosen("name", d.Name); err != nil {
			return err
		}
	}
	for _, name := range d.Products {
		if err := asChosen("products", name); err != nil {
			return err
		}
	}
	at := map[string][]string{
		"company.settings": names(d.Company.Settings), "company.keeps": names(d.Company.Keeps),
		"agent.settings": names(d.Agent.Settings), "agent.keeps": names(d.Agent.Keeps),
		"auth": names(d.Auth), "pages": names(d.Pages), "checks": names(d.Checks), "atlas.parts": names(d.Atlas.Parts), "tools": names(d.Tools),
	}
	for name, t := range d.Tools {
		if t != nil {
			at["tools."+name+".args"] = names(t.Args)
		}
	}
	for name, c := range d.Checks {
		if c != nil {
			at["checks."+name+".args"] = names(c.Args)
		}
	}
	for _, place := range names(at) {
		for _, name := range at[place] {
			if err := asChosen("a name under "+place, name); err != nil {
				return err
			}
		}
	}
	for _, name := range names(d.Tools) {
		if called := d.Name + "_" + name; len(d.Name)+len(called) > maxListed {
			return fmt.Errorf("tools.%s is %s to an agent, which is too long beside a module called %s: give one of the two a shorter name", name, called, d.Name)
		}
	}
	return nil
}

func names[T any](all map[string]T) []string { return slices.Sorted(maps.Keys(all)) }

// settled is why a definition asks for what the engine would not take.
func (d *definition) settled() error {
	if err := d.misnamed(); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(d.Company.Settings)) {
		if run := d.Company.Settings[name].Run; run != nil {
			if err := run.settled(); err != nil {
				return fmt.Errorf("company.settings.%s.run %w", name, err)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(d.Checks)) {
		if err := d.Checks[name].settled(d.Company.checks); err != nil {
			return fmt.Errorf("checks.%s %w", name, err)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(d.Atlas.Parts)) {
		if key := d.Atlas.Parts[name].lacks(); key != "" {
			return fmt.Errorf("atlas.parts.%s needs %s", name, key)
		}
	}
	switch a := &d.Agent.Access; {
	case a.Company == "":
	case a.Company != "default" && a.Company != "allowed":
		return fmt.Errorf("agent.access.company is %q, and it is default or allowed", a.Company)
	case a.By != byProgram:
		return errors.New("agent.access.company leaves a choice between the company's account and one that the program makes: it needs by: program")
	}
	for _, name := range slices.Sorted(maps.Keys(d.Tools)) {
		switch t := d.Tools[name]; {
		case t == nil:
			return fmt.Errorf("tools.%s says nothing", name)
		case t.Asks != nil && slices.Index(classes, t.Asks.For) < 1: // nobody is asked for the first of them
			return fmt.Errorf("tools.%s asks for %q, and somebody is asked for what is public, spend or admin", name, t.Asks.For)
		case t.Asks != nil && t.Asks.For == module.ClassSpend && t.By != byProgram:
			return fmt.Errorf("tools.%s asks for spend, and only a program can say what a call adds to a day: it needs by: program", name)
		case t.Asks != nil && t.Asks.For == module.ClassSpend && d.Spend == nil:
			return fmt.Errorf("tools.%s asks for spend, and the definition has no spend, which says of what accounts the company limits that", name)
		case t.takesFile() && (t.Asks == nil || t.By != byProgram):
			return fmt.Errorf("tools.%s takes a file, and only what a program plans can send one: it needs by: program and asks", name)
		case t.From != "" && !slices.Contains(d.Agent.Access.Levels.all, t.From):
			return fmt.Errorf("tools.%s is from %q, and agent.access.levels has no such level", name, t.From)
		}
	}
	return nil
}

// half is the half of the definition that a place begins with, nil for a place in none,
// and the place's name in it. In a product's the company's half of its base is a third.
func (d *definition) half(place string) (of *party, name string) {
	switch half, name, _ := strings.Cut(place, "."); half {
	case "company":
		return &d.Company, name
	case "agent":
		return &d.Agent, name
	case "base":
		if d.base != nil {
			return &d.base.Company, name
		}
	}
	return nil, ""
}

// secret is whether a place holds one.
func (d *definition) secret(place string) bool {
	of, name := d.half(place)
	return of != nil && of.secret(name)
}

// looks is whether the program says what an agent has at the vendor.
func (d *definition) looks() bool {
	return d.Agent.Access.By == byProgram || d.Agent.Check.By == byProgram
}

// offers is whether the program says what an agent can be given, whether it can have an
// account of its own, or which accounts the company can limit.
func (d *definition) offers() bool {
	a := &d.Agent.Access
	return d.Spend != nil || a.Company != "" || a.Levels.listed || !a.Scope.IsZero() || !a.Grants.IsZero() || a.By == byProgram && len(a.Levels.all)+len(a.Permissions) > 0
}

// party is what a definition asks and keeps of the company, or of an agent.
type party struct {
	Settings map[string]setting
	Keeps    map[string]keep
	Check    struct{ By string }
	Access   access // an agent's alone

	// checks is whether it has a check, by a request or by the program.
	checks bool

	// credential is what an agent signs in with, where the program makes that: the first
	// secret that it can bring again, or else the first that it brings.
	credential string
}

type keep struct {
	Secret bool
	By     string
	Make   string
	Once   bool    // the vendor gives it out a single time
	Issued *issued // nil for one that no request fetches
	SignIn *signIn `yaml:"sign_in"` // nil for one that nobody signs in for
}

// signIn is how a person of the company signs in at the vendor. The engine does all of it,
// and this kit begins where somebody did.
type signIn struct {
	Optional bool // some of the module works without
}

// issued is a value that a request fetches. One that is several values has each as a
// part, which a place names after it.
type issued struct {
	Parts map[string]yaml.Node
	by    *renewal // nil where the request uses nothing up, which this kit does not send
}

func (i *issued) UnmarshalYAML(n *yaml.Node) error {
	var of struct {
		Parts map[string]yaml.Node
		Next  yaml.Node
	}
	if err := n.Decode(&of); err != nil {
		return err
	}
	if i.Parts = of.Parts; of.Next.IsZero() {
		return nil
	}
	i.by = &renewal{}
	return n.Decode(i.by)
}

// kept is what the party keeps under a name, which names the part of one that has any.
func (p *party) kept(name string) (k keep, is bool) {
	whole, part, isPart := strings.Cut(name, ".")
	k, is = p.Keeps[whole]
	if parts := k.parts(); isPart || len(parts) > 0 {
		is = slices.Contains(parts, part)
	}
	return k, is
}

// parts are the names of the values that this one is, none for one value.
func (k keep) parts() []string {
	if k.Issued == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(k.Issued.Parts))
}

func (p *party) UnmarshalYAML(n *yaml.Node) error {
	type plain party
	if err := n.Decode((*plain)(p)); err != nil {
		return err
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		p.checks = p.checks || n.Content[i].Value == "check"
		if n.Content[i].Value != "keeps" {
			continue
		}
		for names := n.Content[i+1].Content; len(names) > 1; names = names[2:] {
			name := names[0].Value
			if p.brings(name) && (p.credential == "" || p.revokes(name) && !p.revokes(p.credential)) {
				p.credential = name
			}
		}
	}
	return nil
}

// brings is whether a name of the party's is a secret that the program brings.
func (p *party) brings(name string) bool {
	return p.Keeps[name].Secret && p.Keeps[name].By == byProgram
}

// revokes is whether a revoke deletes it, as it does each that the program can bring again.
func (p *party) revokes(name string) bool { return p.brings(name) && !p.Keeps[name].Once }

// makes makes the secrets that the engine makes itself, where a test gave none.
func (p *party) makes(given module.Values) {
	for name, k := range p.Keeps {
		if k.Make != "" && !given.Has(name) {
			given[name] = made(k.Make)
		}
	}
}

// made is a new secret in this form: 32 bytes that nobody can guess.
func made(form string) string {
	if len(publics(form)) > 0 {
		key, err := madeKey(form)
		if err != nil {
			panic(err) // a key is made of random bytes alone
		}
		return key
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key) // which never fails
	switch form {
	case "hex":
		return hex.EncodeToString(key)
	case "whsec":
		return "whsec_" + base64.StdEncoding.EncodeToString(key)
	}
	return base64.RawURLEncoding.EncodeToString(key)
}

// secret is whether a name of the party's holds one.
func (p *party) secret(name string) bool {
	k, kept := p.kept(name)
	return p.Settings[name].Kind == "secret" || kept && k.Secret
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
	None     string // words for nobody as the answer, for an agent that is chosen
	Only     map[string]texts
	Options  []option
	Shape    *shape
	Run      *runs
}

// shape is how a typed text has to look.
type shape struct{ Pattern, Says string }

// takes is an error where an answer does not look as it has to.
func (s *shape) takes(name string, v any) error {
	if s == nil {
		return nil
	}
	all := module.Values{"": v}.List("")
	if one, isText := v.(string); isText {
		all = append(all, one)
	}
	for _, one := range all {
		fits, err := regexp.MatchString("^(?:"+s.Pattern+")$", one)
		if err != nil {
			return fmt.Errorf("%s.shape.pattern: %w", name, err)
		}
		if !fits {
			return fmt.Errorf("%s is %q, and has to be %s", name, one, s.Says)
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
// where that is nothing. A choice's answer may stand for more, which is named after it, and
// an address has its host there (`url.host`), with the port where it has one.
func (p *party) value(named string, given module.Values) (any, error) {
	name, further, isFurther := strings.Cut(named, ".")
	s, is := p.Settings[name]
	if !is {
		key, _ := given[name].(string)
		if form := p.Keeps[name].Make; key != "" && slices.Contains(publics(form), further) {
			return public(form, key, further)
		}
		return given[named], nil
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
	case s.Kind == "url" && further == "host":
		u, err := url.Parse(fmt.Sprint(v))
		if err != nil {
			return nil, fmt.Errorf("%s is %v, which is no address", name, v)
		}
		return strings.ToLower(u.Host), nil
	case isFurther && s.Kind != "choice":
		return s.Shape.part(fmt.Sprint(v), further), nil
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
		for _, part := range s.Shape.parts() {
			all = append(all, put(name+"."+part, false))
		}
		for _, o := range s.Options {
			for further := range o.With {
				all = append(all, put(name+"."+further, false))
			}
		}
	}
	for name, k := range p.Keeps {
		if k.Issued == nil { // else it is fetched when a request needs it
			all = append(all, put(name, k.Secret))
		}
		for _, shown := range publics(k.Make) {
			all = append(all, put(name+"."+shown, false))
		}
	}
	return told, errors.Join(all...)
}

// wrong is what a test gives that nobody can give.
func (p *party) wrong(given module.Values) error {
	var all []error
	for _, name := range slices.Sorted(maps.Keys(given)) {
		_, asked := p.Settings[name]
		_, kept := p.kept(name)
		switch parts := p.Keeps[name].parts(); {
		case len(parts) > 0:
			all = append(all, fmt.Errorf("%s is several values: give each by its name, such as %s.%s", name, name, parts[0]))
		case !asked && !kept:
			all = append(all, fmt.Errorf("%s is no name of the definition's", name))
		case p.Keeps[name].SignIn != nil && given.Text(name) == "":
			all = append(all, fmt.Errorf("%s is no token: give the one that a sign-in brought, or leave it out where nobody signed in", name))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.Settings)) {
		s := p.Settings[name]
		v, err := p.value(name, given)
		_, isText := v.(string)
		switch {
		case err != nil:
			all = append(all, err)
		case v != nil && !isText && s.Kind != "toggle" && s.Kind != "list":
			all = append(all, fmt.Errorf("%s is %v, where a text goes", name, v))
		default:
			all = append(all, s.Shape.takes(name, v))
		}
	}
	return errors.Join(all...)
}

// unanswered is what somebody has to answer yet, or to sign in for, before the engine
// goes on.
func (p *party) unanswered(given module.Values) error {
	all := []error{p.lacking(given, func(string) bool { return true })}
	for _, name := range slices.Sorted(maps.Keys(p.Keeps)) {
		if in := p.Keeps[name].SignIn; in != nil && !in.Optional && !given.Has(name) {
			all = append(all, fmt.Errorf("nobody has signed in for %s", name))
		}
	}
	return errors.Join(all...)
}

// unsigned is what is unanswered of the secrets alone.
func (p *party) unsigned(given module.Values) error { return p.lacking(given, p.secret) }

func (p *party) lacking(given module.Values, among func(name string) bool) error {
	var all []error
	for _, name := range slices.Sorted(maps.Keys(p.Settings)) {
		if !among(name) {
			continue
		}
		s := p.Settings[name]
		if v, err := p.value(name, given); v == nil && err == nil && !s.Optional && s.None == "" && p.asked(name, given) {
			all = append(all, fmt.Errorf("%s has no answer", name))
		}
	}
	return errors.Join(all...)
}

// tool is one that an agent may call.
type tool struct {
	By     string
	Writes bool

	// Asks is there where an administrator is asked first, and its For is the most that a
	// call may come to. From is the least level that has the tool, empty where all have it.
	Asks *struct{ For module.Class }
	From string

	Args map[string]struct {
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
			fits = arg.Kind == someFiles ||
				arg.Kind == "list" && !slices.ContainsFunc(v, func(one any) bool { _, is := one.(string); return !is })
		case map[string]any:
			fits = arg.Kind == aFile
		}
		if !fits {
			all = append(all, fmt.Errorf("%s is %v, which the definition does not take", name, v))
		}
	}
	return errors.Join(all...)
}

// leads is whether a person may be sent to u: to one of the definition's hosts, or to where
// one of its pages is.
func (d *definition) leads(u *url.URL, from values) bool {
	for _, p := range d.Pages {
		if at, err := p.URL.host().address(from); err == nil && origin(at) == origin(u) {
			return true
		}
	}
	return d.reaches(u, from)
}

// methods are those a request may have.
var methods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}

// reading is a kind of request that only reads, though it is no GET.
type reading struct {
	method string
	at     template
	when   condition
	body   string // all that it sends, and empty for anything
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
		} else if name == "body" {
			err = value.Decode(&r.body)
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
			slices.EqualFunc(strings.Split(at.EscapedPath(), "/"), strings.Split(u.EscapedPath(), "/"), stands) && r.when.holds(asMessage(u, body)) && (r.body == "" || r.body == string(body))
	})
}

// stands is whether a part of a path is the one that a line of `program.reads` has there: the
// same, any one for a *, and any one with that verb for a * with a verb behind it.
func stands(want, got string) bool {
	if want == got {
		return true
	}
	verb, starred := strings.CutPrefix(want, "*")
	name, ends := strings.CutSuffix(got, verb)
	return starred && ends && name != "" && (verb == "" || !strings.Contains(name, ":"))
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
	says  []path // where its own words stand, the first that has some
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
		case "says":
			var at texts
			if err := value.Decode(&at); err != nil {
				return err
			}
			for _, one := range at {
				p, err := parsePath(one)
				if err != nil {
					return fmt.Errorf("line %d: %w", value.Line, err)
				}
				a.says = append(a.says, p)
			}
			continue
		case "wait": // how long the engine waits before it asks a busy vendor again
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
