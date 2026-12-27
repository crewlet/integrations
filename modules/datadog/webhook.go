package main

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// hook is a webhook as Datadog keeps it.
type hook struct {
	Name string `json:"name"`
	URL  string `json:"url"`

	// Payload is the text Datadog fills in and sends. Without one it sends NOTHING.
	Payload string `json:"payload"`

	// Headers are a JSON object written as a text, which is Datadog's own form.
	Headers string `json:"custom_headers"`
	Encode  string `json:"encode_as"`
}

// payload is what an alert says, in Datadog's variables. The definition's events read it.
const payload = `{
  "id": "$ID",
  "monitor_id": "$ALERT_ID",
  "title": "$EVENT_TITLE",
  "message": "$EVENT_MSG",
  "alert_transition": "$ALERT_TRANSITION",
  "priority": "$PRIORITY",
  "tags": "$TAGS",
  "link": "$LINK",
  "scope": "$ALERT_SCOPE",
  "event_type": "$EVENT_TYPE",
  "date": "$DATE"
}`

// withheld is how the engine shows a secret it holds, so a webhook that has today's
// token reads as this, and one with an older token does not.
const withheld = "[withheld]"

func headers(token string) string {
	text, _ := json.Marshal(map[string]string{"X-Crewlet-Token": token})
	return string(text)
}

// webhook sees to it that Datadog posts alerts to the engine's address.
//
// registered IS EVERY NAME A WEBHOOK OF OURS STILL HAS: a name is all there is to find
// one by, and a company that chooses another leaves monitors behind that send to the old
// one.
func webhook(ctx context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
	dd, name := asCompany(run, q.Question), q.Company.Text("webhook_name")
	var older []string
	for old := range strings.FieldsSeq(q.Company.Text("registered")) {
		if old != name {
			older = append(older, old)
		}
	}
	if q.Want == module.WantGone {
		return module.WebhookAnswer{}, dd.withdraw(ctx, q, name, older)
	}

	answer := module.WebhookAnswer{}
	found, err := dd.settle(ctx, q, name)
	if err != nil {
		return answer, refusedHook(q.Question, err)
	}
	answer.Found = found
	kept := []string{name}
	for _, old := range older {
		there, err := dd.hook(ctx, old)
		switch {
		case err != nil:
			return module.WebhookAnswer{}, refusedHook(q.Question, err)
		case there == nil || there.URL != q.Address:
			continue
		}
		kept = append(kept, old)
		answer.Found = append(answer.Found, module.Found{
			Kind: module.RegistrationOrphaned, Title: "Older webhook",
			Said:   "The webhook " + old + " is still at Datadog, from before it was called " + name + " here.",
			Remedy: "Write @webhook-" + name + " in each monitor that names @webhook-" + old + ", and delete " + old + " at Datadog",
			URL:    "https://" + q.Company.Text("site.app") + "/integrations/webhooks", About: "webhook_name",
		})
	}
	if !q.Test {
		answer.Keep = map[string]string{"registered": strings.Join(kept, " ")}
	}
	return answer, nil
}

// hook is the webhook of that name, and nil where there is none.
func (dd api) hook(ctx context.Context, name string) (*hook, error) {
	var h hook
	err := dd.get(ctx, hookPath(name), &h)
	switch {
	case gone(err):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return &h, nil
}

// settle makes the webhook what it has to be, and for a look says what it is not. It
// writes nothing where nothing differs, since each write is a line in Datadog's audit.
func (dd api) settle(ctx context.Context, q module.WebhookQuestion, name string) ([]module.Found, error) {
	there, err := dd.hook(ctx, name)
	if err != nil {
		return nil, err
	}
	want := hook{Name: name, URL: q.Address, Payload: payload, Headers: headers(withheld), Encode: "json"}
	differs := want.unlike(there)
	switch {
	case len(differs) == 0:
		return nil, nil
	case q.Test && there == nil:
		return []module.Found{{
			Kind: module.IngressPending, Title: "Webhook not registered yet", About: "webhook_name",
			Said: "Datadog has no webhook called " + name + ". Crewlet registers it at the next sync.",
		}}, nil
	case q.Test:
		return []module.Found{{
			Kind: module.IngressBlocked, Title: "Webhook changed at Datadog", About: "webhook_name",
			Said: "The webhook " + name + " has another " + strings.Join(differs, " and another ") + " than Crewlet gave it. Crewlet corrects it at the next sync.",
		}}, nil
	}
	want.Headers = headers(module.Secret("company.webhook_token"))
	if there == nil {
		return nil, dd.call(ctx, http.MethodPost, hooksPath, want, nil)
	}
	return nil, dd.call(ctx, http.MethodPut, hookPath(name), want, nil)
}

// unlike is what of there is not as h has it: all of it where there is none.
func (h hook) unlike(there *hook) []string {
	if there == nil {
		return []string{"address"}
	}
	var out []string
	if there.URL != h.URL {
		out = append(out, "address")
	}
	if !sameJSON(there.Payload, h.Payload) || !strings.EqualFold(there.Encode, h.Encode) {
		out = append(out, "payload")
	}
	if !sameJSON(there.Headers, h.Headers) {
		out = append(out, "token")
	}
	return out
}

// sameJSON is whether two texts are the same JSON. Datadog keeps it in its own order and
// spacing, so texts compared as they stand would differ at every sync.
func sameJSON(a, b string) bool {
	var one, other any
	if json.Unmarshal([]byte(a), &one) != nil || json.Unmarshal([]byte(b), &other) != nil {
		return a == b
	}
	return reflect.DeepEqual(one, other)
}

// withdraw deletes the webhooks that are ours.
//
// ONE THAT POSTS SOMEWHERE ELSE IS LEFT: another deployment may have taken the name. A
// person is told where it is the one this connection names.
func (dd api) withdraw(ctx context.Context, q module.WebhookQuestion, name string, older []string) error {
	for _, one := range slices.Insert(older, 0, name) {
		there, err := dd.hook(ctx, one)
		switch {
		case err != nil:
			return refusedHook(q.Question, err)
		case there == nil:
			continue
		case !there.ours(q.Address) && one == name:
			return &module.Refused{
				Said:   "The webhook " + one + " at Datadog posts to " + there.URL + " and not to this deployment, so Crewlet leaves it.",
				Remedy: "Delete it at Datadog if nothing uses it, or disconnect without it",
				URL:    "https://" + q.Company.Text("site.app") + "/integrations/webhooks",
			}
		case !there.ours(q.Address):
			continue
		}
		if err := dd.call(ctx, http.MethodDelete, hookPath(one), nil, nil); err != nil && !gone(err) {
			return refusedHook(q.Question, err)
		}
	}
	return nil
}

// ours is whether the webhook posts to this deployment. One that has no address any more
// knows its own by today's token.
func (h hook) ours(address string) bool {
	if address == "" {
		return sameJSON(h.Headers, headers(withheld))
	}
	return h.URL == address
}

func refusedHook(q module.Question, err error) error {
	no := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden)
	if no == nil {
		return err
	}
	return &module.Refused{
		Said:   "Datadog did not let Crewlet keep its webhook" + no.reason(),
		Remedy: integrationsFix,
		URL:    page(q, "users"),
	}
}
