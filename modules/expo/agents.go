package main

import (
	"context"
	"errors"

	"github.com/crewlet/integrations/sdk/go/module"
)

const anyLevel = "Give it one of Viewer, Runner, Developer or Release Manager at Expo"

// accounts reads whose token each agent was given and what that may do, with nothing but
// the token itself.
func accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	account := q.Company.Text("account")
	var reader actor
	if q.Company.Has("atlas_token") {
		// Where nobody can say whose that is, no agent has to answer for it.
		reader, _ = api{run.HTTP("atlas")}.viewer(ctx)
	}
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, _ module.Member) (module.Account, error) {
		return robotOf(ctx, api{run.HTTP("agent")}, account, reader.ID)
	}), nil
}

// robotOf is the robot whose token signs expo's requests, at the level that its role on
// the account is. One that no agent may work as is a [*module.Refused], and so is reader,
// the robot of the atlas.
func robotOf(ctx context.Context, expo api, account, reader string) (module.Account, error) {
	refuse := func(said, remedy string) (module.Account, error) {
		return module.Account{}, &module.Refused{Said: said, Remedy: remedy, URL: tokensPage(account)}
	}
	me, err := expo.viewer(ctx)
	switch {
	case errors.Is(err, errDead):
		return module.Account{}, nil // the engine asks for another
	case err != nil:
		return module.Account{}, err
	case !me.robot():
		return refuse("This token belongs to the person "+me.String()+". Each agent needs a robot of its own, so that a build or an update names who made it.",
			"Create the token on the robot's row, not under your own account")
	case me.ID == reader:
		return refuse("This is the robot the atlas reads with.", "Add a robot that is this agent's alone, and paste its token")
	}
	may, err := expo.roleOn(ctx, account)
	switch {
	case errors.Is(err, errNoRole):
		return refuse("Robot "+me.String()+" has no role on "+account+".", "Add it there, or paste a token of a robot that is there")
	case errors.Is(err, errUnsaid):
		return refuse("Expo did not say this robot's role.", "Look at its role at Expo. If this stays, this module needs an update")
	case err != nil:
		return module.Account{}, err
	case may == roleAdmin, may == roleOwner:
		return refuse("Robot "+me.String()+" is an "+may.title()+" of "+account+", which no agent may be.", anyLevel)
	}
	level := named[may].level
	if level == "" {
		return refuse("Robot "+me.String()+" has "+may.held()+" on "+account+".", anyLevel)
	}
	return module.Account{There: true, On: true, ID: me.ID, Name: me.String(), Access: module.Access{Level: level}, Credential: module.Good}, nil
}
