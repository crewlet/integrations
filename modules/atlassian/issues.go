package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// issueTools are Jira's. A text is wiki markup, as version 2 of its API has it, where version 3
// has a tree of nodes.
var issueTools = map[string]module.Tool{
	"read_issue": readIssue, "list_projects": listProjects, "list_fields": listFields,
	"create_issue": createIssue, "update_issue": updateIssue, "move_issue": moveIssue, "assign": assign,
	"link_issues": linkIssues, "comment": commentIssue, "edit_comment": editComment, "read_file": readIssueFile,
}

const jiraPlain = "/rest/api/2"

func issueAt(key string) string { return jiraPlain + "/issue/" + url.PathEscape(key) }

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
	Fields      []string  `json:"fields"` // the others, each as name=value
}

// own are the fields that a tool has an argument for, as far as they were given: Jira refuses
// one that is there and empty, such as an assignee that is nobody.
func (i issue) own() map[string]any {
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
	args, err := argsOf[issue](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	takes := func() ([]field, error) { return newIssueFields(ctx, a, *args.Project, *args.Type) }
	fields := args.own()
	if len(args.Fields) > 0 {
		known, lost := takes()
		if lost != nil {
			return nil, lost
		}
		if err = fieldsGiven(known, args.Fields, fields); err != nil {
			return nil, err
		}
	}
	var made struct {
		Key string `json:"key"`
	}
	err = a.call(ctx, http.MethodPost, jiraPlain+"/issue", map[string]any{"fields": fields}, &made)
	if faultOf(err, module.OutcomeWrong) != nil {
		if known, no := takes(); no == nil { // what Jira said is told in any case
			err = lacking(err, known, fields)
		}
	}
	if err != nil {
		return nil, err
	}
	return map[string]string{"issue": made.Key, "url": addressOf(q.Base) + "/browse/" + made.Key}, nil
}

func updateIssue(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[issue](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	fields := args.own()
	if len(args.Fields) > 0 {
		known, err := issueFields(ctx, a, args.Key)
		if err != nil {
			return nil, err
		}
		if err := fieldsGiven(known, args.Fields, fields); err != nil {
			return nil, err
		}
	}
	if len(fields) == 0 {
		return nil, &module.Refused{Said: "Nothing was given to change."}
	}
	if err := a.call(ctx, http.MethodPut, issueAt(args.Key), map[string]any{"fields": fields}, nil); err != nil {
		return nil, err
	}
	return args.Key + " is changed.", nil
}

// moveIssue moves an issue to another status. The way there can have fields of its own, such
// as a resolution.
func moveIssue(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct {
		Issue, Transition string
		Fields            []string
	}](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	takes := func() ([]field, error) {
		var all struct {
			Transitions []struct {
				ID     string           `json:"id"`
				Fields map[string]field `json:"fields"`
			} `json:"transitions"`
		}
		lost := a.get(ctx, issueAt(args.Issue)+"/transitions?expand=transitions.fields&transitionId="+url.QueryEscape(args.Transition), &all)
		for _, t := range all.Transitions {
			if t.ID == args.Transition {
				return byID(t.Fields), lost
			}
		}
		return nil, lost
	}
	sent, fields := map[string]any{"transition": map[string]string{"id": args.Transition}}, map[string]any{}
	if len(args.Fields) > 0 {
		known, lost := takes()
		if lost != nil {
			return nil, lost
		}
		if err = fieldsGiven(known, args.Fields, fields); err != nil {
			return nil, err
		}
		sent["fields"] = fields
	}
	err = a.call(ctx, http.MethodPost, issueAt(args.Issue)+"/transitions", sent, nil)
	if faultOf(err, module.OutcomeWrong) != nil {
		if known, no := takes(); no == nil {
			err = lacking(err, known, fields)
		}
	}
	if err != nil {
		return nil, err
	}
	return args.Issue + " is moved.", nil
}

func assign(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct {
		Issue   string `json:"issue"`
		Account string `json:"account_id"`
	}](q)
	if err != nil {
		return nil, err
	}
	if err := asAgent(run, q).call(ctx, http.MethodPut, issueAt(args.Issue)+"/assignee", map[string]string{"accountId": args.Account}, nil); err != nil {
		return nil, err
	}
	return args.Issue + " is assigned.", nil
}

// listFields says what an issue takes, or a new one of a type.
func listFields(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct{ Issue, Project, Type string }](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	var known []field
	switch {
	case args.Issue != "":
		known, err = issueFields(ctx, a, args.Issue)
	case args.Project != "" && args.Type != "":
		known, err = newIssueFields(ctx, a, args.Project, args.Type)
	default:
		return nil, &module.Refused{Said: "Say which issue, or the project and the type of a new one."}
	}
	if err != nil {
		return nil, err
	}
	type row struct {
		Name     string `json:"name"`
		ID       string `json:"id"`
		Required bool   `json:"required,omitempty"`
		Takes    string `json:"takes"`
	}
	all := make([]row, len(known))
	for i, f := range known {
		all[i] = row{f.Name, f.ID, f.needed(), f.takes()}
	}
	return map[string]any{"fields": all}, nil
}

func listProjects(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct {
		Query string
		From  int
	}](q)
	if err != nil {
		return nil, err
	}
	path := jiraPlain + "/project/search?maxResults=50&orderBy=key&startAt=" + strconv.Itoa(args.From)
	if args.Query != "" {
		path += "&query=" + url.QueryEscape(args.Query)
	}
	var found struct {
		counting
		Rows []struct {
			Key  string `json:"key"`
			Name string `json:"name"`
		} `json:"values"`
	}
	if err := asAgent(run, q).get(ctx, path, &found); err != nil {
		return nil, err
	}
	out := map[string]any{"projects": found.Rows}
	if next := found.From + len(found.Rows); len(found.Rows) > 0 && next < found.Total {
		out["more"] = fmt.Sprintf("There are %d. Say from: %d for the next.", found.Total, next)
	}
	return out, nil
}

