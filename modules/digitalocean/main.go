// Command digitalocean is the program of the DigitalOcean module. It proves what each
// agent's token may do and reads the team for the atlas. It changes nothing at
// DigitalOcean, where only a person can make a token and the engine ends one.
package main

import "github.com/crewlet/integrations/sdk/go/module"

var program = module.Program{
	Company:  company,
	Accounts: accounts,
	Atlas: map[string]module.AtlasPart{
		"team": teamPart, "droplets": dropletsPart, "clusters": clustersPart, "databases": databasesPart,
		"balancers": balancersPart, "domains": domainsPart, "apps": appsPart, "buckets": bucketsPart,
	},
}

func main() { module.Serve(program) }
