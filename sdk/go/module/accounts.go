package module

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Access is what an agent may do at the vendor, or does hold there. What the definition
// has none of is left out.
type Access struct {
	// Level is a value of the definition's levels, or of those that the program lists.
	Level string `json:"level,omitempty"`

	// Permissions are those it is given one by one, by the definition's key, where that
	// has them in place of levels. One that is not there is one it has no access to.
	Permissions map[string]PermissionLevel `json:"permissions,omitempty"`

	// Scope is what the agent is narrowed to. None is what the definition's scope has
	// under `empty`.
	Scope []string `json:"scope,omitempty"`

	// Grants are the permissions beside the level.
	Grants []Grant `json:"grants,omitempty"`
}

// PermissionLevel is how much of a permission an agent has.
type PermissionLevel string

// The levels of a permission. Write has all that Read has.
const (
	Read  PermissionLevel = "read"
	Write PermissionLevel = "write"
)

// Has is whether l is as much as other, or more. None is the empty one.
func (l PermissionLevel) Has(other PermissionLevel) bool {
	return other == "" || l == other || l == Write
}

// Lower is the lesser of the two: what an agent has of a permission that the company
// wants at one, and that the vendor gave at the other.
func (l PermissionLevel) Lower(other PermissionLevel) PermissionLevel {
	if l.Has(other) {
		return other
	}
	return l
}

// Grant is one permission, where Scope says or, with none, wherever it can hold.
type Grant struct {
	Permission string   `json:"permission"`
	Scope      []string `json:"scope,omitempty"`
}

// Member is an agent as a question about its account has it: what the company wants for
// it, and what the engine knows.
type Member struct {
	Agent

	// On and Access are what the company wants.
	On bool `json:"on"`
	Access

	// Account is the one the engine recorded, and Credential what was made for it last.
	// Each is nil where the engine knows of none, as it does after a person's trip: what
	// that brought is in Settings, and Credential has it once a look has found the account.
	Account    *Known      `json:"account,omitempty"`
	Credential *Credential `json:"credential,omitempty"`

	// Applied is the access it was given last. An account that has another one now was
	// changed at the vendor.
	Applied *Access `json:"applied,omitempty"`

	// Tried is when a create went out that nobody knows the end of, or somebody came back
	// from a trip, and else zero. The program then looks for an account with the mark it
	// puts on its own. Without it no account is an agent's by its name alone: anybody can
	// give one that name.
	Tried time.Time `json:"tried,omitzero"`

	// Beside is where else among the module's products the agent is, with the same account
	// of the company's: where it is on, and where it has an account or a create that nobody
	// knows the end of. Products may share one account of the agent's. The first of them
	// makes it, and the others look for it by the program's mark. IT IS TURNED OFF ONLY
	// WHERE THE AGENT IS ON AT NONE OF THESE, and deleted only where there are none.
	Beside []Beside `json:"beside,omitempty"`
}

// Beside is another product of the module's that an agent is at, or the module itself.
type Beside struct {
	// Name is the product's in the definition's `products`, or the module's own.
	Name string `json:"name"`

	// On says that the agent is on there.
	On bool `json:"on"`
}

// Known is who an agent is at the vendor.
type Known struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`

	// Also are other ids that the vendor's events name it by.
	Also []string `json:"also,omitempty"`
}

// Credential is what a change made for an agent to sign in with: of several secrets the
// first that the definition doesn't say is given out `once`, where there is one.
type Credential struct {
	// ID is the vendor's for it, as [ChangeAnswer.Made] said.
	ID    string    `json:"id,omitempty"`
	Since time.Time `json:"since,omitzero"`
}

// AccountsQuestion asks what each of these agents has at the vendor. They are all that
// have an account or are to have one, those that left the company included.
type AccountsQuestion struct {
	Question
	Agents []Member `json:"agents"`
}

// AccountsAnswer is each agent's account by its handle, as [EachAgent] reads them. An
// agent that is left out is one nobody read, and never one without an account.
//
// A [*Refused] in place of all of it is a vendor that says nothing of anybody.
type AccountsAnswer struct {
	Agents map[string]Account `json:"agents,omitempty"`
}

// Account is what an agent has at the vendor. The empty one is an agent that has none.
type Account struct {
	// There says that there is one, and On that it can be used.
	There bool `json:"there"`
	On    bool `json:"on,omitempty"`

	// ID, Name and Also are who it is. ID has to be there.
	ID   string   `json:"id,omitempty"`
	Name string   `json:"name,omitempty"`
	Also []string `json:"also,omitempty"`

	// Access is what it may do now, read back and never taken from the question. What
	// a token is made with has of each permission the [PermissionLevel.Lower] of what the
	// company wants and what the vendor gave.
	Access

	// Ceiling is what the vendor has the agent's app registered with, past which only a
	// person there raises it. It is nil where there is no such thing. The engine passes
	// over a permission that the definition has not.
	Ceiling map[string]PermissionLevel `json:"ceiling,omitempty"`

	// Credential is [Good] or [Gone], and empty where the vendor can't tell.
	Credential string `json:"credential,omitempty"`

	// Ends is when what it signs in with stops working. The engine has one that ends
	// soon made anew.
	Ends time.Time `json:"ends,omitzero"`

	// Retired are the credentials it still has besides the one in use, 20 at the most.
	Retired []Retired `json:"retired,omitempty"`

	// Refused is why the vendor won't say, where a person can do something about it, and
	// Failed what went wrong otherwise. [EachAgent] writes both.
	Refused *Refused `json:"refused,omitempty"`
	Failed  string   `json:"failed,omitempty"`
}

// What an [Account.Credential] says.
const (
	// Good is a credential that the vendor shows.
	Good = "good"

	// Gone is a vendor that shows none, whatever the engine keeps. The engine has
	// another one made, or asks a person for it.
	Gone = "gone"
)

// Retired is a credential that is in use no longer.
type Retired struct {
	Label string    `json:"label"`
	Since time.Time `json:"since,omitzero"`
}

// sideBySide is how many agents [EachAgent] reads at once. The engine takes 32 requests
// at once, and few vendors like that many.
const sideBySide = 8

// EachAgent reads each agent's account with look, several side by side. The run that look
// gets signs as that agent ([Run.For]).
//
// WHAT GOES WRONG WITH ONE IS THAT ONE'S ALONE. An error of look's is written into the
// agent's own answer, so the others are read all the same. What is wrong for all of them
// is better found before, and returned in place of the answer.
func EachAgent(ctx context.Context, run *Run, agents []Member, look func(context.Context, *Run, Member) (Account, error)) AccountsAnswer {
	answer := AccountsAnswer{Agents: make(map[string]Account, len(agents))}
	var (
		mu   sync.Mutex
		all  sync.WaitGroup
		next = make(chan Member)
	)
	for range min(sideBySide, len(agents)) {
		all.Go(func() {
			for m := range next {
				read := readOne(ctx, run.For(m.Handle), m, look)
				mu.Lock()
				answer.Agents[m.Handle] = read
				mu.Unlock()
			}
		})
	}
	for _, m := range agents {
		next <- m
	}
	close(next)
	all.Wait()
	return answer
}

func readOne(ctx context.Context, run *Run, m Member, look func(context.Context, *Run, Member) (Account, error)) Account {
	if ctx.Err() != nil {
		return Account{Failed: "there was no time left to read it"}
	}
	read, err := look(ctx, run, m)
	if err == nil {
		return read
	}
	if refused, ok := errors.AsType[*Refused](err); ok {
		return Account{Refused: refused}
	}
	return Account{Failed: cut(err.Error())}
}
