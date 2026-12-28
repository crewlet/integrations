package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// draw is the public half of the company's key as Apple takes it. A person pastes it there.
func draw(_ context.Context, _ *module.Run, q module.DrawQuestion) (module.DrawAnswer, error) {
	var set struct {
		Keys []struct {
			X string `json:"x"`
			Y string `json:"y"`
		} `json:"keys"`
	}
	from := q.Company.Text("key.jwks")
	if from == "" {
		return module.DrawAnswer{}, refuse("The key is not made yet. Open this form again.")
	}
	if err := json.Unmarshal([]byte(from), &set); err != nil || len(set.Keys) != 1 {
		return module.DrawAnswer{}, fmt.Errorf("the key's public half is no set of one key: %w", err)
	}
	x, err1 := base64.RawURLEncoding.DecodeString(set.Keys[0].X)
	y, err2 := base64.RawURLEncoding.DecodeString(set.Keys[0].Y)
	public, err3 := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), slices.Concat([]byte{4}, x, y))
	if err := errors.Join(err1, err2, err3); err != nil {
		return module.DrawAnswer{}, err
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		return module.DrawAnswer{}, err
	}
	return module.DrawAnswer{Text: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))}, nil
}

// company looks at the API user: whether Apple takes its key, whose it is and which ad
// accounts it reaches.
func company(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	var none module.CompanyAnswer
	a := apiOf(run, q.Now)
	defer a.spent(ctx)
	var me struct {
		Result struct {
			OrgID text `json:"orgId"`
		} `json:"result"`
	}
	if err := a.get(ctx, "/v1/me", "", &me); err != nil {
		return none, looked(err)
	}
	org := string(me.Result.OrgID)
	if want := q.Company.Text("org_id"); want != "" && want != org {
		return none, &module.Refused{Said: "This API user is one of the organization " + org + ", and not of " + want + ".",
			Remedy: "Give the IDs of an API user of " + want + ", or correct the organization ID", URL: home}
	}
	all, err := a.accounts(ctx, true)
	if err != nil {
		return none, looked(err)
	}
	if len(all) == 0 {
		return none, &module.Refused{Said: "Apple takes the key, and this API user reaches no ad account.",
			Remedy: "Give it the ad accounts that agents work on, under " + users, URL: home}
	}
	var roles, reach []string
	for _, one := range all {
		roles = append(roles, one.Roles...)
		reach = append(reach, one.String())
	}
	slices.Sort(roles)
	return module.CompanyAnswer{Facts: []module.Fact{
		{Label: "Organization", Value: org},
		{Label: "Ad accounts", Value: inLine(strings.Join(reach, ", "), 400)},
		{Label: "Roles", Value: strings.Join(slices.Compact(roles), ", ")},
	}}, nil
}

// looked is an answer of Apple's to a look: what a person has to do about it, or a fault
// where Apple is only down.
func looked(err error) error {
	if f, ok := errors.AsType[*fault](err); ok {
		if r := f.person(); r != nil {
			return r
		}
	}
	return err
}

const (
	// mostOffered is how many ad accounts a person can choose from. Any other is named by
	// its ID.
	mostOffered = 500

	// mostRead is of how many the currency is read, one call for each. A person says it for
	// another.
	mostRead = 60
)

// options lists the ad accounts, for what an agent works on and for what the company limits.
func options(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	a := apiOf(run, q.Now)
	defer a.spent(ctx)
	scope := &module.ScopeOffer{}
	answer := module.OptionsAnswer{Scope: scope, Where: home}
	all, err := a.accounts(ctx, true)
	if err != nil {
		scope.Open, scope.WhyNot = true, "Apple did not list the ad accounts. Name one by its ID, or try again in a few minutes."
		if r, ok := errors.AsType[*module.Refused](looked(err)); ok {
			scope.WhyNot = r.Said
		}
		return answer, nil
	}
	if scope.Open = len(all) > mostOffered; scope.Open {
		all = all[:mostOffered]
	}
	answer.Spend = make([]module.SpendAccount, len(all))
	for i, one := range all {
		scope.Entries = append(scope.Entries, module.ScopeEntry{Value: one.ID, Label: one.Name, Detail: strings.Join(one.Roles, ", ")})
		answer.Spend[i] = module.SpendAccount{ID: one.ID, Name: one.Name}
	}
	// One whose currency Apple does not say now is there without.
	_ = each(min(len(all), mostRead), func(i int) error {
		if of, err := a.details(ctx, all[i].ID); err == nil {
			answer.Spend[i].Currency = of.Currency
		}
		return nil
	})
	return answer, nil
}

// parts are what the atlas is told of.
var parts = map[string]module.AtlasPart{"accounts": adAccounts}

func adAccounts(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	a := apiOf(run, q.Now)
	defer a.spent(ctx)
	all, err := a.accounts(ctx, true)
	if err != nil {
		return module.AtlasAnswer{}, looked(err)
	}
	var out module.AtlasAnswer
	for i, one := range all {
		says := map[string]string{"account_ref": one.ID}
		if one.Name != "" {
			says["account_name"] = one.Name
		}
		out.Entries = append(out.Entries, module.Entry{At: fmt.Sprintf("result.acls[%d]", i), Kind: "vendor_account", Key: "apple_ads/" + module.KeySegment(one.ID), Says: says})
	}
	return out, nil
}
