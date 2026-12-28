package moduletest

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// maxTries is how many tries the engine reads in one answer.
const maxTries = 1000

// Missed has the program say what the vendor tried to deliver since then: to the agent's own
// address, or with no agent named to the company's. The engine asks it as a node begins to
// serve, as far back as `webhook.missed.horizon` says, and has what is owed sent again
// ([Engine.Resend]). The addresses are those of [Engine.Addresses].
func (e *Engine) Missed(agent string, since time.Time) ([]module.Try, error) {
	e.t.Helper()
	r, question, err := e.delivers("missed", agent)
	if err != nil {
		return nil, err
	}
	r.within, question["since"] = 2*time.Minute, since.UTC()
	var answer struct {
		Tries []struct {
			module.Try
			Status *int `json:"status"` // which a program in another language may leave out
		} `json:"tries"`
		Refused *module.Refused `json:"refused"`
	}
	if err = r.ask(question, &answer); err != nil {
		return nil, err
	}
	switch {
	case answer.Refused != nil:
		return nil, e.refused(answer.Refused)
	case answer.Tries == nil:
		return nil, untaken("it needs its tries, and an empty list where there are none")
	case len(answer.Tries) > maxTries:
		return nil, untaken("it has %d tries, and the most is %d", len(answer.Tries), maxTries)
	}
	all := make([]module.Try, 0, len(answer.Tries))
	for _, t := range answer.Tries {
		switch {
		case !isName(t.Delivery), !isName(t.ID), len(t.Hook) > maxName:
			return nil, untaken("it has a try without its delivery or its own id, or with one longer than %d bytes: %+v", maxName, t.Try)
		case t.At.IsZero():
			return nil, untaken("it has a try that does not say when it was: %+v", t.Try)
		case t.Status == nil || !isStatus(*t.Status):
			return nil, untaken("it has a try that does not say what it was answered, which is a status, or 0 for no answer: %+v", t.Try)
		case t.At.Before(since):
			return nil, fmt.Errorf("the engine asked for what there was since %s, and this try is older: %+v", since.UTC().Format(time.RFC3339), t.Try)
		case t.At.After(time.Now()):
			return nil, fmt.Errorf("this try is yet to be made by its time, which may be read in another zone than it is written in: %+v", t.Try)
		}
		t.Try.Status = *t.Status
		all = append(all, t.Try)
	}
	return all, nil
}

// Resend has the program have the vendor send a delivery again by its last try, which is one
// that [Engine.Missed] gave for the same address. What it keeps is then in [Engine.Given], or
// for an agent's own address in [Agent.Given].
//
// With a refusal comes what the answer says beside it.
func (e *Engine) Resend(agent string, last module.Try) (module.ResendAnswer, error) {
	e.t.Helper()
	r, question, err := e.delivers("resend", agent)
	if err != nil {
		return module.ResendAnswer{}, err
	}
	r.within, r.writes, question["id"] = time.Minute, true, last.ID
	if last.Hook != "" {
		question["hook"] = last.Hook
	}
	var answer struct {
		module.ResendAnswer
		Refused *module.Refused `json:"refused"`
	}
	if err = r.ask(question, &answer); err != nil {
		return module.ResendAnswer{}, err
	}
	of, given := r.subject()
	if err = of.takesKept(answer.Keep); err != nil {
		return module.ResendAnswer{}, err
	}
	switch {
	case answer.Refused != nil:
		if err = e.refused(answer.Refused); !isRefusal(err) {
			return module.ResendAnswer{}, err
		}
	case answer.Status != nil && !isStatus(*answer.Status):
		return module.ResendAnswer{}, untaken("its status is %d: it is what was answered, 0 for no answer, or left out", *answer.Status)
	}
	maps.Copy(given, asValues(answer.Keep)) // of a refusal too: what was switched on for it is on
	return answer.ResendAnswer, err
}

// delivers is a run about the deliveries to one address, and what its question has.
func (e *Engine) delivers(do, agent string) (*run, map[string]any, error) {
	hook, whose, at := &e.def.Webhook, addressOf(agent), e.Addresses.Webhook
	switch {
	case hook.Missed.By != byProgram:
		return nil, nil, errors.New("the definition has no webhook.missed, so the engine does not ask for it")
	case !hook.has(whose):
		return nil, nil, noneAt(whose)
	case at == "":
		return nil, nil, errors.New("the engine misses nothing while it has no address that a vendor reaches")
	}
	r, question := &run{Engine: e, do: do, memory: &e.memory}, map[string]any{}
	if err := r.asks(agent, question); err != nil {
		return nil, nil, err
	}
	_, given := r.subject()
	if of, name := e.def.half(hook.Proof.Secret.at(whose)); of != nil && !given.Has(name) {
		return nil, nil, fmt.Errorf("the engine has nothing sent again that it could not prove, and %s.%s is not there", whose, name)
	}
	if question["address"] = at; agent != "" {
		question["address"] = at + "/" + agent
	}
	return r, question, nil
}

// isStatus is whether an HTTP server answers n, or n is 0 for one that did not.
func isStatus(n int) bool { return n == 0 || n >= 100 && n <= 599 }

// has is whether events come to an address of the company's, or of each agent's.
func (h *webhook) has(whose string) bool {
	return slices.Contains(h.Address, whose) || len(h.Address) == 0 && whose == "company"
}

// noneAt is that a definition has no such address.
func noneAt(whose string) error {
	return fmt.Errorf("webhook.address has no %s, so nothing is delivered there", whose)
}

// addressOf is whose address it is, as a definition names that: an agent's, or the
// company's where none is named.
func addressOf(agent string) string {
	if agent == "" {
		return "company"
	}
	return "agent"
}
