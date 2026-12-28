package module

import "context"

// ProjectsQuestion asks which of these projects the tracker has.
type ProjectsQuestion struct {
	Question

	// Keys are what the company wrote for a unit or an agent, in capital letters, and a
	// hundred at the most.
	Keys []string `json:"keys"`

	// Agents are those to look as, as [AtlasQuestion.Agents] are.
	Agents []Agent `json:"agents,omitempty"`
}

// projects is the answer, which without a list is none: every project would be missing.
type projects struct {
	Projects []string `json:"projects,omitzero"`
}

func (p Program) projects(ctx context.Context, run *Run, q ProjectsQuestion) (projects, error) {
	there, err := p.TrackerProjects(ctx, run, q)
	if err != nil {
		return projects{}, err
	}
	if there == nil {
		there = []string{} // none of them is there, and that is said
	}
	return projects{there}, nil
}
