package adsense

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
	under  = "pub-3333333333333333" // an account of our platform's
	client = "ca-pub-1111111111111111"

	host   = "adsense.googleapis.com/v2/accounts/" + ours
	at     = host + "/adclients/" + client
	plat   = "adsenseplatform.googleapis.com/v1/platforms/" + ours + "/accounts"
	groups = "accounts/" + ours + "/platforms/p1/groups/"
	child  = "adsenseplatform.googleapis.com/v1alpha/accounts/" + ours + "/platforms/p1/childAccounts/" + under + "/sites/s1"
)

type obj = growthtest.Obj

func answers(g *growthtest.Google) func(string, string, *http.Request, obj) (int, any) {
	shown := func(id string) obj {
		return obj{"name": "accounts/" + id, "displayName": "Acme", "state": "READY", "timeZone": obj{"id": "Europe/Berlin"}, "pendingTasks": []any{"phone-pin-verification"}}
	}
	return func(email, _ string, r *http.Request, _ obj) (int, any) {
		if r.URL.Path == "/v2/accounts" {
			return 200, obj{"accounts": []any{shown(ours), shown(others)}}
		}
		id, is := strings.CutPrefix(r.URL.Path, "/v2/accounts/")
		id, rest, _ := strings.Cut(strings.Replace(id, ":", "/", 1), "/")
		switch {
		case is && g.Rights[email][id] == "":
			return growthtest.Fault(403, "The caller does not have permission")
		case is && rest == "":
			return 200, shown(id)
		}
		return 200, obj{"name": "it"}
	}
}

// company is Acme with AdSense connected, as whom a person who reaches both accounts signed in.
func company(t *testing.T) (*moduletest.Engine, *growthtest.Google) {
	t.Helper()
	e, g := growthtest.New(t, "..", "adsense", Program())
	e.Given = module.Values{"token": growthtest.SignedIn}
	g.Product = answers(g)
	g.Gives(growthtest.Person, ours, "Administrator")
	g.Gives(growthtest.Person, others, "Administrator")
	g.Answers["GET "+at+"/adunits/5"] = obj{"name": "accounts/" + ours + "/adclients/" + client + "/adunits/5", "displayName": "Side", "state": "ACTIVE",
		"contentAdsSettings": obj{"type": "DISPLAY", "size": "728x90"}}
	g.Answers["GET "+at+"/customchannels/7"] = obj{"displayName": "Blog", "active": true}
	g.Answers["GET "+plat+"/"+under] = obj{"displayName": "Bea's shop"}
	g.Answers["GET "+plat+"/"+under+"/sites/s1"] = obj{"domain": "shop.example.com"}
	g.Answers["GET "+child] = obj{"domain": "shop.example.com", "platformGroup": groups + "a"}
	for id, share := range map[string]string{"a": "15000", "b": "12500"} {
		g.Answers["GET adsenseplatform.googleapis.com/v1alpha/"+groups+id] = obj{"description": "Group " + id, "revshareMillipercent": obj{"value": share}}
	}
	return e, g
}

// working is Acme with Ada on it, who has one of the two.
func working(t *testing.T, level string) (*moduletest.Engine, *growthtest.Google) {
	t.Helper()
	e, g := company(t)
	e.Agents["ada"] = &moduletest.Agent{Access: module.Access{Level: level, Scope: []string{ours}}}
	return e, g
}
