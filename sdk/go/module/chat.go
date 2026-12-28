package module

// ChatThreadQuestion asks what was said in a thread of the company's chat. The engine shows
// it to the agent that was woken there, beside the message that woke it.
//
// THE AGENT'S OWN ACCOUNT READS IT. A [*Refused] is that this one may not. The agent then
// works without, as after any other error, and is told to read the thread itself.
type ChatThreadQuestion struct {
	Question
	Agent Agent `json:"agent"`

	// Channel and Thread are as the definition's events have them: Thread is the message
	// that the others are replies under.
	Channel string `json:"channel"`
	Thread  string `json:"thread"`

	// Most is how many messages are wanted: that one, and the newest.
	Most int `json:"most"`
}

// ChatThreadAnswer is what was said there, the oldest first.
type ChatThreadAnswer struct {
	Messages []ChatMessage `json:"messages,omitempty"`

	// Older is how many are left out between the first and the others. Short is that the
	// newest are missing, as where the app lists a thread from its start and there was no
	// time to come to its end.
	Older int  `json:"older,omitempty"`
	Short bool `json:"short,omitempty"`
}

// ChatMessage is one message of a thread.
type ChatMessage struct {
	// ID is what the definition's event of it calls the message.
	ID string `json:"id"`

	// By is the account that wrote it, as the definition's events name one: the engine reads
	// off it which are the agent's own words. Name is for a message that no account wrote,
	// such as a workflow's.
	By   string `json:"by,omitempty"`
	Name string `json:"name,omitempty"`

	// Text is what it says, and Files the names of those that came with it.
	Text  string   `json:"text,omitempty"`
	Files []string `json:"files,omitempty"`
}
