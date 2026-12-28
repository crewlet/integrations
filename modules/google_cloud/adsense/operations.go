package adsense

import (
	"strings"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/publisher"
)

const (
	management = "https://adsense.googleapis.com/v2"
	platform   = "https://adsenseplatform.googleapis.com/v1"
	alpha      = "https://adsenseplatform.googleapis.com/v1alpha"
)

// catalog is every method of the two APIs, each once.
var catalog = growth.Catalog{
	At: "AdSense", Operations: operations, Levels: []string{"read", "operate", "administer"},
	Needs: map[growth.Class]string{growth.Read: "read", growth.Operate: "operate", growth.Public: "operate", growth.Admin: "administer"},
	Valid: func(name, value string) bool {
		if name == "accountsId" {
			return publisher.IsID(value)
		}
		return growth.IsID(value)
	},
}

const (
	createsUnit    = "adsense.accounts.adclients.adunits.create"
	changesUnit    = "adsense.accounts.adclients.adunits.patch"
	createsChannel = "adsense.accounts.adclients.customchannels.create"
	changesChannel = "adsense.accounts.adclients.customchannels.patch"
	deletesChannel = "adsense.accounts.adclients.customchannels.delete"
	reports        = "adsense.accounts.reports.generate"
	reportsSaved   = "adsense.accounts.reports.saved.generate"

	opensAccount  = "adsenseplatform.platforms.accounts.create"
	closesAccount = "adsenseplatform.platforms.accounts.close"
	addsSite      = "adsenseplatform.platforms.accounts.sites.create"
	removesSite   = "adsenseplatform.platforms.accounts.sites.delete"
	reviewsSite   = "adsenseplatform.platforms.accounts.sites.requestReview"
	changesGroup  = "adsenseplatform.accounts.platforms.groups.patch"
	movesSite     = "adsenseplatform.accounts.platforms.childAccounts.sites.patch"

	readsGroup = "adsenseplatform.accounts.platforms.groups.get"
)

// The notes of what Google opens to some alone, which is also how [limited] knows them.
const (
	someWrite = "Google opens it to some alone, mostly platforms: a company asks its account manager for it"
	platforms = "AdSense for Platforms: Google opens it to a platform's own account alone"
)

func limited(op growth.Operation) bool { return op.Why == someWrite || op.Why == platforms }

// row is a method with the parameters that it takes in its query.
type row struct {
	growth.Operation
	takes []string
}

var (
	paged = []string{"pageSize", "pageToken"}
	mask  = []string{"updateMask"}
	days  = []string{"dateRange", "startDate.year", "startDate.month", "startDate.day", "endDate.year", "endDate.month",
		"endDate.day", "currencyCode", "languageCode", "reportingTimeZone"}
	repeats = []string{"dimensions", "metrics", "filters", "orderBy"}
	columns = append(append([]string{"limit"}, repeats...), days...)
)

