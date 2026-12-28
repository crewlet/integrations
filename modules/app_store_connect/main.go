// Command app_store_connect is the program of the App Store Connect module.
//
// # A key reaches more than its agent may
//
// Apple makes a key for a team and a role, and it reaches every app of that team. So the
// program holds each call to the agent's own apps before it is made: it finds the app of
// everything the call names, in its path, its query and its body ([desk.place]), and refuses
// one that it can't find. What comes back is cut to those apps too ([desk.cut]).
//
// # Who sees a change decides who allows it
//
// The same operation edits a draft that nobody outside the team sees, or a page on sale. So
// a change is judged by what it is made to at that moment ([desk.class]), and a state that
// can't be read counts as the one that more people see.
//
// The package apple has Apple's API as tables: each operation, the roles that may call it,
// and the ways from a resource to its app.
package main

import (
	_ "time/tzdata" // Apple's sales day is one in Pacific time.

	"github.com/crewlet/integrations/sdk/go/module"
)

var program = module.Program{
	Accounts: accounts,
	Options:  options,
	Tools: map[string]module.Tool{
		"operations": operations,
		"read":       read,
		"reviews":    reviews,
		"sales":      sales,
	},
	Plans: map[string]module.Plan{
		"change":           change,
		"administer":       change,
		"reply_to_reviews": reply,
	},
}

func main() { module.Serve(program) }
