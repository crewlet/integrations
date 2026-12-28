// The program of the module for AWS: it gives each agent an IAM role of its own, writes the
// script that sets a company's account up, and lists what the account runs.
package main

import "github.com/crewlet/integrations/sdk/go/module"

func main() { module.Serve(program()) }

func program() module.Program {
	return module.Program{
		Company:  company,
		Draw:     draw,
		Options:  options,
		Accounts: accounts,
		Change:   change,
		Atlas: map[string]module.AtlasPart{
			"account":        accountPart,
			"instances":      instances.part,
			"databases":      databases.part,
			"load_balancers": balancers.part,
			"queues":         queues.part,
			"buckets":        bucketsPart,
			"dns":            dnsPart,
		},
	}
}
