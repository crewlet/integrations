package moduletest

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Program is one that answers a question, as a [module.Program] does. Another one can
// run a program that is no Go of this process, over its two pipes.
type Program interface {
	Answer(ctx context.Context, in io.Reader, out io.Writer) error
}

// Engine plays the engine for one connection to a module, one question at a time.
type Engine struct {
	// Given is what the company gave, by the definition's name for each: its answers in
	// the connection's form, and what the engine keeps for it. A secret stands here as
	// it is, since requests are signed with it. The program is told that there is one.
	//
	// What the definition has `issued:` by a request is fetched from the vendor. One that
	// stands here is used as it is, and then the test sees nothing of the fetch. One with
	// `parts:` has a name for each, such as `session.key`.
	//
	// What a person signs in for (`sign_in:`) is the token that the engine has by that now.
	// Leave it out for a company where nobody signed in. This kit renews none, so another
	// token here is another sign-in.
	Given module.Values

	// Agents are the company's, by their handles.
	Agents map[string]*Agent

	// Spend is what the company lets them spend, by the id of each ad account. The engine
	// makes no call of [module.ClassSpend] in one that is not here.
	Spend map[string]Limits

	// Addresses are the company's Crewlet's own, as [module.Addresses] has them. [New] makes
	// them up. One that is empty is one that Crewlet can't be reached at. Where
	// `webhook.address` has agent, each agent's stands under Webhook, by its handle.
	Addresses module.Addresses

	t       testing.TB
	def     *definition
	program Program
	vendor  http.Handler
	memory  memory
	held    map[string]*held // what the engine fetches, by its place, and the agent before one of its own

	// products play the connections to the module's products, by their names, and base the
	// one that a product's rests on.
	products map[string]*Engine
	base     *Engine

	// mu is held in a run, where Given, Agents, the memory or what is fetched is used. A
	// product's is that of its base, which fetches for it.
	mu *sync.Mutex
}

