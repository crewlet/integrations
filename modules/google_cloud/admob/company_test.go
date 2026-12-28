package admob

import (
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

func TestTheCompanysCheck(t *testing.T) {
	e, g := company(t)
	is, err := e.Company(false)
	if err != nil || len(is.Found) != 1 || !strings.Contains(is.Found[0].Said, host) {
		t.Fatalf("the first time it finds %+v, %v", is, err)
	}
	is, err = e.Company(false)
	if err != nil || len(is.Found) != 0 || is.Facts[0].Value != ours+", "+others {
		t.Fatalf("it finds %+v, %v", is, err)
	}
	if !g.APIs[host] {
		t.Errorf("AdMob's API is not on")
	}

	e.Given["accounts"] = []any{ours, others}
	delete(g.Rights[growthtest.Person], others)
	is, err = e.Company(false)
	if err != nil || len(is.Found) != 1 || is.Found[0].Kind != module.GrantShort || !strings.Contains(is.Found[0].Title, others) || is.Facts[0].Value != ours {
		t.Errorf("an account that the person does not reach: %+v, %v", is, err)
	}

	delete(e.Given, "accounts")
	g.Refuse["GET "+host+"/v1/accounts"] = "403 The caller does not have permission"
	_, err = e.Company(false)
	growthtest.Refused(t, err, "does not let the person who signed in read their accounts: The caller does not have permission")
}

// Google counts a call for the project of the OAuth client, where nobody turned the API on.
func TestAClientOfAnotherProjectIsFound(t *testing.T) {
	const provider = "projects/123456789012/locations/global/workloadIdentityPools/crewlet/providers/crewlet"
	for name, c := range map[string]struct {
		client string
		found  int
	}{
		"the same project":    {"123456789012-abc.apps.googleusercontent.com", 0},
		"another":             {"999999999999-abc.apps.googleusercontent.com", 1},
		"no number to go by":  {"abc.apps.googleusercontent.com", 0},
		"none is given there": {"", 0},
	} {
		base := module.Values{"provider": provider}
		if c.client != "" {
			base["client_id"] = c.client
		}
		if is := product.Elsewhere(base); is != (c.found == 1) {
			t.Errorf("%s: it says %v", name, is)
		}
	}
}

func TestWhatAnAgentCanBeGiven(t *testing.T) {
	e, g := company(t)
	offered, err := e.Options()
	if err != nil || !offered.Scope.Open || len(offered.Scope.Entries) != 2 {
		t.Fatalf("it offers %+v, %v", offered.Scope, err)
	}
	e.Given["accounts"] = []any{ours}
	if offered, err = e.Options(); err != nil || offered.Scope.Open || len(offered.Scope.Entries) != 1 || offered.Scope.Entries[0].Value != ours {
		t.Errorf("of a list it offers %+v, %v", offered.Scope, err)
	}
	delete(e.Given, "accounts")
	g.Refuse["GET "+host+"/v1/accounts"] = "503 Try again"
	if offered, err = e.Options(); err != nil || !offered.Scope.Open || offered.Scope.WhyNot == "" {
		t.Errorf("where Google does not answer it offers %+v, %v", offered.Scope, err)
	}
}

// Google lists only the account that the person opened last, so each is read by its ID.
func TestAnAgentsAccounts(t *testing.T) {
	e, g := working(t, "read")
	text, err := e.Tool("ada", "accounts", nil)
	if err != nil || strings.TrimSpace(text) != ours+" | money in EUR | days of Europe/Berlin" {
		t.Errorf("it says %q, %v", text, err)
	}
	if !slices.Equal(g.Signed, []string{growthtest.SignedIn}) {
		t.Errorf("it is signed by %v", g.Signed)
	}
	text, err = e.Tool("ada", "read", map[string]any{"operation": "admob.accounts.list"})
	if err != nil || !strings.Contains(text, ours) || strings.Contains(text, others) {
		t.Errorf("Google's own list reads %s, %v", text, err)
	}
}
