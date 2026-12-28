package module

import (
	"context"
	"encoding/json"
)

// Tool answers an agent's call of one of the definition's tools. What it returns is
// what the agent reads: a text, or anything that encoding/json writes. The engine cuts
// it at 24,000 characters.
type Tool func(ctx context.Context, run *Run, q ToolQuestion) (any, error)

// ToolQuestion is an agent's call of a tool.
type ToolQuestion struct {
	Question

	// Tool is the tool's name in the definition.
	Tool string `json:"tool"`

	// Args is a JSON object of what the agent gave. The engine has held it to the
	// definition's list, so what isn't optional is there, and each is of its kind: a
	// text, a number, true or false, or a list of texts.
	Args json.RawMessage `json:"args"`

	Agent Caller `json:"agent"`
}

// Caller is the agent that calls a tool, with what the company gives it.
//
// WHERE THE VENDOR DOES NOT HOLD THE AGENT TO THAT, THE PROGRAM HAS TO, as where its key
// reaches a whole account and its Scope names two of the projects there.
type Caller struct {
	Agent

	// As is whom the call is for, where the definition leaves the company that choice
	// (`agent.access.company`), and empty where it doesn't. As the company, nothing goes
	// out with the agent's own, and no account holds it to its Level: sign as the company.
	As As `json:"as,omitempty"`

	Access
}

// As is who an agent works as at the vendor.
type As string

const (
	// AsOwn is an account of its own, which is there and can sign in.
	AsOwn As = "own"

	// AsCompany is the company, whose account it works with.
	AsCompany As = "company"
)