func rows() []row {
	var out []row
	add := func(id, call string, class growth.Class, why string, takes ...string) {
		method, address, _ := strings.Cut(call, " ")
		op := growth.Operation{ID: id, Method: method, URL: address, Class: class, As: publisher.Auth, Why: why, Fields: fields[id]}
		switch id {
		case deletesChannel, closesAccount, removesSite:
			op.Final = true
		}
		if class == growth.Never {
			op.As = ""
		}
		op.Text = strings.HasSuffix(id, "Csv")
		if len(takes) == len(columns) {
			op.Repeats = repeats
		}
		out = append(out, row{op, takes})
	}
	const (
		of      = management + "/accounts/{accountsId}"
		client  = of + "/adclients/{adclientsId}"
		unit    = client + "/adunits/{adunitsId}"
		channel = client + "/customchannels/{customchannelsId}"
		saved   = of + "/reports/{reportsId}/saved"
		under   = platform + "/platforms/{platformsId}/accounts"
		sub     = under + "/{accountsId}"
		site    = sub + "/sites/{sitesId}"
		plat    = alpha + "/accounts/{accountsId}/platforms/{platformsId}"
		group   = plat + "/groups/{groupsId}"
		child   = plat + "/childAccounts/{childAccountsId}/sites"
	)
	add("adsense.accounts.list", "GET "+management+"/accounts", growth.Read, "", paged...)
	add("adsense.accounts.get", "GET "+of, growth.Read, "")
	add("adsense.accounts.listChildAccounts", "GET "+of+":listChildAccounts", growth.Read, "", paged...)
	add("adsense.accounts.getAdBlockingRecoveryTag", "GET "+of+"/adBlockingRecoveryTag", growth.Read, "")
	add("adsense.accounts.adclients.list", "GET "+of+"/adclients", growth.Read, "", paged...)
	add("adsense.accounts.adclients.get", "GET "+client, growth.Read, "")
	add("adsense.accounts.adclients.getAdcode", "GET "+client+"/adcode", growth.Read, "")
	add("adsense.accounts.adclients.adunits.list", "GET "+client+"/adunits", growth.Read, "", paged...)
	add("adsense.accounts.adclients.adunits.get", "GET "+unit, growth.Read, "")
	add("adsense.accounts.adclients.adunits.getAdcode", "GET "+unit+"/adcode", growth.Read, "")
	add("adsense.accounts.adclients.adunits.listLinkedCustomChannels", "GET "+unit+":listLinkedCustomChannels", growth.Read, "", paged...)
	add(createsUnit, "POST "+client+"/adunits", growth.Operate, someWrite)
	add(changesUnit, "PATCH "+unit, growth.Operate, someWrite, mask...)
	add("adsense.accounts.adclients.customchannels.list", "GET "+client+"/customchannels", growth.Read, "", paged...)
	add("adsense.accounts.adclients.customchannels.get", "GET "+channel, growth.Read, "")
	add("adsense.accounts.adclients.customchannels.listLinkedAdUnits", "GET "+channel+":listLinkedAdUnits", growth.Read, "", paged...)
	add(createsChannel, "POST "+client+"/customchannels", growth.Operate, someWrite)
	add(changesChannel, "PATCH "+channel, growth.Operate, someWrite, mask...)
	add(deletesChannel, "DELETE "+channel, growth.Admin, someWrite)
	add("adsense.accounts.adclients.urlchannels.list", "GET "+client+"/urlchannels", growth.Read, "", paged...)
	add("adsense.accounts.adclients.urlchannels.get", "GET "+client+"/urlchannels/{urlchannelsId}", growth.Read, "")
	add("adsense.accounts.alerts.list", "GET "+of+"/alerts", growth.Read, "", "languageCode")
	add("adsense.accounts.payments.list", "GET "+of+"/payments", growth.Read, "")
	add("adsense.accounts.policyIssues.list", "GET "+of+"/policyIssues", growth.Read, "", paged...)
	add("adsense.accounts.policyIssues.get", "GET "+of+"/policyIssues/{policyIssuesId}", growth.Read, "")
	add("adsense.accounts.sites.list", "GET "+of+"/sites", growth.Read, "", paged...)
	add("adsense.accounts.sites.get", "GET "+of+"/sites/{sitesId}", growth.Read, "")
	add(reports, "GET "+of+"/reports:generate", growth.Read, "", columns...)
	add("adsense.accounts.reports.generateCsv", "GET "+of+"/reports:generateCsv", growth.Read, "", columns...)
	add("adsense.accounts.reports.getSaved", "GET "+saved, growth.Read, "")
	add("adsense.accounts.reports.saved.list", "GET "+of+"/reports/saved", growth.Read, "", paged...)
	add(reportsSaved, "GET "+saved+":generate", growth.Read, "", days...)
	add("adsense.accounts.reports.saved.generateCsv", "GET "+saved+":generateCsv", growth.Read, "", days...)

	add("adsenseplatform.platforms.accounts.list", "GET "+under, growth.Read, platforms, paged...)
	add("adsenseplatform.platforms.accounts.lookup", "GET "+under+":lookup", growth.Read, platforms, "creationRequestId")
	add("adsenseplatform.platforms.accounts.get", "GET "+sub, growth.Read, platforms)
	add(opensAccount, "POST "+under, growth.Admin, platforms)
	add(closesAccount, "POST "+sub+":close", growth.Admin, platforms)
	add("adsenseplatform.platforms.accounts.events.create", "POST "+sub+"/events", growth.Never, "Your platform's own server records its sign-ups")
	add("adsenseplatform.platforms.accounts.sites.list", "GET "+sub+"/sites", growth.Read, platforms, paged...)
	add("adsenseplatform.platforms.accounts.sites.get", "GET "+site, growth.Read, platforms)
	add(addsSite, "POST "+sub+"/sites", growth.Admin, platforms)
	add(removesSite, "DELETE "+site, growth.Admin, platforms)
	add(reviewsSite, "POST "+site+":requestReview", growth.Public, platforms)

	add("adsenseplatform.accounts.platforms.list", "GET "+alpha+"/accounts/{accountsId}/platforms", growth.Read, platforms, paged...)
	add("adsenseplatform.accounts.platforms.get", "GET "+plat, growth.Read, platforms)
	add("adsenseplatform.accounts.platforms.groups.list", "GET "+plat+"/groups", growth.Read, platforms, paged...)
	add(readsGroup, "GET "+group, growth.Read, platforms)
	add(changesGroup, "PATCH "+group, growth.Operate, platforms, mask...)
	add("adsenseplatform.accounts.platforms.childAccounts.sites.list", "GET "+child, growth.Read, platforms, paged...)
	add("adsenseplatform.accounts.platforms.childAccounts.sites.get", "GET "+child+"/{sitesId}", growth.Read, platforms)
	add(movesSite, "PATCH "+child+"/{sitesId}", growth.Admin, platforms, mask...)
	return out
}

