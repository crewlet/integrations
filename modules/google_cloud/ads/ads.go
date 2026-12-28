// Package ads is Google Ads: queries, and every method of its API.
//
// AN AGENT IS HELD TO ITS AD ACCOUNTS HERE, before a call goes out, since its account at Google may
// be a user of more. A call acts in the account that its address or its body names, and all that
// its body names has to be in that one, but for the field of three methods that is there to name
// another ([joins]).
//
// WHAT A CHANGE COMES TO IS JUDGED BY WHAT IS THERE NOW: it is read first, and each mutation has
// the class of the highest thing that it does ([judge]). Whatever could not be read, and whatever
// no rule names, has the highest class that it may have. The rules ([families]) go by what a
// change can do. What can cost more is spend: a higher budget or bid, a wider target, something
// that is turned on. What customers read is public, and a pause or a lower amount is made at once.
//
// AN AMOUNT IS HELD TO THE COMPANY'S LIMITS BY WHAT A DAY COMES TO ([desk.money]), which the engine
// compares. One of an administrator's kind that can cost more as well is made as two calls, since
// limits hold for the kind spend alone.
//
// AN ACCOUNT IS OFTEN REACHED THROUGH A MANAGER, and Google wants to be told through which. That is
// looked up and remembered ([ways]).
package ads

import (
	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// Program answers for the product google_ads.
func Program() module.Program {
	setup := growth.Setup{At: catalog.At, APIs: []string{"googleads.googleapis.com"}}
	return module.Program{
		Company: setup.Check, Options: offered, Accounts: identity.Accounts, Change: identity.Change,
		Atlas: map[string]module.AtlasPart{"accounts": onAtlas},
		Tools: map[string]module.Tool{
			"operations": catalog.Search,
			"accounts":   accounts,
			"query":      query,
			"read":       readTool,
		},
		Plans: map[string]module.Plan{
			"pause":      pause,
			"set_budget": setBudget,
			"change":     change,
			"administer": change,
		},
	}
}
