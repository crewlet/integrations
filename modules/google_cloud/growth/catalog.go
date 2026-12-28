package growth

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Class is what a method does, and so what it takes. Each is above the ones before it.
type Class int

// The classes. An administrator is asked about each call from Public on, and Never is a method
// that no agent is offered.
const (
	Read Class = iota
	Operate
	Public
	Spend
	Admin
	Never
)

// Tool is the tool that calls the methods of a class.
func (c Class) Tool() string {
	switch c {
	case Read:
		return "read"
	case Admin:
		return "administer"
	}
	return "change"
}

// Operation is one method of an API.
type Operation struct {
	ID     string // Google's own, such as webmasters.sitemaps.submit
	Method string
	URL    string // with {name} for what a call says
	Class  Class

	// Reads says that it only reads, whatever its method. The definition lists it under
	// `program.reads` then.
	Reads bool

	// Text says that its answer is no JSON, such as a report as CSV.
	Text bool

	// Upload says that its body is a file and nothing else ([Call.File]).
	Upload bool

	// Repeats are the parameters of its query, in lowerCamel, that Google takes more than once.
	Repeats []string

	// Role is the least role at Google that may call it, as Google calls it, and empty where
	// any account may.
	Role string

	// Level is the one from which it is there, where that is not its class's ([Catalog.Needs]).
	Level string

	// As is which of the product's auths signs it, the one with the narrowest scope that does.
	As string

	// Most is the highest class that a call may come to where the product judges each one by
	// itself ([Act.Class]), and Class the least. Read says that it does not.
	Most Class

	// Fields are those of a change that are of a class of their own. A change that has none of
	// them is of the highest class that its Class and these come to.
	Fields []Field

	Final bool   // nobody can undo it
	Why   string // why it is of its class, or not offered, as one sentence
}

// Field is a field that is of a class of its own.
type Field struct {
	Path  string // in lowerCamel, dotted, and of a map without its key: lines.state
	Class Class
	Safe  []any // the values that stop something, which are of the class Operate
}

// judge is the class of a change of these fields.
func (op Operation) judge(changes []Change) Class {
	if len(op.Fields) == 0 || len(changes) == 0 {
		return op.Class
	}
	other := op.Class
	for _, f := range op.Fields {
		other = max(other, f.Class)
	}
	out := Read
	for _, c := range changes {
		class := other
		if i := slices.IndexFunc(op.Fields, func(f Field) bool { return f.Path == c.field() }); i >= 0 {
			if class = op.Fields[i].Class; slices.Contains(op.Fields[i].Safe, c.Now) {
				class = Operate
			}
		}
		out = max(out, class)
	}
	return out
}

// most is the highest class that a call of the method may come to.
func (op Operation) most() Class { return max(op.judge([]Change{{}}), op.Most) }

// takes reports whether this tool calls the method.
func (op Operation) takes(tool string) bool {
	return op.Class.Tool() == tool || tool == Admin.Tool() && op.most() == Admin
}

// Catalog is a product's API.
type Catalog struct {
	// At is what the product is called.
	At string

	// Operations are all of its methods. It is a function so that a program that is asked about
	// something else does not build them.
	Operations func() []Operation

	// Levels are the definition's, least first, and Needs the one from which the methods of a
	// class are there.
	Levels []string
	Needs  map[Class]string

	// Valid says whether value may stand for {name} in an address. Nil takes an ID.
	Valid func(name, value string) bool
}

// Find is the operation with that ID.
func (c *Catalog) Find(id string) (Operation, bool) {
	all := c.Operations()
	i := slices.IndexFunc(all, func(op Operation) bool { return op.ID == id })
	if i < 0 {
		return Operation{}, false
	}
	return all[i], true
}

// lacks is the level that an agent at level would need for op, and empty where it has it.
func (c *Catalog) lacks(op Operation, level string) string {
	if needs := cmp.Or(op.Level, c.Needs[op.Class]); slices.Index(c.Levels, needs) > slices.Index(c.Levels, level) {
		return needs
	}
	return ""
}

// piece is how much of an answer an agent gets at once. The engine cuts one after 24,000
// characters.
const piece = 22_000

// Search finds methods by words in their ID and address, for the tool operations.
func (c *Catalog) Search(_ context.Context, _ *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		Text string `json:"text"`
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	words := strings.Fields(strings.ToLower(a.Text))
	var out strings.Builder
	found, shown := 0, 0
	for _, op := range c.Operations() {
		in := strings.ToLower(op.ID + " " + op.URL)
		if slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(in, w) }) || a.Kind != "" && !op.takes(a.Kind) {
			continue
		}
		found++
		if line := c.line(op, q.Agent.Level); out.Len()+len(line) <= piece {
			out.WriteString(line)
			shown++
		}
	}
	switch {
	case found == 0:
		return "No method has all of these words in its ID or address. Try one word alone.", nil
	case shown < found:
		return fmt.Sprintf("%d of %d. Give more words for the others.\n", shown, found) + out.String(), nil
	}
	return out.String(), nil
}

// line is a method as an agent finds it: which tool calls it, whether an administrator is asked,
// and which role it takes at Google.
func (c *Catalog) line(op Operation, level string) string {
	parts := []string{op.ID, op.Method + " " + op.URL}
	if op.Class == Never {
		return strings.Join(append(parts, "not offered: "+op.Why), " | ") + "\n"
	}
	tool := op.Class.Tool()
	if op.Most == Admin && op.Class != Admin {
		tool += " or " + Admin.Tool()
	}
	parts = append(parts, tool)
	if op.Class != Read {
		asks := "asks an administrator"
		switch {
		case op.Class == Operate && op.Most > Operate:
			asks = "at once, or asks an administrator, by what it changes"
		case op.Class == Operate:
			asks = "at once"
		}
		for _, f := range op.Fields {
			switch {
			case f.Class > Operate && len(f.Safe) > 0:
				asks += fmt.Sprintf(", asks for %s unless it is %v", f.Path, f.Safe[0])
			case f.Class > Operate:
				asks += ", asks for " + f.Path
			case op.Class > Operate:
				asks += ", at once for " + f.Path
			}
		}
		parts = append(parts, asks)
	}
	if op.Upload {
		parts = append(parts, "sends a file")
	}
	if op.Final {
		parts = append(parts, "can't be undone")
	}
	parts = append(parts, "role: "+cmp.Or(op.Role, "any"))
	if needs := c.lacks(op, level); needs != "" {
		parts = append(parts, "needs the level "+needs)
	}
	if op.Why != "" {
		parts = append(parts, op.Why)
	}
	return strings.Join(parts, " | ") + "\n"
}
