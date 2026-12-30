package moduletest

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/crewlet/integrations/sdk/go/module"
)

// The most that the engine takes of where a trip leads.
const (
	maxLeads  = 8 << 10  // of its address, in bytes
	maxFilled = 32       // fields of a form
	maxForm   = 64 << 10 // of their names and values together, in bytes
)

// trips are the names of the ways to the vendor and back, in the definition's order.
type trips []string

func (t *trips) UnmarshalYAML(n *yaml.Node) error {
	for i := 0; i+1 < len(n.Content); i += 2 {
		*t = append(*t, n.Content[i].Value)
	}
	return nil
}

// errNoWayBack is why the engine neither sends anybody away nor begins what somebody would
// have to finish at the vendor.
var errNoWayBack = errors.New("the engine sends nobody to the vendor while it has no address for them to come back to")

// addresses are the engine's own, as a question about an agent's account has them. It has
// none where the definition sends nobody away and no agent has an address of its own.
func (e *Engine) addresses(agent string) map[string]any {
	all, trips := map[string]any{}, len(e.def.Agent.Access.Trips) > 0
	if trips && e.Addresses.Back != "" {
		all["back"] = e.Addresses.Back
	}
	switch at, own := e.Addresses.Webhook, e.def.Webhook.has("agent"); {
	case at == "", len(e.def.Webhook.Events) == 0:
	case own:
		all["webhook"] = at + "/" + agent
	case trips:
		all["webhook"] = at
	}
	return all
}

// travels is a run about an agent's trip, and what its question has.
func (e *Engine) travels(do, agent, trip string) (*run, map[string]any, error) {
	switch {
	case !slices.Contains(e.def.Agent.Access.Trips, trip):
		return nil, nil, fmt.Errorf("the definition has no trip %q", trip)
	case e.Addresses.Back == "":
		return nil, nil, errNoWayBack
	}
	m, err := e.member(agent)
	if err != nil {
		return nil, nil, err
	}
	question := e.addresses(agent)
	question["trip"], question["agent"] = trip, m
	return &run{Engine: e, do: do, about: []string{agent}, records: do == "trip_back", memory: &e.memory}, question, nil
}

// Trip has the program say where a person goes who has pressed a trip's button on an
// agent's row, and gives that back as their browser gets it. The engine shows the button
// once a step waits for the trip. Here the test presses it.
func (e *Engine) Trip(agent, trip string) (module.TripAnswer, error) {
	e.t.Helper()
	if _, err := e.turnedOn(agent); err != nil {
		return module.TripAnswer{}, err
	}
	r, question, err := e.travels("trip", agent, trip)
	if err != nil {
		return module.TripAnswer{}, err
	}
	r.within = 30 * time.Second
	state := made("")
	question["state"] = state
	var answer struct {
		module.TripAnswer
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(question, &answer); err != nil {
		return module.TripAnswer{}, err
	}
	to := &answer.TripAnswer
	switch leads := to.Open != "" || to.Send != nil; {
	case answer.Refused != nil && !leads:
		return module.TripAnswer{}, e.refused(answer.Refused)
	case answer.Refused != nil, !leads, to.Open != "" && to.Send != nil:
		return module.TripAnswer{}, untaken("it says one of open, send and refused")
	}
	if err := (&turn{run: r, agent: agent}).leads(to, state); err != nil {
		return module.TripAnswer{}, err
	}
	return *to, nil
}

// leads holds where a trip leads to what the engine takes, and leaves the address as a
// browser gets it.
func (t *turn) leads(to *module.TripAnswer, state string) error {
	var sent []string
	at := &to.Open
	if to.Send != nil {
		at = &to.Send.URL
		size := 0
		for name, v := range to.Send.Fields {
			if name == "" {
				return untaken("its form has a field without a name")
			}
			sent = append(sent, v)
			size += len(name) + len(v)
		}
		if n := len(sent); n == 0 || n > maxFilled || size > maxForm {
			return untaken("its form has %d fields of %d bytes together, and one has 1 to %d of %d KiB at the most", n, size, maxFilled, maxForm>>10)
		}
	}
	u, err := url.Parse(*at)
	switch {
	case err != nil, len(*at) > maxLeads, u.Host == "", u.User != nil, to.Send != nil && u.Fragment != "":
		return untaken("it leads to %.100q, which is no address of a page, of %d KiB at the most", *at, maxLeads>>10)
	case !t.def.leads(u, t.place):
		return untaken("it leads to %s, which is none of the definition's hosts and no page's", origin(u))
	}
	*at = u.String()
	if !slices.ContainsFunc(append(sent, *at), func(s string) bool { return strings.Contains(s, state) }) {
		return untaken("it leaves out the state, without which nobody comes back")
	}
	return nil
}

// TripBack is a person back from a trip, where query is what the vendor added to the
// address, and has the program see to that. What it brings is in the [Agent] by then, and
// the engine reads the account next, as a test does with [Engine.Accounts]. The state is the
// engine's to look at, so none is needed here and the program is told of none.
//
// Beside a refusal nothing is kept: what was there before is there again.
func (e *Engine) TripBack(agent, trip string, query url.Values) (module.TripBackAnswer, error) {
	e.t.Helper()
	r, question, err := e.travels("trip_back", agent, trip)
	if err != nil {
		return module.TripBackAnswer{}, err
	}
	r.within, r.writes, r.keeping = time.Minute, true, true
	added := map[string]string{}
	for name, all := range query {
		if name != "state" && len(all) == 1 {
			added[name] = all[0]
		}
	}
	question["query"] = added

	a := e.Agents[agent]
	if a.Account == nil {
		a.Tried = time.Now().UTC() // the trip may have made one, which is looked for like that
	}
	e.def.Company.makes(e.Given)
	company, own := maps.Clone(e.Given), maps.Clone(a.Given)
	var answer struct {
		module.TripBackAnswer
		Refused *module.Refused `json:"refused"`
	}
	if err = r.ask(question, &answer); err == nil {
		err = e.takesTheWayBack(trip, answer.Then, answer.Refused)
	}
	if isRefusal(err) {
		restores(e.Given, company)
		restores(a.Given, own)
	} else if slices.Contains(r.kept, e.def.Agent.credential) {
		a.Credential = nil // what is on record is of the one before
	}
	if err != nil {
		return module.TripBackAnswer{}, err
	}
	return answer.TripBackAnswer, nil
}

// takesTheWayBack holds what came of a trip to what the engine takes.
func (e *Engine) takesTheWayBack(trip, then string, refused *module.Refused) error {
	all := e.def.Agent.Access.Trips
	switch {
	case refused != nil && then != "":
		return untaken("it leads on, and is refused as well")
	case refused != nil:
		return e.refused(refused)
	case then != "" && slices.Index(all, then) <= slices.Index(all, trip): // or somebody goes in a circle
		return untaken("it leads on to %q, which is no trip that the definition has after %q", then, trip)
	}
	return nil
}

// restores has given be what it was before.
func restores(given, was module.Values) {
	clear(given)
	maps.Copy(given, was)
}
