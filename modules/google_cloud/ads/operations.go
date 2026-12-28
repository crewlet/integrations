package ads

import (
	"slices"
	"strings"
	"sync"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const (
	api    = "https://googleads.googleapis.com/"
	prefix = "googleads."

	// searches is how anything is read.
	searches = prefix + "customers.googleAds.search"

	// listed names every account that Google lets one in to, whoever's it is.
	listed = prefix + "customers.listAccessibleCustomers"

	// signed is the auth that signs as the agent, and reader the one that signs as the company's
	// reader.
	signed = "ads"
	reader = "reader"
)

// The access levels in an ad account, as Google Ads calls them. Each has all that the ones before
// it have.
const (
	reads    = "Read-only"
	standard = "Standard"
	admins   = "Admin"
)

// catalog is every method of the Google Ads API.
var catalog = growth.Catalog{
	At: "Google Ads", Operations: operations, Levels: []string{"read", "operate", "administer"},
	Needs: map[growth.Class]string{read: "read", operate: "operate", public: "operate", spend: "operate", admin: "administer"},
}

func operations() []growth.Operation {
	var out []growth.Operation
	for _, r := range methods() {
		method, path, _ := strings.Cut(r.call, " ")
		op := growth.Operation{
			ID: prefix + r.id, Method: method, URL: api + path, Class: r.least, Most: r.most, Role: r.role, As: signed,
			Reads: r.least == read && method != "GET", Final: slices.Contains(final, r.id), Why: why[r.id],
		}
		if op.ID == uploads {
			op.Class = growth.Never
		}
		out = append(out, op)
	}
	return out
}

// uploads takes the bytes of a video, which no agent's call has.
const uploads = prefix + "media.upload"

// final are the methods that nobody can undo. A mutation that removes something is final as well,
// whatever its method.
var final = []string{
	"customers.batchJobs.run", "customers.campaignDrafts.promote", "customers.createCustomerClient",
	"customers.experiments.endExperiment", "customers.experiments.promoteExperiment", "customers.incentives.applyIncentive",
	"customers.localServices.appendLeadConversation", "customers.localServicesLeads.provideLeadFeedback",
	"customers.multiPartyAuthReview.resolve", "customers.operations.delete", "customers.reservations.bookCampaigns",
	"customers.youTubeVideoUploads.remove",
}

// why says what an administrator would not see from the call itself.
var why = map[string]string{
	"customers.batchJobs.run":                  "It makes every change that was added to the job. Google shows none of them, only how many there are.",
	"customers.campaignDrafts.promote":         "The campaign takes over all that the draft changes, and what of it costs more is not measured.",
	"customers.createCustomerClient":           "Google Ads can't delete an ad account, only cancel it.",
	"customers.experiments.scheduleExperiment": "The experiment's campaigns then share the budget and the visitors of the one that they are tried against.",
	"customers.experiments.promoteExperiment":  "The campaign takes over all that the experiment changes, and what of it costs more is not measured.",
	"customers.multiPartyAuthReview.resolve":   "It answers for your company whether somebody else's change is made.",
	"customers.reservations.bookCampaigns":     "It commits your company to what the quote says.",
	"customers.uploadUserData":                 "It gives Google data about your customers, which takes their consent.",
	"customers.offlineUserDataJobs.run":        "It gives Google data about your customers, which takes their consent.",
	"media.upload":                             "It takes the bytes of a video, which Crewlet does not send. A person uploads one in Google Ads.",
}

// ruleOf is the rule that judges the calls of a method, and empty where the method has one class.
func ruleOf(id string) string { return rulesByID()[id] }

var rulesByID = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	for _, r := range methods() {
		out[prefix+r.id] = r.rule
	}
	return out
})

// joins are the fields that are there to name another ad account than the one the call acts in,
// which need not be the agent's: the new client of a manager, the manager that a client moves to
// and the account that a link joins. An administrator is asked about each.
var joins = map[string]string{
	prefix + "customers.customerClientLinks.mutate":           "operation.create.client_customer",
	prefix + "customers.customerManagerLinks.moveManagerLink": "new_manager",
	prefix + "customers.productLinks.create":                  "product_link.google_ads.customer",
}
