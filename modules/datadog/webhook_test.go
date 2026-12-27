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

const hooks = "/api/v1/integration/webhooks/configuration/webhooks"

// kept is the webhook seen to by a sync.
func kept(t *testing.T, e *moduletest.Engine) module.WebhookAnswer {
	t.Helper()
	answer, err := e.Webhook(module.WantKept, hooksAddress, false)
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

// TestTheWebhookIsMadeOnceAndPutRight: a sync that finds it as it should be writes
// nothing, however Datadog spaces what it keeps, and one that differs is written anew.
func TestTheWebhookIsMadeOnceAndPutRight(t *testing.T) {
	d := newDatadog(t)
	e := connected(t, d)
	kept(t, e)
	same(t, "the first sync asks for", d.wrote, `["POST `+hooks+`"]`)
	made := d.hooks["crewlet"]
	token, _ := e.Given["webhook_token"].(string)
	var header map[string]string
	if err := json.Unmarshal([]byte(made["custom_headers"]), &header); err != nil || token == "" || header["X-Crewlet-Token"] != token || len(header) != 1 {
		t.Errorf("its headers are %q, and the token %q (%v)", made["custom_headers"], token, err)
	}
	if made["url"] != hooksAddress || made["encode_as"] != "json" || e.Given["registered"] != "crewlet" {
		t.Errorf("it is %v, recorded as %v", made, e.Given["registered"])
	}

	d.wrote = nil
	made["custom_headers"] = `{ "X-Crewlet-Token" : "` + token + `" }`
	made["payload"] = strings.ReplaceAll(made["payload"], "\n", "")
	made["encode_as"] = "JSON"
	kept(t, e)
	same(t, "the next sync asks for", d.wrote, `null`)

	for what, change := range map[string]func(){
		"address": func() { made["url"] = "https://elsewhere.example.com/webhooks/datadog" },
		"payload": func() { made["payload"] = "" },
		"token":   func() { made["custom_headers"] = `{"X-Crewlet-Token":"an-older-one"}` },
	} {
		change()
		d.wrote = nil
		look, err := e.Webhook(module.WantKept, hooksAddress, true)
		if err != nil || len(look.Found) != 1 || look.Found[0].Kind != module.IngressBlocked || !strings.Contains(look.Found[0].Said, "another "+what+" than") || len(d.wrote) > 0 {
			t.Errorf("another %s: a look finds %+v (%v), and wrote %q", what, look.Found, err, d.wrote)
		}
		kept(t, e)
		same(t, "with another "+what+" a sync asks for", d.wrote, `["PUT `+hooks+`/crewlet"]`)
		if made = d.hooks["crewlet"]; made["url"] != hooksAddress || !strings.Contains(made["custom_headers"], token) || !strings.Contains(made["payload"], "$TAGS") {
			t.Errorf("after that it is %v", made)
		}
	}
}

// TestALookBeforeThereIsAWebhook says so, and makes none.
func TestALookBeforeThereIsAWebhook(t *testing.T) {
	d := newDatadog(t)
	look, err := connected(t, d).Webhook(module.WantKept, hooksAddress, true)
	if err != nil || len(look.Found) != 1 || look.Found[0].Kind != module.IngressPending || len(d.wrote) > 0 {
		t.Errorf("finds %+v (%v), and wrote %q", look.Found, err, d.wrote)
	}
}

// TestAnotherNameLeavesTheOlderWebhook: monitors still send to it, so it is named to a
// person until it is gone, and a disconnect takes both away.
func TestAnotherNameLeavesTheOlderWebhook(t *testing.T) {
	d := newDatadog(t)
	e := connected(t, d)
	kept(t, e)
	e.Given["webhook_name"] = "agents"
	for range 2 {
		answer := kept(t, e)
		if len(answer.Found) != 1 || answer.Found[0].Kind != module.RegistrationOrphaned || !strings.Contains(answer.Found[0].Remedy, "@webhook-agents in each monitor that names @webhook-crewlet") {
			t.Errorf("finds %+v", answer.Found)
		}
	}
	if len(d.hooks) != 2 {
		t.Errorf("Datadog has %d webhooks", len(d.hooks))
	}
	d.hooks["crewlet"]["url"] = "https://elsewhere.example.com/webhooks/datadog"
	if answer := kept(t, e); len(answer.Found) > 0 || e.Given["registered"] != "agents" {
		t.Errorf("another deployment has the older name, and it finds %+v and records %v", answer.Found, e.Given["registered"])
	}
	d.hooks["crewlet"]["url"], e.Given["registered"] = hooksAddress, "agents crewlet"
	if _, err := e.Webhook(module.WantGone, hooksAddress, false); err != nil || len(d.hooks) > 0 {
		t.Errorf("a disconnect leaves %v (%v)", d.hooks, err)
	}

	kept(t, e)
	delete(d.hooks, "crewlet")
	if answer := kept(t, e); len(answer.Found) > 0 || e.Given["registered"] != "agents" {
		t.Errorf("with the older one gone it finds %+v, and records %v", answer.Found, e.Given["registered"])
	}
}

// TestADisconnectTakesOnlyItsOwn: by the address, and by the token where the deployment
// has no address any more.
func TestADisconnectTakesOnlyItsOwn(t *testing.T) {
	d := newDatadog(t)
	e := connected(t, d)
	kept(t, e)
	d.hooks["crewlet"]["url"] = "https://elsewhere.example.com/webhooks/datadog"
	_, err := e.Webhook(module.WantGone, hooksAddress, false)
	if no := refusal(t, err); !strings.Contains(no.Said, "elsewhere.example.com") || len(d.hooks) != 1 {
		t.Errorf("is told %+v, and leaves %d webhooks", no, len(d.hooks))
	}

	kept(t, e)
	ours := d.hooks["crewlet"]["custom_headers"]
	d.hooks["crewlet"]["custom_headers"] = `{"X-Crewlet-Token":"of another"}`
	if _, err = e.Webhook(module.WantGone, "", false); err == nil || len(d.hooks) != 1 {
		t.Errorf("without an address one with another token is taken: %v", err)
	}
	d.hooks["crewlet"]["custom_headers"] = ours
	if _, err = e.Webhook(module.WantGone, "", false); err != nil || len(d.hooks) > 0 {
		t.Errorf("without an address ours stays: %v, %v", d.hooks, err)
	}
	if _, err = e.Webhook(module.WantGone, hooksAddress, false); err != nil {
		t.Errorf("one that is gone already is no fault: %v", err)
	}
}

// TestAWebhookDatadogDoesNotAllowSaysWhatToGrant.
func TestAWebhookDatadogDoesNotAllowSaysWhatToGrant(t *testing.T) {
	d := newDatadog(t)
	d.deny["POST "+hooks] = http.StatusForbidden
	_, err := connected(t, d).Webhook(module.WantKept, hooksAddress, false)
	if no := refusal(t, err); !strings.Contains(no.Remedy, "manage integrations") {
		t.Errorf("is told %+v", no)
	}
}

// TestThePayloadHasWhatTheDefinitionReads: Datadog sends exactly this text, so a field that
// an event of the definition reads and this has not is one that is never there. Each value
// stands in quotes, since a variable that Datadog leaves empty would break the JSON.
func TestThePayloadHasWhatTheDefinitionReads(t *testing.T) {
	var fields map[string]string
	if err := json.Unmarshal([]byte(payload), &fields); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	_, webhook, _ := strings.Cut(string(text), "\nwebhook:\n")
	webhook, _, _ = strings.Cut(webhook, "\natlas:\n")
	read := map[string]bool{"id": true, "date": true}
	for _, m := range regexp.MustCompile(`(?m)(?:when: \{|mention: |title: |link: |text: |State: |Priority: |Scope: )([a-z_]+)`).FindAllStringSubmatch(webhook, -1) {
		read[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`about: \[([a-z_]+), ([a-z_]+)\]`).FindAllStringSubmatch(webhook, -1) {
		read[m[1]], read[m[2]] = true, true
	}
	if len(read) < 10 {
		t.Fatalf("the definition reads %v, which can't be all of it", read)
	}
	for field := range read {
		if !strings.HasPrefix(fields[field], "$") {
			t.Errorf("the definition reads %s, and the payload has %q for it", field, fields[field])
		}
	}
}
