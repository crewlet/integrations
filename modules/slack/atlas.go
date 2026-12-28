package main

import (
	"context"
	"net/url"

	"github.com/crewlet/integrations/sdk/go/module"
)

// workspace tells the atlas which workspace the agents' apps are in, and nobody who is in it.
// Any of the apps can say so, and the first that Slack still knows does.
func workspace(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	for _, agent := range q.Agents {
		is, err := whoIs(ctx, run.For(agent.Handle))
		if came(err, module.OutcomeRefused) {
			continue
		}
		if err != nil {
			return module.AtlasAnswer{}, no(err, "say which workspace this is")
		}
		says := map[string]string{"account_ref": is.TeamID, "account_name": is.Team}
		if at, err := url.Parse(is.Site); err == nil && at.Host != "" {
			says["site"] = at.Scheme + "://" + at.Host
		}
		return module.AtlasAnswer{Entries: []module.Entry{{At: "team", Kind: "vendor_account", Says: says}}}, nil
	}
	return module.AtlasAnswer{}, &module.Refused{
		Said: "Slack accepts the token of no agent's app.", Remedy: "Approve an agent's app in the workspace again",
	}
}
