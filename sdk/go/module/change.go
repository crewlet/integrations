package module

import "time"

// ChangeQuestion has one step of a change made to an agent's account.
type ChangeQuestion struct {
	Question
	Addresses

	// Change is which: create, enable, level, scope, grants, mint, disable, revoke,
	// remove, rotate or retire. Step is which of its sentences in the definition this
	// is, from 0, and Steps how many there are. One without sentences has one step.
	Change string `json:"change"`
	Step   int    `json:"step"`
	Steps  int    `json:"steps"`

	// Agent is the agent, with the account that a step before this one made and with the
	// credential that it had before the change. A new one is in Before, as Made, and a
	// request as the agent is signed with that from the moment it is kept.
	Agent Member `json:"agent"`

	// Have is what the last look found, nil where there was no account.
	Have *Account `json:"have"`

	// Before is what the change's earlier steps answered.
	Before []ChangeAnswer `json:"before"`
}

// AccountID is the vendor's id for the account that the step is about: what a step before
// this one made, what the engine recorded, or what the last look found. It is empty where
// there is no account yet.
func (q ChangeQuestion) AccountID() string {
	for i := len(q.Before) - 1; i >= 0; i-- {
		if id := q.Before[i].ID; id != "" {
			return id
		}
	}
	switch {
	case q.Agent.Account != nil:
		return q.Agent.Account.ID
	case q.Have != nil:
		return q.Have.ID
	}
	return ""
}

// ChangeAnswer is what came of the step. The empty one says that it is done.
//
// A CREDENTIAL IS NEVER IN IT: the request that makes one says so ([Keep]), and the
// engine keeps it before this program reads the vendor's answer. A create, a mint and a
// rotate that say they are done and brought none have failed.
//
// Beside a [*Refused] it says what was done before the vendor said no. The engine records
// that, and the next sync goes on from there.
type ChangeAnswer struct {
	// ID, Name and Also are the account that was made.
	ID   string   `json:"id,omitempty"`
	Name string   `json:"name,omitempty"`
	Also []string `json:"also,omitempty"`

	// Off says that the account can't be used any more, and Gone that there is none.
	Off  bool `json:"off,omitempty"`
	Gone bool `json:"gone,omitempty"`

	// Made is the vendor's id for the credential that was made, by which it is deleted
	// later. The engine gives it back in [ChangeQuestion.Before], and in
	// [Member.Credential] once the change is over.
	Made string `json:"made,omitempty"`

	// Dead are the names of the agent's kept values that work no longer. The engine
	// forgets them, as it does after a revoke every secret but those that the definition
	// says the vendor gives out `once`.
	Dead []string `json:"dead,omitempty"`

	// Did is what was done, where the step's sentence in the definition doesn't say it.
	Did string `json:"did,omitempty"`

	// Settles is how long the vendor takes until the change holds, an hour at the most.
	Settles time.Duration `json:"-"`

	// Waits is what a person has to do first. The step is taken again after that.
	Waits *Waits `json:"waits,omitempty"`
}

// Waits is one thing that a person does at the vendor, and where: at URL, an https address,
// or on Trip, one of the definition's. The agent's row has the button of that.
type Waits struct {
	For  string `json:"for"`
	URL  string `json:"url,omitempty"`
	Trip string `json:"trip,omitempty"`
}

// changed is an answer as the engine reads it.
type changed struct {
	ChangeAnswer
	Settles string `json:"settles,omitempty"`
}

func (a ChangeAnswer) changed() changed {
	out := changed{ChangeAnswer: a}
	if a.Settles != 0 {
		out.Settles = a.Settles.String()
	}
	return out
}
