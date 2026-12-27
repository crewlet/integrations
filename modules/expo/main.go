// Command expo is the program of the Expo module. It reads what each agent's robot may
// do, what the atlas shows of the account, and where a build stands. It changes nothing
// at Expo, where only a person can make a robot.
package main

import "github.com/crewlet/integrations/sdk/go/module"

var program = module.Program{
	Company:  company,
	Accounts: accounts,
	Atlas:    map[string]module.AtlasPart{"projects": projects},
	Checks:   map[string]module.Check{"build": {Read: latestBuild, Holds: readsBuilds}},
}

func main() { module.Serve(program) }
