package moduletest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// maxProjects is how many one question names. The engine asks about more in several.
const maxProjects = 100

// tracker is an app that keeps the company's work.
type tracker struct{ By string }

// says is whether its program says which projects there are.
func (t *tracker) says() bool { return t != nil && t.By == byProgram }

// TrackerProjects asks which of these projects the tracker has, as the engine does for those
// of the company's units and agents while the company keeps its work there. It answers with
// the ones that are there. Each other one is a problem on the connection's page.
func (e *Engine) TrackerProjects(keys ...string) ([]string, error) {
	e.t.Helper()
	switch {
	case !e.def.Jobs.Tracker.says():
		return nil, errors.New("jobs.tracker is not by: program, so the engine does not ask which projects there are")
	case len(keys) == 0:
		return nil, errors.New("the engine does not ask about no project")
	case len(keys) > maxProjects:
		return nil, fmt.Errorf("these are %d projects, and one question has %d at the most", len(keys), maxProjects)
	}
	asked := make([]string, len(keys))
	for i, key := range keys {
		asked[i] = strings.ToUpper(strings.TrimSpace(key))
	}
	asks := map[string]any{"keys": asked}
	r, every, err := e.looksAs("tracker_projects", time.Minute, asks)
	if err != nil {
		return nil, err
	}
	if !every {
		return nil, errors.New("the engine does not ask while an agent that is on can't sign in: a project may be there for that one")
	}
	var answer struct {
		Projects []string        `json:"projects"`
		Refused  *module.Refused `json:"refused"`
	}
	if err := r.ask(asks, &answer); err != nil {
		return nil, err
	}
	if answer.Refused != nil {
		return nil, e.refused(answer.Refused)
	}
	if answer.Projects == nil {
		return nil, untaken("it has no projects: name those of the keys that are there, or none in an empty list")
	}
	is := func(key string) func(string) bool { return func(k string) bool { return strings.EqualFold(k, key) } }
	for _, key := range answer.Projects {
		if !slices.ContainsFunc(asked, is(key)) {
			return nil, untaken("it names the project %q, which is none that was asked about", key)
		}
	}
	return slices.DeleteFunc(asked, func(key string) bool { return !slices.ContainsFunc(answer.Projects, is(key)) }), nil
}
