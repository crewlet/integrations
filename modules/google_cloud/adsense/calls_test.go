package adsense

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

func TestTheCompanyAndItsAccounts(t *testing.T) {
	e, g := company(t)
	if _, err := e.Company(false); err != nil || !g.APIs["adsense.googleapis.com"] {
		t.Fatalf("the API is on: %v, %v", g.APIs, err)
	}
	is, err := e.Company(false)
	if err != nil || len(is.Found) != 0 || is.Facts[0].Value != ours+", "+others {
		t.Errorf("it finds %+v, %v", is, err)
	}
	offered, err := e.Options()
	if err != nil || len(offered.Scope.Entries) != 2 || offered.Scope.Entries[0].Label != "Acme" || offered.Scope.Entries[0].Detail != ours {
		t.Errorf("it offers %+v, %v", offered.Scope, err)
	}
	e.Agents["ada"] = &moduletest.Agent{Access: module.Access{Level: "read", Scope: []string{ours, others}}}
	delete(g.Rights[growthtest.Person], others)
	text, err := e.Tool("ada", "accounts", nil)
	want := ours + " | Acme | READY | days of Europe/Berlin | still to do in AdSense: phone-pin-verification\n" + others + " | the person who signed in for the company does not reach it"
	if err != nil || strings.TrimSpace(text) != want {
		t.Errorf("it says %q, %v", text, err)
	}
}

// EVERY CALL IS HELD TO THE AGENT'S ACCOUNTS before anything goes out, wherever an ID stands:
// Google sees one person, who reaches the other account too.
func TestACallOutsideTheAgentsAccountsIsNotMade(t *testing.T) {
	e, g := working(t, "administer")
	for name, args := range map[string]map[string]any{
		"an account":            {"operation": "adsense.accounts.get", "path": []any{"accountsId=" + others}},
		"an ad client":          {"operation": "adsense.accounts.adclients.get", "path": []any{"accountsId=" + ours, "adclientsId=ca-" + others}},
		"a platform":            {"operation": "adsenseplatform.platforms.accounts.list", "path": []any{"platformsId=" + others}},
		"ours at a platform":    {"operation": "adsenseplatform.platforms.accounts.get", "path": []any{"platformsId=" + others, "accountsId=" + ours}},
		"a platform's child":    {"operation": "adsenseplatform.accounts.platforms.childAccounts.sites.list", "path": []any{"accountsId=" + others, "platformsId=p1", "childAccountsId=" + ours}},
		"a report's filter":     {"operation": reports, "path": []any{"accountsId=" + ours}, "query": []any{"filters=AD_CLIENT_ID==ca-" + others}},
		"a parameter not there": {"operation": "adsense.accounts.sites.list", "path": []any{"accountsId=" + ours}, "query": []any{"alt=media"}},
	} {
		if _, err := e.Tool("ada", "read", args); err == nil {
			t.Errorf("%s: it is read", name)
		}
	}
	for _, tool := range []string{"ad_clients", "sites", "alerts", "policy_issues", "payments", "saved_reports"} {
		if _, err := e.Tool("ada", tool, map[string]any{"account": others}); err == nil {
			t.Errorf("%s: it is read", tool)
		}
	}
	for name, args := range map[string]map[string]any{
		"a site's group":    {"operation": movesSite, "path": []any{"accountsId=" + ours, "platformsId=p1", "childAccountsId=" + under, "sitesId=s1"}, "query": []any{"updateMask=platformGroup"}, "body": `{"platformGroup": "accounts/` + others + `/platforms/p1/groups/b"}`},
		"another platform":  {"operation": movesSite, "path": []any{"accountsId=" + ours, "platformsId=p1", "childAccountsId=" + under, "sitesId=s1"}, "query": []any{"updateMask=platformGroup"}, "body": `{"platform_group": "accounts/` + ours + `/platforms/p2/groups/b"}`},
		"an account closed": {"operation": closesAccount, "path": []any{"platformsId=" + others, "accountsId=" + under}},
	} {
		if _, err := e.Plan("ada", "administer", args); err == nil {
			t.Errorf("%s: it is planned", name)
		}
	}
	if len(g.Signed) != 0 {
		t.Errorf("Google was asked %v %v", g.Reads, g.Writes)
	}
	text, err := e.Tool("ada", "read", map[string]any{"operation": "adsense.accounts.list"})
	if err != nil || !strings.Contains(text, ours) || strings.Contains(text, others) {
		t.Errorf("Google's own list reads %s, %v", text, err)
	}
}

