package moduletest

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Agent is one of the company's, with what the engine has of it. The connection is
// turned on for it, unless Off says otherwise.
type Agent struct {
	// Given is what was given for the agent, by the definition's name for each, and what
	// the engine keeps for it. A secret stands here as it is, as in [Engine.Given].
	Given module.Values

	// Off says that the connection was turned off for it, or that it left the company.
	Off bool

	// As is who it works as, where the definition leaves the company that choice
	// (`agent.access.company`). Empty is what the definition says. For the questions about
	// its account, an agent that works as the company is one that is turned off.
	As module.As

	// Access is what the company wants it to have. A level that is not there is the
	// definition's first.
	module.Access

	// Account, Credential, Applied and Tried are the engine's record of it, as a
	// [module.Member] has them. [Engine.Change] keeps the record as the engine does, and
	// a test that begins at a later point writes one here.
	Account    *module.Known
	Credential *module.Credential
	Applied    *module.Access
	Tried      time.Time

	seen    *module.Access // what its account had when it was last looked at, nil while there is none
	settled time.Time      // when the vendor is done with the last change
}

func (e *Engine) agent(handle string) (*Agent, error) {
	if a := e.Agents[handle]; a != nil {
		return a, nil
	}
	return nil, fmt.Errorf("there is no agent %q", handle)
}

// about is an agent as each question about it has it.
func (e *Engine) about(handle string) (module.Agent, error) {
	a := e.Agents[handle]
	if a.Given == nil {
		a.Given = module.Values{}
	}
	e.def.Agent.makes(a.Given)
	settings, err := e.def.Agent.told(a.Given)
	return module.Agent{Handle: handle, Name: called(handle), Short: short(handle), Settings: settings}, err
}

// asks has the run's question be about an agent, whose own credentials it may then sign
// with, or about the company where none is named. It is an error where the engine asks
// nothing as that agent, who is off or can't sign in.
func (r *run) asks(agent string, question map[string]any) error {
	if agent == "" {
		r.def.Company.makes(r.Given)
		return nil
	}
	who, err := r.turnedOn(agent)
	if err != nil {
		return err
	}
	return r.isAbout(agent, who, question)
}

// asksOnceMore is [run.asks] for the last question about an agent whose account a person made,
// which is turned off by now or has left the company. Its secrets are what is left to sign in
// with, and the engine has no other answer about one that left.
func (r *run) asksOnceMore(agent string, question map[string]any) error {
	if agent == "" {
		return r.asks(agent, question)
	}
	who, err := r.agent(agent)
	if err != nil {
		return err
	}
	if err = errors.Join(r.def.Agent.wrong(who.Given), r.def.Agent.unsigned(who.Given)); err != nil {
		return fmt.Errorf("the engine asks for nothing as %s any more: %w", agent, err)
	}
	return r.isAbout(agent, who, question)
}

func (r *run) isAbout(agent string, who *Agent, question map[string]any) error {
	if lacks := r.def.lacks(who.Given); lacks != "" {
		return fmt.Errorf("%s has no %s yet, so nothing is done there as this agent", agent, lacks)
	}
	about, err := r.Engine.about(agent)
	if err != nil {
		return err
	}
	r.about, question["agent"] = []string{agent}, about
	return nil
}

// subject is the half of the definition that the question is about, and what was given for it.
func (r *run) subject() (of *party, given module.Values) {
	if len(r.about) == 0 {
		return &r.def.Company, r.Given
	}
	return &r.def.Agent, r.Agents[r.about[0]].Given
}

// lacks is the secret that an agent signs in with, by its name, while the program brought
// none that does. What proves its webhook does not: the engine may have made that before
// there was an account, and one that was made without a webhook has none.
func (d *definition) lacks(given module.Values) string {
	var lacks string
	for _, name := range slices.Sorted(maps.Keys(d.Agent.Keeps)) {
		switch {
		case !d.Agent.brings(name), "agent."+name == d.Webhook.Proof.Secret.at("agent"):
		case given.Has(name):
			return ""
		case lacks == "":
			lacks = name
		}
	}
	return lacks
}

