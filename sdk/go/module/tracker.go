package module

// ProjectsQuestion asks which of these projects the tracker has.
type ProjectsQuestion struct {
	Question

	// Keys are what the company wrote for a unit or an agent, in capital letters, and a
	// hundred at the most.
	Keys []string `json:"keys"`

	// Agents are those to look as, as [AtlasQuestion.Agents] are.
	Agents []Agent `json:"agents,omitempty"`
}
