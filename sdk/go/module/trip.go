package module

// Addresses are those of the company's Crewlet that an agent's app at the vendor is made
// with. One that Crewlet can't be reached at is empty.
type Addresses struct {
	// Back is where the vendor sends a person back to, where the definition has
	// `agent.access.trips`: one address for every agent and every trip of the connection's.
	Back string `json:"back,omitempty"`

	// Webhook is where the vendor sends the agent's events: an address of the agent's own
	// where the definition's `webhook.address` has `agent`, and else the company's, which
	// only a definition with trips is told here.
	Webhook string `json:"webhook,omitempty"`
}

// TripQuestion asks where a person goes who has just pressed a trip's button.
type TripQuestion struct {
	Question
	Addresses

	// Trip is the definition's name for it, and Agent whom it is for.
	//
	// SOMEBODY CAN PRESS THE BUTTON TWICE, and go twice. A trip that makes something says
	// no once the agent has it.
	Trip  string `json:"trip"`
	Agent Member `json:"agent"`

	// State has to come back with the person, as `state` in the query of the address. A
	// vendor hands on the one it is sent, so an answer that leaves it out is a fault. Whoever
	// the vendor sends back without it all the same says on the agent's row that they are
	// done, and the program is asked for the accounts alone.
	State string `json:"state"`
}

// TripAnswer is where they go: one of the two. The address is at one of the definition's
// hosts or of its pages', and any other is a fault.
type TripAnswer struct {
	// Open is an address to open.
	Open string `json:"open,omitempty"`

	// Send is a form for their own browser to send, which a page of the engine's has.
	Send *Form `json:"send,omitempty"`
}

// Form is what a browser sends, by name, and where: 32 fields and 64 KiB at the most.
type Form struct {
	URL    string            `json:"url"`
	Fields map[string]string `json:"form"`
}

// TripBackQuestion asks what came of a trip, as the person is back. The engine has seen to
// it that it is the person who left, and lets nobody back twice.
type TripBackQuestion struct {
	Question
	Addresses

	// Trip and Agent are as in [TripQuestion].
	Trip  string `json:"trip"`
	Agent Member `json:"agent"`

	// Query is what the vendor added to the address, by name, without the state. What is
	// there twice is left out.
	//
	// IT CAME WITH A PERSON'S BROWSER, so all it proves is what the vendor makes of it.
	// Which app was approved is for the vendor to say.
	Query map[string]string `json:"query"`
}

// TripBackAnswer is what came of it. The empty one says that it is done: the engine then
// reads the agent's account again, as after a create that nobody answered where it knows
// of none ([Member.Tried]).
//
// WHAT THE TRIP BRINGS IS KEPT BY THE REQUEST THAT BRINGS IT ([Keep]). What can't be kept
// is there at the vendor all the same, and nobody has it: take it back there, or say in a
// [*Refused] where to delete it.
//
// Beside a [*Refused] nothing is kept: what stood there before stands there again. So a
// trip that brought another agent's credential gives that back at the vendor, and refuses.
type TripBackAnswer struct {
	// Then is a trip further down in the definition, which the person takes at once.
	Then string `json:"then,omitempty"`
}
