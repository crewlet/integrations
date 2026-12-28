// Package searchconsole is Google Search Console.
//
// A property is what an agent is narrowed to. A person makes the agent's account a user of each,
// since Google has no API for that, and every call is held to those properties before it goes
// out ([made]).
package searchconsole

import (
	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// Program answers for the product search_console.
func Program() module.Program {
	setup := growth.Setup{At: "Search Console", APIs: []string{"searchconsole.googleapis.com", "siteverification.googleapis.com", "indexing.googleapis.com"}}
	return module.Program{
		Company: setup.Check, Options: offered, Accounts: identity.Accounts, Change: identity.Change,
		Tools: map[string]module.Tool{
			"operations":         catalog.Search,
			"sites":              sitesTool,
			"search_analytics":   searchAnalytics,
			"sitemaps":           sitemaps,
			"inspect_url":        inspect,
			"verification_token": token,
			"read":               read,
		},
		Plans: map[string]module.Plan{
			"submit_sitemap":  submit,
			"notify_indexing": notify,
			"verify_site":     verify,
			"update_owners":   updateOwners,
			"change":          change,
			"administer":      change,
		},
	}
}