// errNobody is that a program that looks as the agents has none to look as.
var errNobody = errors.New("the engine does not ask: the program looks as the agents, and none is on that can sign in")

// looksAs is the run of a question with which the program looks at something for the engine.
// It does so with the company's credentials, or where the definition has `looks_as: agents`
// with those of each agent that is on and can sign in, which the question then names. every
// is false where one that is on has no credential yet, and so might show the program more.
func (e *Engine) looksAs(do string, within time.Duration, asks map[string]any) (r *run, every bool, err error) {
	r, every = &run{Engine: e, do: do, within: within, memory: &e.memory}, true
	if e.def.Program.LooksAs == "" {
		return r, true, nil
	}
	var agents []module.Agent
	for _, handle := range slices.Sorted(maps.Keys(e.Agents)) {
		who, err := e.turnedOn(handle)
		if err != nil {
			e.t.Logf("the program does not look as %s: %v", handle, err)
			continue
		}
		if lacks := e.def.lacks(who.Given); lacks != "" {
			e.t.Logf("the program does not look as %s, which has no %s yet", handle, lacks)
			every = false
			continue
		}
		about, err := e.about(handle)
		if err != nil {
			return nil, false, err
		}
		agents, r.about = append(agents, about), append(r.about, handle)
	}
	if len(agents) == 0 {
		return nil, false, errNobody
	}
	asks["agents"] = agents
	return r, every, nil
}

// member is an agent as a question about its account has it.
func (e *Engine) member(handle string) (module.Member, error) {
	a, err := e.agent(handle)
	if err != nil {
		return module.Member{}, err
	}
	about, err := e.about(handle)
	if err = errors.Join(err, e.def.Agent.wrong(a.Given)); err != nil {
		return module.Member{}, fmt.Errorf("%s: %w", handle, err)
	}
	wants := e.wants(a)
	if err := e.def.Agent.Access.takes(wants); err != nil {
		return module.Member{}, fmt.Errorf("the company can't want this for %s: %w", handle, err)
	}
	if err := e.def.Agent.Access.lacks(wants); err != nil {
		return module.Member{}, fmt.Errorf("the company can't want this for %s: it %w", handle, err)
	}
	return module.Member{
		Agent: about, On: e.def.hasOwn(a), Access: wants, Account: a.Account, Credential: a.Credential, Applied: a.Applied, Tried: a.Tried,
		Beside: e.beside(handle),
	}, nil
}

// beside is where else among the module's products an agent is: on there, or with an
// account on record, or a create that nobody knows the end of.
func (e *Engine) beside(handle string) (all []module.Beside) {
	base := cmp.Or(e.base, e)
	family := map[string]*Engine{base.def.Name: base}
	maps.Copy(family, base.products)
	for _, name := range slices.Sorted(maps.Keys(family)) {
		if a := family[name].Agents[handle]; family[name] != e && a != nil && family[name].def.isThere(a) {
			all = append(all, module.Beside{Name: name, On: family[name].def.hasOwn(a)})
		}
	}
	return all
}

// isThere is whether the engine has anything to do with an agent's account at a connection.
func (d *definition) isThere(a *Agent) bool {
	return d.hasOwn(a) || a.Account != nil || !a.Tried.IsZero()
}

// hasOwn is whether an agent is to have an account of its own: it is on, and does not work
// as the company.
func (d *definition) hasOwn(a *Agent) bool { return !a.Off && d.as(a) != module.AsCompany }

// as is who an agent works as, and empty where the definition leaves no choice of it.
func (d *definition) as(a *Agent) module.As {
	switch use := d.Agent.Access.Company; {
	case use == "":
		return ""
	case a.As != "":
		return a.As
	case use == "default":
		return module.AsCompany
	}
	return module.AsOwn
}

