package module

// OptionsQuestion asks what an agent can be given now.
type OptionsQuestion struct {
	Question

	// Agents are those to look as, as [AtlasQuestion.Agents] are.
	Agents []Agent `json:"agents,omitempty"`
}

// OptionsAnswer is what an agent can be given now. The engine asks for it before it gives
// any, and whenever a person opens the form. It has 2,000 grants at the most, and 500 of
// anything else.
type OptionsAnswer struct {
	// Levels are the ones that can't be given now, where the definition has the levels.
	// Where it says `levels: program` they are all there are, least first.
	Levels []LevelOffer `json:"levels,omitempty"`

	// Permissions are the ones that can't be given now.
	Permissions []PermissionOffer `json:"permissions,omitempty"`

	// Scope is what an agent can be narrowed to.
	Scope *ScopeOffer `json:"scope,omitempty"`

	// Grants are the permissions that can stand beside a level, and GrantScope what one
	// of them may name. None is what the scope has.
	Grants     []GrantOffer `json:"grants,omitempty"`
	GrantScope []string     `json:"grant_scope,omitempty"`

	// Spend are the ad accounts that the company can set limits for ([Money]), where the
	// definition has `spend`. A person types one that is not among them.
	Spend []SpendAccount `json:"spend,omitempty"`

	// Own is why the program can't make an agent an account of its own now, where the
	// definition leaves the company that choice (`agent.access.company`): nobody can then
	// choose one. Leave it out where it can.
	Own *Closed `json:"own,omitempty"`

	// Where is the page at the vendor on which a person acts, and VendorAccount what the
	// company is called there.
	Where         string `json:"where,omitempty"`
	VendorAccount string `json:"vendor_account,omitempty"`
}

// LevelOffer is one level.
type LevelOffer struct {
	Value string `json:"value"`

	// Label, Note and Administers are for a level that the program lists. One that
	// administers can manage the vendor's own members and keys.
	Label       string `json:"label,omitempty"`
	Note        string `json:"note,omitempty"`
	Administers bool   `json:"administers,omitempty"`

	Closed *Closed `json:"closed,omitempty"`
}

// PermissionOffer is one permission of the definition's that can't be given now.
type PermissionOffer struct {
	Value  string  `json:"value"`
	Closed *Closed `json:"closed"`
}

// Closed is why something can't be given yet, and Fix what opens it. URL is where.
type Closed struct {
	Why string `json:"why"`
	Fix string `json:"fix,omitempty"`
	URL string `json:"url,omitempty"`
}

// ScopeOffer is what an agent can be narrowed to.
type ScopeOffer struct {
	Entries []ScopeEntry `json:"entries,omitempty"`

	// Open says that others can be named as well, as for a list that is too long.
	Open bool `json:"open,omitempty"`

	// WhyNot is why they could not be listed.
	WhyNot string `json:"why_not,omitempty"`
}

// ScopeEntry is one of them, and Value what an agent's scope has of it.
type ScopeEntry struct {
	Value  string `json:"value"`
	Label  string `json:"label,omitempty"`
	Detail string `json:"detail,omitempty"`
	Group  string `json:"group,omitempty"`
}

// GrantOffer is one permission.
type GrantOffer struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
	Group string `json:"group,omitempty"`

	// Account says that it holds for the whole connection, and names no entry.
	Account bool `json:"account,omitempty"`

	// Reads says that it changes nothing. One that doesn't say so is taken for one that
	// does, and takes a person's fresh sign-in to give.
	Reads bool `json:"reads,omitempty"`

	// InLevel is the least level that has it already.
	InLevel string `json:"in_level,omitempty"`

	Closed *Closed `json:"closed,omitempty"`
	Note   string  `json:"note,omitempty"`

	// AtMostHours is the longest it may be given for, and 0 for as long as is wanted.
	AtMostHours int `json:"at_most_hours,omitempty"`
}

// SpendAccount is one ad account.
type SpendAccount struct {
	// ID is the vendor's, as a plan has it ([PlanAccount.ID]).
	ID string `json:"id"`

	// Name is what people call it, and Currency its own, as three capital letters. Without
	// one a person says which it is.
	Name     string `json:"name,omitempty"`
	Currency string `json:"currency,omitempty"`
}
