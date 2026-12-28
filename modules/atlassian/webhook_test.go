package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

func keepsHooks(t *testing.T, e *moduletest.Engine, address string) {
	t.Helper()
	if _, err := e.Webhook("", module.WantKept, address, false); err != nil {
		t.Fatal(err)
	}
}

// TestJirasWebhook is one, signed with the engine's secret, and written only where something
// differs: a secret that Jira has is never shown.
func TestJirasWebhook(t *testing.T) {
	a := newAtlassian(t)
	a.hooks["jira"] = []row{{"self": siteAt + "/x/1", "name": "Somebody's", "url": "https://else.example.com", "enabled": true}}
	_, jira, _ := connected(t, a)
	if look, err := jira.Webhook("", module.WantKept, hooksAddress, true); err != nil || len(look.Found) != 1 || len(a.wrote) > 0 {
		t.Errorf("a look finds %+v (%v), and wrote %q", look, err, a.wrote)
	}
	keepsHooks(t, jira, hooksAddress)
	h := a.hooks["jira"][1]
	if len(a.hooks["jira"]) != 2 || h["url"] != hooksAddress || h["secret"] != jira.Given["hook_secret"] || h["excludeBody"] != false {
		t.Fatalf("the webhooks are %v", a.hooks["jira"])
	}
	again := func(what string, writes int) {
		t.Helper()
		a.wrote = nil
		if keepsHooks(t, jira, hooksAddress); len(a.wrote) != writes || len(a.hooks["jira"]) != 2 {
			t.Errorf("%s asks for %q, and leaves %d", what, a.wrote, len(a.hooks["jira"]))
		}
	}
	again("nothing new", 0)
	h["enabled"] = false
	again("one that is off", 1)
	h["filters"] = row{"issue-related-events-section": "project = ENG"}
	again("one that leaves events out", 1)
	jira.Given["hook_secret"] = strings.Repeat("ab", 32)
	again("another secret", 1)
	if h["secret"] != jira.Given["hook_secret"] || h["enabled"] != true {
		t.Errorf("it is %v by then", h)
	}
	h["url"] = "https://older.example.com"
	again("another address", 1)

	if _, err := jira.Webhook("", module.WantGone, "", false); err != nil || len(a.hooks["jira"]) != 1 || a.hooks["jira"][0]["name"] != "Somebody's" {
		t.Errorf("withdrawn there are %v (%v)", a.hooks["jira"], err)
	}
}

// TestConfluencesWebhooks are one for each event, which its address names, with the secret
// that proves it. The new ones are there before an older one goes.
func TestConfluencesWebhooks(t *testing.T) {
	a := newAtlassian(t)
	a.hooks["confluence"] = []row{{"self": siteAt + "/x/1", "name": "Somebody's", "url": "https://else.example.com", "events": []string{"page_created"}, "enabled": true}}
	_, _, wiki := connected(t, a)
	urls := func() (out []string) {
		for _, h := range a.hooks["confluence"][1:] {
			out = append(out, h["url"].(string))
		}
		slices.Sort(out)
		return out
	}
	want := func() (out []string) {
		for _, e := range confluenceEvents {
			out = append(out, hooksAddress+"?event="+e+"&token="+wiki.Given.Text("hook_token"))
		}
		slices.Sort(out)
		return out
	}
	keepsHooks(t, wiki, hooksAddress)
	if !slices.Equal(urls(), want()) {
		t.Fatalf("the webhooks are at %q", urls())
	}
	a.wrote = nil
	if keepsHooks(t, wiki, hooksAddress); len(a.wrote) > 0 {
		t.Errorf("nothing new asks for %q", a.wrote)
	}
	a.hooks["confluence"][1]["enabled"] = false
	if look, err := wiki.Webhook("", module.WantKept, hooksAddress, true); err != nil || len(look.Found) != 1 || !strings.Contains(look.Found[0].Said, "page_created") || len(a.wrote) > 0 {
		t.Errorf("a look finds %+v (%v)", look, err)
	}

	wiki.Given["hook_token"] = strings.Repeat("cd", 32)
	keepsHooks(t, wiki, hooksAddress)
	if !slices.Equal(urls(), want()) || !strings.HasPrefix(a.wrote[0], "POST") || !strings.HasPrefix(a.wrote[len(a.wrote)-1], "DELETE") {
		t.Errorf("with another secret they are at %q, after %q", urls(), a.wrote)
	}
	if _, err := wiki.Webhook("", module.WantGone, "", false); err != nil || len(a.hooks["confluence"]) != 1 {
		t.Errorf("withdrawn there are %v (%v)", a.hooks["confluence"], err)
	}
}