// caller is an agent as a call of a tool has it, and signs whose own the program may then
// sign with. It is an error where the engine refuses each call of the agent's, whose own
// account isn't there: it never makes one as the company in its place.
func (e *Engine) caller(handle string, who *Agent) (c module.Caller, signs []string, err error) {
	as := e.def.as(who)
	switch {
	case who.As != "" && as == "" || as != "" && as != module.AsOwn && as != module.AsCompany:
		return c, nil, fmt.Errorf("%s can't work as %q: it is own or company, where agent.access.company leaves the choice", handle, who.As)
	case as == module.AsOwn && (who.Account == nil || e.def.lacks(who.Given) != ""):
		return c, nil, fmt.Errorf("the engine does not make this call: %s works with an account of its own, which isn't there yet", handle)
	}
	about, err := e.about(handle)
	if err != nil {
		return c, nil, err
	}
	c = module.Caller{Agent: about, As: as, Access: e.wants(who)}
	if as != module.AsCompany {
		return c, []string{handle}, nil
	}
	maps.DeleteFunc(c.Settings, func(name string, _ any) bool { // what is kept of an account that is turned off
		before, _, _ := strings.Cut(name, ".")
		_, kept := e.def.Agent.Keeps[before]
		return kept
	})
	return c, nil, nil
}

// wants is what the company wants an agent to have.
func (e *Engine) wants(a *Agent) module.Access {
	wants := a.Access
	if all := e.def.Agent.Access.Levels.all; wants.Level == "" && len(all) > 0 {
		wants.Level = all[0]
	}
	return wants
}

// Accounts asks what the agents have at the vendor, as the engine does again and again.
// It asks about each that the connection is turned on for, and about one that is off
// where the engine has an account on record, or a create that nobody knows the end of.
//
// What the engine does not take of an agent's account, and an agent that the program says
// nothing about, is that agent's Failed.
func (e *Engine) Accounts() (map[string]module.Account, error) {
	e.t.Helper()
	var about []string
	for handle, a := range e.Agents {
		asked := e.def.isThere(a)
		if e.def.Agent.Access.By != byProgram { // a person makes the account, and gives its credential
			asked = !a.Off && e.def.Agent.unanswered(a.Given) == nil
		}
		if asked {
			about = append(about, handle)
		}
	}
	slices.Sort(about)
	return e.look(about)
}

