package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/crewlet/integrations/sdk/go/module"
)

// issueTools are the two of Jira's that a request in the definition can't make: Jira refuses
// a field that is there and empty, such as an assignee that is nobody.
var issueTools = map[string]module.Tool{"create_issue": createIssue, "update_issue": updateIssue}

// asAgent is the product as the agent that calls.
func asAgent(run *module.Run, q module.ToolQuestion) api { return atGateway(run, q.Question) }

// atGateway is the product as the agent that a question is about. A SERVICE ACCOUNT'S TOKEN
// WORKS HERE ALONE, and not at the site's own address.
func atGateway(run *module.Run, q module.Question) api {
	p := catalog[q.Product]
	return api{http: run.HTTP("agent"), name: p.title, root: admin + "/ex/" + p.word + "/" + url.PathEscape(q.Base.Text("cloud_id"))}
}

// answered is err as the agent reads it: a no of the product's with its reason.
func answered(err error) error {
	if no := denied(err); no != nil {
		return &module.Refused{Said: no.name + " did not do it" + no.reason()}
	}
	return err
}

// issue is what an agent gave for one. What is nil was left out.
type issue struct {
	Key         string    `json:"issue"`
	Project     *string   `json:"project"`
	Type        *string   `json:"type"`
	Summary     *string   `json:"summary"`
	Description *string   `json:"description"`
	Assignee    *string   `json:"assignee"`
	Priority    *string   `json:"priority"`
	Parent      *string   `json:"parent"`
	Labels      *[]string `json:"labels"`
	Due         *string   `json:"due"`
}

// fields are those that were given, as version 2 of Jira's API takes them. Its texts are
// plain, where version 3 has a tree.
func (i issue) fields() map[string]any {
	out := map[string]any{}
	for name, value := range map[string]*string{"summary": i.Summary, "description": i.Description, "duedate": i.Due} {
		if value != nil {
			out[name] = *value
		}
	}
	for name, in := range map[string]struct {
		key   string
		value *string
	}{
		"project": {"key", i.Project}, "issuetype": {"name", i.Type}, "assignee": {"accountId", i.Assignee},
		"priority": {"name", i.Priority}, "parent": {"key", i.Parent},
	} {
		if in.value != nil {
			out[name] = map[string]string{in.key: *in.value}
		}
	}
	if i.Labels != nil {
		out["labels"] = *i.Labels
	}
	return out
}

func createIssue(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var args issue
	if err := json.Unmarshal(q.Args, &args); err != nil {
		return nil, err
	}
	var made struct {
		Key string `json:"key"`
	}
	if err := asAgent(run, q).call(ctx, http.MethodPost, "/rest/api/2/issue", map[string]any{"fields": args.fields()}, &made); err != nil {
		return nil, answered(err)
	}
	return map[string]string{"issue": made.Key, "url": addressOf(q.Base) + "/browse/" + made.Key}, nil
}

func updateIssue(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var args issue
	if err := json.Unmarshal(q.Args, &args); err != nil {
		return nil, err
	}
	fields := args.fields()
	if len(fields) == 0 {
		return nil, &module.Refused{Said: "Nothing was given to change."}
	}
	if err := asAgent(run, q).call(ctx, http.MethodPut, "/rest/api/2/issue/"+url.PathEscape(args.Key), map[string]any{"fields": fields}, nil); err != nil {
		return nil, answered(err)
	}
	return args.Key + " is changed.", nil
}
