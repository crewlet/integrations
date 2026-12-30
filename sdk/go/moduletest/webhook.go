package moduletest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// Webhook has the program see to the webhook that brings the vendor's events to the agent's
// own address, or with no agent named to the company's. address is the whole of it. With
// [module.WantKept] they are to come there, as the engine asks for again and again, and with
// [module.WantGone] none is to come there any more. With test the program only looks.
//
// AN AGENT'S IS TO GO where a person made its account, as it is turned off or leaves the
// company: it may be Off by then, with no answer given that is no secret.
//
// What it keeps is then in [Engine.Given], or for an agent's own address in [Agent.Given],
// beside the secret that the engine made for the vendor's proof. With another secret there,
// the question has another fingerprint. With a refusal comes what the answer says beside it.
func (e *Engine) Webhook(agent string, want module.Want, address string, test bool) (module.WebhookAnswer, error) {
	e.t.Helper()
	hook, whose, kept := &e.def.Webhook, addressOf(agent), want == module.WantKept
	switch {
	case hook.Register.By != byProgram:
		return module.WebhookAnswer{}, errors.New("webhook.register is not by: program, so the engine does not ask for it")
	case !hook.has(whose):
		return module.WebhookAnswer{}, noneAt(whose)
	case slices.Contains(hook.Steps, whose):
		return module.WebhookAnswer{}, errors.New("webhook.steps has a person give the vendor this address, so the engine does not ask for it")
	case !kept && want != module.WantGone:
		return module.WebhookAnswer{}, errors.New("a webhook is wanted kept or gone")
	case !kept && agent != "" && e.def.Agent.Access.By == byProgram:
		return module.WebhookAnswer{}, errors.New("the engine has no agent's webhook go whose account the program makes: it goes with that")
	case !kept && test:
		return module.WebhookAnswer{}, errors.New("the engine does not try out how a webhook goes")
	case kept && address == "":
		return module.WebhookAnswer{}, errors.New("the engine asks for no webhook without a public address")
	}
	r := &run{Engine: e, do: "webhook", writes: !test, keeping: kept && !test, records: kept, within: time.Minute, memory: &e.memory}
	question := map[string]any{"want": want, "address": address, "test": test}
	about := r.asks
	if !kept {
		about = r.asksOnceMore
	}
	if err := about(agent, question); err != nil {
		return module.WebhookAnswer{}, err
	}
	of, given := r.subject()
	place := hook.Proof.Secret.at(whose)
	if _, name := e.def.half(place); kept && of.Keeps[name].Make != "" {
		if secret := given.Text(name); secret != "" {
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
	if err := errors.Join(of.takesKept(answer.Keep), e.takesFound(answer.Found, webhookKinds)); err != nil {
		return module.WebhookAnswer{}, err
	}
	if agent != "" && slices.ContainsFunc(answer.Found, func(f module.Found) bool { return f.About != "" }) {
		return module.WebhookAnswer{}, untaken("it finds something about a setting of the company's, and was asked about an agent's address: leave about out")
	}
	if r.keeping {
		maps.Copy(given, asValues(answer.Keep))
	}
	if _, name := e.def.half(place); r.keeping && answer.Refused == nil && len(answer.Found) == 0 &&
		of.Keeps[name].By == byProgram && given.Text(name) == "" {
		return module.WebhookAnswer{}, fmt.Errorf("the answer says that all is as wanted, and nobody has kept %s, which webhook.proof reads, "+
			"so the engine would refuse every delivery: have the request that brings it keep it (module.Keep)", place)
	}
	if answer.Refused != nil {
		return answer.WebhookAnswer, e.refused(answer.Refused)
	}
	return answer.WebhookAnswer, nil
}

// fingerprint is what the engine tells of the secret that it made for the vendor's proof,
// so that a test which puts another one where it is given sees the vendor told again.
func fingerprint(secret string) string {
	sum := hmac.New(sha256.New, []byte(secret))
	sum.Write([]byte("crewlet webhook fingerprint"))
	return hex.EncodeToString(sum.Sum(nil)[:6])
}
