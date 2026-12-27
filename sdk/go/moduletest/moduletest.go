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
	// request but the program's.
	Given module.Values

	// Agents are those the connection is turned on for, by their handles, each with
	// what was given for it.
	Agents map[string]module.Values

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
	return &Engine{Given: module.Values{}, Agents: map[string]module.Values{}, t: t, def: def, program: program, vendor: vendor}
}

// fits is whether a program has a handler for each thing that the definition says it
// does, and for nothing else.
func (d *definition) fits(p module.Program) error {
	var all []error
	switch asked := d.Company.Check.By == byProgram; {
	case asked && p.Company == nil:
		all = append(all, errors.New("company.check is by: program, and the program has no Company"))
	case !asked && p.Company != nil:
		all = append(all, errors.New("the program has a Company, and company.check is not by: program"))
	}
	for name, t := range d.Tools {
		if t.By == byProgram && p.Tools[name] == nil {
			all = append(all, fmt.Errorf("tools.%s is by: program, and the program has no such tool", name))
		}
	}
	for name := range p.Tools {
		if t := d.Tools[name]; t == nil || t.By != byProgram {
			all = append(all, fmt.Errorf("the program has a tool %s, and the definition has none by: program", name))
		}
	}
	return errors.Join(all...)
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
		for name, value := range answer.Keep {
			e.Given[name] = value
		}
	}
	return answer.CompanyAnswer, nil
}

// Tool is an agent's call of a tool, and what the agent reads of the answer.
func (e *Engine) Tool(agent, tool string, args map[string]any) (string, error) {
	e.t.Helper()
	def := e.def.Tools[tool]
	if def == nil || def.By != byProgram {
		return "", fmt.Errorf("the definition has no tool %q by: program", tool)
	}
	given, on := e.Agents[agent]
	if !on {
		return "", fmt.Errorf("there is no agent %q", agent)
	}
	if err := e.def.Agent.amiss(given); err != nil {
		return "", fmt.Errorf("the engine does not turn %s on: %w", agent, err)
	}
	settings, err := e.def.Agent.told(given)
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

	r := &run{Engine: e, do: "tool", agent: agent, writes: def.Writes, within: time.Minute, memory: &e.memory}
	var answer struct {
		Output  jsontext.Value  `json:"output"`
		Refused *module.Refused `json:"refused"`
	}
	err = r.ask(map[string]any{
		"tool": tool, "args": plain, "agent": module.Agent{Handle: agent, Name: called(agent), Settings: settings},
	}, &answer)
	if err != nil {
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
	agent   string // whose question it is, empty for the company's
	writes  bool   // whether a request may change something at the vendor
	keeping bool   // whether what a request brings is kept
	within  time.Duration
	memory  *memory
	brought []string // the secrets that requests have brought

	asked atomic.Int64
}

// ask has the program answer the question, and reads what it says into answer.
func (r *run) ask(question map[string]any, answer any) error {
	r.t.Helper()
	if err := r.def.Company.amiss(r.Given); err != nil {
		return fmt.Errorf("the engine asks nothing yet: %w", err)
	}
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

// place is what stands in a place of the definition's, for this question.
func (r *run) place(name string) (any, error) {
	switch name {
	case "agent.handle":
		return r.agent, nil
	case "agent.name":
		return called(r.agent), nil
	}
	of, inHalf := r.def.half(name)
	if of == nil {
		return nil, fmt.Errorf("{%s} is no place of the definition's", name)
	}
	return of.value(inHalf, r.given(of))
}

// given is what was given for the company, or for the agent whose question it is.
func (r *run) given(of *party) module.Values {
	if of == &r.def.Agent {
		return r.Agents[r.agent]
	}
	return r.Given
}

// gives keeps a value for the company, or for that agent.
func (r *run) gives(of *party, name, value string) { r.given(of)[name] = value }

// counts holds a run to how much it may ask for: nothing else ends a program that asks
// for ever, since it uses none of its own time meanwhile.
func (r *run) counts() error {
	if r.asked.Add(1) > maxAsked {
		return refuse("this run has asked for %d things, and that is the most", maxAsked)
	}
	return nil
}
