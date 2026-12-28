// Package analytics is Google Analytics: reports, and every method of the Data and Admin APIs.
//
// AN AGENT IS HELD TO ITS PROPERTIES HERE, before a call goes out, since its account at Google
// may be a user of more. A call can name a property in its address, in its body, or by naming
// something in one, and a call about an account reaches every property in that.
//
// GOOGLE DOES NOT SHOW AN ACCOUNT ITS OWN ROLE at a property. So an agent whose person gave it
// less than its level finds that out when Google refuses a call.
package analytics

import (
	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// Program answers for the product google_analytics.
func Program() module.Program {
	setup := growth.Setup{At: "Google Analytics", APIs: []string{"analyticsadmin.googleapis.com", "analyticsdata.googleapis.com"}}
	return module.Program{
		Company: setup.Check, Options: offered, Accounts: identity.Accounts, Change: identity.Change,
		Tools: map[string]module.Tool{
			"operations":      catalog.Search,
			"properties":      propertiesTool,
			"report":          runReport,
			"realtime_report": runRealtime,
			"read":            read,
		},
		Plans: map[string]module.Plan{
			"mark_key_event": markKeyEvent,
			"change":         change,
			"administer":     change,
		},
	}
}
