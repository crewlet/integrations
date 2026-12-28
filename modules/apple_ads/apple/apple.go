// Package apple is the Apple Ads Platform API as a table: each operation, the roles that may
// make it, and what it comes to.
//
// # What a call comes to
//
// Read changes nothing. Operate starts and raises no spend and publishes nothing. Public is
// what customers see, Spend is what an ad account can spend in a day, and Admin is the
// account itself, money that is no part of a day's, or a delete, which Apple can't undo.
//
// The same update can be any of the first four, so many depend on what they change. A field
// that [Field] doesn't name is spend: only a pause, a lower amount and a new name are less.
// A budget order is Admin, since it says what a customer is billed for and adds nothing to a
// day.
package apple

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"sync"
)

// Class is what an operation comes to. Each is above the ones before it.
type Class int

// The classes, least first.
const (
	Read Class = iota
	Operate
	Public
	Spend
	Admin
)

// The roles that Apple gives a user on an ad account, as its answers name them.
const (
	RoleAdmin            = "Admin"
	RoleAccountManager   = "API Account Manager"
	RoleAccountReadOnly  = "API Account Read Only"
	RoleLimitedReadWrite = "Limited Access: API Read & Write"
	RoleLimitedReadOnly  = "Limited Access: API Read Only"
)

var (
	everyone = []string{RoleAdmin, RoleAccountManager, RoleAccountReadOnly, RoleLimitedReadWrite, RoleLimitedReadOnly}
	writers  = []string{RoleAdmin, RoleAccountManager, RoleLimitedReadWrite}
	managers = []string{RoleAdmin, RoleAccountManager}
)

// How Apple writes whether something is on.
const (
	Enabled = "ENABLED"
	Paused  = "PAUSED"
)

// DailyBudget is where a campaign has the amount that it can spend in a day.
const DailyBudget = "dailyBudget.value.amount"

// Operation is one of the API's.
type Operation struct {
	// ID is Apple's own, such as campaignsIdPut.
	ID, Method, Path string

	Class Class

	// Roles are those that may make it.
	Roles []string

	// Fields are the changes of an update that come to Operate alone.
	Fields []Field

	// Unused says that it comes to Operate while no ad uses what it changes.
	Unused bool
}

// Field is a change of one field that starts and raises nothing.
type Field struct {
	Path string

	Safe  string // the value that is safe, such as [Paused]
	Lower bool   // any amount that is less than the one before
	Any   bool   // every value
}

// Permits reports whether a user with one of these roles may make the operation.
func (o Operation) Permits(roles []string) bool {
	return slices.ContainsFunc(roles, func(r string) bool { return slices.Contains(o.Roles, r) })
}

// Final reports whether nobody can undo it.
func (o Operation) Final() bool {
	return o.Method == "DELETE" || strings.HasSuffix(o.Path, "/bulk-delete")
}

// Updates reports whether it is an update of several things.
func (o Operation) Updates() bool { return strings.HasSuffix(o.Path, "/bulk-update") }

// One is what the operation does to one thing: for an update of several, the update of one of
// them, whose Fields say what each comes to. Any other is that itself.
func (o Operation) One() Operation {
	if !o.Updates() {
		return o
	}
	all := Operations()
	return all[slices.IndexFunc(all, func(of Operation) bool { return of.Method == "PUT" && of.Path == "/v1/"+o.Kind()+"/{id}" })]
}

// Queries reports whether it is a read that Apple takes as a POST.
func (o Operation) Queries() bool { return o.Method == "POST" && o.Class == Read }

// Places reports whether its path has a place for an ID. No path has two.
func (o Operation) Places() bool { return strings.Contains(o.Path, "{") }

// At is the operation's path, with id in its place.
func (o Operation) At(id string) string {
	before, rest, there := strings.Cut(o.Path, "{")
	if !there {
		return o.Path
	}
	_, after, _ := strings.Cut(rest, "}")
	return before + id + after
}

// Kind is what its path is about, such as "campaigns".
func (o Operation) Kind() string { return strings.Split(o.Path, "/")[2] }

// OfAll reports whether it is about the organization, and so names no ad account beside its
// request.
func (o Operation) OfAll() bool {
	return o.Kind() == "shared-budgets" || slices.Contains([]string{"getUserAcls", "getMe", "orgsIdGet", "getAdvertiserResources", "adAccountsPost"}, o.ID)
}

var byID = sync.OnceValue(func() map[string]Operation {
	out := map[string]Operation{}
	for _, o := range Operations() {
		out[o.ID] = o
	}
	return out
})

// Find is the operation of that ID.
func Find(id string) (Operation, bool) {
	o, there := byID()[id]
	return o, there
}

// references are the fields of a request that name something of an ad account, in small
// letters, and where it is read.
var references = map[string]string{
	"campaignid": "/v1/campaigns/", "adgroupid": "/v1/adgroups/", "adid": "/v1/ads/", "creativeid": "/v1/creatives/",
	"keywordid": "/v1/keywords/", "negativekeywordid": "/v1/negative-keywords/", "productpageid": "/v1/product-pages/",
	"locationgroupid": "/v1/location-groups/", "assetid": "/v1/assets/", "budgetid": "/v1/shared-budgets/",
}

// Reference is where the thing is read that a field of a request names, or each of several
// that a field such as campaignIds names. It is empty for a field that names none.
func Reference(field string) string {
	field = strings.ToLower(field)
	return cmp.Or(references[field], references[strings.TrimSuffix(field, "s")])
}

// Held reports whether what stands under a kind belongs to one ad account, or is a budget
// order, which names its own.
func Held(kind string) bool {
	return slices.Contains(slices.Collect(maps.Values(references)), "/v1/"+kind+"/")
}