// look asks what these agents have.
func (e *Engine) look(about []string) (map[string]module.Account, error) {
	e.t.Helper()
	if !e.def.looks() {
		return nil, errors.New("neither agent.access nor agent.check is by: program, so the engine asks for no accounts")
	}
	all := map[string]module.Account{}
	if len(about) == 0 {
		return all, nil
	}
	members := make([]module.Member, 0, len(about))
	for _, handle := range about {
		m, err := e.member(handle)
		if err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	r := &run{Engine: e, do: "accounts", about: about, records: true, within: 90 * time.Second, memory: &e.memory}
	var answer struct {
		Agents  map[string]*module.Account `json:"agents"`
		Refused *module.Refused            `json:"refused"`
	}
	if err := r.ask(map[string]any{"agents": members}, &answer); err != nil {
		return nil, err
	}
	if answer.Refused != nil {
		return nil, e.refused(answer.Refused)
	}
	for _, handle := range slices.Sorted(maps.Keys(answer.Agents)) {
		if !slices.Contains(about, handle) {
			e.t.Logf("the engine passes over what is said of %q, whom it did not ask about", handle)
		}
	}
	for _, handle := range about {
		seen := answer.Agents[handle]
		if seen == nil {
			seen = &module.Account{Failed: "the program said nothing about its account"}
		} else if err := e.takesAccount(seen, e.Agents[handle].Account); err != nil {
			seen = &module.Account{Failed: "the program answered with an account that " + err.Error()}
		}
		all[handle] = *seen
		if seen.Failed == "" && seen.Refused == nil {
			e.Agents[handle].sees(seen)
		}
	}
	return all, nil
}

// sees records what a look found that the agent's account has.
func (a *Agent) sees(is *module.Account) {
	if a.seen = nil; is.There {
		has := is.Access
		a.seen = &has
	}
}

// The most that the engine keeps of an agent's account.
const (
	maxOf      = 500  // of a scope, and of what can be chosen
	maxOffered = 2000 // grants: AWS writes some 1,060 that an agent may be given
	maxGrants  = 100
	maxAlso    = 8
	maxRetired = 20
)

// takesAccount holds what is said of one agent to what the engine takes, and leaves of
// it what the engine reads. known is the account on record.
func (e *Engine) takesAccount(a *module.Account, known *module.Known) error {
	switch {
	case a.Refused != nil:
		if !isRefusal(e.refused(a.Refused)) {
			return errors.New("is refused without a word about why")
		}
		*a = module.Account{Refused: a.Refused}
		return nil
	case a.Failed != "":
		*a = module.Account{Failed: e.shown(a.Failed, maxSaid)}
		return nil
	case !a.There:
		*a = module.Account{}
		return nil
	case !isName(a.ID):
		return errors.New("has no id")
	case known != nil && known.ID != a.ID && e.def.Agent.Access.By == byProgram:
		return fmt.Errorf("is %s, and the one it made is %s", a.ID, known.ID)
	case len(a.Also) > maxAlso, !areNames(a.Also):
		return fmt.Errorf("has more than %d other ids, or one that is no id", maxAlso)
	case a.Credential != "" && a.Credential != module.Good && a.Credential != module.Gone:
		return fmt.Errorf("has a credential that is %q, and one is %s or %s", a.Credential, module.Good, module.Gone)
	case len(a.Retired) > maxRetired:
		return fmt.Errorf("has more than %d credentials that are in use no longer", maxRetired)
	}
	a.Name = e.shown(a.Name, maxFact)
	for i := range a.Retired {
		if a.Retired[i].Label = e.shown(a.Retired[i].Label, maxFact); a.Retired[i].Label == "" {
			return errors.New("has a credential that is in use no longer, and that has no label")
		}
	}
	for key, level := range a.Ceiling {
		if _, there := e.def.Agent.Access.Permissions[key]; !there {
			delete(a.Ceiling, key)
		} else if !isLevel(level) {
			return fmt.Errorf("is registered with %q at %q, which is no level", key, level)
		}
	}
	return e.def.Agent.Access.takes(a.Access)
}

// access is what an agent can be given, and who gives it.
type access struct {
	By     string
	Levels levels

	// Company is where an agent may also work as the company: "default" where it does
	// unless somebody chose its own account, "allowed" where somebody has to choose that.
	Company string

	// Permissions are what an agent is given one by one, in place of levels.
	Permissions map[string]permission

	// Always is what each agent has beside those.
	Always map[string]module.PermissionLevel

	Scope   yaml.Node
	Grants  yaml.Node
	Rotates bool
	Changes map[string]yaml.Node
	Trips   trips
}

// given is what a place names of what an agent was given: `permissions`, `scope` for all the
// entries of that, `scope.` and a part that its pattern names for that of each, and
// `scope.first` for the one that a person named first. It is false for any other place.
//
// WHAT AN AGENT WAS NOT GIVEN IS NEVER LEFT TO THE VENDOR: a request that names no permission,
// or none of what the agent is narrowed to, is one for all there are.
func (a *access) given(place string, of *Agent) (v any, is bool, err error) {
	name, part, _ := strings.Cut(place, ".")
	first := place == "scope.first"
	switch {
	case first, name == "permissions" && len(a.Permissions) > 0, name == "scope" && !a.Scope.IsZero():
	default:
		return nil, false, nil
	}
	var narrows struct {
		Required bool
		Shape    *shape
	}
	if a.Scope.Kind == yaml.MappingNode {
		if err := a.Scope.Decode(&narrows); err != nil {
			return nil, true, fmt.Errorf("agent.access.scope: %w", err)
		}
	}
	if of == nil {
		of = &Agent{}
	}
	levels, scope := of.Permissions, of.Scope
	if a.By == byProgram {
		levels, scope = of.within(narrows.Required)
	}
	lacks := missing("agent." + place)
	switch {
	case first && !narrows.Required: // THE ENGINE TAKES A DEFINITION WITH IT only where every agent has to name one
		return nil, true, errors.New("{agent.scope.first} takes an agent.access.scope with required: true")
	case first && len(scope) == 0:
		return nil, true, nil
	case first:
		return scope[0], true, nil
	case len(of.Scope) > 0 && len(scope) == 0:
		return nil, true, lacks
	case name == "permissions":
		all := map[string]any{}
		for _, some := range []map[string]module.PermissionLevel{a.Always, levels} {
			for key, level := range some {
				if isLevel(level) {
					all[key] = string(level)
				}
			}
		}
		if len(all) == 0 {
			return nil, true, lacks
		}
		return all, true, nil
	case len(scope) == 0 && narrows.Required:
		return nil, true, lacks
	case len(scope) == 0:
		return nil, true, nil
	}
	all := make([]any, 0, len(scope))
	for _, entry := range scope {
		all = append(all, cmp.Or(narrows.Shape.part(entry, part), any(entry)))
	}
	return all, true, nil
}

// within is what a credential of the agent's is asked for with: of all that the company wants
// for it, what its account had when it was last looked at. A vendor refuses one that is for
// more, all of it. An account that nobody has seen yet is asked for as wanted.
func (a *Agent) within(required bool) (levels map[string]module.PermissionLevel, scope []string) {
	if a.seen == nil {
		return a.Permissions, a.Scope
	}
	levels = map[string]module.PermissionLevel{}
	for key, level := range a.Permissions {
		levels[key] = level.Lower(a.seen.Permissions[key])
	}
	if len(a.seen.Scope) == 0 && !required { // which reaches everything
		return levels, a.Scope
	}
	for _, entry := range a.Scope {
		if slices.ContainsFunc(a.seen.Scope, func(has string) bool { return strings.TrimSpace(has) == strings.TrimSpace(entry) }) {
			scope = append(scope, entry)
		}
	}
	return levels, scope
}

// permission is one of them. Only is write for one that nobody has for reading, and Needs
// what it does nothing without.
type permission struct {
	Only  module.PermissionLevel
	Needs map[string]module.PermissionLevel
}

func isLevel(l module.PermissionLevel) bool { return l == module.Read || l == module.Write }

// lacks is the need of a permission that what the company wants does not have. An account
// may lack one: the vendor gave less.
func (a *access) lacks(wants module.Access) error {
	for _, key := range slices.Sorted(maps.Keys(wants.Permissions)) {
		needs := a.Permissions[key].Needs
		for _, need := range slices.Sorted(maps.Keys(needs)) {
			if !wants.Permissions[need].Has(needs[need]) {
				return fmt.Errorf("has the permission %q, which needs %q at %q", key, need, needs[need])
			}
		}
	}
	return nil
}

// levels are the definition's, or those that the program lists.
type levels struct {
	listed bool
	all    []string
}

func (l *levels) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		l.listed = n.Value == byProgram
		return nil
	}
	var all []option
	err := n.Decode(&all)
	for _, one := range all {
		l.all = append(l.all, one.Value)
	}
	return err
}

