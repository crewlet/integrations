package main

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Each agent's app has a webhook of its own, which brings what happens in the repositories that
// the app is installed on to that agent's address. The app looks after it itself.

const (
	appHook     = "/app/hook"
	appsSetting = appHook + "/config"
)

// appsWebhook keeps the webhook of an agent's app.
//
// GITHUB HAS NO CALL THAT GIVES AN APP ONE. It is made with the app, where GitHub could reach
// Crewlet then, and else a person adds it. So one that is missing is told, and any other is put
// right.
func appsWebhook(ctx context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
	var none module.WebhookAnswer
	if !reached(q) {
		return none, nil // The company's own look says so once for all of them.
	}
	a, err := appOf(ctx, run, q.Question, *q.Agent)
	if a == nil || err != nil {
		return none, err
	}
	var there leads
	if err := a.get(ctx, appsSetting, nil, &there); err != nil && !came(err, module.OutcomeGone) {
		return none, a.no(err, "show the webhook of "+q.Agent.Name+"'s app")
	}
	if there.URL == "" {
		events := shownEvents(a.subscribable())
		if len(events) == 0 {
			return none, nil // With its permissions a webhook would bring it nothing.
		}
		return a.unheard(q, module.IngressBlocked, "The app has no webhook",
			"The app "+a.Slug+" was made without a webhook, so nothing that happens at GitHub wakes "+q.Agent.Name+".",
			"In the app's settings tick Active under Webhook, enter "+q.Address+" as its URL and save. Then tick "+
				and(events)+" under Permissions & events. Crewlet sets the secret itself", ""), nil
	}
	want := leadsTo(q.Address, "agent.webhook_secret")
	differs := want.unlike(there)
	if q.Agent.Settings.Text("registered") != q.Fingerprint {
		differs = append([]string{"another secret"}, differs...)
	}
	answer := a.deafTo(q)
	switch {
	case len(differs) == 0:
	case q.Test:
		answer.Found = append(answer.Found, module.Found{
			Kind: module.IngressBlocked, Title: "Webhook changed at GitHub", URL: a.settings(""),
			Said: "The webhook of the app " + a.Slug + " has " + strings.Join(differs, " and ") + ". Crewlet corrects it at the next sync.",
		})
	default:
		if err := a.do(ctx, http.MethodPatch, appsSetting, nil, want, nil); err != nil {
			return none, a.no(err, "change the webhook of "+q.Agent.Name+"'s app")
		}
		answer.Keep = map[string]string{"registered": q.Fingerprint}
	}
	return answer, nil
}

// subscribable are the events that the app may subscribe to with the permissions it has, of
// those that the definition reads.
func (a *ownApp) subscribable() (events []string) {
	for _, p := range given {
		if a.Permissions[p.name] != "" {
			events = append(events, p.events...)
		}
	}
	return events
}

// deafTo is that the app hears less than its permissions let it: a permission that somebody
// adds to an app at GitHub does not bring its events.
func (a *ownApp) deafTo(q module.WebhookQuestion) module.WebhookAnswer {
	lacks := slices.DeleteFunc(a.subscribable(), func(e string) bool { return slices.Contains(a.Events, e) })
	if len(lacks) == 0 {
		return module.WebhookAnswer{}
	}
	events := and(shownEvents(lacks))
	return a.unheard(q, module.CoveragePartial, "The app does not hear everything",
		"The app "+a.Slug+" is not subscribed to "+events+", so none of that wakes "+q.Agent.Name+".",
		"Tick "+events+" under Subscribe to events", "permissions")
}

// unheard is that something at GitHub does not reach the agent, and nothing where the
// organization's webhook brings it all the same.
func (a *ownApp) unheard(q module.WebhookQuestion, kind module.Kind, title, said, remedy, page string) module.WebhookAnswer {
	if q.Company.Text("coverage") == everywhere {
		return module.WebhookAnswer{}
	}
	return module.WebhookAnswer{Found: []module.Found{{Kind: kind, Title: title, Said: said, Remedy: remedy, URL: a.settings(page)}}}
}

// settings is a page of the app's settings, and the first of them for "".
func (a *ownApp) settings(page string) string { return strings.TrimSuffix(a.page(page), "/") }

// reached is whether GitHub can reach the address that the question is about.
func reached(q module.WebhookQuestion) bool { return deliveryTo(q.Question, q.Address) != nil }

// outOfReach says once for the company that GitHub can't reach Crewlet. Everything that its
// agents do at GitHub goes the other way, and works.
func outOfReach(q module.WebhookQuestion) module.Found {
	host := q.Address
	if to, err := url.Parse(q.Address); err == nil && to.Host != "" {
		host = to.Host
	}
	return module.Found{
		Kind: module.IngressBlocked, Title: "GitHub can't reach Crewlet",
		Said:   "GitHub can't send anything to " + host + ", so nothing that happens there wakes an agent. The agents still push, review and comment.",
		Remedy: "Give Crewlet an address that GitHub reaches",
	}
}
