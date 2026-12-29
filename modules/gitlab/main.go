// Command gitlab is the program of the GitLab module. It makes and keeps a service account
// for each agent in the company's group, registers the webhook that brings what happens
// there and tells whose words a new issue has, reads what the atlas shows of the group, and
// answers for the company's code.
package main

import "github.com/crewlet/integrations/sdk/go/module"

var program = module.Program{
	Company:  company,
	Webhook:  webhook,
	Missed:   missed,
	Resend:   resend,
	Accounts: accounts,
	Options:  options,
	Change:   change,
	Code:     code,
	Fetch:    issueOpened,
	Atlas: map[string]module.AtlasPart{
		"group": theGroup, "projects": projects, "pipelines": pipelines,
	},
}

func main() { module.Serve(program) }
