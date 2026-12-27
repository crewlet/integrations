// Command cloudflare is the program of the Cloudflare module. It makes each agent an
// account API token at its level and renews and deletes it, with the one token the
// company gave. It reads the account for the atlas and for two checks as well.
package main

import "github.com/crewlet/integrations/sdk/go/module"

var program = module.Program{
	Company:  company,
	Accounts: accounts,
	Options:  options,
	Change:   change,
	Atlas: map[string]module.AtlasPart{
		"zones": zonesPart, "workers": workersPart, "pages": pagesPart, "tunnels": tunnelsPart, "buckets": bucketsPart,
	},
	Checks: map[string]module.Check{
		"zone_status": {Read: zoneStatus, Holds: reads(zoneRead)},
		"dns_record":  {Read: dnsRecord, Holds: reads(zoneRead, dnsRead)},
	},
}

func main() { module.Serve(program) }
