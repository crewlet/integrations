package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/crewlet/integrations/sdk/go/module"
)

// linkType is a kind of link, and how each of its two ends stands to the other.
type linkType struct {
	ID      string `json:"id"`
	Inward  string `json:"inward"`
	Outward string `json:"outward"`
}

// linked is the issue at the other end of a link, or a part of one.
type linked struct {
	Key    string `json:"key"`
	Fields struct {
		Summary string `json:"summary"`
		Status  titled `json:"status"`
	} `json:"fields"`
}

type titled struct {
	Name string `json:"name"`
}

type link struct {
	Type    linkType `json:"type"`
	Inward  *linked  `json:"inwardIssue"`
	Outward *linked  `json:"outwardIssue"`
}

// other is another issue as the agent reads it.
type other struct {
	How     string `json:"how,omitempty"` // how the one that is read stands to it
	Issue   string `json:"issue"`
	Summary string `json:"summary"`
	Status  string `json:"status"`
}

func (l linked) said(how string) other {
	return other{how, l.Key, l.Fields.Summary, l.Fields.Status.Name}
}

func (l link) said() other {
	if l.Outward != nil {
		return l.Outward.said(l.Type.Outward)
	}
	if l.Inward != nil {
		return l.Inward.said(l.Type.Inward)
	}
	return other{}
}

// besides are Jira's own fields that not every issue has.
var besides = []string{"components", "versions", "fixVersions", "environment", "resolution", "security"}

// notSaid are the types of fields that say nothing to a reader: the order on a board, and what
// Jira has of the code beside it, as a line for its own use.
var notSaid = []string{"gh-lexo-rank", "devsummarycf"}

// readIssue reads one issue with every field that has something, also those that somebody
// added to the site, such as its sprint. EACH STANDS UNDER THE NAME THAT PEOPLE SEE: its id
// says nothing, and another site has another for it.
func readIssue(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct{ Issue string }](q)
	if err != nil {
		return nil, err
	}
	var got struct {
		Key    string                     `json:"key"`
		Names  map[string]string          `json:"names"`
		Schema map[string]kindOf          `json:"schema"`
		Fields map[string]json.RawMessage `json:"fields"`
	}
	if err := asAgent(run, q).get(ctx, issueAt(args.Issue)+"?expand=names,schema&fields=*all,-comment,-worklog", &got); err != nil {
		return nil, err
	}
	var own struct {
		Summary     string   `json:"summary"`
		Description string   `json:"description"`
		Project     titled   `json:"project"`
		Type        titled   `json:"issuetype"`
		Status      titled   `json:"status"`
		Priority    titled   `json:"priority"`
		Assignee    *person  `json:"assignee"`
		Reporter    *person  `json:"reporter"`
		Parent      *linked  `json:"parent"`
		Subtasks    []linked `json:"subtasks"`
		Links       []link   `json:"issuelinks"`
		Labels      []string `json:"labels"`
		Due         string   `json:"duedate"`
		Created     string   `json:"created"`
		Updated     string   `json:"updated"`
		Files       []struct {
			ID     string  `json:"id"`
			Name   string  `json:"filename"`
			Type   string  `json:"mimeType"`
			Size   int64   `json:"size"`
			At     string  `json:"created"`
			Author *person `json:"author"`
		} `json:"attachment"`
	}
	text, err := json.Marshal(got.Fields)
	if err == nil {
		err = json.Unmarshal(text, &own)
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", args.Issue, err)
	}
	type file struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Type string `json:"type"`
		Size int64  `json:"size"`
		At   string `json:"at"`
		By   string `json:"by,omitempty"`
	}
	out := struct {
		Issue       string         `json:"issue"`
		URL         string         `json:"url"`
		Project     string         `json:"project"`
		Type        string         `json:"type"`
		Summary     string         `json:"summary"`
		Status      string         `json:"status"`
		Priority    string         `json:"priority,omitempty"`
		Assignee    string         `json:"assignee,omitempty"`
		Reporter    string         `json:"reporter,omitempty"`
		Due         string         `json:"due,omitempty"`
		Labels      []string       `json:"labels,omitempty"`
		Fields      map[string]any `json:"fields,omitempty"`
		Parent      *other         `json:"parent,omitempty"`
		Subtasks    []other        `json:"subtasks,omitempty"`
		Links       []other        `json:"links,omitempty"`
		Attachments []file         `json:"attachments,omitempty"`
		Created     string         `json:"created"`
		Updated     string         `json:"updated"`
		Description string         `json:"description,omitempty"` // the longest, so the last
	}{
		Issue: got.Key, URL: addressOf(q.Base) + "/browse/" + got.Key, Project: own.Project.Name, Type: own.Type.Name,
		Summary: own.Summary, Status: own.Status.Name, Priority: own.Priority.Name, Assignee: own.Assignee.said(), Reporter: own.Reporter.said(),
		Due: own.Due, Labels: own.Labels, Created: own.Created, Updated: own.Updated, Description: own.Description, Fields: map[string]any{},
	}
	if own.Parent != nil {
		parent := own.Parent.said("")
		out.Parent = &parent
	}
	for _, s := range own.Subtasks {
		out.Subtasks = append(out.Subtasks, s.said(""))
	}
	for _, l := range own.Links {
		out.Links = append(out.Links, l.said())
	}
	for _, f := range own.Files {
		out.Attachments = append(out.Attachments, file{f.ID, f.Name, f.Type, f.Size, f.At, f.Author.said()})
	}
	for id, raw := range got.Fields {
		kind := got.Schema[id]
		if kind.Custom == "" && !slices.Contains(besides, id) || slices.ContainsFunc(notSaid, kind.ends) {
			continue
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, fmt.Errorf("reading %s: %w", id, err)
		}
		if v = plain(v); v == nil {
			continue
		}
		name := cmp.Or(got.Names[id], id)
		if namesake(got.Names, got.Fields, id) {
			name += " (" + id + ")"
		}
		out.Fields[name] = v
	}
	return out, nil
}

// namesake is whether another field of the issue has the name of this one.
func namesake(names map[string]string, fields map[string]json.RawMessage, id string) bool {
	for other, name := range names {
		if _, there := fields[other]; there && other != id && name == names[id] {
			return true
		}
	}
	return false
}

// plain is a field's value as people see it, and nil for one that is empty.
func plain(value any) any {
	switch v := value.(type) {
	case string:
		if v == "" {
			return nil
		}
	case []any:
		var all []any
		for _, one := range v {
			if one = plain(one); one != nil {
				all = append(all, one)
			}
		}
		if len(all) == 0 {
			return nil
		}
		return all
	case map[string]any:
		if id, _ := v["accountId"].(string); id != "" {
			name, _ := v["displayName"].(string)
			return (&person{id, name}).said()
		}
		name := called(v)
		if id, is := v["id"].(float64); is && v["state"] != nil { // a sprint, which is set by its id
			return fmt.Sprintf("%s (id %.0f, %v)", name, id, v["state"])
		}
		if child, is := v["child"].(map[string]any); is {
			return name + oneInside + called(child)
		}
		if len(v) == 0 {
			return nil
		}
		if name != "" {
			return name
		}
	}
	return value
}
