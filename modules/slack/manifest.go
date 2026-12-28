package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Slack makes an app of a manifest, and shows it again for the asking. Each agent's app is made
// of the same one but for its name and its address, so what somebody changed at Slack is found
// by comparing the two.

// scopes are what each agent's app may do in the workspace. In a channel that it was not
// invited to it reads and writes nothing, whatever stands here.
var scopes = []string{
	"app_mentions:read", // hear that it was named
	"channels:history",  // hear and read what is said in a public channel
	"channels:read",     // find_channels
	"chat:write",        // write, and show that it is at work
	"files:read",        // read_file, and the name of a file in a message
	"groups:history",    // as in a public channel, in a private one
	"groups:read",
	"im:history", // and in a direct message
	"im:read",    // read_channel, with a person in place of a channel
	"im:write",   // begin a direct message
	"mpim:history",
	"mpim:read",
	"reactions:write",
	"usergroups:read", // find_people
	"users:read",      // who wrote something, and find_people
}

// events are what Slack tells the app of. A message that names the agent comes by two of them,
// and app_mention also comes from a channel that the agent isn't in.
var events = []string{"app_mention", "message.channels", "message.groups", "message.im", "message.mpim"}

type obj = map[string]any

// The most characters that Slack takes.
const (
	nameMost    = 35 // of an app's name
	displayMost = 80 // of its bot's
	aboutMost   = 140
)

// manifestOf is an agent's app as it is to be, with Crewlet at these addresses.
func manifestOf(agent module.Agent, at module.Addresses) obj {
	m := kept(at)
	m["display_information"] = obj{"name": cut(agent.Name, nameMost), "description": cut("The agent "+agent.Name+" of your company, at work in Crewlet", aboutMost)}
	bot := agent.Handle
	if len(bot) > displayMost {
		bot = agent.Short
	}
	m["features"].(obj)["bot_user"] = obj{"display_name": bot, "always_online": true}
	return m
}

// kept is the part of a manifest that is put right when somebody changed it. The app's name,
// its description and its colour are the company's to change. An address that is not known here
// is left as it is.
func kept(at module.Addresses) obj {
	oauth := obj{"scopes": obj{"bot": scopes}}
	if at.Back != "" {
		oauth["redirect_urls"] = []string{at.Back}
	}
	return obj{
		// Without this tab nobody can write to the app alone.
		"features":     obj{"app_home": obj{"messages_tab_enabled": true, "messages_tab_read_only_enabled": false}},
		"oauth_config": oauth,
		"settings": obj{
			"event_subscriptions": obj{"request_url": at.Webhook, "bot_events": events},
			// The engine needs each of these off. An app for all of an organization's workspaces
			// has other ids, one with a socket sends nothing to its address, and a token that is
			// renewed ends after twelve hours.
			"org_deploy_enabled": false, "socket_mode_enabled": false, "token_rotation_enabled": false,
		},
	}
}

// cut is a text with this many characters at the most.
func cut(text string, most int) string {
	if all := []rune(text); len(all) > most {
		return strings.TrimSpace(string(all[:most-1])) + "…"
	}
	return text
}

// compared are the parts of [kept], as a person is told of them.
var compared = []struct {
	path []string
	said string

	// without is what a part comes to that a manifest leaves out: Slack leaves out what is off.
	without string
}{
	{[]string{"oauth_config", "scopes", "bot"}, "its permissions", ""},
	{[]string{"settings", "event_subscriptions", "bot_events"}, "the events it hears of", ""},
	{[]string{"settings", "event_subscriptions", "request_url"}, "the address of its events", ""},
	{[]string{"oauth_config", "redirect_urls"}, "the address that an approval leads back to", ""},
	{[]string{"features", "app_home", "messages_tab_enabled"}, "its Messages tab", "false"},
	{[]string{"features", "app_home", "messages_tab_read_only_enabled"}, "who may write in its Messages tab", "false"},
	{[]string{"settings", "org_deploy_enabled"}, "Org Level Apps", "false"},
	{[]string{"settings", "socket_mode_enabled"}, "Socket Mode", "false"},
	{[]string{"settings", "token_rotation_enabled"}, "Token Rotation", "false"},
}

// changed is what of an app is not as it is to be.
func changed(is, want obj) (said []string) {
	for _, part := range compared {
		to := valuesAt(want, part.path, "")
		if to != nil && !slices.Equal(valuesAt(is, part.path, part.without), to) {
			said = append(said, part.said)
		}
	}
	return said
}

// valuesAt is what a manifest has in one place, in an order of its own.
func valuesAt(m obj, path []string, without string) (all []string) {
	var at any = m
	for _, name := range path {
		of, _ := at.(obj)
		at = of[name]
	}
	switch is := at.(type) {
	case nil:
		if without != "" {
			all = []string{without}
		}
	case []string:
		all = slices.Clone(is)
	case []any:
		for _, one := range is {
			all = append(all, fmt.Sprint(one))
		}
	default:
		all = []string{fmt.Sprint(is)}
	}
	slices.Sort(all)
	return all
}

// over is an app's manifest with this put over it, and the rest as it was: Slack takes a whole
// one alone, and what is missing there it takes from the app.
func over(is, put obj) obj {
	out := maps.Clone(is)
	if out == nil {
		out = obj{}
	}
	for name, value := range put {
		inner, more := value.(obj)
		if has, ok := out[name].(obj); more && ok {
			value = over(has, inner)
		}
		out[name] = value
	}
	return out
}

// asForm is what a call with a manifest sends. Slack takes that as a text.
func asForm(m obj, app string) (url.Values, error) {
	text, err := json.Marshal(m)
	form := url.Values{"manifest": {string(text)}}
	if app != "" {
		form.Set("app_id", app)
	}
	return form, err
}
