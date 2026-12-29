package main

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// company looks at the token the atlas reads with, where there is one. There is nothing else
// of the company's to look at: the team's name is proven by the first agent's token.
//
// WHAT IS WRONG WITH IT IS FOUND, and refuses nothing: no agent waits for the atlas. It is
// found as a token that is short of what it is for, whatever is wrong: the atlas reads
// nothing with it until somebody pastes another.
func company(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	if !q.Company.Has("atlas_token") {
		return module.CompanyAnswer{}, nil
	}
	reads, err := proveAtlas(ctx, run, q.Question)
	if f, ok := errors.AsType[*flaw](err); ok {
		return module.CompanyAnswer{Found: []module.Found{{
			Kind: module.GrantShort, Title: "Atlas token refused", Said: f.said, Remedy: f.remedy, URL: newToken, About: "atlas_token",
		}}}, nil
	}
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	return module.CompanyAnswer{Facts: []module.Fact{{Label: "The atlas reads", Value: reads.Name}, {Label: "Team ID", Value: reads.UUID}}}, nil
}

// proven is what is remembered of the atlas's token.
type proven struct {
	Team team      `json:"team"`
	At   time.Time `json:"at"`
}

// lasts is how long a proof of the atlas's token is taken for good. Nobody can change a
// token's scopes, and the engine forgets it with the token. So this only spares DigitalOcean
// the same thirty requests for each part of one read.
const lasts = 50 * time.Minute

// proveAtlas is the team that the atlas's token reads, once that has proven to change nothing
// and to read nothing secret. Any other token is a [*flaw].
func proveAtlas(ctx context.Context, run *module.Run, q module.Question) (team, error) {
	do := api{run.HTTP("atlas")}
	dead := func(err error) error {
		if errors.Is(err, errDead) || came(err, module.OutcomeRefused) {
			return &flaw{"DigitalOcean did not accept the atlas's token.", "Make a new one for the atlas, and paste it"}
		}
		return err
	}
	who, err := do.ownerOf(ctx, q.Company.Text("team"))
	if err != nil {
		return team{}, dead(err)
	}
	has, err := do.prove(ctx, neverProofs, writeProofs, administerProofs)
	if err != nil {
		return team{}, dead(err)
	}
	if p := has.holds(slices.Concat(neverProofs, writeProofs, administerProofs)); p != nil {
		return team{}, &flaw{"The atlas's token can " + p.can + " (" + p.scope + "). The atlas reads with one that changes nothing and reads no secret.",
			"Delete it at DigitalOcean, and make another one with the eight scopes that the README lists, and no other"}
	}
	// What can't be remembered is proven again by the next part.
	_ = run.Remember(ctx, "atlas", proven{who.Team, q.Now})
	return who.Team, nil
}
