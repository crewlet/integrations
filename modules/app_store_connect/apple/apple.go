// Package apple is App Store Connect's API as Apple describes it: every operation, which
// role may call it and what it does, and the resources that belong to an app.
//
// # What a call comes to
//
// [Operations] has the class of each. Read changes nothing, Operate is seen by nobody
// outside the company, Public is what customers or external testers see, and Admin is the
// account itself or a delete that nobody can undo. Many depend on what they change: the text
// of a draft is nobody's business, and the same text on sale is public ([Rule]).
//
// # Which app a resource is in
//
// The types that belong to exactly one app are read out of Apple's document ([Topology]): one
// with a to-one relationship to an app or to something of an app's, or one that something of
// an app's lists, that the team can't list by itself and that lists no such parents back.
// What is reached many-to-many (testers, users, devices) or listed for the whole team
// (territories, categories, repositories) is no app's.
//
// Where the read of a resource can include what it belongs to, that is the way up to its app.
// Where none can, the way down is through the lists of the parents that it is made under,
// since any other list has only some of them.
//
// The files that end in _gen.go are specgen's.
package apple

import (
	"slices"
	"sync"
)

// Class is what an operation comes to. Each is above the ones before it.
type Class string

// The classes.
const (
	Read    Class = "read"
	Operate Class = "operate"
	Public  Class = "public"
	Admin   Class = "admin"
)

// Classes is every class, least first.
var Classes = []Class{Read, Operate, Public, Admin}

// Below reports whether c is less than other.
func (c Class) Below(other Class) bool {
	return slices.Index(Classes, c) < slices.Index(Classes, other)
}

// State is what an operation can find its target in.
type State string

// The states: a draft that nobody outside the team sees, testing that reaches the team
// alone, and anything that is no draft, whose removal customers see.
const (
	Draft    State = "draft"
	Internal State = "internal"
	Live     State = "live"
)

// Rule is a state that lowers an operation's class.
type Rule struct {
	When  State
	Class Class
}

// The roles that a key can have, and the Account Holder's, which no key has.
const (
	RoleAccountHolder   = "ACCOUNT_HOLDER"
	RoleAdmin           = "ADMIN"
	RoleAppManager      = "APP_MANAGER"
	RoleDeveloper       = "DEVELOPER"
	RoleMarketing       = "MARKETING"
	RoleFinance         = "FINANCE"
	RoleSales           = "SALES"
	RoleCustomerSupport = "CUSTOMER_SUPPORT"
	RoleAccessToReports = "ACCESS_TO_REPORTS"
)

// KeyRoles are the roles that a key can have.
var KeyRoles = []string{RoleAdmin, RoleAppManager, RoleDeveloper, RoleMarketing, RoleFinance, RoleSales, RoleCustomerSupport, RoleAccessToReports}

var roleNames = map[string]string{
	RoleAccountHolder: "Account Holder", RoleAdmin: "Admin", RoleAppManager: "App Manager",
	RoleDeveloper: "Developer", RoleMarketing: "Marketing", RoleFinance: "Finance", RoleSales: "Sales",
	RoleCustomerSupport: "Customer Support", RoleAccessToReports: "Access to Reports",
}

// RoleName is what App Store Connect calls a role.
func RoleName(role string) string {
	if name := roleNames[role]; name != "" {
		return name
	}
	return role
}

// Operation is one of the API's.
type Operation struct {
	// ID is Apple's own, such as apps_getCollection.
	ID, Method, Path string

	// Resource is the family that Apple's document lists it under.
	Resource string

	Class  Class
	States []Rule

	// Roles are those that may call it.
	Roles []string

	// Final is that nobody can undo it.
	Final bool
}

// Permits reports whether a key of that role may call the operation.
func (o Operation) Permits(role string) bool { return slices.Contains(o.Roles, role) }

// Can reports whether the operation can come to c.
func (o Operation) Can(c Class) bool {
	return o.Class == c || slices.ContainsFunc(o.States, func(r Rule) bool { return r.Class == c })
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

// Reads is the operation that reads a path, by its template.
func Reads(path string) (Operation, bool) {
	i := slices.IndexFunc(Operations(), func(o Operation) bool { return o.Method == "GET" && o.Path == path })
	if i < 0 {
		return Operation{}, false
	}
	return Operations()[i], true
}

// Tables are the ways between a resource and its app.
type Tables struct {
	Owned     map[string]bool
	Upward    map[string]Up
	Downward  map[string][]Hop
	IDFilters map[string]map[string]string
}

// Up is the read of a resource that includes what it belongs to, nearest its app first.
type Up struct {
	Path string
	Rels []string
}

// Hop is a list of what stands below a parent. One is a single resource in place of a list,
// and Limit is the most that a page of it has, where that is not [Page].
type Hop struct {
	Path  string
	One   bool
	Limit int
}

// Page is the most that a page of most of Apple's lists has.
const Page = 200

// Shape is what a read's request takes: whether it goes by pages, the type its answer comes
// in where that is not JSON, and the parameters it can't be without.
type Shape struct {
	Limit    bool
	Accept   string
	Required []string
}

// Removes is the type of what the delete of that ID lists in its body, and empty for one
// that takes no body.
func Removes(id string) string { return removals()[id] }

// BundleID is the type of a resource that an app's bundle ID names.
const BundleID = "bundleId"

// attributes are those of Apple's write bodies that name a resource, and its type.
var attributes = map[string]string{
	"basePricePointId":            "subscriptionPricePoints",
	"subscriptionPricePointId":    "subscriptionPricePoints",
	"territoryId":                 "territories",
	"bundleId":                    BundleID,
	"classicMatchmakingBundleIds": BundleID,
}

// filters are those of Apple's reads that name a resource and are not called after its
// type, as those in [Tables.IDFilters] are.
var filters = map[string]string{"upfrontPricePointId": "subscriptionPricePoints"}

// Attribute is the type that an attribute of a write to path names, and empty for one that
// names none. An app's own bundleId is given to it, and names none.
func Attribute(path, name string) string {
	if attributes[name] == BundleID && path == "/v1/apps/{id}" {
		return ""
	}
	return attributes[name]
}

// Filter is the type that a filter of the read of path names, and empty for one that names
// none.
func Filter(path, name string) string {
	if of := Topology().IDFilters[path][name]; of != "" {
		return of
	}
	return filters[name]
}

// Holds reports whether an attribute or a filter of that name is known to name a resource.
// Specgen holds Apple's document against it.
func Holds(name string) bool { return attributes[name] != "" || filters[name] != "" }
