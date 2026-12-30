package main

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// An agent's account at Slack is an app that is that agent's alone. The company's token makes
// it, changes it and deletes it. Only a person lets it into the workspace, which is what gives
// it the token that the agent works with.

// manages looks whether the company's token makes apps, and whether Slack takes the one that is
// made for an agent. Slack only looks at it.
func manages(ctx context.Context, run *module.Run, _ module.CompanyQuestion) (module.CompanyAnswer, error) {
	const at = "https://crewlet.example.com"
	form, err := asForm(manifestOf(module.Agent{Handle: "agent", Name: "Agent"}, module.Addresses{Back: at + "/back", Webhook: at + "/events"}), "")
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	_, err = apiOf(run, "company").post(ctx, "apps.manifest.validate", form, nil)
	return module.CompanyAnswer{}, companysNo(err, "take the app that Crewlet makes for an agent")
}

// companysNo is err as a person is to hear it, of what is done with the company's token.
func companysNo(err error, what string) error {
	switch {
	case came(err, module.OutcomeRefused):
		return &module.Refused{
			Said:   "Slack no longer accepts the app configuration token.",
			Remedy: "Generate a new one for the workspace, and paste its refresh token into the connection", URL: ourApps,
		}
	case came(err, module.OutcomeBusy):
		// SOME ONE A MINUTE is what Slack takes of the calls that make, change and delete apps.
		return &module.Refused{Said: "Slack makes and changes about one app a minute, and is not ready for the next.", Remedy: "Wait: Crewlet goes on by itself"}
	}
	return no(err, what)
}

// appID is the app that an agent has, and empty for none.
func appID(m module.Member) string {
	if m.Account != nil {
		return m.Account.ID
	}
	return m.Settings.Text("app_id")
}

// appPage is where a person looks after an app.
func appPage(app string) string { return ourApps + "/" + url.PathEscape(app) }

// identity is whom a token of an app's is for.
type identity struct {
	Bot   string `json:"user"`
	User  string `json:"user_id"`
	BotID string `json:"bot_id"`

	Team   string `json:"team"`
	TeamID string `json:"team_id"`
	Site   string `json:"url"`

	lacks []string // of the app's permissions, those that the token was not approved for
}

// also are the ids that Slack's events name the agent by. What it writes has one of them or both.
func (i identity) also() []string {
	return slices.DeleteFunc([]string{i.User, i.BotID}, func(id string) bool { return id == "" })
}

// whoIs asks as an agent who it is. Slack says beside that what the token may do.
func whoIs(ctx context.Context, run *module.Run) (is identity, err error) {
	header, err := apiOf(run, "agent").post(ctx, "auth.test", nil, &is)
	if err != nil {
		return is, err
	}
	if may := words(header, "X-OAuth-Scopes"); len(may) > 0 {
		is.lacks = slices.DeleteFunc(slices.Clone(scopes), func(s string) bool { return slices.Contains(may, s) })
	}
	return is, nil
}

// words are what a header lists.
func words(header http.Header, name string) []string {
	return strings.FieldsFunc(header.Get(name), func(r rune) bool { return r == ',' || r == ' ' })
}

// app is an agent's, as the company's token shows it.
type app struct {
	Manifest obj `json:"manifest"`
}

// show is an app's manifest as Slack has it, and nil where there is no such app.
func show(ctx context.Context, run *module.Run, id string) (obj, error) {
	var is app
	_, err := apiOf(run, "company").post(ctx, "apps.manifest.export", url.Values{"app_id": {id}}, &is)
	if came(err, module.OutcomeGone) {
		return nil, nil
	}
	if is.Manifest == nil && err == nil {
		is.Manifest = obj{}
	}
	return is.Manifest, companysNo(err, "show the app "+id)
}

// accounts says what each agent's app is.
func accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	return module.EachAgent(ctx, run, q.Agents, account), nil
}

func account(ctx context.Context, run *module.Run, m module.Member) (module.Account, error) {
	id := appID(m)
	if id == "" {
		return module.Account{}, nil
	}
	is := module.Account{There: true, ID: id, Name: m.Handle}
	if m.Settings.Has("bot_token") {
		who, err := whoIs(ctx, run)
		if err == nil {
			is.On, is.Name, is.Also, is.Credential = true, cmp.Or(who.Bot, m.Handle), who.also(), module.Good
			if len(who.lacks) > 0 {
				is.Credential = module.Gone // It works, and a person has to approve the rest.
			}
			return is, nil
		}
		if !came(err, module.OutcomeRefused) {
			return module.Account{}, no(err, "say who "+m.Name+" is")
		}
	}
	there, err := show(ctx, run, id)
	if there == nil || err != nil {
		return module.Account{}, err
	}
	is.Credential = module.Gone
	return is, nil
}

// changes takes one step of a change to an agent's app.
func changes(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	switch id := cmp.Or(q.AccountID(), appID(q.Agent)); {
	case q.Change == "create" && q.Step == 0:
		return create(ctx, run, q)
	case q.Change == "disable" || q.Change == "revoke":
		return revoke(ctx, run, q.Agent)
	case q.Change == "remove":
		return remove(ctx, run, q.Agent, id)
	default:
		return approve(ctx, run, q, id)
	}
}

