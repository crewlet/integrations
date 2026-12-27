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
	"os"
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
	// What the definition has `issued:` by a request stands here too: this kit sends no
	// request but the program's. One with `parts:` has a name for each, such as `session.key`.
	Given module.Values

	// Agents are the company's, by their handles.
	Agents map[string]*Agent

	t       testing.TB
	def     *definition
	program Program
	vendor  http.Handler
	memory  memory

	mu sync.Mutex // held in a run, where Given, Agents or the memory is used
}

// New plays the engine for the program of the definition in file, a module.yaml. The
// vendor answers its requests.
func New(t testing.TB, file string, program Program, vendor http.Handler) *Engine {
	t.Helper()
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	def, err := readDefinition(text)
	if err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	if p, is := program.(module.Program); is {
		if err := def.fits(p); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	return &Engine{Given: module.Values{}, Agents: map[string]*Agent{}, t: t, def: def, program: program, vendor: vendor}
}

// fits is whether a program has a handler for each thing that the definition says it
// does, and for nothing else.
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
	one(d.Webhook.Register.By == byProgram, p.Webhook != nil, "webhook.register", "Webhook")
	one(d.looks(), p.Accounts != nil, "agent.access or agent.check", "Accounts")
	one(d.offers(), p.Options != nil, "what agent.access has to choose from", "Options")
	one(d.Agent.Access.By == byProgram, p.Change != nil, "agent.access", "Change")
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
	each("checks.*.holds", "Checks[*].Holds", named(d.Checks, func(c *check) bool { return c.Holds.By == byProgram }), holds)
	each("atlas.parts.*", "Atlas[*]", named(d.Atlas.Parts, func(a *atlasPart) bool { return a.By == byProgram }),
		named(p.Atlas, func(a module.AtlasPart) bool { return a != nil }))
	each("tools.*", "Tools[*]", named(d.Tools, func(t *tool) bool { return t.By == byProgram }),
		named(p.Tools, func(t module.Tool) bool { return t != nil }))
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
// person who tries what stands in the form.
func (e *Engine) Company(test bool) (module.CompanyAnswer, error) {
	e.t.Helper()
	r := &run{Engine: e, do: "company", writes: true, keeping: true, within: 2 * time.Minute, memory: &e.memory}
	if test {
		r = &run{Engine: e, do: "company", within: time.Minute, memory: &memory{}}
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

// Tool is an agent's call of a tool, and what the agent reads of the answer.
func (e *Engine) Tool(agent, tool string, args map[string]any) (string, error) {
	e.t.Helper()
	def := e.def.Tools[tool]
	if def == nil || def.By != byProgram {
		return "", fmt.Errorf("the definition has no tool %q by: program", tool)
	}
	who, err := e.agent(agent)
	if err != nil {
		return "", err
	}
	if who.Off {
		return "", fmt.Errorf("the connection is turned off for %s, who has none of its tools", agent)
	}
	if err = errors.Join(e.def.Agent.wrong(who.Given), e.def.Agent.unanswered(who.Given)); err != nil {
		return "", fmt.Errorf("the engine does not turn %s on: %w", agent, err)
	}
	about, err := e.about(agent)
	if err != nil {
		return "", err
	}
	text, err := jsonv2.Marshal(args)
	if err != nil {
		return "", err
	}
	var plain map[string]any
	if err = jsonv2.Unmarshal(text, &plain); err != nil {
		return "", err
	}
	if err = def.amiss(plain); err != nil {
		return "", fmt.Errorf("the engine does not make this call: %w", err)
	}

	r := &run{Engine: e, do: "tool", about: []string{agent}, writes: def.Writes, within: time.Minute, memory: &e.memory}
	var answer struct {
		Output  jsontext.Value  `json:"output"`
		Refused *module.Refused `json:"refused"`
	}
	if err = r.ask(map[string]any{"tool": tool, "args": plain, "agent": about}, &answer); err != nil {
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
	about   []string // the agents whose question it is, none for the company's
	writes  bool     // whether a request may change something at the vendor
	keeping bool     // whether what a request brings is kept
	told    string   // the place of the one secret that a body may have, if any
	within  time.Duration
	memory  *memory
	brought []string // the secrets that requests have brought
	kept    []string // the names of an agent's own that they have

	asked atomic.Int64
	wrote atomic.Bool // whether something may have changed at the vendor
}

// ask has the program answer the question, and reads what it says into answer.
func (r *run) ask(question map[string]any, answer any) error {
	r.t.Helper()
	if err := errors.Join(r.def.Company.wrong(r.Given), r.def.Company.unanswered(r.Given)); err != nil {
		return fmt.Errorf("the engine asks nothing yet: %w", err)
	}
	r.def.Company.makes(r.Given)
	company, err := r.def.Company.told(r.Given)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	maps.Copy(question, map[string]any{
		"do": r.do, "now": now, "until": now.Add(r.within), "module": map[string]string{"name": r.def.Name, "version": r.def.Version},
		"connection": r.def.Name, "company": company,
	})
	text, err := jsonv2.Marshal(question)
	if err != nil {
		return err
	}
	if with := fmt.Sprint(r.Given); r.memory.with != with {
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

// counts holds a run to how much it may ask for: nothing else ends a program that asks
// for ever, since it uses none of its own time meanwhile.
func (r *run) counts() error {
	if r.asked.Add(1) > maxAsked {
		return refuse("this run has asked for %d things, and that is the most", maxAsked)
	}
	return nil
}
