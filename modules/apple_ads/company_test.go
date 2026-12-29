package main

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

// A person pastes this at Apple, so it is the text that Apple takes: the key in PEM.
func TestThePublicKeyIsWhatApplesFormTakes(t *testing.T) {
	drawn, err := acmes(t, newAds(t), "read").Draw("client_id")
	if err != nil {
		t.Fatal(err)
	}
	block, rest := pem.Decode([]byte(drawn.Text))
	if block == nil || block.Type != "PUBLIC KEY" || len(rest) != 0 {
		t.Fatalf("it is %q", drawn.Text)
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if of, is := key.(*ecdsa.PublicKey); err != nil || !is || of.Curve.Params().Name != "P-256" {
		t.Errorf("the key is %T: %v", key, err)
	}
}

func TestTheCheckSaysWhoseUserItIs(t *testing.T) {
	s := newAds(t)
	engine := acmes(t, s, "read")
	is, err := engine.Company(false)
	if err != nil {
		t.Fatal(err)
	}
	var facts []string
	for _, f := range is.Facts {
		facts = append(facts, f.Label+": "+f.Value)
	}
	if want := "Organization: 987654; Ad accounts: Acme (100200300), Acme Maps (100200301); Roles: API Account Manager"; strings.Join(facts, "; ") != want {
		t.Errorf("it says %q", facts)
	}
	engine.Given["org_id"] = "111"
	_, err = engine.Company(false)
	refusal(t, err, "one of the organization 987654, and not of 111")
	engine.Given["org_id"] = org
	if _, err = engine.Company(false); err != nil {
		t.Error(err)
	}
	s.roles = map[string][]string{}
	_, err = engine.Company(false)
	refusal(t, err, "reaches no ad account")
	s.refuse["GET /v1/me"] = "401 UNAUTHORIZED No."
	_, err = engine.Company(false)
	refusal(t, err, "does not know this API user any more")
}

// Apple says no to a key where it gives out tokens, and not where the program asks. A person
// reads what to compare, and never a word of the protocol's.
func TestAKeyThatAppleDoesNotTakeIsToldInWords(t *testing.T) {
	s := newAds(t)
	s.unissued = "invalid_client"
	_, err := acmes(t, s, "read").Company(true)
	refusal(t, err, "Apple does not take the key")
	if strings.Contains(err.Error(), s.unissued) {
		t.Errorf("it says %v", err)
	}
}

func TestTheAdAccountsAreThereToChooseFrom(t *testing.T) {
	s := newAds(t)
	s.refuse["GET /v1/ad-accounts/"+other] = "500 DOWN No."
	is, err := acmes(t, s, "read").Options()
	if err != nil {
		t.Fatal(err)
	}
	if is.Scope == nil || len(is.Scope.Entries) != 2 || is.Scope.Entries[0] != (module.ScopeEntry{Value: acme, Label: "Acme", Detail: apple.RoleAccountManager}) {
		t.Errorf("the scope is %+v", is.Scope)
	}
	if len(is.Spend) != 2 || is.Spend[0] != (module.SpendAccount{ID: acme, Name: "Acme", Currency: "EUR"}) || is.Spend[1].Currency != "" {
		t.Errorf("the accounts to limit are %+v", is.Spend)
	}
	s.refuse["GET /v1/acls"] = "403 FORBIDDEN Not with this role."
	if is, err = acmes(t, s, "read").Options(); err != nil || is.Scope == nil || !is.Scope.Open || !strings.Contains(is.Scope.WhyNot, "does not allow this at Apple") {
		t.Errorf("where Apple lists none it is %+v: %v", is.Scope, err)
	}
}

func TestTheAtlasHasTheAdAccounts(t *testing.T) {
	is, err := acmes(t, newAds(t), "read").Atlas("accounts")
	if err != nil || len(is.Entries) != 2 {
		t.Fatalf("it has %+v: %v", is, err)
	}
	if e := is.Entries[0]; e.Kind != "vendor_account" || e.Key != "apple_ads/"+acme || e.Says["account_name"] != "Acme" || e.Says["account_ref"] != acme {
		t.Errorf("the first is %+v", e)
	}
}