// has is whether there is such a level, or can be one that the program lists.
func (l *levels) has(level string) bool {
	return slices.Contains(l.all, level) || l.listed && isName(level)
}

// takes holds what an agent may do to the definition.
func (a *access) takes(is module.Access) error {
	switch {
	case is.Level != "" && !a.Levels.has(is.Level):
		return fmt.Errorf("has the level %q, and the definition has no such level", is.Level)
	case len(is.Permissions) > 0 && len(a.Permissions) == 0:
		return errors.New("has permissions, and the definition gives none one by one")
	case len(is.Scope) > 0 && a.Scope.IsZero():
		return errors.New("is narrowed to a scope, and the definition has none")
	case len(is.Grants) > 0 && a.Grants.IsZero():
		return errors.New("has grants, and the definition has none")
	case len(is.Scope) > maxOf, len(is.Grants) > maxGrants:
		return fmt.Errorf("has a scope of %d and %d grants, and the engine keeps %d and %d", len(is.Scope), len(is.Grants), maxOf, maxGrants)
	case !areNames(is.Scope):
		return errors.New("has something in its scope that is no name")
	}
	for _, key := range slices.Sorted(maps.Keys(is.Permissions)) {
		switch p, there := a.Permissions[key]; {
		case !there:
			return fmt.Errorf("has the permission %q, and the definition has no such one", key)
		case !isLevel(is.Permissions[key]), p.Only != "" && is.Permissions[key] != p.Only:
			return fmt.Errorf("has the permission %q at %q, and the definition has no such level of it", key, is.Permissions[key])
		}
	}
	for _, g := range is.Grants {
		if !isName(g.Permission) || len(g.Scope) > maxOf || !areNames(g.Scope) {
			return errors.New("has a grant without the permission's name, or with a scope that is none")
		}
	}
	return nil
}

