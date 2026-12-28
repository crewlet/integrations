package searchconsole

import "github.com/crewlet/integrations/modules/google_cloud/growth"

const (
	sites     = "https://searchconsole.googleapis.com/webmasters/v3/sites"
	inspects  = "https://searchconsole.googleapis.com/v1"
	verifies  = "https://www.googleapis.com/siteVerification/v1"
	resources = verifies + "/webResource"
	indexes   = "https://indexing.googleapis.com/v3/urlNotifications"

	restricted = "Restricted user"
	full       = "Full user"
	owner      = "Owner"
)

// What signs a call, by the scope that it has at Google: the definition has an auth for each.
const (
	asReader  = "read"   // webmasters.readonly
	asManager = "manage" // webmasters
	asProver  = "prove"  // siteverification.verify_only
	asOwner   = "own"    // siteverification
	asIndexer = "index"  // indexing
)

// catalog is every method of the Search Console, Site Verification and Indexing APIs.
var catalog = growth.Catalog{
	At: "Search Console", Operations: operations, Levels: []string{"read", "operate", "administer"},
	Needs: map[growth.Class]string{growth.Read: "read", growth.Operate: "operate", growth.Admin: "administer"},
	Valid: valid,
}

func operations() []growth.Operation {
	const owners = "Whoever owns a property has full control of it."
	return []growth.Operation{
		{ID: "webmasters.searchanalytics.query", Method: "POST", URL: sites + "/{siteUrl}/searchAnalytics/query", Reads: true, Role: restricted, As: asReader},
		{ID: "webmasters.sitemaps.list", Method: "GET", URL: sites + "/{siteUrl}/sitemaps", Role: restricted, As: asReader},
		{ID: "webmasters.sitemaps.get", Method: "GET", URL: sites + "/{siteUrl}/sitemaps/{feedpath}", Role: restricted, As: asReader},
		{ID: "webmasters.sitemaps.submit", Method: "PUT", URL: sites + "/{siteUrl}/sitemaps/{feedpath}", Class: growth.Operate, Role: full, As: asManager},
		{ID: "webmasters.sitemaps.delete", Method: "DELETE", URL: sites + "/{siteUrl}/sitemaps/{feedpath}", Class: growth.Operate, Role: full, As: asManager,
			Why: "It goes off the report alone: Google still reads it, and submitting it again brings it back."},
		{ID: "webmasters.sites.list", Method: "GET", URL: sites, As: asReader},
		{ID: "webmasters.sites.get", Method: "GET", URL: sites + "/{siteUrl}", As: asReader},
		{ID: "webmasters.sites.add", Method: "PUT", URL: sites + "/{siteUrl}", Class: growth.Admin, As: asManager},
		{ID: "webmasters.sites.delete", Method: "DELETE", URL: sites + "/{siteUrl}", Class: growth.Admin, As: asManager, Final: true,
			Why: "The agent's access goes with it, and only an owner gives it back."},
		{ID: "searchconsole.urlInspection.index.inspect", Method: "POST", URL: inspects + "/urlInspection/index:inspect", Reads: true, Role: restricted, As: asReader},
		{ID: "searchconsole.urlTestingTools.mobileFriendlyTest.run", Method: "POST", URL: inspects + "/urlTestingTools/mobileFriendlyTest:run", Class: growth.Never,
			Why: "Google took this test away on December 1, 2023."},
		{ID: "siteVerification.webResource.getToken", Method: "POST", URL: verifies + "/token", Reads: true, As: asProver},
		{ID: "siteVerification.webResource.insert", Method: "POST", URL: resources, Class: growth.Admin, As: asProver,
			Why: "It makes the agent's account an owner, at every product of Google that goes by this."},
		{ID: "siteVerification.webResource.list", Method: "GET", URL: resources, Role: owner, As: asOwner},
		{ID: "siteVerification.webResource.get", Method: "GET", URL: resources + "/{id}", Role: owner, As: asOwner},
		{ID: "siteVerification.webResource.update", Method: "PUT", URL: resources + "/{id}", Class: growth.Admin, Role: owner, As: asOwner, Why: owners},
		{ID: "siteVerification.webResource.patch", Method: "PATCH", URL: resources + "/{id}", Class: growth.Admin, Role: owner, As: asOwner, Why: owners},
		{ID: "siteVerification.webResource.delete", Method: "DELETE", URL: resources + "/{id}", Class: growth.Admin, Role: "Owner that verified it itself", As: asOwner, Final: true,
			Why: "The agent's account is no owner any more, until it verifies the property again."},
		{ID: "indexing.urlNotifications.publish", Method: "POST", URL: indexes + ":publish", Class: growth.Operate, Role: owner, As: asIndexer,
			Why: "Google takes it for pages with a job posting or a live stream alone."},
		{ID: "indexing.urlNotifications.getMetadata", Method: "GET", URL: indexes + "/metadata", Role: owner, As: asIndexer},
	}
}
