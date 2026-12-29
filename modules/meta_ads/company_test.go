package main

import (
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

func TestTheCheckSaysWhoseTokensTheyAre(t *testing.T) {
	s := newGraph(t)
	ends := time.Now().Add(40 * 24 * time.Hour).Truncate(time.Second)
	s.tokens[operateToken]["expires_at"] = ends.Unix()
	engine := acmes(t, s, "read")
	is, err := engine.Company(false)
	if err != nil {
		t.Fatal(err)
	}
	var facts []string
	for _, f := range is.Facts {
		facts = append(facts, f.Label+": "+f.Value)
	}
	if want := "System user: 777; Ad accounts: Acme (act_100200300), Acme Shop (act_100200301)"; strings.Join(facts, "; ") != want || !is.Ends.Equal(ends) || len(is.Found) > 0 {
		t.Errorf("it says %q, ends %s and found %+v", facts, is.Ends, is.Found)
	}
	// The first that ends is the one to say.
	s.tokens[readToken]["expires_at"] = ends.Add(-time.Hour).Unix()
	if is, err = engine.Company(false); err != nil || !is.Ends.Equal(ends.Add(-time.Hour)) {
		t.Errorf("it ends %s: %v", is.Ends, err)
	}
	s.tokens[readToken]["expires_at"] = 0
	// A token that never ends has no end to say.
	s.tokens[operateToken]["expires_at"] = 0
	if is, err = engine.Company(false); err != nil || !is.Ends.IsZero() {
		t.Errorf("it ends %s: %v", is.Ends, err)
	}
	// Meta answers without the proof where the app does not require it.
	s.open = true
	if is, err = engine.Company(false); err != nil || len(is.Found) != 1 || is.Found[0].Title != "Require App Secret is off" || is.Found[0].About != "app_secret" {
		t.Errorf("found is %+v: %v", is.Found, err)
	}
	s.edges["me/adaccounts"] = nil
	_, err = engine.Company(false)
	refusal(t, err, "assigned to no ad account")
}

// A token that may do more than it is for is not worked with.
func TestATokenThatIsNotOneToWorkWith(t *testing.T) {
	for says, c := range map[string]struct {
		name string
		sets obj
	}{
		"may change something: ads_management":              {readToken, obj{"scopes": []string{"ads_read", "ads_management"}}},
		"lacks the permission ads_read":                     {readToken, obj{"scopes": []string{"pages_show_list"}}},
		"read token has expired":                            {readToken, obj{"is_valid": false, "error": obj{"subcode": 463}}},
		"was made for another app":                          {readToken, obj{"app_id": "1"}},
		"is one of a Page or an app":                        {readToken, obj{"type": "PAGE"}},
		"may do what no ad needs: user_photos":              {readToken, obj{"scopes": []string{"ads_read", "user_photos"}}},
		"with business_management. Only":                    {operateToken, obj{"scopes": []string{"ads_management", "business_management"}}},
		"operate token lacks the permission ads_management": {operateToken, obj{"scopes": []string{"ads_read"}}},
		"lacks the permission business_management":          {adminToken, obj{"scopes": []string{"ads_management"}}},
		"is of another user":                                {adminToken, obj{"user_id": "778"}},
	} {
		s := newGraph(t)
		for k, v := range c.sets {
			s.tokens[c.name][k] = v
		}
		engine := acmes(t, s, "operate")
		_, err := engine.Company(true)
		refusal(t, err, says)
		// Later on, agents go on reading with a good read token, and a person is told of the other.
		is, err := engine.Company(false)
		if c.name == readToken {
			refusal(t, err, says)
		} else if err != nil || len(is.Found) != 1 || is.Found[0].Kind != module.GrantShort || !strings.Contains(is.Found[0].Said, says) || is.Found[0].About != c.name+"_token" {
			t.Errorf("found is %+v: %v", is.Found, err)
		}
		if c.name == operateToken {
			_, err = engine.Plan("ada", "pause", args{"level": "campaign", "ids": []string{"1"}})
			refusal(t, err, says)
		}
	}
}

func TestAWrongAppSecretIsSaidSo(t *testing.T) {
	s := newGraph(t)
	s.refuse["GET debug_token"] = "400 190 0 Invalid OAuth access token signature."
	_, err := acmes(t, s, "read").Company(true)
	refusal(t, err, "does not take the app's ID and secret")
}

func TestTheAdAccountsAreThereToChooseFrom(t *testing.T) {
	s := newGraph(t)
	is, err := acmes(t, s, "read").Options()
	if err != nil {
		t.Fatal(err)
	}
	if is.Scope == nil || len(is.Scope.Entries) != 2 || is.Scope.Entries[0] != (module.ScopeEntry{Value: acme, Label: "Acme", Detail: "EUR, active"}) {
		t.Errorf("the scope is %+v", is.Scope)
	}
	if len(is.Spend) != 2 || is.Spend[1] != (module.SpendAccount{ID: other, Name: "Acme Shop", Currency: "JPY"}) {
		t.Errorf("the accounts to limit are %+v", is.Spend)
	}
	s.refuse["GET me/adaccounts"] = "400 200 0 Not with this token."
	if is, err = acmes(t, s, "read").Options(); err != nil || is.Scope == nil || !is.Scope.Open || !strings.Contains(is.Scope.WhyNot, "may not do this at Meta") {
		t.Errorf("without a list it is %+v: %v", is.Scope, err)
	}
}

func TestTheAtlasHasTheAdAccounts(t *testing.T) {
	is, err := acmes(t, newGraph(t), "read").Atlas("accounts")
	if err != nil || len(is.Entries) != 2 || is.Entries[0].Key != "meta_ads/"+module.KeySegment(acme) || is.Entries[0].Says["account_name"] != "Acme" {
		t.Errorf("it is %+v: %v", is.Entries, err)
	}
}