// changes are all that the engine asks for, which of them take something away, and which
// end with the agent having something to sign in with.
var (
	changes   = []string{"create", "enable", "level", "scope", "grants", "mint", "disable", "revoke", "remove", "rotate", "retire"}
	takesAway = []string{"disable", "revoke", "remove"}
	brings    = []string{"create", "enable", "mint", "rotate"}
)

// steps is how many steps a change has, and an error for one that the engine never asks
// for with this definition.
func (p *party) steps(change string) (int, error) {
	a, brings := &p.Access, p.credential != ""
	never := map[string]bool{
		"level": !a.Levels.listed && len(a.Levels.all)+len(a.Permissions) == 0, "scope": a.Scope.IsZero(), "grants": a.Grants.IsZero(),
		"mint": !brings, "revoke": !p.revokes(p.credential), "retire": !brings, "rotate": !brings || !a.Rotates,
	}
	switch {
	case a.By != byProgram:
		return 0, errors.New("agent.access is not by: program, so the engine asks for no change")
	case !slices.Contains(changes, change):
		return 0, fmt.Errorf("%q is no change: one is %s", change, strings.Join(changes, ", "))
	case never[change]:
		return 0, fmt.Errorf("the engine never asks for %q with this definition, which has nothing that it changes", change)
	}
	if all, said := a.Changes[change]; said && all.Kind == yaml.SequenceNode {
		return len(all.Content), nil
	}
	return 1, nil
}

// Change has the program make a change to an agent's account, one step after the other,
// and gives back what each step answered. It looks first, as the engine does, and keeps
// what came of each step in the [Agent]. The changes are create, enable, level, scope,
// grants, mint, disable, revoke, remove, rotate and retire.
//
// A step that waits for a person is the last one, and no error. Where it waits for a trip,
// [Engine.Trip] and [Engine.TripBack] are how somebody goes on it. With an error come the
// answers that there are by then, and with a refusal that step's as well.
func (e *Engine) Change(agent, change string) ([]module.ChangeAnswer, error) {
	e.t.Helper()
	steps, err := e.def.Agent.steps(change)
	if err != nil {
		return nil, err
	}
	a, err := e.agent(agent)
	if err != nil {
		return nil, err
	}
	if err = e.def.Agent.unanswered(a.Given); err != nil && !slices.Contains(takesAway, change) {
		return nil, fmt.Errorf("the engine waits for somebody to answer for %s: %w", agent, err)
	}
	if len(e.def.Agent.Access.Trips) > 0 && e.Addresses.Back == "" && slices.Contains(brings, change) {
		return nil, errNoWayBack
	}
	seen, err := e.look([]string{agent})
	if err != nil {
		return nil, err
	}
	have := seen[agent]
	switch {
	case have.Refused != nil:
		return nil, have.Refused
	case have.Failed != "":
		return nil, fmt.Errorf("the engine changes nothing for %s, whose account it can't read: %s", agent, have.Failed)
	case have.There && change == "create":
		return nil, fmt.Errorf("the engine makes no second account, and %s has %s", agent, have.ID)
	case !have.There && change != "create":
		return nil, fmt.Errorf("the engine has nothing to change: %s has no account", agent)
	}
	e.records(a, &have)

	c := &changing{Engine: e, a: a, handle: agent, change: change, steps: steps, began: a.Credential, signsIn: a.Given.Has(e.def.Agent.credential)}
	if have.There {
		c.have = &have
	}
	defer func() { a.settled = later(a.settled, c.settled) }()
	for step := range steps {
		answer, err := c.step(step)
		if answer != nil {
			c.did = append(c.did, *answer)
		}
		if err != nil || answer.Waits != nil {
			return c.did, err
		}
	}
	a.applied(change, e.wants(a))
	return c.did, nil
}

