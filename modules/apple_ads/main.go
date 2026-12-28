// Command apple_ads is the program of the Apple Ads module.
//
// # Agents share the company's API user
//
// Apple has no account for an agent, so every call is signed as the one API user that the
// company has. The engine holds an agent to its level, and this program to its ad accounts:
// each call is made in one of them, everything that it names is looked at first ([desk.holds]),
// and what comes back is cut to them ([desk.cut]).
//
// # What a change comes to
//
// The same operation pauses a campaign or doubles its budget. So a change is judged by the
// fields that it changes on the thing as it is now ([desk.class]): a pause, a lower amount and
// a new name are made at once, and an administrator allows the rest. What can't be read counts
// as what asks for more.
//
// A change that has to do with money says what it adds to what the ad account can spend in a
// day ([desk.money]), and the engine holds that to the company's limits.
//
// The package apple has Apple's API as a table.
package main

import (
	_ "time/tzdata" // An ad account counts its days in a time zone of its own.

	"github.com/crewlet/integrations/sdk/go/module"
)

var program = module.Program{
	Draw:    draw,
	Company: company,
	Options: options,
	Tools: map[string]module.Tool{
		"operations": operations,
		"read":       read,
		"report":     report,
	},
	Plans: map[string]module.Plan{
		"pause":        pause,
		"set_budget":   setBudget,
		"set_bids":     setBids,
		"upload_image": uploadImage,
		"change":       change,
		"administer":   change,
	},
	Atlas: parts,
}

func main() { module.Serve(program) }
