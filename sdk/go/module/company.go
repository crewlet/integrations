package module

import "time"

// CompanyQuestion asks whether what the company gave works, and what is left for a
// person to do at the vendor. It is not asked while a required answer is missing.
type CompanyQuestion struct {
	Question

	// Test says that this only looks: a person tries what stands in the form, or
	// wants to know how things are now. Nothing may change, and nothing is kept.
	Test bool `json:"test"`
}

// CompanyAnswer is what came of the look. The empty one says that all is well.
type CompanyAnswer struct {
	// Ends is when what the engine signs in with stops working, where the vendor
	// says so.
	Ends time.Time `json:"ends,omitzero"`

	// Keep are ids and names for the engine to keep, by the definition's name for
	// each, which says `by: program` there. A secret is never among them, since a
	// program has none: the request that brings one says so ([Keep]).
	Keep map[string]string `json:"keep,omitempty"`

	// Facts are what a person reads beside a test that passed, 8 at the most.
	Facts []Fact `json:"facts,omitempty"`

	// Found is what somebody has to see to although it works, 20 at the most.
	Found []Found `json:"found,omitempty"`
}

// Fact is one thing a program read, such as the name of the account.
type Fact struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Found is one thing that a person has to see to.
type Found struct {
	Kind Kind `json:"kind"`

	// Title is a few words, and Said a sentence. Neither can be empty.
	Title string `json:"title"`
	Said  string `json:"said"`

	// Remedy is what to do about it, and URL where, an https address.
	Remedy string `json:"remedy,omitempty"`
	URL    string `json:"url,omitempty"`

	// About is the setting of the company's form that it is about. Empty is the
	// connection as a whole.
	About string `json:"about,omitempty"`
}

// Kind is what sort of thing a person has to see to.
type Kind string

// The kinds a program may find.
const (
	// ApprovalRequired is an app or a permission that a person has to install or
	// approve at the vendor.
	ApprovalRequired Kind = "approval_required"

	// GrantShort is a credential that can do less than it is needed for, and
	// GrantExcess one that can do more.
	GrantShort  Kind = "grant_short"
	GrantExcess Kind = "grant_excess"

	// LevelUnavailable is a level of access that the company's credential can't give
	// an agent yet.
	LevelUnavailable Kind = "level_unavailable"

	// RegistrationOrphaned is something this connection once made at the vendor and
	// looks after no longer, such as a webhook under an old name.
	RegistrationOrphaned Kind = "registration_orphaned"

	// CoveragePartial is a connection that works, over less than it could reach.
	CoveragePartial Kind = "coverage_partial"

	// IngressBlocked is a webhook that brings no events, IngressPending one that brings
	// none yet, and DeliveriesMissed one that brings them again, where some are lost: the
	// vendor had switched it off, and kept none of that time. Only an answer about the
	// webhook finds these.
	IngressBlocked   Kind = "ingress_blocked"
	IngressPending   Kind = "ingress_pending"
	DeliveriesMissed Kind = "deliveries_missed"
)
