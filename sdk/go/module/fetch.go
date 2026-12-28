package module

import "encoding/json"

// FetchQuestion asks for what an event leaves out, for one that has `fetch` in the
// definition: some vendors tell that a comment was written, and not what it says.
//
// It is asked as the event is routed, when its `when` holds, and only looks. THE ENGINE ROUTES
// NOTHING ELSE MEANWHILE, so ask for no more than the event reads.
//
// A [*Refused] is that the vendor won't tell, as where the comment is gone by now. The event
// is then judged by what the delivery itself says. After any other error the engine asks
// again, for some ten minutes, and then does the same.
type FetchQuestion struct {
	Question

	// Event is which one it is, by its place under `webhook.events`, from 0.
	Event    int      `json:"event"`
	Delivery Delivery `json:"delivery"`
}

// Delivery is what the vendor sent, without what proves it.
type Delivery struct {
	// Headers are those that the definition reads, by the names it has for them.
	Headers map[string]string `json:"headers,omitempty"`
	Query   map[string]string `json:"query,omitempty"`
	Body    json.RawMessage   `json:"body"`
}

// FetchAnswer is what the vendor said of it.
type FetchAnswer struct {
	// Fetched is what the event reads as `fetched.<path>`: a struct or a map, 64 KiB of JSON
	// at the most. Shorten a long text yourself.
	Fetched any `json:"fetched,omitempty"`
}
