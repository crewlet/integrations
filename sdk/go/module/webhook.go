package module

// WebhookQuestion asks for the webhook that brings the vendor's events to one address, for a
// definition whose `webhook.register` is `by: program`: the company's, and each agent's own,
// where the definition has no `steps` for that.
//
// Ours is the one with the Address, or with the id that an earlier answer kept. A secret
// that the engine holds reads "[withheld]" in what the vendor says of a webhook, so one
// with an older secret can be told from one with today's.
type WebhookQuestion struct {
	Question

	// Agent is whose address it is, and nil for the company's. The engine asks for an agent's
	// again and again too, once it can sign in as the agent: an app that was made before the
	// vendor could reach the engine has none until then. With [WantGone] the agent may have
	// left the company, and its Settings then have only what the engine keeps for it.
	Agent *Agent `json:"agent"`

	// Want is how it is to be.
	Want Want `json:"want"`

	// Address is where the engine takes the events. It is empty where the engine has no
	// public address any more, and only with [WantGone].
	Address string `json:"address"`

	// Test says that this only looks: what is not as it should be is found, and left.
	Test bool `json:"test"`

	// Fingerprint is 12 letters and digits that change with the secret the engine made
	// for the vendor's proof. Keep it beside the webhook ([WebhookAnswer.Keep]), or write
	// it where the vendor shows it: with another one there, the vendor still has an older
	// secret, and has to be told again. It is empty with [WantGone], where a person or the
	// vendor brought the secret, and from an engine that is older than it.
	Fingerprint string `json:"fingerprint"`
}

// Want is how a webhook is to be.
type Want string

const (
	// WantKept has the vendor send its events to the address, each with the proof that
	// the definition reads.
	WantKept Want = "kept"

	// WantGone has it send none there. An agent's is wanted so once, before the engine forgets
	// what the agent signs in with, and only where a person made its account: one that the
	// program makes takes its webhook along. Where the webhook can't go, a [*Refused] says
	// where a person deletes it, and one that is not there is gone.
	WantGone Want = "gone"
)

// WebhookAnswer is how it stands. The empty one says that it is as wanted, and a
// [*Refused] that it can't be.
type WebhookAnswer struct {
	// Keep are ids and names to keep, as [CompanyAnswer.Keep]: the company's for its address,
	// and the agent's for that agent's.
	Keep map[string]string `json:"keep,omitempty"`

	// Found is what somebody has to see to although events arrive, 20 at the most. Of
	// the kinds these can be here: [IngressBlocked], [IngressPending], [DeliveriesMissed],
	// [ApprovalRequired], [RegistrationOrphaned] and [CoveragePartial]. At an agent's address
	// each is about that agent, and About stays empty.
	Found []Found `json:"found,omitempty"`
}

// Secret stands in a request's body for the secret that proves the vendor's events, such
// as Secret("company.hook_secret"). Only the engine knows that, and it writes the secret
// in its place. It does so for the one secret that the definition's `webhook.proof` has for
// the address that is asked about, where the engine made it, and in answer to a
// [WebhookQuestion] that is no test.
//
// THIS IS A MARK, AND NEVER THE SECRET. It has letters, digits and hyphens alone, so it
// stays as it is in a JSON text, in a form, and in a JSON text within another.
func Secret(place string) string { return marked(isSecret, place) }

// told is a piece of a body that the engine writes a secret in the place of.
type told struct {
	Secret string `json:"secret"`

	// In is "form" for a value of a form, and "json" for one between the quotes of a
	// JSON text.
	In string `json:"in"`
}
