package moduletest

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/crewlet/integrations/sdk/go/module"
)

// check is one thing that a plan can wait for.
type check struct {
	By   string
	Args map[string]struct {
		Shape    *shape
		Optional bool
	}
	Fields fields
	Holds  struct{ By string }
}

// fields are the names of what a check reads.
type fields []string

func (f *fields) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.SequenceNode {
		return n.Decode((*[]string)(f))
	}
	var from map[string]yaml.Node // each with where a request's answer has it
	err := n.Decode(&from)
	*f = slices.Sorted(maps.Keys(from))
	return err
}

// Check makes a check, as a plan does that waits for what it reads. Nothing there is an
// answer without Values, and no error.
func (e *Engine) Check(name string, args map[string]string) (module.CheckAnswer, error) {
	e.t.Helper()
	c := e.def.Checks[name]
	if c == nil || c.By != byProgram {
		return module.CheckAnswer{}, fmt.Errorf("the definition has no check %q by: program", name)
	}
	if err := c.wrong(args); err != nil {
		return module.CheckAnswer{}, fmt.Errorf("the engine does not make this check: %w", err)
	}
	if args == nil {
		args = map[string]string{}
	}
	r := &run{Engine: e, do: "check", within: time.Minute, memory: &e.memory}
	var answer struct {
		module.CheckAnswer
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(map[string]any{"check": name, "args": args}, &answer); err != nil {
		return module.CheckAnswer{}, err
	}
	if answer.Refused != nil {
		return module.CheckAnswer{}, e.refused(answer.Refused)
	}
	for _, field := range slices.Sorted(maps.Keys(answer.Values)) {
		value := answer.Values[field]
		switch {
		case !slices.Contains(c.Fields, field):
			return module.CheckAnswer{}, fmt.Errorf("the engine does not take the answer: the check has no field %q", field)
		case value == "" || inLine(value) != value || len([]rune(value)) > maxFact:
			return module.CheckAnswer{}, fmt.Errorf("the engine does not take the answer: %s is %.120q, and a value is one line of 1 to %d characters",
				field, value, maxFact)
		}
	}
	return answer.CheckAnswer, nil
}

// wrong is what these arguments are that nobody can give the check.
func (c *check) wrong(args map[string]string) error {
	var all []error
	for _, name := range slices.Sorted(maps.Keys(args)) {
		if _, is := c.Args[name]; !is {
			all = append(all, fmt.Errorf("%s is none of its arguments", name))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Args)) {
		value, given := args[name]
		switch arg := c.Args[name]; {
		case value != "":
			all = append(all, arg.Shape.takes(name, value))
		case given, !arg.Optional:
			all = append(all, fmt.Errorf("%s is missing", name))
		}
	}
	return errors.Join(all...)
}

// Holds asks whether the company's credential may make a check. A refusal is a no.
func (e *Engine) Holds(name string) (bool, error) {
	e.t.Helper()
	if c := e.def.Checks[name]; c == nil || c.Holds.By != byProgram {
		return false, fmt.Errorf("the definition has no check %q with holds: {by: program}", name)
	}
	r := &run{Engine: e, do: "check_holds", within: time.Minute, memory: &e.memory}
	var answer struct {
		Holds   bool            `json:"holds"`
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(map[string]any{"check": name}, &answer); err != nil {
		return false, err
	}
	if answer.Refused == nil {
		return answer.Holds, nil
	}
	if err := e.refused(answer.Refused); !isRefusal(err) {
		return false, err
	}
	e.t.Logf("the check %s may not be made: %s", name, answer.Refused.Said)
	return false, nil
}
