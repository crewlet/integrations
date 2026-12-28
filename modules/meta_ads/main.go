// Command meta_ads is the program of the Meta Ads module.
//
// # Whom a call is made as
//
// Agents share the one system user that the company has at Meta, and each call is made with the
// token that may do the least and still covers it ([api.as]). The company may give an agent a
// system user of its own instead ([systemUsers], [changeUser]), which every call of that agent's is
// made as, so that Meta's own history names the agent. Either way the engine holds an agent to its level, and this
// program to its ad accounts: a call is placed in one of them ([desk.place]), everything that it
// names is looked at first ([desk.holds]), and what comes back is cut to them ([desk.cut]).
//
// # What a change comes to
//
// The same operation pauses a campaign or doubles its budget. So a change is judged by the fields
// that it changes on the thing as it is now ([desk.class]): a pause, a lower amount and a new name
// are made at once, and an administrator allows the rest. What can't be read counts as what asks
// for more.
//
// A change that has to do with money says what it adds to what the ad account can spend in a day
// ([desk.money]), and the engine holds that to the company's limits.
//
// The package meta has Meta's API as a table.
package main

import (
	_ "time/tzdata" // An ad account counts its days in a time zone of its own.

	"github.com/crewlet/integrations/sdk/go/module"
)

var program = module.Program{
	Company:  company,
	Options:  options,
	Accounts: systemUsers,
	Change:   changeUser,
	Tools: map[string]module.Tool{
		"operations": operations,
		"read":       read,
		"accounts":   accounts,
		"list":       list,
		"insights":   insights,
	},
	Plans: map[string]module.Plan{
		"pause":               setStatus(paused),
		"enable":              setStatus(active),
		"set_budget":          setBudget,
		"set_bid":             setBid,
		"change_targeting":    changeTargeting,
		"create_ad":           createAd,
		"create_app_campaign": createAppCampaign,
		"change":              change,
		"administer":          change,
	},
	Atlas: parts,
}

func main() { module.Serve(program) }
