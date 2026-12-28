// Command slack is the program of the Slack module. It makes each agent's app and keeps it as
// it should be, and takes what a person's approval of it brings. It reads channels, threads,
// files and people for the agents, each as that agent's app.
package main

import "github.com/crewlet/integrations/sdk/go/module"

var program = module.Program{
	Company:  manages,
	Webhook:  webhook,
	Accounts: accounts, Change: changes,
	Trip: trip, TripBack: back,
	ChatThread: chatThread,
	Tools: map[string]module.Tool{
		"read_channel": readChannel, "read_thread": readThread, "read_file": readFile,
		"find_channels": findChannels, "find_people": findPeople,
	},
	Atlas: map[string]module.AtlasPart{"workspace": workspace},
}

func main() { module.Serve(program) }
