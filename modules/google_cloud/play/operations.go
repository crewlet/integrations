package play

import (
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const (
	publisher = "https://androidpublisher.googleapis.com"
	reporting = "https://playdeveloperreporting.googleapis.com"
	storage   = "https://storage.googleapis.com"

	// inPublisher and inReporting are before the IDs of their methods.
	inPublisher = "androidpublisher."
	inReporting = "playdeveloperreporting."
)

// The permissions of Play Console, as it calls them. Each but the last also lets somebody see the
// app.
const (
	viewing      = "View app information"
	financial    = "View financial data"
	orders       = "Manage orders and subscriptions"
	presence     = "Manage store presence"
	onProduction = "Release to production"
	onTests      = "Release to testing tracks"
	onEither     = onTests + ", or " + onProduction + " there"
	testers      = "Manage testing tracks"
	replying     = "Reply to reviews"
	declaring    = "Manage policy declarations"
	private      = "Create and publish private apps"
	admin        = "Admin"
	appStore     = "none, but an app store of its own that Google has let in to Google Play"
	reports      = "" // the company's reader reads them
)

// What signs a call: the definition has an auth for each. The last three are the company's reader,
// which sees all of its apps and changes none.
const (
	asAgent   = "play"
	asQuality = "vitals"
	asLister  = "reader"
	asLooker  = "looker"
	asBucket  = "bucket"
)

// catalog is every method of the Google Play Android Developer API and of the Play Developer
// Reporting API, and those of Cloud Storage for the bucket with the monthly reports.
var catalog = growth.Catalog{
	At: "Google Play", Operations: operations, Levels: []string{"read", "operate", "administer"},
	Needs: map[growth.Class]string{growth.Read: "read", growth.Operate: "operate", growth.Public: "operate", growth.Admin: "administer"},
	Valid: valid,
}

func operations() []growth.Operation {
	var out []growth.Operation
	add := func(name, host, under, as string, rows []row) {
		for _, r := range rows {
			method, path, _ := strings.Cut(r.call, " ")
			op := growth.Operation{
				ID: name + r.id, Method: method, Class: r.class, Most: r.most, Role: r.role, As: as,
				Reads: r.class == growth.Read && method != "GET", Why: why[r.id], Final: slices.Contains(final, r.id),
				Repeats: several,
			}
			if path, op.Upload = strings.CutPrefix(path, "^"); op.Upload {
				op.URL = host + "/upload" + under + path
			} else {
				op.URL = host + under + path
			}
			switch {
			case strings.HasPrefix(r.id, "users.") || strings.HasPrefix(r.id, "grants."):
				op.Level = "administer"
			case r.id == "objects.list":
				op.Why = "the tool report lists the reports that you may read."
			case as == asBucket && r.class == growth.Never:
				op.Why = "the bucket is Google's, and Play Console lets nobody write to it."
			}
			out = append(out, op)
		}
	}
	add(inPublisher, publisher, "/androidpublisher/v3/", asAgent, publisherMethods())
	add(inReporting, reporting, "/v1beta1/", asQuality, reportingMethods())
	add("storage.", storage, "/storage/v1/", asBucket, bucketMethods())
	return out
}

// several are the parameters of a batch that is read, such as orders.batchget.
var several = []string{"orderIds", "productIds", "sku"}

// does is what a change does, by its ID, with {name} for what stands in its address.
var does = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	for _, r := range publisherMethods() {
		out[inPublisher+r.id] = r.does
	}
	return out
})

// final are the methods that nobody can undo. Google keeps the ID of a product that is deleted,
// so nobody can make it again.
var final = []string{
	"apprecovery.cancel", "appsigning.enrollApp", "appsigning.rotateAppSigningKey",
	"externaltransactions.createexternaltransaction", "externaltransactions.refundexternaltransaction",
	"inappproducts.batchDelete", "inappproducts.delete",
	"monetization.onetimeproducts.batchDelete", "monetization.onetimeproducts.delete",
	"monetization.onetimeproducts.purchaseOptions.batchDelete", "monetization.onetimeproducts.purchaseOptions.offers.batchDelete",
	"monetization.onetimeproducts.purchaseOptions.offers.cancel",
	"monetization.subscriptions.basePlans.batchMigratePrices", "monetization.subscriptions.basePlans.migratePrices",
	"monetization.subscriptions.basePlans.delete", "monetization.subscriptions.basePlans.offers.delete", "monetization.subscriptions.delete",
	"orders.refund", "orders.reviewrefund",
	"purchases.products.acknowledge", "purchases.products.consume", "purchases.subscriptions.acknowledge",
	"purchases.subscriptions.cancel", "purchases.subscriptions.defer",
	"purchases.subscriptionsv2.cancel", "purchases.subscriptionsv2.defer", "purchases.subscriptionsv2.revoke",
}

const (
	ownEdits = "Crewlet opens, commits and throws away each edit by itself. Give what is to change to change, and a dry run to try_changes."
	noFile   = "a tool can't hand over a file. The list beside it says what there is."
)

// why says of a method what an administrator would not see from the call, or why it is not offered.
var why = map[string]string{
	"edits.commit": ownEdits, "edits.delete": ownEdits, "edits.get": ownEdits, "edits.insert": ownEdits, "edits.validate": ownEdits,
	"generatedapks.download": noFile, "systemapks.variants.download": noFile,
	"monetization.subscriptions.archive": "Google no longer archives subscriptions.",

	"apprecovery.deploy":                                      "Google Play updates the app on users' devices, or asks them to.",
	"appsigning.rotateAppSigningKey":                          "Google signs new installs and updates with another key from then on.",
	"monetization.subscriptions.basePlans.migratePrices":      "Google tells the subscribers. Who does not agree to a higher price loses the subscription, where they have to agree.",
	"monetization.subscriptions.basePlans.batchMigratePrices": "Google tells the subscribers. Who does not agree to a higher price loses the subscription, where they have to agree.",
	"orders.refund":                                           "The buyer gets their money back. They keep what they bought unless the call revokes it.",
	"purchases.products.consume":                              "The buyer can then buy it again.",
	"purchases.subscriptionsv2.revoke":                        "The subscription ends at once, and the buyer gets back what the call says.",
	"reviews.reply":                                           "Google tells whoever wrote the review of a first reply.",
	"users.create":                                            "Google sends this person an invitation.",
}

var (
	packageShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`) })
	emailShape   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9.-]{1,190}$`) })
	objectShape  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*$`) })
	tokenShape   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9_.:~-]+$`) })
)

// isPackage reports whether name is one that an app can have.
func isPackage(name string) bool { return len(name) <= 150 && packageShape().MatchString(name) }

// appIn are the names under which an address has the app that a call is about.
var appIn = []string{"packageName", "applicationsId", "appsId", "name"}

// valid says whether value may stand for {name} in an address.
func valid(name, value string) bool {
	switch {
	case slices.Contains(appIn, name) || name == "appStorePackageName" || name == "playAppPackageName" || name == "grantsId":
		return isPackage(value)
	case name == "usersId":
		return emailShape().MatchString(value)
	case name == "token" || name == "purchaseToken":
		return tokenShape().MatchString(value)
	case name == "object":
		return len(value) <= 1024 && objectShape().MatchString(value) && !slices.Contains(strings.Split(value, "/"), "..")
	}
	return growth.IsID(value)
}

// staged reports whether a method works in an edit, which every one does but those of the edit
// itself.
func staged(op growth.Operation) bool { return strings.Contains(op.URL, "/edits/{editId}/") }
