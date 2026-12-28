package moduletest

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// keysAtOnce is how many projects or spaces one question names. The engine asks about more in
// several.
const keysAtOnce = 100

// tracker is an app that keeps the company's work.
type tracker struct{ By string }

// says is whether its program says which projects there are.
func (t *tracker) says() bool { return t != nil && t.By == byProgram }

// TrackerProjects asks which of these projects the tracker has, as the engine does for those
// of the company's units and agents while the company keeps its work there. It answers with
// the ones that are there. Each other one is a problem on the connection's page.
func (e *Engine) TrackerProjects(keys ...string) ([]string, error) {
	e.t.Helper()
	if !e.def.Jobs.Tracker.says() {
		return nil, errors.New("jobs.tracker is not by: program, so the engine does not ask which projects there are")
	}
	var answer struct {
		Projects []string        `json:"projects"`
		Refused  *module.Refused `json:"refused"`
	}
	return e.there("project", "tracker_projects", keys, &answer, func() ([]string, *module.Refused) { return answer.Projects, answer.Refused })
}

// there asks which of the company's keys the app has, each the key of one of what. says is
// what stands in the answer once the program gave it.
func (e *Engine) there(what, do string, keys []string, answer any, says func() ([]string, *module.Refused)) ([]string, error) {
	e.t.Helper()
	switch {
	case len(keys) == 0:
		return nil, fmt.Errorf("the engine does not ask about no %s", what)
	case len(keys) > keysAtOnce:
		return nil, fmt.Errorf("these are %d %ss, and one question has %d at the most", len(keys), what, keysAtOnce)
	}
	asked := capitals(keys)
	asks := map[string]any{"keys": asked}
	r, every, err := e.looksAs(do, time.Minute, asks)
	if err != nil {
		return nil, err
	}
	if !every {
		return nil, fmt.Errorf("the engine does not ask while an agent that is on can't sign in: a %s may be there for that one", what)
	}
	if err := r.ask(asks, answer); err != nil {
		return nil, err
	}
	there, refused := says()
	if refused != nil {
		return nil, e.refused(refused)
	}
	if there == nil {
		return nil, untaken("it has no %ss: name those of the keys that are there, or none in an empty list", what)
	}
	for _, key := range there {
		if !slices.ContainsFunc(asked, is(key)) {
			return nil, untaken("it names the %s %q, which is none that was asked about", what, key)
		}
	}
	return slices.DeleteFunc(asked, func(key string) bool { return !slices.ContainsFunc(there, is(key)) }), nil
}