// records takes over what a look found: an account that the engine did not know, something
// it signs in with that no change has made, and that one it knew is gone, with what it kept
// of that.
func (e *Engine) records(a *Agent, have *module.Account) {
	switch {
	case have.There && a.Account == nil:
		a.Account = &module.Known{ID: have.ID, Name: have.Name, Also: have.Also}
	case !have.There && a.Account != nil:
		e.forgets(a)
	}
	if have.There {
		e.finds(a)
	}
	a.Tried = time.Time{} // whatever came of a create is known now
}

// finds puts on record what an agent signs in with that no change has made, which a person
// brought back from a trip, and is whether there was such a thing.
func (e *Engine) finds(a *Agent) bool {
	name := e.def.Agent.credential
	found := name != "" && a.Credential == nil && a.Given.Has(name)
	if found {
		a.Credential = &module.Credential{Since: time.Now().UTC()}
	}
	return found
}

// forgets is an account that is gone.
func (e *Engine) forgets(a *Agent) {
	a.Account, a.Credential, a.seen = nil, nil, nil
	for name := range e.def.Agent.Keeps {
		if e.def.Agent.brings(name) {
			delete(a.Given, name)
		}
	}
}

// applied is what the agent was given with a change that is done, and what its account has by
// that.
func (a *Agent) applied(change string, wants module.Access) {
	a.Applied, a.seen = after(change, a.Applied, wants), after(change, a.seen, wants)
}

// after is what an account that had has has of what is wanted, once that change is done.
func after(change string, has *module.Access, wants module.Access) *module.Access {
	now := module.Access{}
	if has != nil {
		now = *has
	}
	wants.Permissions, wants.Scope = maps.Clone(wants.Permissions), slices.Clone(wants.Scope) // which a test may change where they stand
	switch change {
	case "create", "enable":
		now = wants
	case "level":
		now.Level, now.Permissions = wants.Level, wants.Permissions
	case "scope":
		now.Scope = wants.Scope
	case "grants":
		now.Grants = wants.Grants
	default:
		return has
	}
	return &now
}

// later is the later of the two.
func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// changing is a change on its way.
type changing struct {
	*Engine
	a      *Agent
	handle string
	change string
	steps  int
	have   *module.Account
	did    []module.ChangeAnswer

	// began is the credential from before the change. Each step is told that one, or a
	// step that deletes it would delete the new one.
	began *module.Credential

	signsIn bool      // whether the agent had something to sign in with before
	kept    []string  // what of the agent's the change has brought by now
	settled time.Time // when the vendor is done with the steps that there were
}

