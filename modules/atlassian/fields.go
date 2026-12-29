package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// field is one that an issue takes, or the way to a status.
type field struct {
	ID       string           `json:"fieldId"` // a new issue's have it, and the others stand under it
	Name     string           `json:"name"`
	Required bool             `json:"required"`
	Filled   bool             `json:"hasDefaultValue"`
	Schema   kindOf           `json:"schema"`
	Allowed  []map[string]any `json:"allowedValues"`
}

// kindOf is what a field holds.
type kindOf struct {
	Type   string `json:"type"`
	Items  string `json:"items"`  // of a list
	Custom string `json:"custom"` // the type of a field that somebody added to the site
}

// ends is whether the field somebody added is of this type of Atlassian's own.
func (k kindOf) ends(name string) bool { return strings.HasSuffix(k.Custom, ":"+name) }

const (
	aList     = "array"
	sprints   = "gh-sprint" // it reads as a list, and takes one id
	twoLevels = "option-with-child"
	oneInside = " > " // between an option and the one under it
)

func (f field) isList() bool { return f.Schema.Type == aList && !f.Schema.ends(sprints) }

func (f field) of() string {
	if f.Schema.Type == aList {
		return f.Schema.Items
	}
	return f.Schema.Type
}

// needed is whether somebody has to give it. A tool has arguments for the first two, and Jira
// fills in who reports.
func (f field) needed() bool {
	return f.Required && !f.Filled && !slices.Contains([]string{"project", "issuetype", "reporter"}, f.ID)
}

// takes says what to give for it.
func (f field) takes() string {
	what := map[string]string{
		"number": "a number", "date": "a day, such as 2027-01-31", "datetime": "a time, such as 2027-01-31T09:00:00.000+0000",
		"user": "an account id, from find_user", "group": "a group's name", "project": "a project's key", "issuelink": "an issue's key",
	}[f.of()]
	switch {
	case f.Schema.ends(sprints):
		return "a sprint's id, which another issue of that sprint shows"
	case len(f.Allowed) > 0:
		what = "one of: " + strings.Join(f.choices(), " | ")
	case what == "":
		what = "a text"
	}
	if f.isList() {
		what += ". Give the field again for each more"
	}
	return what
}

// mostChoices is how many of a field's values are named. One such as the versions of an old
// project has hundreds.
const mostChoices = 40

func (f field) choices() []string {
	var all []string
	for _, one := range f.Allowed {
		under := inside(one)
		if f.of() != twoLevels || len(under) == 0 {
			all = append(all, called(one))
			continue
		}
		for _, child := range under {
			all = append(all, called(one)+oneInside+called(child))
		}
	}
	if len(all) > mostChoices {
		return append(all[:mostChoices:mostChoices], fmt.Sprintf("and %d more", len(all)-mostChoices))
	}
	return all
}

// called is what people call a value that Jira has as an object.
func called(value map[string]any) string {
	for _, key := range []string{"value", "name", "displayName", "key", "id"} {
		if text, _ := value[key].(string); text != "" {
			return text
		}
	}
	return ""
}

// inside are the options under one.
func inside(option map[string]any) (all []map[string]any) {
	children, _ := option["children"].([]any)
	for _, c := range children {
		if one, ok := c.(map[string]any); ok {
			all = append(all, one)
		}
	}
	return all
}

// chosen is the value that a text names, as people see it or by its id.
func chosen(all []map[string]any, text string) map[string]any {
	for _, by := range []func(map[string]any) string{called, func(v map[string]any) string { id, _ := v["id"].(string); return id }} {
		if i := slices.IndexFunc(all, func(v map[string]any) bool { return strings.EqualFold(by(v), text) }); i >= 0 {
			return all[i]
		}
	}
	return nil
}

// value is what Jira takes for these texts. An empty one empties the field.
func (f field) value(texts []string) (any, error) {
	texts = slices.DeleteFunc(slices.Clone(texts), func(s string) bool { return s == "" })
	if !f.isList() {
		switch len(texts) {
		case 0:
			return nil, nil
		case 1:
			return f.one(texts[0])
		}
		return nil, &module.Refused{Said: f.Name + " takes one value, and here are " + strconv.Itoa(len(texts)) + "."}
	}
	all := []any{}
	for _, text := range texts {
		v, err := f.one(text)
		if err != nil {
			return nil, err
		}
		all = append(all, v)
	}
	return all, nil
}

func (f field) one(text string) (any, error) {
	of := f.of()
	// An app can add a field of any shape, and only its own documentation says which.
	if of != "string" && strings.ContainsAny(text[:1], "{[") && json.Valid([]byte(text)) {
		return json.RawMessage(text), nil
	}
	no := &module.Refused{Said: fmt.Sprintf("%s does not take %q. It takes %s.", f.Name, text, f.takes())}
	if len(f.Allowed) > 0 {
		first, second, two := text, "", false
		if of == twoLevels {
			first, second, two = strings.Cut(text, oneInside)
		}
		option := chosen(f.Allowed, first)
		if option == nil {
			return nil, no
		}
		v := map[string]any{"id": option["id"]}
		if two {
			child := chosen(inside(option), second)
			if child == nil {
				return nil, no
			}
			v["child"] = map[string]any{"id": child["id"]}
		}
		return v, nil
	}
	if of == "number" || f.Schema.ends(sprints) {
		n, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, no
		}
		return n, nil
	}
	if key := map[string]string{
		"user": "accountId", "option": "value", "project": "key", "issuelink": "key",
		"group": "name", "component": "name", "version": "name", "priority": "name", "resolution": "name", "securitylevel": "name",
	}[of]; key != "" {
		return map[string]string{key: text}, nil
	}
	return text, nil
}

