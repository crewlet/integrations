package main

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Only a person lets an app into a workspace, on a page of Slack's. They come back from there
// with a code, for which Slack hands out the app's token.

// trip leads to that page.
func trip(ctx context.Context, run *module.Run, q module.TripQuestion) (module.TripAnswer, error) {
	client := q.Agent.Settings.Text("client_id")
	if client == "" {
		return module.TripAnswer{}, &module.Refused{Said: q.Agent.Name + " has no Slack app yet.", Remedy: "Wait until Crewlet has made it"}
	}
	if q.Agent.Settings.Has("bot_token") {
		if who, err := whoIs(ctx, run); err == nil && len(who.lacks) == 0 {
			return module.TripAnswer{}, &module.Refused{Said: q.Agent.Name + "'s app is approved already.", Remedy: "Check the agent again"}
		}
	}
	return module.TripAnswer{Open: "https://slack.com/oauth/v2/authorize?" + url.Values{
		"client_id": {client}, "scope": {strings.Join(scopes, ",")}, "redirect_uri": {q.Back}, "state": {q.State},
	}.Encode()}, nil
}

// back takes the token of the app that the person approved.
func back(ctx context.Context, run *module.Run, q module.TripBackQuestion) (module.TripBackAnswer, error) {
	var done module.TripBackAnswer
	again := "Press Approve in Slack on " + q.Agent.Name + "'s row again"
	code := q.Query["code"]
	switch why := q.Query["error"]; {
	case why == "access_denied":
		return done, &module.Refused{Said: "The app of " + q.Agent.Name + " was not approved.", Remedy: "Have somebody approve it who may add apps to the workspace"}
	case why != "":
		return done, &module.Refused{Said: "Slack did not approve the app of " + q.Agent.Name + ": " + why + ".", Remedy: again}
	case code == "":
		return done, &module.Refused{Said: "Slack handed over nothing for " + q.Agent.Name + ".", Remedy: again}
	}
	keeping, kept := module.Keep(ctx, "agent.bot_token", "access_token")
	var got struct {
		App string `json:"app_id"`
	}
	if _, err := apiOf(run, "app").post(keeping, "oauth.v2.access", url.Values{"code": {code}, "redirect_uri": {q.Back}}, &got); err != nil {
		said, ok := errors.AsType[*module.Refused](no(err, "hand over the token of "+q.Agent.Name+"'s app"))
		if !ok {
			return done, err
		}
		said.Remedy = again
		return done, said
	}
	if err := kept.Err(); err != nil {
		return done, err
	}
	// THE CODE CAME WITH A BROWSER. Slack says whose it is, and what another app brought is
	// given back there: the engine forgets it as well.
	if id := appID(q.Agent); got.App != id {
		if _, err := revoke(ctx, run, withToken(q.Agent)); err != nil {
			return done, err
		}
		return done, &module.Refused{Said: "That was the app " + got.App + ", and " + q.Agent.Name + "'s is " + id + ".", Remedy: again}
	}
	return done, nil
}

// withToken is an agent that has a token since the question was asked.
func withToken(m module.Member) module.Member {
	settings := module.Values{"bot_token": true}
	for name, value := range m.Settings {
		settings[name] = value
	}
	m.Settings = settings
	return m
}
