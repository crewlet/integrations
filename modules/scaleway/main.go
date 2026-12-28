// Command scaleway is the program of the Scaleway module. It makes each agent an IAM
// application with a policy at its level and one API key, and renews and deletes them, with
// the one key the company gave. It reads the Organization for the atlas as well.
package main

import "github.com/crewlet/integrations/sdk/go/module"

var program = module.Program{
	Company:  company,
	Accounts: accounts,
	Options:  options,
	Change:   change,
	Atlas: map[string]module.AtlasPart{
		"projects": projectsPart, "servers": serversPart, "clusters": clustersPart, "balancers": balancersPart,
		"databases": databasesPart, "redis": redisPart, "buckets": bucketsPart, "dns": dnsPart, "containers": containersPart, "functions": functionsPart,
	},
}

func main() { module.Serve(program) }
