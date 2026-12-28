package main

import (
	"cmp"
	"context"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// member is a person in the workspace, or the bot of an app.
type member struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
	Bot     bool   `json:"is_bot"`
	Profile struct {
		Shown string `json:"display_name"`
		Real  string `json:"real_name"`
		Title string `json:"title"`
	} `json:"profile"`
}

// called is what Slack shows a member as.
func (m member) called() string { return cmp.Or(m.Profile.Shown, m.Profile.Real, m.Name) }

// mentioned is what stands in a text for whoever it names.
var mentioned = regexp.MustCompile(`<@([UWB][A-Z0-9]+)(?:\|[^>]*)?>`)

// names is what those are called who wrote these messages or are named in them, by their IDs.
// Whom Slack does not show has none.
func names(ctx context.Context, run *module.Run, day string, all []message) map[string]string {
	ids := map[string]bool{}
	for _, m := range all {
		ids[m.by()] = true
		for _, one := range mentioned.FindAllStringSubmatch(m.text(), -1) {
			ids[one[1]] = true
		}
	}
	delete(ids, "")

	// EVERY APP IN THE WORKSPACE SEES THE SAME NAMES, so what one agent learnt does for all of
	// them, until the next day.
	const key, room = "names", 500
	var known struct {
		Day   string            `json:"day"`
		Names map[string]string `json:"names"`
	}
	if there, err := run.Recall(ctx, key, &known); err != nil || !there || known.Day != day || len(known.Names) > room {
		known.Day, known.Names = day, map[string]string{}
	}
	maps.DeleteFunc(ids, func(id string, _ bool) bool { return known.Names[id] != "" })
	if len(ids) == 0 {
		return known.Names
	}

	// Slack takes some 100 of these calls a minute.
	const most, atOnce = 60, 8
	who := slices.Sorted(maps.Keys(ids))
	who = who[:min(most, len(who))]
	found := make([]string, len(who))
	slack := apiOf(run, "agent")
	for from := 0; from < len(who); from += atOnce {
		var asks []func() error
		for i := from; i < min(from+atOnce, len(who)); i++ {
			asks = append(asks, func() (err error) {
				found[i], err = slack.name(ctx, who[i])
				return err
			})
		}
		if err := together(asks...); err != nil {
			run.Log().Debug("not everybody's name was read", "why", err)
		}
	}
	for i, name := range found {
		if name != "" {
			known.Names[who[i]] = name
		}
	}
	if err := run.Remember(ctx, key, known); err != nil {
		run.Log().Debug("the names are not remembered", "why", err)
	}
	return known.Names
}

func (a api) name(ctx context.Context, id string) (string, error) {
	var got struct {
		User member `json:"user"`
		Bot  struct {
			Name string `json:"name"`
		} `json:"bot"`
	}
	if strings.HasPrefix(id, "B") {
		err := a.get(ctx, "bots.info", url.Values{"bot": {id}}, &got)
		return got.Bot.Name, err
	}
	err := a.get(ctx, "users.info", url.Values{"user": {id}}, &got)
	return got.User.called(), err
}
