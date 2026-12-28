package moduletest_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// tracks is the lounge as an app that keeps work, whose program says which projects it has.
func tracks(t *testing.T) string {
	t.Helper()
	return definedFrom(t, lounge, "    thread: {by: program}\n", "  tracker: {by: program}\n")
}

// WHICH PROJECTS THERE ARE, as a module's own test goes through it: the program is asked
// with the keys as the company's chart has them, and the test has those that are there.
func TestWhichProjectsThereAre(t *testing.T) {
	p := module.Program{TrackerProjects: func(ctx context.Context, run *module.Run, q module.ProjectsQuestion) (there []string, err error) {
		at := url.Values{"keys": {strings.Join(q.Keys, ",")}}
		err = asksOf(ctx, run, module.Nobody, http.MethodGet, loungeAPI+"projects?"+at.Encode(), nil, &there)
		return there, err
	}}
	engine := lounges(t, tracks(t), p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if keys := r.URL.Query().Get("keys"); keys != "ENG,OPS,WEB" {
			t.Errorf("it is asked about %q", keys)
		}
		_ = json.NewEncoder(w).Encode([]string{"web", "ENG"})
	}))
	if got, err := engine.TrackerProjects("eng", " OPS ", "WEB"); err != nil || !slices.Equal(got, []string{"ENG", "WEB"}) {
		t.Errorf("there are %q, %v", got, err)
	}
}

// AN ANSWER THAT MISSES A PROJECT IS SAID TO SOMEBODY, so one that says nothing of them, or
// names another, is none.
func TestAnAnswerAboutProjects(t *testing.T) {
	const untaken = "the engine does not take the answer: "
	says := func(there []string, err error) module.Program {
		return module.Program{TrackerProjects: func(context.Context, *module.Run, module.ProjectsQuestion) ([]string, error) { return there, err }}
	}
	for name, c := range map[string]struct {
		program module.Program
		want    string
	}{
		"none of them": {says(nil, nil), ""},
		"another":      {says([]string{"ENG", "WEB"}, nil), untaken + `it names the project "WEB", which is none that was asked about`},
		"it won't say": {says(nil, &module.Refused{Said: "The key may not list projects."}), "The key may not list projects."},
	} {
		got, err := lounges(t, tracks(t), c.program, http.HandlerFunc(nobody)).TrackerProjects("ENG")
		if (err == nil) != (c.want == "") || err != nil && err.Error() != c.want || len(got) > 0 {
			t.Errorf("%s: %q, %v, want %q", name, got, err, c.want)
		}
	}
	for want, keys := range map[string][]string{
		"the engine does not ask about no project":                     nil,
		"these are 101 projects, and one question has 100 at the most": make([]string, 101),
	} {
		if _, err := lounges(t, tracks(t), says(nil, nil), http.HandlerFunc(nobody)).TrackerProjects(keys...); err == nil || err.Error() != want {
			t.Errorf("about %d projects: %v, want %q", len(keys), err, want)
		}
	}
	if _, err := lounges(t, lounge, recalls(module.ChatThreadAnswer{}), http.HandlerFunc(nobody)).TrackerProjects("ENG"); err == nil ||
		err.Error() != "jobs.tracker is not by: program, so the engine does not ask which projects there are" {
		t.Errorf("an app that keeps no work: %v", err)
	}
}

// A PROJECT MAY BE THERE FOR AN AGENT THAT COULD NOT LOOK, so a program that looks as the
// agents is asked only while all that are on can.
func TestProjectsAreAskedForAsEveryAgent(t *testing.T) {
	var as []string
	p := idle()
	p.TrackerProjects = func(_ context.Context, _ *module.Run, q module.ProjectsQuestion) ([]string, error) {
		for _, a := range q.Agents {
			as = append(as, a.Handle)
		}
		return q.Keys, nil
	}
	keeps := definedFrom(t, rack, "  protocol: 1\n", "  protocol: 1\n  looks_as: agents\n")
	engine := moduletest.New(t, definedFrom(t, keeps, "\nwebhook:\n", "\njobs:\n  tracker: {by: program}\n\nwebhook:\n"), p, http.HandlerFunc(nobody))
	engine.Given["key"] = "company-key"
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "ada-token"}}
	if got, err := engine.TrackerProjects("ENG"); err != nil || len(got) != 1 || !slices.Equal(as, []string{"ada"}) {
		t.Errorf("there are %q, %v, as %q", got, err, as)
	}
	engine.Agents["bo"] = &moduletest.Agent{}
	if _, err := engine.TrackerProjects("ENG"); err == nil || !strings.HasPrefix(err.Error(), "the engine does not ask while an agent that is on can't sign in") {
		t.Errorf("without the look of one of them: %v", err)
	}
	engine.Agents["ada"].Given = nil
	if _, err := engine.TrackerProjects("ENG"); err == nil || !strings.Contains(err.Error(), "none is on that can sign in") {
		t.Errorf("with nobody to look as: %v", err)
	}
}