// create makes an agent's app. Slack gives its secrets out in the answer to that and never again.
func create(ctx context.Context, run *module.Run, q module.ChangeQuestion) (module.ChangeAnswer, error) {
	var none module.ChangeAnswer
	form, err := asForm(manifestOf(q.Agent.Agent, q.Addresses), "")
	if err != nil {
		return none, err
	}
	keeping, _ := module.Keep(ctx, "agent.app_id", "app_id")
	keeping, _ = module.Keep(keeping, "agent.client_id", "credentials.client_id")
	keeping, _ = module.Keep(keeping, "agent.client_secret", "credentials.client_secret")
	keeping, kept := module.Keep(keeping, "agent.signing_secret", "credentials.signing_secret")
	var made struct {
		ID string `json:"app_id"`
	}
	if _, err := apiOf(run, "company").post(keeping, "apps.manifest.create", form, &made); err != nil {
		return none, companysNo(err, "make an app for "+q.Agent.Name)
	}
	if why := kept.Err(); why != nil {
		// NOBODY CAN USE IT WITHOUT ITS SECRETS, so it goes, and the next sync makes another.
		if _, err := remove(ctx, run, q.Agent, made.ID); err != nil {
			return none, &module.Refused{
				Said:   "Crewlet could not keep the secrets of " + q.Agent.Name + "'s new app, which Slack gives out once: " + why.Error() + ".",
				Remedy: "Delete the app at Slack. Crewlet then makes another", URL: appPage(made.ID),
			}
		}
		return none, why
	}
	return module.ChangeAnswer{ID: made.ID, Name: q.Agent.Handle}, nil
}

// approve waits for a person to let the app into the workspace, or to do so again. Before that
// the app is put right: Slack lets it have no more than its manifest asks for, and leads the
// person back to no address that is not in it.
func approve(ctx context.Context, run *module.Run, q module.ChangeQuestion, id string) (module.ChangeAnswer, error) {
	answer := module.ChangeAnswer{ID: id}
	todo := "Approve " + q.Agent.Name + "'s app in the workspace."
	if q.Agent.Settings.Has("bot_token") {
		// Without it links to messages are drawn as addresses, which is no reason to stop.
		keeping, _ := module.Keep(ctx, "agent.site", "url")
		who, err := whoIs(keeping, run)
		switch {
		case err == nil && len(who.lacks) == 0:
			answer.Name, answer.Also = who.Bot, who.also()
			return answer, nil
		case err == nil:
			todo = "Approve " + q.Agent.Name + "'s app again. It lacks " + and(who.lacks) + " so far, and works without."
		case !came(err, module.OutcomeRefused):
			return answer, no(err, "say who "+q.Agent.Name+" is")
		}
	}
	if !q.Agent.Settings.Has("client_id") || !q.Agent.Settings.Has("client_secret") {
		return answer, &module.Refused{
			Said:   "Crewlet does not have the client secret of " + q.Agent.Name + "'s app, and Slack gives it out once.",
			Remedy: "Turn " + q.Agent.Name + " off, remove the access and turn it on again. That makes a new app",
		}
	}
	if len(q.Before) == 0 { // else it was made a moment ago
		gone, _, err := putRight(ctx, run, id, q.Addresses, false)
		if gone || err != nil {
			answer.Gone = gone
			return answer, err
		}
	}
	answer.Waits = &module.Waits{For: todo, Trip: "install"}
	return answer, nil
}

// putRight changes back what somebody changed of an app, and says what that was. With look it
// changes nothing.
func putRight(ctx context.Context, run *module.Run, id string, at module.Addresses, look bool) (gone bool, was []string, err error) {
	is, err := show(ctx, run, id)
	if is == nil || err != nil {
		return err == nil, nil, err
	}
	want := kept(at)
	was = changed(is, want)
	if len(was) == 0 || look {
		return false, was, nil
	}
	form, err := asForm(over(is, want), id)
	if err != nil {
		return false, was, err
	}
	_, err = apiOf(run, "company").post(ctx, "apps.manifest.update", form, nil)
	return false, was, companysNo(err, "change the app "+id)
}

// revoke takes an agent's token from it. Its app stays, for a person to approve again.
func revoke(ctx context.Context, run *module.Run, m module.Member) (module.ChangeAnswer, error) {
	done := module.ChangeAnswer{Off: true, Dead: []string{"bot_token"}}
	if !m.Settings.Has("bot_token") {
		return done, nil
	}
	if _, err := apiOf(run, "agent").post(ctx, "auth.revoke", nil, nil); err != nil && !came(err, module.OutcomeRefused) {
		return module.ChangeAnswer{}, no(err, "revoke the token of "+m.Name+"'s app")
	}
	return done, nil
}

// remove deletes an app, and its place in the workspace with it.
func remove(ctx context.Context, run *module.Run, m module.Member, id string) (module.ChangeAnswer, error) {
	_, err := apiOf(run, "company").post(ctx, "apps.manifest.delete", url.Values{"app_id": {id}}, nil)
	if err != nil && !came(err, module.OutcomeGone) {
		return module.ChangeAnswer{}, companysNo(err, "delete "+m.Name+"'s app")
	}
	return module.ChangeAnswer{Off: true, Gone: true}, nil
}
