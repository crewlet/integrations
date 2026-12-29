// The program of the Atlassian module. It looks after the agents' service accounts in the
// company's Atlassian organization, their access to Jira and to Confluence, and the webhooks
// that bring what happens in both. The company may keep its work in the one and its pages in
// the other.
//
// AN AGENT HAS ONE SERVICE ACCOUNT FOR BOTH PRODUCTS, and a token of its own for each. The
// product that is turned on first makes the account, and the last that is removed deletes it.
package main

import "github.com/crewlet/integrations/sdk/go/module"

var program = module.Program{
	Company: company,
	Atlas:   map[string]module.AtlasPart{"products": products},
	Products: map[string]module.Program{
		"atlassian_jira":       {Company: productCheck, Webhook: jiraWebhook, Accounts: accounts, Options: options, Change: change, Tools: answering(issueTools), Plans: issuePlans, Fetch: issueEvent, TrackerProjects: projectsThere},
		"atlassian_confluence": {Company: productCheck, Webhook: confluenceWebhooks, Accounts: accounts, Options: options, Change: change, Tools: answering(pageTools), Plans: pagePlans, Fetch: pageEvent, Knowledge: wiki},
	},
}

func main() { module.Serve(program) }
