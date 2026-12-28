package moduletest

import (
	"errors"
	"fmt"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Options asks what an agent can be given now, as the engine does before it gives an
// agent anything and when a person opens the form. Which accounts the company can limit
// (`spend`) is asked with it. Where the program looks as the agents and one that is on can't
// sign in, others than those it lists can be named too.
func (e *Engine) Options() (module.OptionsAnswer, error) {
	e.t.Helper()
	if !e.def.offers() {
		return module.OptionsAnswer{}, errors.New("agent.access leaves the program nothing to offer, and there is no spend, so the engine does not ask")
	}
	asks := map[string]any{}
	r, every, err := e.looksAs("options", time.Minute, asks)
	if err != nil {
		return module.OptionsAnswer{}, err
	}
	var answer struct {
		module.OptionsAnswer
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(asks, &answer); err != nil {
		return module.OptionsAnswer{}, err
	}
	if answer.Refused != nil {
		return module.OptionsAnswer{}, e.refused(answer.Refused)
	}
	if err := e.takesOptions(&answer.OptionsAnswer); err != nil {
		return module.OptionsAnswer{}, fmt.Errorf("the engine does not take the answer: %w", err)
	}
	if answer.Scope != nil && !every {
		answer.Scope.Open = true
	}
	return answer.OptionsAnswer, nil
}

// takesOptions holds what is offered to the definition, and leaves of its words what a
// person reads.
func (e *Engine) takesOptions(o *module.OptionsAnswer) error {
	a := &e.def.Agent.Access
	if most := max(len(o.Levels), len(o.Permissions), len(o.GrantScope), len(o.Spend)); most > maxOf {
		return fmt.Errorf("it offers %d of one thing, and the most is %d", most, maxOf)
	}
	if len(o.Grants) > maxOffered {
		return fmt.Errorf("it offers %d grants, and the most is %d", len(o.Grants), maxOffered)
	}
	if o.Own != nil && a.Company == "" {
		return errors.New("it says that no agent can have its own account now, and agent.access.company leaves no choice of that")
	}
	if err := e.takesClosed(o.Own); err != nil {
		return err
	}
	levels := map[string]bool{}
	for i := range o.Levels {
		l := &o.Levels[i]
		if err := offers(levels, "level", l.Value); err != nil {
			return err
		}
		if !a.Levels.has(l.Value) {
			return fmt.Errorf("it offers the level %q, and the definition has no such level", l.Value)
		}
		l.Label, l.Note = e.shown(l.Label, maxFact), e.shown(l.Note, maxSaid)
		if err := e.takesClosed(l.Closed); err != nil {
			return err
		}
	}
	permissions := map[string]bool{}
	for _, p := range o.Permissions {
		if err := offers(permissions, "permission", p.Value); err != nil {
			return err
		}
		if _, there := a.Permissions[p.Value]; !there {
			return fmt.Errorf("it has the permission %q, and the definition has no such one", p.Value)
		}
		if p.Closed == nil {
			return fmt.Errorf("it lists the permission %q, and does not say why it can't be given", p.Value)
		}
		if err := e.takesClosed(p.Closed); err != nil {
			return err
		}
	}
	for _, level := range a.Levels.all {
		levels[level] = true
	}
	switch {
	case o.Scope != nil && a.Scope.IsZero():
		return errors.New("it offers a scope, and the definition has none")
	case len(o.Grants) > 0 && a.Grants.IsZero():
		return errors.New("it offers grants, and the definition has none")
	case !areNames(o.GrantScope):
		return errors.New("it has something in grant_scope that is no name")
	}
	if s := o.Scope; s != nil {
		if len(s.Entries) > maxOf {
			return fmt.Errorf("it lists %d entries of the scope, and the most is %d: list the likeliest, and say that it is open", len(s.Entries), maxOf)
		}
		entries := map[string]bool{}
		for i := range s.Entries {
			one := &s.Entries[i]
			if err := offers(entries, "entry", one.Value); err != nil {
				return err
			}
			one.Label, one.Detail, one.Group = e.shown(one.Label, maxFact), e.shown(one.Detail, maxFact), e.shown(one.Group, maxTitle)
		}
		s.WhyNot = e.shown(s.WhyNot, maxSaid)
	}
	grants := map[string]bool{}
	for i := range o.Grants {
		g := &o.Grants[i]
		if err := offers(grants, "grant", g.Value); err != nil {
			return err
		}
		switch {
		case g.InLevel != "" && !levels[g.InLevel]:
			return fmt.Errorf("it says that the level %q has %q already, and there is no such level", g.InLevel, g.Value)
		case g.AtMostHours < 0:
			return fmt.Errorf("it offers %q for %d hours", g.Value, g.AtMostHours)
		}
		g.Label, g.Group, g.Note = e.shown(g.Label, maxFact), e.shown(g.Group, maxTitle), e.shown(g.Note, maxSaid)
		if err := e.takesClosed(g.Closed); err != nil {
			return err
		}
	}
	o.Where, o.VendorAccount = e.link(o.Where), e.shown(o.VendorAccount, maxFact)
	return e.takesAccounts(o.Spend)
}

// offers holds what is offered to being there once, by a name.
func offers(before map[string]bool, what, value string) error {
	switch {
	case !isName(value):
		return fmt.Errorf("it offers the %s %q, which is no name", what, value)
	case before[value]:
		return fmt.Errorf("it offers the %s %q twice", what, value)
	}
	before[value] = true
	return nil
}

func (e *Engine) takesClosed(c *module.Closed) error {
	if c == nil {
		return nil
	}
	if c.Why, c.Fix, c.URL = e.shown(c.Why, maxSaid), e.shown(c.Fix, maxSaid), e.link(c.URL); c.Why == "" {
		return errors.New("it closes something, and does not say why")
	}
	return nil
}
