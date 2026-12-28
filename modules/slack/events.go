package main

import (
	"context"

	"github.com/crewlet/integrations/sdk/go/module"
)

// webhook keeps an agent's app as it is to be, its permissions included: what an app hears of
// and what it may do stand in one manifest.
//
// WHAT IT MAY DO HOLDS FROM THE NEXT APPROVAL ON. The token that the agent works with is as it
// was approved, and [accounts] tells of one that lacks something.
func webhook(ctx context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
	var answer module.WebhookAnswer
	if q.Agent == nil {
		return answer, nil
	}
	id := q.Agent.Settings.Text("app_id")
	if id == "" {
		return answer, nil
	}
	gone, was, err := putRight(ctx, run, id, module.Addresses{Webhook: q.Address}, q.Test)
	if gone || err != nil || !q.Test || len(was) == 0 {
		return answer, err // One that is gone is told of with the account.
	}
	answer.Found = []module.Found{{
		Kind: module.IngressBlocked, Title: "App changed at Slack", URL: appPage(id),
		Said: "The app of " + q.Agent.Name + " is not as Crewlet made it. This differs: " + and(was) + ". Crewlet puts it right at the next sync.",
	}}
	return answer, nil
}
