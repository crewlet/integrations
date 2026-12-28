package ads

import (
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// Acme has two ad accounts below its manager account, and somebody else has a third.
const (
	shop    = "1234567890"
	blog    = "2345678901"
	manager = "1112223334"
	theirs  = "9999999999"

	at = "googleads.googleapis.com/v26/customers"

	running = "customers/" + shop + "/campaigns/1" // on the budget large
	stopped = "customers/" + shop + "/campaigns/2" // on the budget small
	large   = "customers/" + shop + "/campaignBudgets/10"
	small   = "customers/" + shop + "/campaignBudgets/20"
	idle    = "customers/" + shop + "/campaignBudgets/30" // no campaign has it
	group   = "customers/" + shop + "/adGroups/4"
)

type obj = growthtest.Obj

// google is a Google with Google Ads. Whoever is a user of a manager account reaches what is below
// it, through the manager alone.
type google struct {
	*growthtest.Google

	below  map[string][]string // the ad accounts below a manager account
	things map[string]obj      // by resource name, as Google's JSON has them
	hides  bool                // whether it leaves out who has which role
	unread map[string]int      // the status with which it answers a query of a kind

	asked   []string // each query, behind the ad account that it is of
	through []string // the manager account of each request
}

func (g *google) answer(email, to string, r *http.Request, body obj) (int, any) {
	if to == "GET "+at+":listAccessibleCustomers" {
		names := []any{}
		for _, id := range slices.Sorted(maps.Keys(g.Rights[email])) {
			names = append(names, "customers/"+id)
		}
		if len(names) == 0 {
			return fault(401, "authenticationError", "NOT_ADS_USER", "The Google account is a user of no ad account.")
		}
		return 200, obj{"resourceNames": names}
	}
	through := r.Header.Get("Login-Customer-Id")
	g.through = append(g.through, through)
	in, is := strings.CutPrefix(r.URL.Path, "/v26/customers/")
	if !is {
		return 200, nil
	}
	in, _, _ = strings.Cut(in, "/")
	in, _, _ = strings.Cut(in, ":")
	if g.Rights[email][through] == "" || in != through && !slices.Contains(g.below[through], in) {
		return fault(403, "authorizationError", "USER_PERMISSION_DENIED", "User doesn't have permission to access customer.")
	}
	if query, is := body["query"].(string); is && strings.HasSuffix(r.URL.Path, "/googleAds:search") {
		return g.search(email, in, query)
	}
	return 200, nil
}

// fault is an error as Google Ads writes one: what is wrong stands in its details.
func fault(status int, of, code, words string) (int, any) {
	return status, obj{"error": obj{"code": status, "message": "Request contains an error.", "details": []any{obj{
		"@type": "type.googleapis.com/google.ads.googleads.v26.errors.GoogleAdsFailure", "errors": []any{obj{"errorCode": obj{of: code}, "message": words}}}}}}
}

var gaql = regexp.MustCompile(`^SELECT (.+) FROM ([a-z_]+)(?: WHERE (.+))?$`)

// search answers a query as Google does: with the fields that it names and no other.
func (g *google) search(email, in, query string) (int, any) {
	g.asked = append(g.asked, in+" "+query)
	m := gaql.FindStringSubmatch(query)
	if m == nil {
		g.T.Errorf("Google is asked %q", query)
		return growthtest.Fault(400, "Error in query.")
	}
	kind, where := m[2], m[3]
	if status := g.unread[kind]; status != 0 {
		return growthtest.Fault(status, "Nobody can read "+kind+".")
	}
	var found []obj
	named := strings.Contains(where, "IN (")
	switch {
	case kind == "customer_user_access" && !named:
		if g.hides {
			return fault(403, "authorizationError", "ACTION_NOT_PERMITTED", "The caller does not have permission.")
		}
		if role := g.Rights[email][in]; role != "" && strings.Contains(where, "'"+email+"'") {
			found = append(found, obj{"customerUserAccess": obj{"accessRole": role}})
		}
	case kind == "customer_client":
		for _, id := range append([]string{in}, g.below[in]...) {
			of := maps.Clone(g.things["customers/"+id])
			of["id"], of["manager"] = id, len(g.below[id]) > 0
			found = append(found, obj{"customerClient": of})
		}
	case kind == "customer":
		found = append(found, obj{"customer": g.things["customers/"+in]})
	default:
		for _, name := range slices.Sorted(maps.Keys(g.things)) {
			owner, of, is := kindOf(name)
			if !is || owner != in || of != kind || named && !strings.Contains(where, "'"+name+"'") {
				continue
			}
			thing := g.things[name]
			if strings.Contains(where, "campaign_criterion.type = 'AD_SCHEDULE'") && thing["type"] != "AD_SCHEDULE" {
				continue
			}
			row := obj{growth.LowerCamel(kind): thing}
			if budget, has := thing["campaignBudget"].(string); has && kind == "campaign" {
				row["campaignBudget"], row["metrics"] = g.things[budget], obj{"costMicros": thing["spent"]}
			}
			found = append(found, row)
		}
	}
	rows := []any{}
	for _, row := range found {
		out := obj{}
		for _, field := range strings.Split(m[1], ", ") {
			if v := growth.Lookup(row, field); v != nil {
				put(out, strings.Split(growth.LowerCamel(field), "."), v)
			}
		}
		rows = append(rows, out)
	}
	return 200, obj{"results": rows}
}

func put(in obj, path []string, v any) {
	for _, name := range path[:len(path)-1] {
		if in[name] == nil {
			in[name] = obj{}
		}
		in = in[name].(obj)
	}
	in[path[len(path)-1]] = v
}

// sent are the changes that Google was sent, each by its address.
func (g *google) sent() []string {
	return slices.DeleteFunc(slices.Clone(g.Writes), func(to string) bool { return strings.HasSuffix(to, "/googleAds:search") })
}

func (g *google) forget() {
	g.Forget()
	g.asked, g.through = nil, nil
}

// has puts a thing there, under its name.
func (g *google) has(name string, of obj) {
	of["resourceName"] = name
	g.things[name] = of
}

func company(t *testing.T) (*moduletest.Engine, *google) {
	t.Helper()
	e, of := growthtest.New(t, "..", "google_ads", Program())
	g := &google{Google: of, below: map[string][]string{manager: {shop, blog}}, things: map[string]obj{}, unread: map[string]int{}}
	of.Product = g.answer
	for id, name := range map[string]string{shop: "Shop", blog: "Blog", manager: "Acme", theirs: "Theirs"} {
		g.has("customers/"+id, obj{"descriptiveName": name, "currencyCode": "EUR", "timeZone": "Europe/Berlin", "status": "ENABLED"})
	}
	g.has(running, obj{"name": "Spring", "status": "ENABLED", "campaignBudget": large, "biddingStrategyType": "MANUAL_CPC"})
	g.has(stopped, obj{"name": "Summer", "status": "PAUSED", "campaignBudget": small, "biddingStrategyType": "MANUAL_CPC"})
	g.has(large, obj{"name": "Spring", "amountMicros": "100000000", "referenceCount": "1"})
	g.has(small, obj{"name": "Summer", "amountMicros": "30000000", "referenceCount": "1"})
	g.has(idle, obj{"name": "Idle", "amountMicros": "40000000", "referenceCount": "0"})
	g.has(group, obj{"name": "Shoes", "status": "ENABLED", "cpcBidMicros": "500000"})
	e.Spend[shop] = moduletest.Limits{Currency: "EUR", PerChange: 50_000_000, Daily: 200_000_000}
	return e, g
}

// roles are what a person gives an agent of each level.
var roles = map[string]string{"read": "READ_ONLY", "operate": "STANDARD", "administer": "STANDARD"}

// working is Acme with Ada in it, whose account a person has made a user of the manager account.
func working(t *testing.T, level string, scope ...string) (*moduletest.Engine, *google) {
	t.Helper()
	e, g := company(t)
	if len(scope) == 0 {
		scope = []string{shop}
	}
	e.Agents["ada"] = &moduletest.Agent{Given: growthtest.Tokens("ada", signed), Access: module.Access{Level: level, Scope: scope}}
	did, err := e.Change("ada", "create")
	if err != nil || len(did) != 3 || did[2].Waits == nil {
		t.Fatalf("Ada is set up with %+v, %v", did, err)
	}
	g.Gives(did[0].Name, manager, roles[level])
	g.forget()
	return e, g
}

// mutate are the arguments of a call of a service's mutate in the shop's ad account.
func mutate(service, body string) map[string]any {
	return map[string]any{"operation": prefix + "customers." + service + ".mutate", "path": []any{"customersId=" + shop}, "body": body}
}

// updating is the body of a mutate that changes one thing, making one that makes it, and removing
// one that removes it. fields are JSON without the braces around it.
func updating(name, mask, fields string) string {
	if fields != "" {
		fields = ", " + fields
	}
	return `{"operations": [{"update": {"resourceName": "` + name + `"` + fields + `}, "updateMask": "` + mask + `"}]}`
}

func making(fields string) string { return `{"operations": [{"create": {` + fields + `}}]}` }

func removing(name string) string { return `{"operations": [{"remove": "` + name + `"}]}` }
