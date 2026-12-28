package adsense

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// change makes any change of the tool's kind.
func change(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var a growth.Asked
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return module.PlanAnswer{}, err
	}
	call, err := catalog.Call(a, q.Tool, q.Agent.Level)
	return planned(ctx, run, q, call, err)
}

// planned is the plan of a call in the agent's accounts.
func planned(ctx context.Context, run *module.Run, q module.PlanQuestion, call *growth.Call, err error) (module.PlanAnswer, error) {
	var none module.PlanAnswer
	if call, err = made(q.Agent.Scope, call, err); err != nil {
		return none, err
	}
	if err = before(ctx, run, call); err != nil {
		return none, err
	}
	at, _ := owner(call)
	act := growth.Act{Call: call, Account: module.PlanAccount{ID: at, Name: at}, Target: target(call), Notes: notes[call.Op.ID]}
	act.About = named(call, act.Target)
	act.To = says(call, act.About)
	switch {
	case call.Op.ID == movesSite:
		if act.Judged, err = moves(ctx, run, call); err != nil {
			return none, err
		}
	case strings.HasSuffix(call.Op.ID, ".create"):
		act.Answer = map[string]string{"name": "name"}
	}
	return catalog.Plan(ctx, q.Tool, act)
}

// notes say what an administrator would not see from the change itself.
var notes = map[string][]string{
	changesUnit:    {"Every page that carries this ad unit's code shows the change."},
	deletesChannel: {"Its ID goes out of the reports, and nobody can bring it back."},
	opensAccount:   {"The platform is then answerable to Google for this account."},
	closesAccount:  {"The account stays closed."},
	reviewsSite:    {"Ads start on the site once Google approves it."},
}

// target is the ID of what the call is about, which is the last that its address names.
func target(call *growth.Call) string {
	id := ""
	for _, part := range strings.Split(call.Op.URL, "/") {
		if name, is := strings.CutPrefix(part, "{"); is {
			name, _, _ = strings.Cut(name, "}")
			id = call.Path[name]
		}
	}
	return id
}

// named is a thing in the words of a person: what it is called, and its ID.
func named(call *growth.Call, id string) string {
	for _, field := range []string{"displayName", "domain", "description"} {
		if name, _ := call.Was[field].(string); name != "" && name != id {
			return growth.Line(name, 80) + " (" + id + ")"
		}
	}
	return id
}

// says is what a call does, as the middle of the question that an administrator reads.
func says(call *growth.Call, about string) string {
	new := func(field string) string {
		name, _ := call.Field(field).(string)
		return growth.Line(name, 80)
	}
	switch call.Op.ID {
	case createsUnit:
		return "create the ad unit " + new("displayName")
	case changesUnit:
		return "change the ad unit " + about
	case createsChannel:
		return "create the custom channel " + new("displayName")
	case changesChannel:
		return "change the custom channel " + about
	case deletesChannel:
		return "delete the custom channel " + about
	case opensAccount:
		return "open an account under the platform " + about
	case closesAccount:
		return "close the platform's account " + about
	case addsSite:
		return "add the site " + new("domain") + " to the platform's account " + about
	case removesSite:
		return "remove the site " + about + " from a platform's account"
	case reviewsSite:
		return "ask Google to review the site " + about
	case changesGroup:
		return "describe the platform's group " + about
	case movesSite:
		return "move the site " + about + " to another group, with its share of the revenue"
	}
	return call.Op.ID
}

// moves says what a site's move changes: its group, and with it what its owner is paid. Both
// shares are read now, and the plan rests on them.
func moves(ctx context.Context, run *module.Run, call *growth.Call) (any, error) {
	share := func(name any) (string, error) {
		if name == nil || name == any("") {
			return "", nil // a site in no group
		}
		id, err := groupOf(call, name)
		if err != nil {
			return "", err
		}
		path := map[string]string{"accountsId": call.Path["accountsId"], "platformsId": call.Path["platformsId"], "groupsId": id}
		group, err := get(ctx, run, readsGroup, path)
		if err != nil {
			return "", err
		}
		return percent(growth.Lookup(group, "revshareMillipercent.value")), nil
	}
	was, now := call.Was["platformGroup"], call.Field("platformGroup")
	before, err := share(was)
	if err != nil {
		return nil, err
	}
	after, err := share(now)
	if err != nil {
		return nil, err
	}
	call.Given = []growth.Change{{Path: "platformGroup", Was: was, Now: now}, {Path: "share of the revenue", Was: before, Now: after}}
	return []string{before, after}, nil
}

// percent is a share as Google has it, in thousandths of a percent.
func percent(v any) string {
	text, _ := v.(string)
	n, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return "not said by Google"
	}
	return strconv.FormatFloat(n/1000, 'f', -1, 64) + "%"
}

var size = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[0-9]{1,4}x[0-9]{1,4}$`) })

// fields that the tools below set.
type sets struct {
	in
	Name   string `json:"name"`
	Size   string `json:"size"`
	State  string `json:"state"`
	Active string `json:"collects"`
}

func asked(q module.PlanQuestion) (a sets, err error) {
	if err = json.Unmarshal(q.Args, &a); err == nil && a.Size != "" && !size().MatchString(a.Size) {
		err = growth.Refuse("size is its width and height such as 728x90, or 1x3 for one that fits its place.")
	}
	return a, err
}

// createAdUnit makes a display ad unit, which is the one kind that Google lets an app make.
func createAdUnit(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	a, err := asked(q)
	if err != nil {
		return module.PlanAnswer{}, err
	}
	call, err := catalog.New(createsUnit, a.path(), nil, map[string]any{"displayName": a.Name, "state": "ACTIVE",
		"contentAdsSettings": map[string]any{"type": "DISPLAY", "size": a.Size}})
	return planned(ctx, run, q, call, err)
}

func changeAdUnit(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	a, err := asked(q)
	if err != nil {
		return module.PlanAnswer{}, err
	}
	body := map[string]any{}
	if a.Name != "" {
		body["displayName"] = a.Name
	}
	if a.State != "" {
		body["state"] = strings.ToUpper(a.State)
	}
	if a.Size != "" {
		body["contentAdsSettings"] = map[string]any{"size": a.Size}
	}
	return patched(ctx, run, q, changesUnit, a, body)
}

func createChannel(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	a, err := asked(q)
	if err != nil {
		return module.PlanAnswer{}, err
	}
	call, err := catalog.New(createsChannel, a.path(), nil, map[string]any{"displayName": a.Name, "active": true})
	return planned(ctx, run, q, call, err)
}

func changeChannel(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	a, err := asked(q)
	if err != nil {
		return module.PlanAnswer{}, err
	}
	body := map[string]any{}
	if a.Name != "" {
		body["displayName"] = a.Name
	}
	if a.Active != "" {
		body["active"] = a.Active == "yes"
	}
	return patched(ctx, run, q, changesChannel, a, body)
}

// patched is the plan of a change of what the body has.
func patched(ctx context.Context, run *module.Run, q module.PlanQuestion, id string, a sets, body map[string]any) (module.PlanAnswer, error) {
	var mask []string
	for _, field := range masks[id] {
		if growth.Lookup(body, field) != nil && field != "contentAdsSettings" {
			mask = append(mask, field)
		}
	}
	if len(mask) == 0 {
		return module.PlanAnswer{}, growth.Refuse("Say what is to change.")
	}
	call, err := catalog.New(id, a.path(), url.Values{"updateMask": {strings.Join(mask, ",")}}, body)
	return planned(ctx, run, q, call, err)
}
