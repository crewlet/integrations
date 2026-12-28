package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// channel is one as Slack lists it.
type channel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Private bool   `json:"is_private"`
	Group   bool   `json:"is_mpim"` // a direct message among several
	Member  bool   `json:"is_member"`
	User    string `json:"user"` // whom a direct message is with
	Topic   note   `json:"topic"`
	Purpose note   `json:"purpose"`
}

// note is a text as Slack has a channel's topic.
type note struct {
	Value string `json:"value"`
}

type channels struct {
	page
	Channels []channel `json:"channels"`
}

const (
	mostFound = 60 // rows that an agent is shown
	mostLists = 10 // pages of 1,000 rows. Slack takes some 20 of these calls a minute
)

// findChannels finds channels by a part of their name or topic, or those that the agent is in.
func findChannels(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var args struct {
		Words string `json:"words"`
	}
	if err := json.Unmarshal(q.Args, &args); err != nil {
		return nil, err
	}
	slack := apiOf(run, "agent")
	call, query := "users.conversations", url.Values{"types": {"public_channel,private_channel,mpim"}, "exclude_archived": {"true"}, "limit": {"1000"}}
	look := strings.TrimPrefix(strings.TrimSpace(args.Words), "#")
	if look != "" {
		call = "conversations.list"
	}
	var found []channel
	short, err := pages(ctx, slack, call, query, mostLists, func(p channels) {
		for _, c := range p.Channels {
			c.Member = c.Member || look == ""
			if holds(look, c.Name, c.Topic.Value, c.Purpose.Value) {
				found = append(found, c)
			}
		}
	})
	if err != nil {
		return nil, no(err, "list the channels")
	}
	// Those that the agent can write in come first, and then those called just that.
	slices.SortStableFunc(found, func(a, b channel) int {
		return cmp.Or(first(a.Member, b.Member), first(strings.EqualFold(a.Name, look), strings.EqualFold(b.Name, look)), cmp.Compare(a.Name, b.Name))
	})
	rows := make([]string, len(found))
	for i, c := range found {
		kind := "public"
		switch {
		case c.Group:
			kind = "a direct message among several"
		case c.Private:
			kind = "private"
		}
		if !c.Member {
			kind += ", and you are not in it"
		}
		rows[i] = fmt.Sprintf("%s #%s (%s)", c.ID, c.Name, kind)
		if about := cmp.Or(c.Topic.Value, c.Purpose.Value); about != "" {
			rows[i] += ": " + cut(oneLine(about), 200)
		}
	}
	none := "You are in no channel yet. Somebody has to invite you."
	if look != "" {
		none = "No channel that you can see has " + look + " in its name or its topic."
	}
	return listed(rows, short, none), nil
}

type people struct {
	page
	Members []member `json:"members"`
}

// findPeople finds people, the bots of apps and user groups by a part of their name.
func findPeople(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var args struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(q.Args, &args); err != nil {
		return nil, err
	}
	slack := apiOf(run, "agent")
	look := strings.TrimPrefix(strings.TrimSpace(args.Name), "@")
	var (
		found  []member
		groups struct {
			All []struct {
				ID     string `json:"id"`
				Name   string `json:"name"`
				Handle string `json:"handle"`
			} `json:"usergroups"`
		}
		short bool
	)
	err := together(
		func() (err error) {
			short, err = pages(ctx, slack, "users.list", url.Values{"limit": {"1000"}}, mostLists, func(p people) {
				for _, m := range p.Members {
					if !m.Deleted && holds(look, m.Profile.Shown, m.Profile.Real, m.Name) {
						found = append(found, m)
					}
				}
			})
			return err
		},
		func() error {
			// A workspace on Slack's free plan has none, and Slack says no there.
			if err := slack.get(ctx, "usergroups.list", nil, &groups); err != nil {
				run.Log().Debug("no user groups were read", "why", err)
			}
			return nil
		},
	)
	if err != nil {
		return nil, no(err, "list who is in the workspace")
	}
	slices.SortStableFunc(found, func(a, b member) int {
		return cmp.Or(first(strings.EqualFold(a.called(), look), strings.EqualFold(b.called(), look)), cmp.Compare(a.called(), b.called()))
	})
	var rows []string
	for _, m := range found {
		row := "<@" + m.ID + "> " + m.called()
		if real := m.Profile.Real; real != "" && real != m.called() {
			row += " (" + real + ")"
		}
		if m.Bot {
			row += ", an app"
		}
		if m.Profile.Title != "" {
			row += ", " + cut(oneLine(m.Profile.Title), 100)
		}
		rows = append(rows, row)
	}
	for _, g := range groups.All {
		if holds(look, g.Name, g.Handle) {
			rows = append(rows, "<!subteam^"+g.ID+"> "+g.Name+" (@"+g.Handle+"), a user group")
		}
	}
	return listed(rows, short, "Nobody in the workspace has "+look+" in their name."), nil
}

// holds is whether one of these has the words in it, in capitals or not.
func holds(words string, in ...string) bool {
	return slices.ContainsFunc(in, func(s string) bool { return strings.Contains(strings.ToLower(s), strings.ToLower(words)) })
}

// first puts what is so before what is not.
func first(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// listed are rows as an agent reads them, or none.
func listed(rows []string, short bool, none string) string {
	var more []string
	if left := len(rows) - mostFound; left > 0 {
		more = append(more, fmt.Sprintf("There are %d more. Look for a longer part of the name.", left))
		rows = rows[:mostFound]
	}
	if short {
		more = append(more, "The workspace has more than could be read, so this may not be all.")
	}
	if len(rows) == 0 {
		rows = []string{none}
	}
	return strings.Join(append(rows, more...), "\n")
}