// New plays the engine for the program of the definition in file, a module.yaml. The
// vendor answers its requests. The files of the module's products stand in the folder
// products beside it.
func New(t testing.TB, file string, program Program, vendor http.Handler) *Engine {
	t.Helper()
	def, err := readModule(file)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if p, is := program.(module.Program); is {
		if err := def.fits(p); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	e := newEngine(t, def, program, vendor)
	e.products = map[string]*Engine{}
	for name, of := range def.products {
		e.products[name] = newEngine(t, of, program, vendor)
		e.products[name].base, e.products[name].mu = e, e.mu
	}
	return e
}

func newEngine(t testing.TB, def *definition, program Program, vendor http.Handler) *Engine {
	const at = "https://crewlet.example.com"
	return &Engine{
		Given: module.Values{}, Agents: map[string]*Agent{}, Spend: map[string]Limits{}, t: t, def: def, program: program, vendor: vendor, held: map[string]*held{}, mu: &sync.Mutex{},
		Addresses: module.Addresses{Back: at + "/trips/" + def.Name, Webhook: at + "/webhooks/" + def.Name},
	}
}

// Product plays the engine for the company's connection to one of the module's products,
// by its name in the definition. It is an engine like this one, with answers, agents and
// limits of its own, and asks the same program. This one is its base, whose [Engine.Given]
// is what `{base.…}` stands for there, and what it fetches it fetches for all of them.
func (e *Engine) Product(name string) *Engine {
	e.t.Helper()
	of := e.products[name]
	if of == nil {
		e.t.Fatalf("the definition of %s has no product %q", e.def.Name, name)
	}
	return of
}

// companys is what the company gave for one of the definition's halves that are its own:
// at this connection, or at the one that a product's rests on.
func (e *Engine) companys(of *party) module.Values {
	if e.base != nil && of == &e.base.def.Company {
		return e.base.Given
	}
	return e.Given
}

// fits is whether a program has a handler for each thing that the definition says it
// does, and for nothing else, and so has the program of each of its products.
func (d *definition) fits(p module.Program) error {
	var all []error
	one := func(asked, has bool, where, handler string) {
		switch {
		case asked && !has:
			all = append(all, fmt.Errorf("%s is by: program, and the program has no %s", where, handler))
		case !asked && has:
			all = append(all, fmt.Errorf("the program has %s, and %s is not by: program", handler, where))
		}
	}
	each := func(where, handler string, asked, has []string) {
		for _, name := range slices.Compact(slices.Sorted(slices.Values(slices.Concat(asked, has)))) {
			one(slices.Contains(asked, name), slices.Contains(has, name), strings.Replace(where, "*", name, 1), strings.Replace(handler, "*", strconv.Quote(name), 1))
		}
	}
	one(d.Company.Check.By == byProgram, p.Company != nil, "company.check", "Company")
	one(slices.ContainsFunc(slices.Collect(maps.Values(d.Company.Settings)), func(s setting) bool { return s.Run != nil }),
		p.Draw != nil, "a run in company.settings", "Draw")
	one(d.Webhook.Register.By == byProgram, p.Webhook != nil, "webhook.register", "Webhook")
	one(d.Webhook.Missed.By == byProgram, p.Missed != nil, "webhook.missed", "Missed")
	one(d.Webhook.Missed.By == byProgram, p.Resend != nil, "webhook.missed", "Resend")
	one(d.Webhook.fetches(), p.Fetch != nil, "an event's fetch", "Fetch")
	one(d.looks(), p.Accounts != nil, "agent.access or agent.check", "Accounts")
	one(d.offers(), p.Options != nil, "what agent.access or spend has to choose from", "Options")
	one(d.Agent.Access.By == byProgram, p.Change != nil, "agent.access", "Change")
	one(len(d.Agent.Access.Trips) > 0, p.Trip != nil, "agent.access.trips", "Trip")
	one(len(d.Agent.Access.Trips) > 0, p.TripBack != nil, "agent.access.trips", "TripBack")
	one(d.Jobs.Chat.threads(), p.ChatThread != nil, "jobs.chat.thread", "ChatThread")
	one(d.Jobs.Tracker.says(), p.TrackerProjects != nil, "jobs.tracker", "TrackerProjects")
	one(d.Jobs.Knowledge != nil, p.Knowledge.Search != nil, "jobs.knowledge", "Knowledge.Search")
	one(d.Jobs.Knowledge != nil, p.Knowledge.Pages != nil, "jobs.knowledge", "Knowledge.Pages")
	one(d.Jobs.Knowledge != nil, p.Knowledge.Read != nil, "jobs.knowledge", "Knowledge.Read")
	one(d.Jobs.Knowledge != nil, p.Knowledge.Spaces != nil, "jobs.knowledge", "Knowledge.Spaces")
	var reads, holds []string
	for name, c := range p.Checks {
		if c.Read != nil {
			reads = append(reads, name)
		}
		if c.Holds != nil {
			holds = append(holds, name)
		}
	}
	each("checks.*", "Checks[*].Read", named(d.Checks, func(c *check) bool { return c.By == byProgram }), reads)
	each("checks.*.holds", "Checks[*].Holds", named(d.Checks, func(c *check) bool { return c.holdsBy() == byProgram }), holds)
	each("atlas.parts.*", "Atlas[*]", named(d.Atlas.Parts, func(a *atlasPart) bool { return a.By == byProgram }),
		named(p.Atlas, func(a module.AtlasPart) bool { return a != nil }))
	tools := slices.AppendSeq(slices.AppendSeq(slices.Collect(maps.Keys(d.Tools)), maps.Keys(p.Tools)), maps.Keys(p.Plans))
	slices.Sort(tools)
	for _, name := range slices.Compact(tools) {
		t, tool, plan := d.Tools[name], p.Tools[name] != nil, p.Plans[name] != nil
		is := t != nil && t.By == byProgram
		switch asks := is && t.Asks != nil; {
		case asks && tool:
			all = append(all, fmt.Errorf("tools.%s has asks, so the program plans it: its handler stands in Plans, and not in Tools", name))
		case is && !asks && plan:
			all = append(all, fmt.Errorf("tools.%s has no asks, so the program makes the call itself: its handler stands in Tools, and not in Plans", name))
		default:
			one(is && !asks, tool, "tools."+name, fmt.Sprintf("Tools[%q]", name))
			one(asks, plan, "tools."+name, fmt.Sprintf("Plans[%q]", name))
		}
	}
	hosts := d.Jobs.CodeHost != nil && d.Jobs.CodeHost.By == byProgram
	for _, c := range []struct {
		name       string
		has, files bool
	}{
		{"Change", p.Code.Change != nil, false}, {"Checks", p.Code.Checks != nil, false}, {"Contains", p.Code.Contains != nil, false},
		{"Merge", p.Code.Merge != nil, false}, {"Repositories", p.Code.Repositories != nil, false}, {"Branches", p.Code.Branches != nil, false},
		{"Commit", p.Code.Commit != nil, true}, {"Files", p.Code.Files != nil, true}, {"File", p.Code.File != nil, true},
	} {
		switch said := hosts && d.Jobs.CodeHost.Files; {
		case !hosts || !c.files:
			one(hosts, c.has, "jobs.code_host", "Code."+c.name)
		case said && !c.has:
			all = append(all, fmt.Errorf("jobs.code_host says files: true, and the program has no Code.%s", c.name))
		case !said && c.has:
			all = append(all, fmt.Errorf("the program has Code.%s, and jobs.code_host does not say files: true", c.name))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(d.products)) {
		if err := d.products[name].fits(p.Products[name]); err != nil {
			all = append(all, fmt.Errorf("products/%s.yaml and the program's Products[%q]: %w", name, name, err))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.Products)) {
		if d.products[name] == nil {
			all = append(all, fmt.Errorf("the program has Products[%q], and %s has no such product", name, d.Name))
		}
	}
	return errors.Join(all...)
}

// named are the names under which of has something that is so.
func named[T any](of map[string]T, is func(T) bool) (names []string) {
	for name, one := range of {
		if is(one) {
			names = append(names, name)
		}
	}
	return names
}

// Company asks whether what the company gave works, as the engine does again and again.
// What the program finds is then in [Engine.Given]. With test it only looks, as for a
// person who tries what stands in the form. That form has no test where the definition has a
// value with `next:`, since the test would use up what it is fetched with.
func (e *Engine) Company(test bool) (module.CompanyAnswer, error) {
	e.t.Helper()
	r := &run{Engine: e, do: "company", writes: true, keeping: true, within: 2 * time.Minute, memory: &e.memory}
	if test {
		r = &run{Engine: e, do: "company", within: time.Minute, memory: &memory{}}
		if len(e.def.spends()) > 0 {
			return module.CompanyAnswer{}, errors.New("the engine does not ask this: the form has no test, which would use up what works once")
		}
	}
	if err := r.tries(); err != nil {
		return module.CompanyAnswer{}, err
	}
	var answer struct {
		module.CompanyAnswer
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(map[string]any{"test": test}, &answer); err != nil {
		return module.CompanyAnswer{}, err
	}
	if err := e.takes(&answer.CompanyAnswer); err != nil {
		return module.CompanyAnswer{}, err
	}
	if answer.Refused != nil {
		return module.CompanyAnswer{}, e.refused(answer.Refused)
	}
	if !test {
		maps.Copy(e.Given, asValues(answer.Keep))
	}
	return answer.CompanyAnswer, nil
}

// asValues are ids and names as they stand among what was given.
func asValues(kept map[string]string) module.Values {
	all := module.Values{}
	for name, value := range kept {
		all[name] = value
	}
	return all
}

// Tool is an agent's call of a tool, and what the agent reads of the answer. One that has
// `asks` in the definition is for [Engine.Plan] and [Engine.Allow].
func (e *Engine) Tool(agent, tool string, args map[string]any) (string, error) {
	e.t.Helper()
	question, signs, _, err := e.calls(agent, tool, args, false)
	if err != nil {
		return "", err
	}
	r := &run{Engine: e, do: "tool", about: signs, writes: e.def.Tools[tool].Writes, within: time.Minute, memory: &e.memory}
	var answer struct {
		Output  jsontext.Value  `json:"output"`
		Refused *module.Refused `json:"refused"`
	}
	if err = r.ask(question, &answer); err != nil {
		return "", err
	}
	if answer.Refused != nil {
		return "", e.refused(answer.Refused)
	}
	output := string(answer.Output)
	if words := ""; jsonv2.Unmarshal(answer.Output, &words) == nil { // null is no words
		output = words
	}
	if all := []rune(output); len(all) > maxOutput {
		e.t.Logf("%s says %d characters, and the agent reads the first %d", tool, len(all), maxOutput)
		output = string(all[:maxOutput])
	}
	return output, nil
}

// calls is an agent's call of a tool as the program is asked about it, with the files that
// it gives, whose own it may sign with, and an error where the engine would not ask. plans
// is whether it is to be planned.
func (e *Engine) calls(agent, tool string, args map[string]any, plans bool) (question map[string]any, signs []string, files map[string]File, err error) {
	def := e.def.Tools[tool]
	switch {
	case def == nil:
		return nil, nil, nil, fmt.Errorf("the definition has no tool %q", tool)
	case def.By != byProgram:
		return nil, nil, nil, fmt.Errorf("the tool %q is a request of the definition's, so the engine does not ask the program for it. %s", tool, tries)
	case def.Asks != nil && !plans:
		return nil, nil, nil, fmt.Errorf("the tool %q has asks, so the program plans it and the engine makes it: Engine.Plan is what it would change, and Engine.Allow has it made", tool)
	case def.Asks == nil && plans:
		return nil, nil, nil, fmt.Errorf("the tool %q has no asks, so nobody plans it or allows it: Engine.Tool makes the call", tool)
	}
	who, err := e.turnedOn(agent)
	if err != nil {
		return nil, nil, nil, err
	}
	if !e.has(who, def) {
		return nil, nil, nil, fmt.Errorf("the engine does not make this call: %s has the level %q, and the tool %q is there from %q on", agent, e.wants(who).Level, tool, def.From)
	}
	caller, signs, err := e.caller(agent, who)
	if err != nil {
		return nil, nil, nil, err
	}
	files, heard, err := def.files(args)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("the engine does not make this call: %w", err)
	}
	text, err := jsonv2.Marshal(heard)
	if err != nil {
		return nil, nil, nil, err
	}
	var plain map[string]any
	if err = jsonv2.Unmarshal(text, &plain); err != nil {
		return nil, nil, nil, err
	}
	if err = def.amiss(plain); err != nil {
		return nil, nil, nil, fmt.Errorf("the engine does not make this call: %w", err)
	}
	return map[string]any{"tool": tool, "args": plain, "agent": caller}, signs, files, nil
}

// turnedOn is an agent that the connection is on for, with all it takes to be used.
func (e *Engine) turnedOn(handle string) (*Agent, error) {
	who, err := e.agent(handle)
	if err != nil {
		return nil, err
	}
	if who.Off {
		return nil, fmt.Errorf("the connection is turned off for %s, so nothing is done there as this agent", handle)
	}
	if e.def.as(who) == module.AsCompany { // what an agent is asked is for an account of its own
		return who, nil
	}
	if err = errors.Join(e.def.Agent.wrong(who.Given), e.def.Agent.unanswered(who.Given)); err != nil {
		return nil, fmt.Errorf("the engine does not turn %s on: %w", handle, err)
	}
	return who, nil
}

// has is whether an agent's level has a tool. The levels stand in the definition from the
// least to the most, and a tool that names none is from before the first.
func (e *Engine) has(who *Agent, t *tool) bool {
	levels := e.def.Agent.Access.Levels.all
	return slices.Index(levels, e.wants(who).Level) >= slices.Index(levels, t.From)
}

// tries is where the definition's own part is seen, which this kit does not play.
const tries = "`crewlet module try` shows what the definition does alone"

const (
	// maxOutput is how much an agent reads of what a tool says, in characters.
	maxOutput = 24_000

	// maxAsked is how much one run asks for in all.
	maxAsked = 10_000
)

// called is a name for the agent with this handle.
func called(handle string) string {
	return strings.ToUpper(handle[:min(1, len(handle))]) + handle[min(1, len(handle)):]
}

// run is one question, and what the engine does for the program that answers it.
type run struct {
	*Engine
	do      string
	about   []string        // the agents whose question it is, none for the company's
	writes  bool            // whether a request may change something at the vendor
	own     bool            // whether one that does has to be signed with the agent's own
	alone   bool            // whether every one has to be
	keeping bool            // whether what a request brings is kept
	told    string          // the place of the one secret that a body may have, if any
	files   map[string]File // those that a body may have, by the argument of the call; nil where it may have none
	from    []string        // what alone is told of the company, and then no request may go out
	within  time.Duration
	memory  *memory
	records bool              // whether what it finds of an agent's account lasts, so that a no which is none yet is a failure
	brought []string          // the secrets that requests have brought
	kept    []string          // the names of an agent's own that they have
	nothing map[*held]nothing // the values that no fetch has brought

	asked atomic.Int64
	wrote atomic.Bool // whether something may have changed at the vendor
}

// ask has the program answer the question, and reads what it says into answer.
func (r *run) ask(question map[string]any, answer any) error {
	r.t.Helper()
	company, err := r.setUp(r.from != nil)
	if err != nil {
		return fmt.Errorf("the engine asks nothing yet: %w", err)
	}
	name, with := r.def.Name, fmt.Sprint(r.Given)
	if r.base != nil {
		var base module.Values
		if base, err = r.base.setUp(false); err != nil {
			return fmt.Errorf("the engine asks nothing yet, as the connection to %s is not set up: %w", r.base.def.Name, err)
		}
		question["product"], question["base"] = name, base
		name, with = r.base.def.Name, with+fmt.Sprint(r.base.Given)
	}
	if r.from != nil {
		only(company, r.from)
	}
	now := time.Now().UTC()
	maps.Copy(question, map[string]any{
		"do": r.do, "now": now, "until": now.Add(r.within), "module": map[string]string{"name": name, "version": r.def.Version},
		"connection": r.def.Name, "company": company,
	})
	text, err := jsonv2.Marshal(question)
	if err != nil {
		return err
	}
	if r.memory.with != with {
		*r.memory = memory{with: with} // what was learnt with other answers is forgotten
	}

	ctx, cancel := context.WithTimeout(r.t.Context(), r.within)
	defer cancel()
	t := newTalk(ctx, r, text)
	ended := make(chan error, 1)
	go func() { ended <- r.program.Answer(ctx, t, t) }()
	why := fmt.Errorf("the program has no answer after %s", r.within)
	select {
	case <-t.over:
	case <-ctx.Done():
	case err := <-ended:
		why = fmt.Errorf("the program ended without an answer: %w", cmp.Or(err, errors.New("it wrote nothing more")))
	}
	t.mu.Lock()
	t.ends(nil, why)
	t.mu.Unlock()
	cancel()
	t.doing.Wait()
	if t.err != nil {
		return t.err
	}
	if err := jsonv2.Unmarshal(t.answer, answer, jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("the engine does not take the answer: %w", plain(err))
	}
	return nil
}

// setUp is what the company gave at a connection, as a question says it, and why the
// connection can't be used yet. While somebody types, not every answer is there.
func (e *Engine) setUp(typing bool) (module.Values, error) {
	err := e.def.Company.wrong(e.Given)
	if !typing {
		err = errors.Join(err, e.def.Company.unanswered(e.Given))
	}
	if err != nil {
		return nil, err
	}
	e.def.Company.makes(e.Given)
	return e.def.Company.told(e.Given)
}

// counts holds a run to how much it may ask for: nothing else ends a program that asks
// for ever, since it uses none of its own time meanwhile.
func (r *run) counts() error {
	if r.asked.Add(1) > maxAsked {
		return refuse("this run has asked for %d things, and that is the most", maxAsked)
	}
	return nil
}