func TestWhatEachChangeIs(t *testing.T) {
	where := func(more ...any) map[string]any {
		out := map[string]any{"account": ours, "ad_client": client}
		for i := 0; i < len(more); i += 2 {
			out[more[i].(string)] = more[i+1]
		}
		return out
	}
	method := func(id, body string, path ...any) map[string]any {
		out := map[string]any{"operation": id, "path": path}
		if body != "" {
			out["body"] = body
		}
		return out
	}
	with := func(args map[string]any, mask string) map[string]any {
		args["query"] = []any{"updateMask=" + mask}
		return args
	}
	unit := []any{"accountsId=" + ours, "adclientsId=" + client, "adunitsId=5"}
	sub := []any{"platformsId=" + ours, "accountsId=" + under}
	moved := []any{"accountsId=" + ours, "platformsId=p1", "childAccountsId=" + under, "sitesId=s1"}
	for name, c := range map[string]struct {
		tool     string
		args     map[string]any
		class    module.Class
		final    bool
		to, says string
		fields   string // each as its label, what was and what will be
	}{
		"a new unit": {"create_ad_unit", where("name", "Top", "size", "1x3"), module.ClassOperate, false,
			"POST " + at + "/adunits", "create the ad unit Top", `contentAdsSettings  {"size":"1x3","type":"DISPLAY"};displayName  Top;state  ACTIVE`},
		"a unit's name": {"change_ad_unit", where("ad_unit", "5", "name", "Left", "state", "archived"), module.ClassOperate, false,
			"PATCH " + at + "/adunits/5", "change the ad unit Side (5)", "displayName Side Left;state ACTIVE ARCHIVED"},
		"a unit's size": {"change_ad_unit", where("ad_unit", "5", "name", "Left", "size", "1x3"), module.ClassPublic, false,
			"PATCH " + at + "/adunits/5", "change the ad unit Side (5)", "contentAdsSettings.size 728x90 1x3;displayName Side Left"},
		"a unit's settings whole": {"change", with(method(changesUnit, `{"content_ads_settings": {"size": "1x3", "type": "DISPLAY"}}`, unit...), "content_ads_settings"), module.ClassPublic, false,
			"PATCH " + at + "/adunits/5", "change the ad unit Side (5)", `content_ads_settings {"size":"728x90","type":"DISPLAY"} {"size":"1x3","type":"DISPLAY"}`},
		"a new channel": {"create_channel", where("name", "News"), module.ClassOperate, false,
			"POST " + at + "/customchannels", "create the custom channel News", "active  true;displayName  News"},
		"a channel off": {"change_channel", where("channel", "7", "collects", "no"), module.ClassOperate, false,
			"PATCH " + at + "/customchannels/7", "change the custom channel Blog (7)", "active true false"},
		"a channel deleted": {"administer", method(deletesChannel, "", "accountsId="+ours, "adclientsId="+client, "customchannelsId=7"), module.ClassAdmin, true,
			"DELETE " + at + "/customchannels/7", "delete the custom channel Blog (7)", ""},
		"a new account": {"administer", method(opensAccount, `{"creationRequestId": "42", "regionCode": "DE"}`, "platformsId="+ours), module.ClassAdmin, false,
			"POST " + plat, "open an account under the platform " + ours, "creationRequestId  42;regionCode  DE"},
		"an account closed": {"administer", method(closesAccount, "", sub...), module.ClassAdmin, true,
			"POST " + plat + "/" + under + ":close", "close the platform's account Bea's shop (" + under + ")", ""},
		"a site added": {"administer", method(addsSite, `{"domain": "new.example.com"}`, sub...), module.ClassAdmin, false,
			"POST " + plat + "/" + under + "/sites", "add the site new.example.com to the platform's account Bea's shop (" + under + ")", "domain  new.example.com"},
		"a site removed": {"administer", method(removesSite, "", append(slices.Clone(sub), "sitesId=s1")...), module.ClassAdmin, true,
			"DELETE " + plat + "/" + under + "/sites/s1", "remove the site shop.example.com (s1) from a platform's account", ""},
		"a review": {"change", method(reviewsSite, "", append(slices.Clone(sub), "sitesId=s1")...), module.ClassPublic, false,
			"POST " + plat + "/" + under + "/sites/s1:requestReview", "ask Google to review the site shop.example.com (s1)", ""},
		"a group's words": {"change", with(method(changesGroup, `{"description": "Big"}`, "accountsId="+ours, "platformsId=p1", "groupsId=a"), "description"), module.ClassOperate, false,
			"PATCH adsenseplatform.googleapis.com/v1alpha/" + groups + "a", "describe the platform's group Group a (a)", "description Group a Big"},
		"a site's move": {"administer", with(method(movesSite, `{"platformGroup": "`+groups+`b"}`, moved...), "platform_group"), module.ClassAdmin, false,
			"PATCH " + child, "move the site shop.example.com (s1) to another group, with its share of the revenue",
			"platformGroup " + groups + "a " + groups + "b;share of the revenue 15% 12.5%"},
	} {
		e, g := working(t, "administer")
		plan, err := e.Plan("ada", c.tool, c.args)
		if err != nil || plan.Class != c.class || plan.Final != c.final || plan.To != c.says || plan.Account.ID != ours {
			t.Errorf("%s: the plan is %+v, %v", name, plan, err)
			continue
		}
		var fields []string
		for _, f := range plan.Changes[0].Fields {
			fields = append(fields, fmt.Sprintf("%s %s %s", f.Label, f.Before, f.After))
		}
		if got := strings.Join(fields, ";"); got != c.fields {
			t.Errorf("%s: an administrator reads\n%s, want\n%s", name, got, c.fields)
		}
		told, err := e.Allow("ada", c.tool, c.args)
		if err != nil || told[0].Outcome != moduletest.Made || !slices.Equal(g.Writes, []string{c.to}) {
			t.Errorf("%s: %+v, %v, with %v", name, told, err, g.Writes)
		}
		if c.class == module.ClassAdmin {
			if _, err = e.Plan("ada", "change", c.args); err == nil {
				t.Errorf("%s: change takes it", name)
			}
		}
	}
}

