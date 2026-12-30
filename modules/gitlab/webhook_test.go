package main

import (
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// kept is the webhook seen to by a sync.
func kept(t *testing.T, e *moduletest.Engine) module.WebhookAnswer {
	t.Helper()
	answer, err := e.Webhook("", module.WantKept, hooksAddress, false)
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

// TestTheWebhookIsMadeOnceAndPutRight: a sync that finds it as it has to be writes
// nothing, and one that differs in anything GitLab shows is written anew.
func TestTheWebhookIsMadeOnceAndPutRight(t *testing.T) {
	g := newGitLab(t)
	e := connected(t, g)
	kept(t, e)
	same(t, "the first sync asks for", g.wrote, `["POST /groups/1/hooks"]`)
	made := g.hooks[""][0]
	key, _ := e.Given["signing_key"].(string)
	if made["signing_token"] != key || !strings.HasPrefix(key, "whsec_") || made["url"] != hooksAddress || made["name"] != "Crewlet" {
		t.Errorf("it is %v, and the key %q", made, key)
	}
	on := 0
	for name, want := range events {
		if made[name] != want {
			t.Errorf("%s is %v", name, made[name])
		}
		if want {
			on++
		}
	}
	if on != 4 {
		t.Errorf("it brings %d kinds of event", on)
	}

	g.wrote = nil
	kept(t, e)
	same(t, "the next sync asks for", g.wrote, `null`)

	for what, change := range map[string]func(){
		"address":     func() { made["url"] = "https://older.example.com/webhooks/gitlab" },
		"name":        func() { made["name"] = "Mine" },
		"event":       func() { made["note_events"] = false },
		"other event": func() { made["push_events"] = true },
		"certificate": func() { made["enable_ssl_verification"] = false },
		"no key":      func() { delete(made, "signing_token_present") },
		"older key":   func() { made["description"] = strings.Replace(made["description"].(string), keyed, keyed+"0", 1) },
	} {
		change()
		g.wrote = nil
		look, err := e.Webhook("", module.WantKept, hooksAddress, true)
		if err != nil || len(look.Found) != 1 || look.Found[0].Kind != module.IngressBlocked || len(g.wrote) > 0 {
			t.Errorf("%s: a look finds %+v (%v), and wrote %q", what, look.Found, err, g.wrote)
		}
		kept(t, e)
		if len(g.wrote) != 1 || !strings.HasPrefix(g.wrote[0], "PUT /groups/1/hooks/") {
			t.Errorf("%s: a sync asks for %q", what, g.wrote)
		}
	}

	// The engine has a new key, and moved as well: the webhook is still known by its mark.
	e.Given["signing_key"], g.wrote = "whsec_"+strings.Repeat("bmV3", 11), nil
	made["url"] = "https://older.example.com/webhooks/gitlab"
	kept(t, e)
	if len(g.wrote) != 1 || made["signing_token"] != e.Given["signing_key"] || len(g.hooks[""]) != 1 {
		t.Errorf("a new key asks for %q, and leaves %v", g.wrote, g.hooks[""])
	}

	// GitLab stopped sending, and one more of ours is there.
	made["alert_status"], g.wrote = "disabled", nil
	g.hooks[""] = append(g.hooks[""], row{"id": 900, "url": hooksAddress})
	found := kept(t, e).Found
	same(t, "a stopped one, and one too many, ask for", g.wrote, `["DELETE /groups/1/hooks/900","PUT /groups/1/hooks/101","POST /groups/1/hooks/101/test/push_events"]`)
	if made["alert_status"] != "executable" || len(found) != 1 || found[0].Kind != module.DeliveriesMissed {
		t.Errorf("it is %v, and told as %+v", made["alert_status"], found)
	}
}

// TestSomebodyElsesWebhookIsLeftAlone, also by a disconnect: another deployment's of
// Crewlet has the same name and another mark.
func TestSomebodyElsesWebhookIsLeftAlone(t *testing.T) {
	g := newGitLab(t)
	other := row{"id": 900, "url": "https://other.example.com/webhooks/gitlab", "name": hookName, "description": markOf("another")}
	g.hooks[""] = []row{other}
	g.hooks["acme/shop"] = []row{{"id": 901, "url": hooksAddress}}
	e := connected(t, g)
	kept(t, e)
	if len(g.hooks[""]) != 2 {
		t.Fatalf("the group has %v", g.hooks[""])
	}
	if _, err := e.Webhook("", module.WantGone, hooksAddress, false); err != nil {
		t.Fatal(err)
	}
	if len(g.hooks[""]) != 1 || len(g.hooks["acme/shop"]) > 0 {
		t.Errorf("a disconnect leaves %v", g.hooks)
	}
}

// TestWhereTheWebhookGoes: on each project under a plan without webhooks of a group, and
// in one of the two places only.
func TestWhereTheWebhookGoes(t *testing.T) {
	g := newGitLab(t)
	g.plan = "free"
	e := connected(t, g)
	kept(t, e)
	same(t, "a free plan asks for", g.wrote, `["POST /projects/acme%2Fshop/hooks","POST /projects/acme%2Fweb%2Fsite/hooks"]`)

	g.plan, g.wrote = "premium", nil
	e.Given["projects"] = []string{"acme/shop", "acme/web/site"}
	kept(t, e)
	if len(g.hooks[""]) != 1 || len(g.hooks["acme/shop"])+len(g.hooks["acme/web/site"]) > 0 {
		t.Errorf("a plan with them leaves %v", g.hooks)
	}
	e.Given["webhook_on"], e.Given["projects"] = "projects", []string{"acme/shop", "acme/gone"}
	kept(t, e)
	if len(g.hooks[""]) > 0 || len(g.hooks["acme/shop"]) != 1 {
		t.Errorf("each project by choice leaves %v", g.hooks)
	}

	g.plan, e.Given["webhook_on"] = "free", "group"
	_, err := e.Webhook("", module.WantKept, hooksAddress, false)
	if no := refusal(t, err); !strings.Contains(no.Said, "has no webhooks of a group") {
		t.Errorf("the group by choice on a free plan is told as %+v", no)
	}

	// One's own GitLab without a licence has no such page.
	g = newGitLab(t)
	g.deny["GET /groups/1/hooks"], g.deny["GET /namespaces/1"] = http.StatusNotFound, http.StatusNotFound
	kept(t, connected(t, g))
	if len(g.hooks["acme/shop"]) != 1 {
		t.Errorf("without a page for them it leaves %v", g.hooks)
	}

	// A PLAN THAT CAN'T BE READ IS NOT A FREE ONE.
	g = newGitLab(t)
	g.deny["GET /namespaces/1"] = http.StatusBadGateway
	if _, err := connected(t, g).Webhook("", module.WantKept, hooksAddress, false); err == nil || len(g.wrote) > 0 {
		t.Errorf("an unreadable plan comes to %v, and wrote %q", err, g.wrote)
	}
}

// TestAGitLabThatCannotSign is refused, and no webhook is left there.
func TestAGitLabThatCannotSign(t *testing.T) {
	g := newGitLab(t)
	g.unsigned = true
	_, err := connected(t, g).Webhook("", module.WantKept, hooksAddress, false)
	if no := refusal(t, err); no.Remedy != "Update GitLab to 19.1 or newer" || len(g.hooks[""]) > 0 {
		t.Errorf("is told %+v, and leaves %v", no, g.hooks)
	}
}

// TestEveryEventSaysWhenItHappened: of the times that GitLab documents for each kind of event, the
// definition takes the one of what has just happened. An approval leaves the others as they were.
func TestEveryEventSaysWhenItHappened(t *testing.T) {
	definition, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`\n  at: \[(.+)\]\n`).FindSubmatch(definition)
	kinds := regexp.MustCompile(`object_kind: ([a-z_]+)`).FindAllSubmatch(definition, -1)
	if line == nil || len(kinds) == 0 {
		t.Fatal("the definition names no time, or no event")
	}
	const before, now = "2026-01-16T05:56:22.000Z", "2026-01-16T05:58:26.000Z"
	documented := map[string]row{
		"issue":         {"created_at": before, "updated_at": now},
		"merge_request": {"created_at": before, "updated_at": before, "actioned_at": now},
		"note":          {"created_at": before, "updated_at": now},
		"pipeline":      {"created_at": before, "finished_at": now},
	}
	for _, kind := range kinds {
		var at any
		for _, path := range strings.Split(string(line[1]), ", ") {
			if at = documented[string(kind[1])][strings.TrimPrefix(path, "object_attributes.")]; at != nil {
				break
			}
		}
		if at != now {
			t.Errorf("an event of kind %s happened at %v by the definition", kind[1], at)
		}
	}
}

// TestAnIssueHasAWriterOnlyWhereTheyOpenedIt: one that somebody moves to another project opens there
// once more, with the text of its first author, and names whoever moved it as the one who acts.
func TestAnIssueHasAWriterOnlyWhereTheyOpenedIt(t *testing.T) {
	e := connected(t, newGitLab(t))
	for what, c := range map[string]struct{ issue, want string }{
		"opened":                             {`"author_id":7,"last_edited_at":null`, `{"writer":"ana"}`},
		"moved by somebody else":             {`"author_id":9,"last_edited_at":null`, `{}`},
		"moved by its author after a change": {`"author_id":7,"last_edited_at":"2026-01-16T05:56:22.000Z"`, `{}`},
		"of nobody":                          {`"author_id":null`, `{}`},
	} {
		got, err := e.Fetch(module.Delivery{Body: json.RawMessage(
			`{"object_kind":"issue","user":{"id":7,"username":"ana"},"object_attributes":{"action":"open",` + c.issue + `}}`)})
		if err != nil {
			t.Errorf("%s: %v", what, err)
			continue
		}
		same(t, what, got, c.want)
	}

	definition, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	_, event, _ := strings.Cut(string(definition), "\n    - when: {object_kind: issue, object_attributes.action: open}\n")
	event, _, _ = strings.Cut(event, "\n    - when: ")
	if !strings.Contains(event, "\n      writer: fetched.writer\n") {
		t.Errorf("the definition has another writer for an issue that opens:\n%s", event)
	}
}
