package main

import (
	"context"
	"errors"

	"github.com/crewlet/integrations/sdk/go/module"
)

// company looks at the token the atlas reads with, where there is one. There is nothing
// else of the company's to look at: the account's name is proven by the first robot.
//
// WHAT IS WRONG WITH IT IS FOUND, and refuses nothing: no agent waits for the atlas.
func company(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	if !q.Company.Has("atlas_token") {
		return module.CompanyAnswer{}, nil
	}
	robot, err := atlasRobot(ctx, api{run.HTTP("atlas")}, q.Company.Text("account"))
	if no, ok := errors.AsType[*unfit](err); ok {
		return module.CompanyAnswer{Found: []module.Found{{
			Kind: no.kind, Title: "Atlas token refused", Said: no.why.Said, Remedy: no.why.Remedy, URL: no.why.URL, About: "atlas_token",
		}}}, nil
	}
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	return module.CompanyAnswer{Facts: []module.Fact{{Label: "The atlas reads as", Value: robot.String()}}}, nil
}

// unfit is why the atlas does not read with the token it was given.
type unfit struct {
	kind module.Kind
	why  module.Refused
}

func (u *unfit) Error() string { return u.why.Said }
func (u *unfit) Unwrap() error { return &u.why }

// atlasRobot is the robot the atlas reads with: a robot, and a Viewer, the one role that
// can change nothing. Any other token is an [*unfit].
func atlasRobot(ctx context.Context, expo api, account string) (actor, error) {
	refuse := func(kind module.Kind, said, remedy string) (actor, error) {
		return actor{}, &unfit{kind: kind, why: module.Refused{Said: said, Remedy: remedy, URL: tokensPage(account)}}
	}
	me, err := expo.viewer(ctx)
	switch {
	case errors.Is(err, errDead):
		return refuse(module.CoveragePartial, "Expo did not accept the atlas's token.", "Create a new token on the row of its robot, and paste it")
	case err != nil:
		return actor{}, err
	case !me.robot():
		return refuse(module.GrantExcess, "The atlas's token belongs to the person "+me.String()+". The atlas reads as a robot of its own, so that its reads are nobody else's.",
			"Add a robot named crewlet-atlas with the role Viewer, and create the token on its row")
	}
	may, err := expo.roleOn(ctx, account)
	switch {
	case errors.Is(err, errNoRole):
		return refuse(module.GrantShort, "Robot "+me.String()+" has no role on "+account+".", "Add it there with the role Viewer")
	case errors.Is(err, errUnsaid):
		return refuse(module.CoveragePartial, "Expo did not say the role of the atlas's robot.", "Look at its role at Expo. If this stays, this module needs an update")
	case err != nil:
		return actor{}, err
	case may != roleViewer:
		return refuse(module.GrantExcess, "Robot "+me.String()+" has "+may.held()+" on "+account+". The atlas reads as a Viewer, which can change nothing.",
			"Give it the role Viewer with Edit robot at Expo")
	}
	return me, nil
}

// atlas is Expo's API as the atlas's robot, once that has proven to be one.
func atlas(ctx context.Context, run *module.Run, q module.Question) (api, error) {
	if !q.Company.Has("atlas_token") {
		return api{}, &module.Refused{Said: "There is no token for the atlas."}
	}
	expo := api{run.HTTP("atlas")}
	_, err := atlasRobot(ctx, expo, q.Company.Text("account"))
	return expo, err
}
