// Command datadog is the program of the Datadog module. It registers the webhook that
// brings a monitor's alerts, makes and keeps a service account for each agent, and reads
// what the atlas shows of the organization.
package main

import "github.com/crewlet/integrations/sdk/go/module"

var program = module.Program{
	Company:  company,
	Webhook:  webhook,
	Accounts: accounts,
	Options:  options,
	Change:   change,
	Atlas: map[string]module.AtlasPart{
		"organization": organization, "monitors": monitors, "services": services, "hosts": hosts, "tests": tests,
	},
	Checks: map[string]module.Check{"monitor": {Read: monitorState, Holds: readsMonitors}},
}

func main() { module.Serve(program) }
