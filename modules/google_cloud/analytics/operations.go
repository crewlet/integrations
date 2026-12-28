package analytics

import (
	"slices"
	"strings"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const (
	dataAPI  = "https://analyticsdata.googleapis.com/"
	adminAPI = "https://analyticsadmin.googleapis.com/"
)

// The roles at a property, as Google Analytics calls them. Each has all that the ones before it
// have.
const (
	viewer        = "Viewer"
	analyst       = "Analyst"
	marketer      = "Marketer"
	editor        = "Editor"
	administrator = "Administrator"
)

// What signs a call, by the scope that it has at Google: the definition has an auth for each.
const (
	asReader  = "read"    // analytics.readonly
	asEditor  = "edit"    // analytics.edit
	asLister  = "users"   // analytics.manage.users.readonly
	asManager = "members" // analytics.manage.users
	asAsker   = "chat"    // analytics.chatbot.read
)

// catalog is every method of the Google Analytics Data and Admin APIs.
var catalog = growth.Catalog{
	At: "Google Analytics", Operations: operations, Levels: []string{"read", "market", "operate", "administer"},
	Needs: map[growth.Class]string{growth.Read: "read", growth.Operate: "operate", growth.Admin: "administer"},
}

func operations() []growth.Operation {
	var out []growth.Operation
	add := func(name, at string, rows []row) {
		for _, r := range rows {
			method, path, _ := strings.Cut(r.call, " ")
			op := growth.Operation{
				ID: name + "." + r.id, Method: method, URL: at + path, Class: r.class, Role: r.role, As: r.as,
				Reads: r.class == growth.Read && method != "GET", Fields: fields[r.id], Why: why[r.id],
				Final: strings.HasSuffix(r.id, ".delete") || strings.HasSuffix(r.id, ".archive") || slices.Contains(final, r.id),
			}
			if r.class == growth.Operate && (r.role == analyst || r.role == marketer) {
				op.Level = "market"
			}
			out = append(out, op)
		}
	}
	add("analyticsdata", dataAPI, dataMethods())
	add("analyticsadmin", adminAPI, adminMethods())
	return out
}

// final are the methods that nobody can undo, beside those that delete or archive.
var final = []string{
	"accounts.accessBindings.batchDelete", "properties.accessBindings.batchDelete",
	"properties.recurringAudienceLists.create", "properties.submitUserDeletion", "properties.updateDataRetentionSettings",
}

// why says what an administrator would not see from the call itself.
var why = map[string]string{
	"accounts.list":                            "An account does not say here which properties it has. Read analyticsadmin.accountSummaries.list.",
	"accounts.provisionAccountTicket":          "Somebody then opens the address with the ticket and accepts Google's terms.",
	"accounts.delete":                          "The account and all of its properties are in the trash for 35 days, and then gone.",
	"properties.delete":                        "The property is in the trash for 35 days, and then gone.",
	"properties.submitUserDeletion":            "Google deletes what it has of this user, and nobody can bring it back.",
	"properties.updateDataRetentionSettings":   "A shorter time deletes what is older.",
	"properties.acknowledgeUserDataCollection": "It says for your company that it has the consent of the people whose data this is.",
	"properties.updateGoogleSignalsSettings":   "Google then joins the visits of people who are signed in to it.",
	"properties.recurringAudienceLists.create": "Google makes the list anew each day, and nothing stops it but deleting the audience.",
	"properties.bigQueryLinks.create":          "It exports the property's data to a project of BigQuery, which pays for it.",
}

// fields are the changes that are of another class than their method.
var fields = map[string][]growth.Field{
	"properties.bigQueryLinks.patch": {
		{Path: "streamingExportEnabled", Class: growth.Admin, Safe: []any{false}},
		{Path: "freshDailyExportEnabled", Class: growth.Admin, Safe: []any{false}},
		{Path: "dailyExportEnabled", Class: growth.Admin, Safe: []any{false}},
		{Path: "exportStreams", Class: growth.Admin},
		{Path: "excludedEvents", Class: growth.Admin},
		{Path: "includeAdvertisingId", Class: growth.Admin},
	},
	"properties.customDimensions.patch": {
		{Path: "displayName", Class: growth.Operate},
		{Path: "description", Class: growth.Operate},
		{Path: "disallowAdsPersonalization", Class: growth.Admin},
	},
	"properties.customMetrics.patch": {
		{Path: "displayName", Class: growth.Operate},
		{Path: "description", Class: growth.Operate},
		{Path: "measurementUnit", Class: growth.Operate},
		{Path: "restrictedMetricType", Class: growth.Admin},
	},
	"properties.dataStreams.updateDataRedactionSettings": {
		{Path: "emailRedactionEnabled", Class: growth.Admin},
		{Path: "queryParameterRedactionEnabled", Class: growth.Admin},
		{Path: "queryParameterKeys", Class: growth.Admin},
	},
}
