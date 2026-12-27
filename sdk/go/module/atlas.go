package module

import (
	"context"
	"fmt"
	"strings"
)

// AtlasPart reads one part of what the company has at the vendor, for an entry under the
// definition's `atlas.parts`.
//
// IT RETURNS THE WHOLE PART EACH TIME, since the atlas forgets what is not among it. So a
// listing that breaks off is an error, and never a shorter part. A part that has more
// than can be read is a [TooMany].
type AtlasPart func(ctx context.Context, run *Run, q AtlasQuestion) ([]Entry, error)

// AtlasQuestion asks for one part.
type AtlasQuestion struct {
	Question

	// Part is its name in the definition.
	Part string `json:"part"`
}

// Entry is one thing at the vendor, in the atlas's words. sdk/protocol.md has them all.
type Entry struct {
	// At is where the vendor's answer has it, such as "zones[3]", for whoever asks why
	// one is not on the atlas.
	At string `json:"at,omitempty"`

	Kind string `json:"kind"`

	// Key is which one. A vendor_account without one is the account that the connection is
	// to, whose key the engine makes of the settings. One with a key is another account.
	Key string `json:"key,omitempty"`

	// Named says that the vendor doesn't hold the thing itself and only tells something
	// of it, so this is no claim that it exists.
	Named bool `json:"named,omitempty"`

	// Says are its facts, by the atlas's name for each. For a second value of one, such as
	// another address of a host, the entry is there again.
	Says map[string]string `json:"says,omitempty"`

	Relates []Relation `json:"relates,omitempty"`
}

// Relation is a line from an entry to another.
type Relation struct {
	As string `json:"as"`
	To Target `json:"to"`
}

// Target is the entry that a line goes to, whose key is as [Entry.Key] is.
type Target struct {
	Kind string `json:"kind"`
	Key  string `json:"key,omitempty"`
}

// TooMany is the error of a part that has more than the program reads: TooMany(5000) says
// that there are more than 5000. The engine leaves what the atlas has of the part as it
// was, and tells a person that there are too many.
type TooMany int

func (n TooMany) Error() string {
	return fmt.Sprintf("there are more than %d, which are too many to read", int(n))
}

// KeySegment is a name of the vendor's as one segment of an entry's key: letters, digits
// and . _ + - as they are, and every other byte as ~ and its two hex digits. So a name
// with a space or a slash has a key as well, and no two names share one.
func KeySegment(name string) string {
	var out strings.Builder
	for i := range len(name) {
		c := name[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("._+-", c) >= 0 {
			out.WriteByte(c)
		} else {
			fmt.Fprintf(&out, "~%02x", c)
		}
	}
	return out.String()
}
