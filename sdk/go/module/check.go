package module

import "context"

// Check answers for one entry under the definition's `checks`.
type Check struct {
	// Read makes the check, for `by: program`.
	Read func(ctx context.Context, run *Run, q CheckQuestion) (CheckAnswer, error)

	// Holds is whether the company's credential may make it, or any of the agents' where the
	// program looks as them, for `holds: {by: program}`. The check is offered while it may.
	// A [*Refused] is a no, and any other error is one until the engine asks again.
	Holds func(ctx context.Context, run *Run, q HoldsQuestion) (bool, error)
}

// CheckQuestion asks for one reading.
type CheckQuestion struct {
	Question

	// Check is its name in the definition.
	Check string `json:"check"`

	// Args are held to the definition's list, and those that are bound to what the
	// company has.
	Args map[string]string `json:"args"`

	// Agents are those to look as, as [AtlasQuestion.Agents] are.
	Agents []Agent `json:"agents,omitempty"`
}

// CheckAnswer is one reading. The empty one says that there is nothing there, which is a
// reading as well: what went wrong is an error.
type CheckAnswer struct {
	// Values are the definition's `fields` that have one. Each is a status, an id, a
	// version, a number or a time, in one line of at most 200 characters.
	Values map[string]string `json:"values"`

	// Pending says that this is not settled yet, as for a build that still runs.
	Pending bool `json:"pending,omitempty"`
}

// HoldsQuestion asks whether a check may be made ([Check.Holds]).
type HoldsQuestion struct {
	Question
	Check string `json:"check"`

	// Agents are those to look as, as [AtlasQuestion.Agents] are.
	Agents []Agent `json:"agents,omitempty"`
}