// A SITE'S MOVE RESTS ON WHAT BOTH GROUPS PAY: another share by then is another call.
func TestAMoveRestsOnBothShares(t *testing.T) {
	e, g := working(t, "administer")
	args := map[string]any{"operation": movesSite, "path": []any{"accountsId=" + ours, "platformsId=p1", "childAccountsId=" + under, "sitesId=s1"},
		"query": []any{"updateMask=platformGroup"}, "body": `{"platformGroup": "` + groups + `b"}`}
	first, err := e.Plan("ada", "administer", args)
	if err != nil {
		t.Fatal(err)
	}
	g.Answers["GET adsenseplatform.googleapis.com/v1alpha/"+groups+"b"] = obj{"revshareMillipercent": obj{"value": "90000"}}
	then, err := e.Plan("ada", "administer", args)
	if err != nil || then.Judged == first.Judged {
		t.Errorf("it rests on the same: %v, %v", then.Judged, err)
	}
}

func TestWhatAChangeRefuses(t *testing.T) {
	e, _ := working(t, "administer")
	unit := []any{"accountsId=" + ours, "adclientsId=" + client, "adunitsId=5"}
	of := func(mask, body string) map[string]any {
		out := map[string]any{"operation": changesUnit, "path": unit, "body": body}
		if mask != "" {
			out["query"] = []any{"updateMask=" + mask}
		}
		return out
	}
	for name, c := range map[string]struct {
		tool, says string
		args       map[string]any
	}{
		"no mask":            {"change", "takes updateMask", of("", `{"displayName": "x"}`)},
		"any mask":           {"change", "is none of", of("*", `{"displayName": "x"}`)},
		"a field not there":  {"change", "is none of", of("reportingDimensionId", `{"reportingDimensionId": "x"}`)},
		"nothing to put":     {"change", "has to say what it will be", of("displayName,state", `{"displayName": "x"}`)},
		"another's name":     {"change", "and its body names", of("displayName", `{"displayName": "x", "name": "accounts/`+ours+`/adclients/`+client+`/adunits/6"}`)},
		"as it is":           {"change", "It is so already", of("displayName", `{"displayName": "Side"}`)},
		"a size of words":    {"create_ad_unit", "size is its width", map[string]any{"account": ours, "ad_client": client, "name": "x", "size": "big"}},
		"nothing to change":  {"change_channel", "Say what is to change", map[string]any{"account": ours, "ad_client": client, "channel": "7"}},
		"a sign-up's report": {"administer", "own server records", map[string]any{"operation": "adsenseplatform.platforms.accounts.events.create", "path": []any{"platformsId=" + ours, "accountsId=" + under}}},
	} {
		_, err := e.Plan("ada", c.tool, c.args)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: it says %v, want %q", name, err, c.says)
		}
	}
}