// fieldsGiven adds to an issue's fields those that an agent gave as "name=value".
//
// BY THE NAME THAT PEOPLE SEE, or by the id where two have one name. A field given twice has
// two values, since any character may stand in one.
func fieldsGiven(known []field, given []string, to map[string]any) error {
	texts, order := map[string][]string{}, []field{}
	for _, one := range given {
		name, text, is := strings.Cut(one, "=")
		name = strings.TrimSpace(name)
		if !is {
			return &module.Refused{Said: fmt.Sprintf("%q is no field with a value. Write it as name=value.", one)}
		}
		var those []field
		for _, f := range known {
			if f.ID == name {
				those = []field{f}
				break
			}
			if strings.EqualFold(f.Name, name) {
				those = append(those, f)
			}
		}
		switch len(those) {
		case 0:
			names := make([]string, len(known))
			for i, f := range known {
				names[i] = f.Name
			}
			return &module.Refused{Said: fmt.Sprintf("There is no field %q here. There are: %s.", name, strings.Join(names, ", "))}
		case 1:
		default:
			ids := make([]string, len(those))
			for i, f := range those {
				ids[i] = f.ID
			}
			return &module.Refused{Said: fmt.Sprintf("More than one field is called %s. Give the id in place of the name: %s.", name, strings.Join(ids, " or "))}
		}
		f := those[0]
		if _, again := texts[f.ID]; !again {
			order = append(order, f)
		}
		texts[f.ID] = append(texts[f.ID], strings.TrimSpace(text))
	}
	for _, f := range order {
		v, err := f.value(texts[f.ID])
		if err != nil {
			return err
		}
		to[f.ID] = v
	}
	return nil
}

// lacking adds to a no of Jira's which fields have to be there and were not given. Jira names
// one by its id alone, or says only that something is missing.
func lacking(err error, known []field, sent map[string]any) error {
	var all []string
	for _, f := range known {
		if f.needed() && sent[f.ID] == nil {
			all = append(all, f.Name+" ("+f.takes()+")")
		}
	}
	no := faultOf(err, module.OutcomeWrong)
	if no == nil || len(all) == 0 {
		return err
	}
	return &module.Refused{Said: no.told() + " These have to be there too: " + strings.Join(all, "; ") + "."}
}

// newIssueFields are those of a type in a project.
func newIssueFields(ctx context.Context, a api, project, kind string) ([]field, error) {
	at := jiraPlain + "/issue/createmeta/" + url.PathEscape(project) + "/issuetypes"
	type issueType struct{ ID, Name string }
	types, err := counted(ctx, a, at, func(p struct {
		counting
		Rows []issueType `json:"issueTypes"`
	}) (counting, []issueType) {
		return p.counting, p.Rows
	})
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(types, func(t issueType) bool { return strings.EqualFold(t.Name, kind) || t.ID == kind })
	if i < 0 {
		names := make([]string, len(types))
		for i, t := range types {
			names[i] = t.Name
		}
		return nil, &module.Refused{Said: fmt.Sprintf("%s has no type %q for you. It has: %s.", project, kind, strings.Join(names, ", "))}
	}
	return counted(ctx, a, at+"/"+url.PathEscape(types[i].ID), func(p struct {
		counting
		Rows []field `json:"fields"`
	}) (counting, []field) {
		return p.counting, p.Rows
	})
}

// counting is where a page of a listing stands in it.
type counting struct {
	From  int `json:"startAt"`
	Total int `json:"total"`
}

// counted reads a listing of Jira's that counts its rows to its end.
func counted[P, T any](ctx context.Context, a api, path string, of func(P) (counting, []T)) ([]T, error) {
	return pages(func(cursor string) ([]T, string, error) {
		var page P
		if err := a.get(ctx, path+"?maxResults=200&startAt="+cmp.Or(cursor, "0"), &page); err != nil {
			return nil, "", err
		}
		at, some := of(page)
		if next := at.From + len(some); len(some) > 0 && next < at.Total {
			return some, strconv.Itoa(next), nil
		}
		return some, "", nil
	})
}

// byID are fields that stand under their ids, in the order of their names.
func byID(all map[string]field) []field {
	out := make([]field, 0, len(all))
	for id, f := range all {
		f.ID = id
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b field) int { return strings.Compare(a.Name+a.ID, b.Name+b.ID) })
	return out
}

// issueFields are those that somebody can change on an issue.
func issueFields(ctx context.Context, a api, issue string) ([]field, error) {
	var is struct {
		Fields map[string]field `json:"fields"`
	}
	err := a.get(ctx, jiraPlain+"/issue/"+url.PathEscape(issue)+"/editmeta", &is)
	return byID(is.Fields), err
}
