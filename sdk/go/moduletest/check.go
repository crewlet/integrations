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
	By, About, Needs string
	Args             map[string]checkArg
	Fields           fields
	Holds            *struct{ By string } // nil where the company's own check says it
}

// checkArg is one argument of a check: one of what the company has, or a text of a shape.
type checkArg struct {
	From struct {
		Setting, Atlas string
	}
	Shape    *shape
	Optional bool
}

// bound is whether the argument is one of what the company has.
func (a checkArg) bound() bool { return a.From.Setting != "" || a.From.Atlas != "" }

// holdsBy is who says whether the check may be made, "" where it has no holds.
func (c *check) holdsBy() string {
	if c.Holds == nil {
		return ""
	}
	return c.Holds.By
}

// lacks is a key that the engine needs of a check and this one has not, and "" for none.
func (c *check) lacks() string {
	switch {
	case c == nil || c.About == "":
		return "about"
	case c.Needs == "":
		return "needs"
	case len(c.Args) == 0:
		return "args"
	case len(c.Fields) == 0:
		return "fields"
	}
	return ""
}

// settled is why the engine would not take a check, in a definition whose company has a
// check of its own or not.
func (c *check) settled(companys bool) error {
	if key := c.lacks(); key != "" {
		return fmt.Errorf("needs %s", key)
	}
	own := false
	for _, name := range slices.Sorted(maps.Keys(c.Args)) {
		arg := c.Args[name]
		if arg.bound() == (arg.Shape != nil) {
			return fmt.Errorf("has an argument %s, which needs one of from, where the company named what it may be, and shape", name)
		}
		own = own || arg.bound() && !arg.Optional
	}
	switch {
	case !own:
		return errors.New("asks about nothing the company named: one argument that is not optional needs from")
	case c.Holds == nil && !companys:
		return errors.New("needs holds, which says whether the credential may make it: there is no company.check that would")
	}
	return nil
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
	asks := map[string]any{"check": name, "args": args}
	r, _, err := e.looksAs("check", time.Minute, asks)
	if err != nil {
		return module.CheckAnswer{}, err
	}
	var answer struct {
		module.CheckAnswer
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(asks, &answer); err != nil {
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

// Holds asks whether a check may be made, with the company's credential or with any of the
// agents' where the program looks as them. A refusal is a no, and so is that no agent is on.
func (e *Engine) Holds(name string) (bool, error) {
	e.t.Helper()
	if c := e.def.Checks[name]; c == nil || c.holdsBy() != byProgram {
		return false, fmt.Errorf("the definition has no check %q with holds: {by: program}", name)
	}
	asks := map[string]any{"check": name}
	r, _, err := e.looksAs("check_holds", time.Minute, asks)
	if errors.Is(err, errNobody) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var answer struct {
		Holds   bool            `json:"holds"`
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(asks, &answer); err != nil {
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