// An agent has no sign-in of its own to mend, so it is told what the company's lacks.
func TestWhatGoogleRefuses(t *testing.T) {
	e, g := working(t, "operate")
	args := map[string]any{"account": ours, "ad_client": client, "ad_unit": "5", "name": "x"}
	for refusal, says := range map[string]string{
		"403 Request had insufficient authentication scopes.": "allows less than adsense.accounts.adclients.adunits.get needs",
		"403 The caller does not have permission":             "has to be an Administrator or a Standard user of that account",
	} {
		g.Refuse["GET "+at+"/adunits/5"] = refusal
		_, err := e.Plan("ada", "change_ad_unit", args)
		growthtest.Refused(t, err, says)
	}
	g.Refuse["GET "+plat] = "403 The caller does not have permission"
	_, err := e.Tool("ada", "read", map[string]any{"operation": "adsenseplatform.platforms.accounts.list", "path": []any{"platformsId=" + ours}})
	growthtest.Refused(t, err, "asks its account manager at Google")
}

func TestEveryMethodThatReadsGoesOut(t *testing.T) {
	e, g := working(t, "read")
	n := 0
	for _, op := range operations() {
		if op.Class != growth.Read {
			continue
		}
		n++
		address, path := op.URL, []any{}
		for name, value := range map[string]string{"accountsId": ours, "platformsId": ours, "childAccountsId": under, "adclientsId": client,
			"adunitsId": "5", "customchannelsId": "7", "urlchannelsId": "8", "policyIssuesId": "9", "reportsId": "3", "sitesId": "s1", "groupsId": "a"} {
			if strings.Contains(address, "{"+name+"}") {
				address, path = strings.ReplaceAll(address, "{"+name+"}", value), append(path, name+"="+value)
			}
		}
		g.Forget()
		if _, err := e.Tool("ada", "read", map[string]any{"operation": op.ID, "path": path}); err != nil {
			t.Errorf("%s: %v", op.ID, err)
			continue
		}
		if asked, want := slices.Concat(g.Reads, g.Writes), op.Method+" "+strings.TrimPrefix(address, "https://"); !slices.Equal(asked, []string{want}) {
			t.Errorf("%s asks %v, want %s", op.ID, asked, want)
		}
	}
	if n != 39 {
		t.Errorf("%d methods read, want 39", n)
	}
}

func TestTheTableIsWhole(t *testing.T) {
	seen := map[string]bool{}
	for _, op := range operations() {
		if seen[op.ID] {
			t.Errorf("%s is there twice", op.ID)
		}
		seen[op.ID] = true
		if op.Reads || op.Class == growth.Read && op.Method != http.MethodGet {
			t.Errorf("%s reads with %s", op.ID, op.Method)
		}
		changes := op.Class != growth.Read && op.Class != growth.Never
		if changes && says(&growth.Call{Op: op}, "") == op.ID {
			t.Errorf("%s has no words for an administrator", op.ID)
		}
		if (op.Method == http.MethodPatch) != (masks[op.ID] != nil) || slices.Contains(takes(op), "updateMask") != (masks[op.ID] != nil) {
			t.Errorf("%s has the mask %v", op.ID, masks[op.ID])
		}
		if changes && (getters[op.ID] == "") != (op.ID == createsUnit || op.ID == createsChannel || op.ID == opensAccount) {
			t.Errorf("%s is read before by %q", op.ID, getters[op.ID])
		}
	}
	for id, reads := range getters {
		if op, is := catalog.Find(reads); !is || op.Class != growth.Read || !seen[id] {
			t.Errorf("%s is read by %s", id, reads)
		}
	}
	e, _ := working(t, "read")
	text, err := e.Tool("ada", "operations", map[string]any{"text": "adsenseplatform"})
	if err != nil || strings.Count(text, "\n") != 19 || len(seen) != 33+19 || !strings.Contains(text, "not offered: Your platform's own server") {
		t.Errorf("it lists %s, %v", text, err)
	}
}
