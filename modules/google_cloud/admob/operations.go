package admob

import (
	"slices"
	"strings"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/publisher"
)

const api = "https://admob.googleapis.com"

// The roles that a method takes, of the person who signed in.
const (
	views   = "Inventory management: View"
	manages = "Inventory management: View and manage"
	reports = "Reports and performance data: View"
)

// catalog is every method of the AdMob API, each once: the six that v1 has there, and the others
// on v1beta.
var catalog = growth.Catalog{
	At: "AdMob", Operations: operations, Levels: []string{"read", "operate", "administer"},
	Needs: map[growth.Class]string{growth.Read: "read", growth.Operate: "operate", growth.Admin: "administer"},
	Valid: func(name, value string) bool {
		if name == "accountsId" {
			return publisher.IsID(value)
		}
		return growth.IsID(value)
	},
}

const (
	createsApp     = "admob.accounts.apps.create"
	createsUnit    = "admob.accounts.adUnits.create"
	mapsUnit       = "admob.accounts.adUnits.adUnitMappings.create"
	mapsUnits      = "admob.accounts.adUnitMappings.batchCreate"
	listsGroups    = "admob.accounts.mediationGroups.list"
	createsGroup   = "admob.accounts.mediationGroups.create"
	changesGroup   = "admob.accounts.mediationGroups.patch"
	startsTest     = "admob.accounts.mediationGroups.mediationAbExperiments.create"
	stopsTest      = "admob.accounts.mediationGroups.mediationAbExperiments.stop"
	reportsNetwork = "admob.accounts.networkReport.generate"
	reportsAll     = "admob.accounts.mediationReport.generate"
	reportsAds     = "admob.accounts.campaignReport.generate"
)

// limited are the methods that Google opens to those whom their account manager lets in.
var limited = []string{
	createsApp, createsUnit, "admob.accounts.adUnits.adUnitMappings.list", mapsUnit, mapsUnits,
	listsGroups, createsGroup, changesGroup, startsTest, stopsTest,
}

func operations() []growth.Operation {
	var out []growth.Operation
	add := func(id, call string, class growth.Class, role string) {
		method, path, _ := strings.Cut(call, " ")
		op := growth.Operation{
			ID: id, Method: method, URL: api + path, Class: class, Role: role, As: publisher.Auth,
			Reads: class == growth.Read && method != "GET", Fields: fields[id],
		}
		if slices.Contains(limited, id) {
			op.Why = "Google opens it to some alone: a company asks its account manager for it"
		}
		out = append(out, op)
	}
	const a, group = "/v1beta/accounts/{accountsId}", "/v1beta/accounts/{accountsId}/mediationGroups/{mediationGroupsId}"
	add("admob.accounts.list", "GET /v1/accounts", growth.Read, "")
	add("admob.accounts.get", "GET /v1/accounts/{accountsId}", growth.Read, "")
	add("admob.accounts.apps.list", "GET /v1/accounts/{accountsId}/apps", growth.Read, views)
	add(createsApp, "POST "+a+"/apps", growth.Operate, manages)
	add("admob.accounts.adUnits.list", "GET /v1/accounts/{accountsId}/adUnits", growth.Read, views)
	add(createsUnit, "POST "+a+"/adUnits", growth.Operate, manages)
	add("admob.accounts.adUnits.adUnitMappings.list", "GET "+a+"/adUnits/{adUnitsId}/adUnitMappings", growth.Read, views)
	add(mapsUnit, "POST "+a+"/adUnits/{adUnitsId}/adUnitMappings", growth.Operate, manages)
	add(mapsUnits, "POST "+a+"/adUnitMappings:batchCreate", growth.Operate, manages)
	add("admob.accounts.adSources.list", "GET "+a+"/adSources", growth.Read, views)
	add("admob.accounts.adSources.adapters.list", "GET "+a+"/adSources/{adSourcesId}/adapters", growth.Read, views)
	add(listsGroups, "GET "+a+"/mediationGroups", growth.Read, views)
	add(createsGroup, "POST "+a+"/mediationGroups", growth.Operate, manages)
	add(changesGroup, "PATCH "+group, growth.Operate, manages)
	add(startsTest, "POST "+group+"/mediationAbExperiments", growth.Operate, manages)
	add(stopsTest, "POST "+group+"/mediationAbExperiments:stop", growth.Operate, manages)
	add(reportsNetwork, "POST /v1/accounts/{accountsId}/networkReport:generate", growth.Read, reports)
	add(reportsAll, "POST /v1/accounts/{accountsId}/mediationReport:generate", growth.Read, reports)
	add(reportsAds, "POST "+a+"/campaignReport:generate", growth.Read, reports)
	return out
}

// The states of a mediation line.
const (
	enabled  = "ENABLED"
	disabled = "DISABLED"
	removed  = "REMOVED"
)

// keepsControl ends an experiment with the lines that the group had.
const keepsControl = "VARIANT_CHOICE_A"

// fields are what a change may set at once, and what asks an administrator. One that is not here
// asks too.
var fields = map[string][]growth.Field{
	createsApp: {
		{Path: "platform", Class: growth.Operate},
		{Path: "manualAppInfo.displayName", Class: growth.Operate},
		{Path: "linkedAppInfo.androidAppStores", Class: growth.Operate},
		{Path: "linkedAppInfo.appStoreId", Class: growth.Admin},
	},
	changesGroup: {
		{Path: "mediationGroupLines.displayName", Class: growth.Operate},
		{Path: "mediationGroupLines.adSourceId", Class: growth.Operate},
		{Path: "mediationGroupLines.cpmMode", Class: growth.Operate},
		{Path: "mediationGroupLines.cpmMicros", Class: growth.Operate},
		{Path: "mediationGroupLines.adUnitMappings", Class: growth.Operate},
		{Path: "mediationGroupLines.state", Class: growth.Admin, Safe: []any{enabled, disabled}},
		{Path: "targeting.adUnitIds", Class: growth.Operate},
	},
	stopsTest: {
		{Path: "variantChoice", Class: growth.Admin, Safe: []any{keepsControl}},
	},
}