func operations() []growth.Operation {
	var out []growth.Operation
	for _, r := range rows() {
		out = append(out, r.Operation)
	}
	return out
}

// takes are the parameters that a method has in its query.
func takes(op growth.Operation) []string {
	for _, r := range rows() {
		if r.ID == op.ID {
			return r.takes
		}
	}
	return nil
}

// fields are those of an ad unit. An archived one goes on serving, and is only hidden in AdSense.
var fields = map[string][]growth.Field{
	changesUnit: {
		{Path: "displayName", Class: growth.Operate},
		{Path: "state", Class: growth.Operate},
		{Path: "contentAdsSettings", Class: growth.Public},
		{Path: "contentAdsSettings.size", Class: growth.Public},
		{Path: "contentAdsSettings.type", Class: growth.Public},
	},
}

// masks are the fields that Google documents for each change, in lowerCamel. Any other might be
// read there as something that nobody judged here.
var masks = map[string][]string{
	changesUnit:    {"displayName", "state", "contentAdsSettings", "contentAdsSettings.size", "contentAdsSettings.type"},
	changesChannel: {"displayName", "active"},
	changesGroup:   {"description"},
	movesSite:      {"platformGroup"},
}

// getters read what a change is made to, as it is now.
var getters = map[string]string{
	changesUnit:    "adsense.accounts.adclients.adunits.get",
	changesChannel: "adsense.accounts.adclients.customchannels.get",
	deletesChannel: "adsense.accounts.adclients.customchannels.get",
	closesAccount:  "adsenseplatform.platforms.accounts.get",
	addsSite:       "adsenseplatform.platforms.accounts.get",
	removesSite:    "adsenseplatform.platforms.accounts.sites.get",
	reviewsSite:    "adsenseplatform.platforms.accounts.sites.get",
	changesGroup:   readsGroup,
	movesSite:      "adsenseplatform.accounts.platforms.childAccounts.sites.get",
}