// commentIssue writes a comment.
func commentIssue(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct{ Issue, Text string }](q)
	if err != nil {
		return nil, err
	}
	var made struct {
		ID string `json:"id"`
	}
	err = asAgent(run, q).call(ctx, http.MethodPost, issueAt(args.Issue)+"/comment", map[string]string{"body": args.Text}, &made)
	return map[string]string{"comment": made.ID}, err
}

// editComment writes a comment of the agent's anew, AND NOBODY ELSE'S: with some roles Jira
// would let it change what a person said.
func editComment(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct{ Issue, Comment, Text string }](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	at := issueAt(args.Issue) + "/comment/" + url.PathEscape(args.Comment)
	var is struct {
		Author person `json:"author"`
	}
	if err = a.get(ctx, at, &is); err != nil {
		return nil, err
	}
	own, err := me(ctx, a, q)
	if err != nil {
		return nil, err
	}
	if is.Author.ID != own {
		return nil, &module.Refused{Said: "That comment is not yours. Write one of your own to answer it."}
	}
	if err := a.call(ctx, http.MethodPut, at, map[string]string{"body": args.Text}, nil); err != nil {
		return nil, err
	}
	return "The comment is changed.", nil
}

// linkIssues says of two issues how the first stands to the second, in the words that people
// read there: "blocks" or "is blocked by".
//
// IT READS THE LINK BACK. Jira's documentation does not say which of the two issues is which
// end of a link, and one the wrong way round says the opposite.
func linkIssues(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct{ Issue, How, Other string }](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	var all struct {
		Types []linkType `json:"issueLinkTypes"`
	}
	if err := a.get(ctx, jiraPlain+"/issueLinkType", &all); err != nil {
		return nil, err
	}
	var ways []string
	sent := map[string]any(nil)
	for _, t := range all.Types {
		for _, way := range []struct{ how, from, to string }{{t.Outward, args.Issue, args.Other}, {t.Inward, args.Other, args.Issue}} {
			if strings.EqualFold(way.how, args.How) && sent == nil {
				sent = map[string]any{"type": map[string]string{"id": t.ID}, "inwardIssue": map[string]string{"key": way.from}, "outwardIssue": map[string]string{"key": way.to}}
			}
			if !slices.Contains(ways, way.how) {
				ways = append(ways, way.how)
			}
		}
	}
	if sent == nil {
		return nil, &module.Refused{Said: fmt.Sprintf("Jira has no link %q. It has: %s.", args.How, strings.Join(ways, ", "))}
	}
	if err := a.call(ctx, http.MethodPost, jiraPlain+"/issueLink", sent, nil); err != nil {
		return nil, err
	}
	var is struct {
		Fields struct {
			Links []link `json:"issuelinks"`
		} `json:"fields"`
	}
	if err := a.get(ctx, issueAt(args.Issue)+"?fields=issuelinks", &is); err == nil {
		for _, l := range slices.Backward(is.Fields.Links) {
			if s := l.said(); strings.EqualFold(s.Issue, args.Other) && l.Type.ID == sent["type"].(map[string]string)["id"] {
				return args.Issue + " " + s.How + " " + s.Issue + ".", nil
			}
		}
	}
	return "The two are linked. Read " + args.Issue + " to see how.", nil
}
