package main

import (
	"context"
	"errors"

	"github.com/crewlet/integrations/sdk/go/module"
)

const read, operate, administer = "read", "operate", "administer"

// shown is what a person calls a level.
var shown = map[string]string{read: "Read", operate: "Operate", administer: "Administer"}

// accounts reads whose token each agent was given and what that may do, with nothing but
// the token itself.
func accounts(ctx context.Context, run *module.Run, q module.AccountsQuestion) (module.AccountsAnswer, error) {
	return module.EachAgent(ctx, run, q.Agents, func(ctx context.Context, run *module.Run, m module.Member) (module.Account, error) {
		a, err := accountOf(ctx, api{run.HTTP("agent")}, q.Company.Text("team"), m.Level)
		if f, ok := errors.AsType[*flaw](err); ok {
			return module.Account{}, f.refusal()
		}
		return a, err
	}), nil
}

// accountOf is the person whose token signs do's requests, at the level that its scopes are.
// wanted is the level chosen, which only words what is wrong.
func accountOf(ctx context.Context, do api, team, wanted string) (module.Account, error) {
	who, err := do.ownerOf(ctx, team)
	if err == nil {
		var has scopes
		if has, err = do.prove(ctx, neverProofs, readProofs, writeProofs, administerProofs); err == nil {
			var level string
			if level, err = has.level(wanted); err == nil {
				return module.Account{There: true, On: true, ID: who.UUID, Name: who.String(),
					Access: module.Access{Level: level}, Credential: module.Good}, nil
			}
		}
	}
	if errors.Is(err, errDead) || came(err, module.OutcomeRefused) {
		return module.Account{}, nil // the engine asks for another
	}
	return module.Account{}, err
}

// level is the level that these scopes are, and a [*flaw] where they are none's. What no agent
// may have is said first, then what is missing, then what is too much.
func (s scopes) level(wanted string) (string, error) {
	lacks := func(p *proof, level string) error {
		return &flaw{module.GrantShort, "This token lacks " + p.scope + ", which " + shown[level] + " needs. " +
			"Its maker's role in the team may have been narrowed since.", remake("every one of them ticked")}
	}
	if p := s.holds(neverProofs); p != nil {
		return "", &flaw{module.GrantExcess, "This token can " + p.can + " (" + p.scope + "). No agent may.", remake("and no other")}
	}
	if p := s.missing(readProofs); p != nil {
		return "", lacks(p, read)
	}
	missing, writes, opens := s.missing(writeProofs), s.holds(writeProofs), s.holds(administerProofs)
	switch {
	case writes == nil && opens == nil:
		return read, nil
	case missing != nil && writes != nil && wanted != read && wanted != "":
		return "", lacks(missing, operate)
	case missing != nil:
		if writes == nil {
			writes = opens
		}
		return "", &flaw{module.GrantExcess, "This token can " + writes.can + " (" + writes.scope + "), which Read can't.", remake("and no other")}
	case opens == nil:
		return operate, nil
	}
	if p := s.missing(administerProofs); p != nil {
		if wanted == administer {
			return "", lacks(p, administer)
		}
		return "", &flaw{module.GrantExcess, "This token can " + opens.can + " (" + opens.scope + "), which only Administer can.", remake("and no other")}
	}
	return administer, nil
}