// step has the program take one step, and records what came of it. It has no answer where
// the program gave none.
func (c *changing) step(step int) (*module.ChangeAnswer, error) {
	c.t.Helper()
	m, err := c.member(c.handle)
	if err != nil {
		return nil, err
	}
	m.Credential = c.began
	before := make([]module.ChangeAnswer, 0, len(c.did))
	for _, d := range c.did {
		before = append(before, module.ChangeAnswer{ID: d.ID, Name: d.Name, Also: d.Also, Off: d.Off, Gone: d.Gone, Made: d.Made})
	}
	question := c.addresses(c.handle)
	maps.Copy(question, map[string]any{"change": c.change, "step": step, "steps": c.steps, "agent": m, "before": before})
	if c.have != nil {
		question["have"] = c.have
	}
	creates := c.change == "create" && c.a.Account == nil
	if creates {
		c.a.Tried = time.Now().UTC()
	}

	r := &run{Engine: c.Engine, do: "change", about: []string{c.handle}, writes: true, keeping: true, records: true, within: time.Minute, memory: &c.memory}
	var answer struct {
		module.ChangeAnswer
		Settles string          `json:"settles"`
		Refused *module.Refused `json:"refused"`
	}
	err = r.ask(question, &answer)
	if err == nil {
		err = c.takesStep(&answer.ChangeAnswer, answer.Settles, answer.Refused != nil)
	}
	if creates && (err == nil || !r.wrote.Load()) {
		c.a.Tried = time.Time{}
	}
	c.kept = append(c.kept, r.kept...)
	if slices.Contains(r.kept, c.def.Agent.credential) {
		c.a.Credential = &module.Credential{Since: time.Now().UTC()}
	}
	if err != nil {
		return nil, err
	}
	did := &answer.ChangeAnswer
	if did.Settles > 0 {
		c.settled = later(c.settled, time.Now().Add(did.Settles))
	}
	if did.ID != "" && c.a.Account == nil {
		c.a.Account = &module.Known{ID: did.ID, Name: did.Name, Also: did.Also}
	}
	if slices.Contains(r.kept, c.def.Agent.credential) {
		c.a.Credential.ID = did.Made
	}
	switch {
	case answer.Refused != nil:
		return did, c.refused(answer.Refused)
	case did.Waits != nil:
		return did, nil
	}
	last := step == c.steps-1
	for name := range c.def.Agent.Keeps {
		dead := slices.Contains(did.Dead, name) || last && c.change == "revoke" && c.def.Agent.revokes(name)
		if dead && !slices.Contains(c.kept, name) { // else a new one stands where the dead one stood
			if delete(c.a.Given, name); name == c.def.Agent.credential {
				c.a.Credential = nil
			}
		}
	}
	if did.Gone {
		c.forgets(c.a)
	}
	if last {
		return did, c.short()
	}
	return did, nil
}

// short is what a change that says it is done has not brought.
func (c *changing) short() error {
	if c.change == "create" && c.a.Account == nil {
		return errors.New("the program says that it made the account, and no step said which one it is")
	}
	name := c.def.Agent.credential
	switch makes := slices.Contains(brings, c.change) && (c.change != "enable" || !c.signsIn); {
	case !makes, name == "", slices.Contains(c.kept, name):
		return nil
	case len(c.def.Agent.Access.Trips) > 0 && c.finds(c.a): // somebody brought it while the change waited for them
		return nil
	}
	return fmt.Errorf("the program says that the change is done, and no request has kept agent.%s, which the agent signs in with", name)
}

// takesStep holds a step's answer to what the engine takes.
func (c *changing) takesStep(a *module.ChangeAnswer, settles string, refused bool) error {
	switch {
	case a.ID != "" && !isName(a.ID), a.Made != "" && !isName(a.Made), len(a.Also) > maxAlso, !areNames(a.Also):
		return untaken("it has an id that is none, or more than %d of them", maxAlso)
	case a.Waits != nil && refused:
		return untaken("it waits for a person, and is refused as well")
	}
	for _, name := range a.Dead {
		if c.def.Agent.Keeps[name].By != byProgram {
			return untaken("%q can't be dead: the program brings no such value of an agent's", name)
		}
	}
	if settles != "" {
		took, err := time.ParseDuration(settles)
		if err != nil || took < 0 || took > time.Hour {
			return untaken("it settles in %q, and the most is an hour", settles)
		}
		a.Settles = took
	}
	if w := a.Waits; w != nil {
		switch w.For = c.shown(w.For, maxSaid); {
		case w.For == "":
			return untaken("it waits for a person, and does not say what for")
		case w.Trip != "" && !slices.Contains(c.def.Agent.Access.Trips, w.Trip):
			return untaken("it waits for the trip %q, which the definition has not", w.Trip)
		case w.Trip != "" && w.URL != "":
			return untaken("it waits for a trip, and sends the person to an address of its own as well")
		}
		w.URL = c.link(w.URL)
	}
	a.Name, a.Did = c.shown(a.Name, maxFact), c.shown(a.Did, maxSaid)
	return nil
}
