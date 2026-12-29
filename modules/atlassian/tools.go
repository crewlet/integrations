package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

func argsOf[T any](q module.ToolQuestion) (args T, err error) {
	err = json.Unmarshal(q.Args, &args)
	return args, err
}

// asAgent is the product as the agent that calls.
func asAgent(run *module.Run, q module.ToolQuestion) api { return atGateway(run, q.Question) }

// atGateway is the product as the agent that a question is about. A SERVICE ACCOUNT'S TOKEN
// WORKS HERE ALONE, and not at the site's own address.
func atGateway(run *module.Run, q module.Question) api {
	p := catalog[q.Product]
	return api{http: run.HTTP("agent"), name: p.title, root: gatewayOf(q)}
}

// gatewayOf is the product's address for a service account.
func gatewayOf(q module.Question) string {
	return admin + "/ex/" + catalog[q.Product].word + "/" + url.PathEscape(q.Base.Text("cloud_id"))
}

// told is a no of the product's as the agent reads it, with its reason.
func (f *fault) told() string { return f.name + " did not do it" + f.reason() }

// answered is err as the agent reads it.
func answered(err error) error {
	if no := denied(err); no != nil {
		return &module.Refused{Said: no.told()}
	}
	return err
}

// answering are these tools with each no of the product's in words for the agent.
func answering(tools map[string]module.Tool) map[string]module.Tool {
	out := map[string]module.Tool{}
	for name, tool := range tools {
		out[name] = func(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
			said, err := tool(ctx, run, q)
			if no := denied(err); no != nil {
				return nil, &module.Refused{Said: no.told() + roleOf(ctx, run, q, no)}
			}
			return said, err
		}
	}
	return out
}

// roleOf is what the agent has there, as a further sentence after a no that may be for want of
// a permission. ATLASSIAN OFTEN SAYS SO IN WORDS ALONE: what somebody may not see is not there
// for them, with a 404.
func roleOf(ctx context.Context, run *module.Run, q module.ToolQuestion, no *fault) string {
	if no.outcome != module.OutcomeForbidden && no.outcome != module.OutcomeRefused && !strings.Contains(strings.ToLower(no.said), "permission") {
		return ""
	}
	const how = " An administrator can choose another role for you in Crewlet."
	s, at, err := opened(ctx, run, q.Question)
	if err != nil {
		return how
	}
	all, err := s.offers(ctx, at)
	i := slices.IndexFunc(all, func(l module.LevelOffer) bool { return l.Value == q.Agent.Level })
	if err != nil || i < 0 {
		return how
	}
	return " Your role there is " + all[i].Label + "." + how
}

// person is somebody as Jira names them.
type person struct {
	ID   string `json:"accountId"`
	Name string `json:"displayName"`
}

// said is them for the agent, who can tell them of something with it. Nobody is empty.
func (p *person) said() string {
	if p == nil || p.ID == "" {
		return ""
	}
	return strings.TrimSpace(p.Name + " " + mentionOpens + p.ID + mentionCloses)
}

// me is the account that the agent works as.
func me(ctx context.Context, a api, q module.ToolQuestion) (id string, err error) {
	var is person
	err = a.call(ctx, http.MethodGet, catalog[q.Product].me, nil, &is)
	return is.ID, err
}
