// Package meta is Meta's Marketing API as a table: every operation that has to do with ads, what
// each comes to, and which permission of a token and which task at Meta it takes.
//
// The table is operations.txt. What an update comes to by the fields that it sets stands beside
// it, in rules.go. AN OPERATION THAT META ADDS IS IN NEITHER, and nothing makes it until it has a
// class.
package meta

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Version is the one of the API that the table is of, and that every call is made to.
const Version = "v27.0"

// Class is what an operation comes to, from the least to the most.
type Class int

// The classes. An operation without one is none of the table's.
const (
	Read Class = iota + 1
	Operate
	Public
	Spend
	Admin

	// Never is an operation that no agent makes. Its Why says why.
	Never
)

var classes = map[string]Class{"read": Read, "operate": Operate, "public": Public, "spend": Spend, "admin": Admin, "never": Never}

// State is how something is, or how a request makes it, where a call then comes to less.
type State string

// The states.
const (
	Daily       State = "daily"       // what it is of spends a daily budget
	Draft       State = "draft"       // an Instant Experience that is not published
	Inactive    State = "inactive"    // an ad that is paused
	New         State = "new"         // a message flow that no ad has yet
	Paused      State = "paused"      // all that is made is made paused
	PausesOnly  State = "pauses only" // an automated rule that pauses or tells, and no more
	TestEvents  State = "test events" // events that count for nothing
	Unpublished State = "unpublished" // a post that nobody sees
	Unused      State = "in no use"   // an audience that no ad can use now
)

// Rule is what one field of an update comes to. A value in one of its lists decides before Lower
// does, and Lower before While.
type Rule struct {
	Field string
	Class Class

	// Lower says that a number below the one before is [Operate]. Where Within is set, it is
	// so in that state alone.
	Lower  bool
	Within State

	// Safe are the values that are [Operate], and Admin those that nobody can undo.
	Safe, Admin []string

	// Unlimited are the values that look low and take a limit away. An empty text is a field
	// that is cleared.
	Unlimited []string

	// While is the state in which it is [Operate].
	While State

	// Unread says that Meta does not show the field, so that nobody knows how it was.
	Unread bool
}

func of(r Rule, fields ...string) []Rule {
	out := make([]Rule, len(fields))
	for i, f := range fields {
		out[i] = r
		out[i].Field = f
	}
	return out
}

// Operation is one of the API's.
type Operation struct {
	ID     string
	Method string
	Path   string
	Class  Class

	// Permissions are those that the token has to have, and Tasks those of which the system user
	// has to have one, as "ad_account:ADVERTISE".
	Permissions, Tasks []string

	// Final says that nobody can undo it, and Held that its list can have things of other ad
	// accounts, each of which says whose it is.
	Final, Held bool

	// About is what it does, and Why the reason that no agent makes it.
	About, Why string
}

// Rules are what the fields of an update come to, and none where the operation alone says it.
func (o Operation) Rules() []Rule { return rulesOf[o.ID] }

// Eased is the state in which the whole operation comes to [Operate], and empty for none.
func (o Operation) Eased() State { return eased[o.ID] }

// Rule is that of a field.
func (o Operation) Rule(field string) (Rule, bool) {
	all := o.Rules()
	i := slices.IndexFunc(all, func(r Rule) bool { return r.Field == field })
	if i < 0 {
		return Rule{}, false
	}
	return all[i], true
}

// Kind is what the operation's path is about, such as ad_set.
func (o Operation) Kind() string {
	kind, _, _ := strings.Cut(o.ID, ".")
	return kind
}

const account = "/act_{ad_account_id}"

// OfAccount reports whether the path names the ad account itself.
func (o Operation) OfAccount() bool { return strings.HasPrefix(o.Path, account) }

// OfThing reports whether the path names something that says in which ad account it is.
func (o Operation) OfThing() bool { return !o.OfAccount() && slices.Contains(owned, o.Kind()) }

// owned are the kinds of things that say in which ad account they are, as account_id.
var owned = []string{
	"ad", "ad_creative", "ad_draft", "ad_image", "ad_place_page_set", "ad_report_run", "ad_rule", "ad_set", "ad_topline",
	"campaign", "custom_audience", "custom_conversion", "reach_frequency_prediction",
}

// Places reports whether something stands in the path for an ID.
func (o Operation) Places() bool { return strings.Contains(o.Path, "{") }

// At is the path with id in it, below the version. The digits alone stand for an ad account.
func (o Operation) At(id string) string {
	before, rest, places := strings.Cut(o.Path, "{")
	if !places {
		return "/" + Version + o.Path
	}
	_, after, _ := strings.Cut(rest, "}")
	return "/" + Version + before + id + after
}

//go:embed operations.txt
var table string

// Operations are all of the API's, in the table's order.
var Operations = sync.OnceValue(func() []Operation {
	var all []Operation
	for line := range strings.Lines(table) {
		line = strings.TrimRight(line, "\n")
		if line == "" || line[0] == '#' {
			continue
		}
		part := strings.Split(line, "|")
		if len(part) != 9 {
			panic(fmt.Sprintf("the table has a line of %d columns: %s", len(part), line))
		}
		for i := range part {
			part[i] = strings.TrimSpace(part[i])
		}
		marks := strings.Fields(part[6])
		all = append(all, Operation{ID: part[0], Method: part[1], Path: part[2], Class: classes[part[3]],
			Permissions: strings.Fields(part[4]), Tasks: strings.Fields(part[5]),
			Final: slices.Contains(marks, "final"), Held: slices.Contains(marks, "held"), About: part[7], Why: part[8]})
	}
	return all
})

var byID = sync.OnceValue(func() map[string]Operation {
	all := make(map[string]Operation, len(Operations()))
	for _, o := range Operations() {
		all[o.ID] = o
	}
	return all
})

// Find is the operation with that ID.
func Find(id string) (Operation, bool) {
	o, ok := byID()[id]
	return o, ok
}

// Tasks are the tasks that a system user can have on something of a business, as Meta's Business
// Settings name them.
var Tasks = map[string]string{
	"ad_account:MANAGE": "Ad account: Manage ad account", "ad_account:ADVERTISE": "Ad account: Manage campaigns",
	"ad_account:ANALYZE": "Ad account: View performance",
	"page:MANAGE":        "Page: Full control", "page:CREATE_CONTENT": "Page: Content", "page:MODERATE": "Page: Community activity",
	"page:ADVERTISE": "Page: Ads", "page:ANALYZE": "Page: Insights", "page:MANAGE_LEADS": "Page: Leads access", "page:MESSAGING": "Page: Messages",
	"catalog:MANAGE": "Catalog: Manage catalog", "catalog:ADVERTISE": "Catalog: Advertise",
	"pixel:EDIT": "Dataset: Manage", "pixel:UPLOAD": "Dataset: Upload", "pixel:ANALYZE": "Dataset: Analyze",
	"instagram:ADVERTISE": "Instagram account: Ads", "instagram:ANALYZE": "Instagram account: Insights",
	"instagram:COMMUNITY_ACTIVITY": "Instagram account: Community activity",
	"business:ADMIN":               "Business: Admin", "business:EMPLOYEE": "Business: Employee",
	"business:FINANCE_EDITOR": "Business: Finance editor", "business:FINANCE_ANALYST": "Business: Finance analyst",
	"app:ADMIN": "App: Admin", "app:DEVELOPER": "App: Developer", "app:ADVERTISER": "App: Advertiser",
}
