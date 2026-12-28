package moduletest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Webhook has the program see to the webhook that brings the vendor's events: with
// [module.WantKept] that they come to address, as the engine asks for again and again, and
// with [module.WantGone] that none comes there any more. With test the program only
// looks. What it keeps is then in [Engine.Given], beside the secret that the engine made
// for the vendor's proof. With another secret there, the question has another fingerprint.
//
// With a refusal comes what the answer says beside it.
func (e *Engine) Webhook(want module.Want, address string, test bool) (module.WebhookAnswer, error) {
	e.t.Helper()
	kept := want == module.WantKept
	switch {
	case e.def.Webhook.Register.By != byProgram:
		return module.WebhookAnswer{}, errors.New("webhook.register is not by: program, so the engine does not ask for it")
	case !kept && want != module.WantGone:
		return module.WebhookAnswer{}, errors.New("a webhook is wanted kept or gone")
	case !kept && test:
		return module.WebhookAnswer{}, errors.New("the engine does not try out how a webhook goes")
	case kept && address == "":
		return module.WebhookAnswer{}, errors.New("the engine asks for no webhook without a public address")
	}
	r := &run{Engine: e, do: "webhook", writes: !test, keeping: kept && !test, within: time.Minute, memory: &e.memory}
	question := map[string]any{"want": want, "address": address, "test": test}
	place := e.def.Webhook.Proof.Secret.at("company")
	if of, name := e.def.half(place); kept && of != nil && of != &e.def.Agent && of.Keeps[name].Make != "" {
		of.makes(e.companys(of))
		if secret := e.companys(of).Text(name); secret != "" {
			question["fingerprint"] = fingerprint(secret)
		}
		if r.keeping {
			r.told = place
		}
	}
	var answer struct {
		module.WebhookAnswer
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(question, &answer); err != nil {
		return module.WebhookAnswer{}, err
	}
	if err := errors.Join(e.def.Company.takesKept(answer.Keep), e.takesFound(answer.Found, webhookKinds)); err != nil {
		return module.WebhookAnswer{}, err
	}
	if r.keeping {
		maps.Copy(e.Given, asValues(answer.Keep))
	}
	if answer.Refused != nil {
		return answer.WebhookAnswer, e.refused(answer.Refused)
	}
	return answer.WebhookAnswer, nil
}

// fingerprint is what the engine tells of the secret that it made for the vendor's proof,
// so that a test which puts another one into [Engine.Given] sees the vendor told again.
func fingerprint(secret string) string {
	sum := hmac.New(sha256.New, []byte(secret))
	sum.Write([]byte("crewlet webhook fingerprint"))
	return hex.EncodeToString(sum.Sum(nil)[:6])
}
