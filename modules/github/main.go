// Command github is the program of the GitHub module. It keeps each agent's app to what the
// company gives that agent. It reads and merges pull requests, and reads files, checks and
// what the atlas shows, each time as one of those apps. For a company that wants to hear of
// every repository it keeps the organization's webhook. It has GitHub send again what Crewlet
// missed.
package main

import "github.com/crewlet/integrations/sdk/go/module"

var program = module.Program{
	Company: companysToken,
	Webhook: webhook,
	Missed:  missed, Resend: resend,
	Accounts: accounts, Options: options, Change: changes,
	Trip: trip, TripBack: back,
	Code: module.Code{
		Change: change, Checks: checks, Contains: contains, Merge: merge,
		Repositories: repositories, Branches: branches,
		Commit: commit, Files: files, File: file,
	},
	Checks: watched,
	Atlas:  parts,
}

func main() { module.Serve(program) }
