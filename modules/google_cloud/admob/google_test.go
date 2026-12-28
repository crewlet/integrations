package admob

import (
	"net/http"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

const (
	ours   = "pub-1111111111111111"
	others = "pub-2222222222222222"
	host   = "admob.googleapis.com"
)

type obj = growthtest.Obj

// group is a mediation group of ours, with a line of the AdMob Network and one of another.
func group() obj {
	return obj{
		"name": "accounts/" + ours + "/mediationGroups/77", "mediationGroupId": "77", "displayName": "Banners", "state": "ENABLED",
		"targeting": obj{"platform": "ANDROID", "format": "BANNER", "adUnitIds": []any{"ca-app-pub-1111111111111111/5"}},
		"mediationGroupLines": obj{
			"12": obj{"id": "12", "displayName": "Meta", "adSourceId": "9", "cpmMode": "MANUAL", "cpmMicros": "1500000", "state": "ENABLED", "experimentVariant": "ORIGINAL"},
			"13": obj{"id": "13", "displayName": "AdMob", "adSourceId": "1", "cpmMode": "LIVE", "state": "ENABLED"},
		},
	}
}

// admobOf answers for one person who reaches the accounts in Rights.
func admobOf(g *growthtest.Google) func(string, string, *http.Request, obj) (int, any) {
	shown := func(id string) obj {
		return obj{"name": "accounts/" + id, "publisherId": id, "currencyCode": "EUR", "reportingTimeZone": "Europe/Berlin"}
	}
	return func(email, at string, r *http.Request, _ obj) (int, any) {
		if at == "GET "+host+"/v1/accounts" {
			return 200, obj{"account": []any{shown(ours), shown(others)}}
		}
		id, rest, _ := strings.Cut(r.URL.Path[strings.LastIndex(r.URL.Path, "accounts/")+len("accounts/"):], "/")
		switch {
		case g.Rights[email][id] == "":
			return growthtest.Fault(403, "The caller does not have permission")
		case rest == "" && r.Method == http.MethodGet:
			return 200, shown(id)
		case rest == "mediationGroups" && r.Method == http.MethodGet:
			return 200, obj{"mediationGroups": []any{obj{"mediationGroupId": "7"}, group()}}
		}
		return 200, obj{"name": "accounts/" + id + "/things/1"}
	}
}

// company is Acme with AdMob connected, as whom a person who reaches both accounts signed in.
func company(t *testing.T) (*moduletest.Engine, *growthtest.Google) {
	t.Helper()
	e, g := growthtest.New(t, "..", "admob", Program())
	e.Given = module.Values{"token": growthtest.SignedIn}
	g.Product = admobOf(g)
	g.Gives(growthtest.Person, ours, "Administrator")
	g.Gives(growthtest.Person, others, "Administrator")
	return e, g
}

// working is Acme with Ada on it, who has one of the two.
func working(t *testing.T, level string) (*moduletest.Engine, *growthtest.Google) {
	t.Helper()
	e, g := company(t)
	e.Agents["ada"] = &moduletest.Agent{Access: module.Access{Level: level, Scope: []string{ours}}}
	return e, g
}
