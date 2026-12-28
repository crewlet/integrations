package module

import "time"

// DeliveriesQuestion is what the questions say about the events that the vendor could not
// deliver: at which of the engine's addresses.
type DeliveriesQuestion struct {
	Question

	// Agent is whose address it is, and nil for the company's.
	Agent *Agent `json:"agent"`

	// Address is where the engine takes the events there. A webhook that leads elsewhere,
	// as to where the engine was before, has nothing for it: the vendor would send an event
	// again to where it leads.
	Address string `json:"address"`
}

// MissedQuestion asks what the vendor tried to deliver to an address since a time, for a
// definition with `webhook.missed`: its vendor keeps a log of that, and sends an event again
// only when it is asked to.
//
// The engine asks as a node of it begins to serve. IT DECIDES WHICH ARE OWED, since it knows
// which it took, and has the program ask for each of them ([ResendQuestion]). So this only
// looks.
//
// The answer is each [Try] since then, in any order and 1,000 at the most. Where there are
// more, leave out the deliveries that were taken in the end, each with all its tries, and
// after those the oldest. Where no webhook leads to the address, there are none, and that is
// no refusal.
type MissedQuestion struct {
	DeliveriesQuestion
	Since time.Time `json:"since"`
}

// Try is one time that the vendor sent an event, or could not.
type Try struct {
	// Delivery is the event's id as the definition's `webhook.id` reads it when it arrives:
	// the vendor's own for the event, the same in every try and at every address.
	Delivery string `json:"delivery"`

	// ID is what the vendor sends it again by: this try's own id, or for some the event's.
	ID string `json:"id"`

	// Hook is the webhook that sent it, by the vendor's id for that, where several lead to
	// the address. The engine lets one be that fails again, and goes on with the others.
	Hook string `json:"hook,omitempty"`

	// At is when that was, and Status what the engine answered: 0 where it did not.
	At     time.Time `json:"at"`
	Status int       `json:"status"`

	// Again is that somebody asked for it, and it is not the vendor's own. The engine asks
	// for an event three times at the most. With a vendor that does not tell the two apart, it
	// is every try but the event's oldest here.
	Again bool `json:"again,omitempty"`
}

// ResendQuestion has the vendor send an event once more. ID and Hook are those of its last
// [Try].
//
// Some vendors send nothing through a webhook that they switched off because it failed.
// Switch it on first, and keep when you did ([ResendAnswer].Keep).
type ResendQuestion struct {
	DeliveriesQuestion
	ID   string `json:"id"`
	Hook string `json:"hook"`
}

// ResendAnswer is that the vendor sends it, or has sent it.
type ResendAnswer struct {
	// Status is what the engine answered to it, and 0 where it did not, from a vendor that
	// waits for that and says it, as new(200). It is nil with one that sends it later.
	Status *int `json:"status,omitempty"`

	// Keep are the ids and names that this changed, as [CompanyAnswer].Keep: the company's for
	// its address, and the agent's for that agent's. They are kept beside a [Refused] too, but
	// not beside another error. Name none that did not change, since the engine may ask for the
	// webhook at the same time.
	//
	// NO LOG HAS WHAT A VENDOR DID NOT SEND through a webhook that was switched off. So keep
	// when it was switched on, and say for some days that events are lost
	// ([DeliveriesMissed]) where the engine asks for the webhook ([WebhookQuestion]), which
	// is that of the company's address.
	Keep map[string]string `json:"keep,omitempty"`
}
