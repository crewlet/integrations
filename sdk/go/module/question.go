package module

import "time"

// Question is what every question says beside what it asks.
type Question struct {
	// Now is the engine's clock, and Until when it waits for the answer no longer. A
	// handler's context ends a little before that, so there is time to answer with
	// what it has by then.
	Now   time.Time `json:"now"`
	Until time.Time `json:"until"`

	// Module is this program's, as its definition says.
	Module struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"module"`

	// Product is which of the module's products the question is about, by its name in the
	// definition's `products`, and empty for the module itself.
	Product string `json:"product"`

	// Connection is what the company calls the connection that the question is about.
	Connection string `json:"connection"`

	// Company is what the company answered in the connection's form, and what the
	// engine keeps for it.
	Company Values `json:"company"`

	// Base is the same of the connection that a product's rests on, which is one to the
	// module itself. It is nil where the question is about no product.
	Base Values `json:"base"`
}

// Agent is one that a question is about.
type Agent struct {
	Handle string `json:"handle"`
	Name   string `json:"name"`

	// Short is the handle in 27 characters at the most, small letters, digits and dashes,
	// with a part of its hash, so that no two agents share one. It is for a vendor that allows
	// few characters, and is what `{agent.short}` stands for in the definition.
	Short string `json:"short"`

	// Settings are what was answered for this agent, and what the engine keeps for it.
	Settings Values `json:"settings"`
}

// Values are a form's answers and what is kept beside them, by the definition's name
// for each. What has no value is left out. A choice's further values stand under its
// name and their own, such as "region.host", and so do the named groups of a text's
// `shape.pattern`, and what a key that the engine made shows of itself: "key.jwks" and
// "key.id", or "authority.certificate".
//
// A SECRET IS ONLY EVER true. The engine signs requests with it, and tells no program
// what it is.
type Values map[string]any

// Has is whether there is a value, which is all there is to know of a secret.
func (v Values) Has(name string) bool {
	_, there := v[name]
	return there
}

// Text is a value that is a text, and empty where there is none.
func (v Values) Text(name string) string {
	text, _ := v[name].(string)
	return text
}

// On is whether a toggle is on.
func (v Values) On(name string) bool {
	on, _ := v[name].(bool)
	return on
}

// List is a value that is a list of texts, and nil where there is none.
func (v Values) List(name string) []string {
	var list []string
	switch all := v[name].(type) {
	case []string:
		return all
	case []any:
		for _, one := range all {
			if text, ok := one.(string); ok {
				list = append(list, text)
			}
		}
	}
	return list
}

// Refused is an error that a person has to do something about: the vendor won't, or
// not before somebody changes something there. A handler returns it as its error, and
// the engine shows its words where the question came from. Any other error is a fault,
// and the engine says that the module's program failed.
type Refused struct {
	// Said is what is wrong, in a sentence. It can't be empty.
	Said string `json:"said"`

	// Remedy is what to do about it, and URL where, an https address.
	Remedy string `json:"remedy,omitempty"`
	URL    string `json:"url,omitempty"`
}

func (r *Refused) Error() string { return r.Said }
