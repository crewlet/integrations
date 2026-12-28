package play

import (
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// WHAT CUSTOMERS OR TESTERS SEE ASKS, and what nobody sees yet is done at once, by what is there
// now. So a release that a change leaves out counts too, and what can't be read counts as seen.
func TestAChangeIsJudgedByWhatIsThere(t *testing.T) {
	at := func(name string) []string { return []string{"packageName=" + shop, "track=" + name} }
	releases := func(all string) string { return `{"releases": [` + all + `]}` }
	const (
		live    = `{"versionCodes": ["41"], "status": "completed"}`
		rolling = `{"versionCodes": ["42"], "status": "inProgress", "userFraction": 0.1}`
		halted  = `{"versionCodes": [42], "status": "halted", "user_fraction": 0.1}`
		draft   = `{"versionCodes": ["43"], "status": "draft"}`
	)
	product := func(status, state string) map[string]obj {
		return map[string]obj{
			"inappproducts/gold":                      {"sku": "gold", "status": status, "managedProductTaxesAndComplianceSettings": obj{"eeaWithdrawalRightType": "x"}},
			"subscriptions/gold":                      {"productId": "gold", "taxAndComplianceSettings": obj{"isTokenizedDigitalAsset": true}, "basePlans": []any{obj{"basePlanId": "month", "state": state}}},
			"oneTimeProducts/gold":                    {"productId": "gold", "purchaseOptions": []any{obj{"purchaseOptionId": "buy", "state": state}}},
			"subscriptions/gold/basePlans/m/offers/o": {"offerId": "o", "state": state},
		}
	}
	tracks := map[string]obj{
		"tracks/production": track("production", built("completed", "41"), obj{"versionCodes": []any{"42"}, "status": "inProgress", "userFraction": 0.1}, built("draft", "43")),
		"tracks/beta":       track("beta", built("draft", "44")),
	}
	sold, unsold := product("active", "ACTIVE"), product("inactive", "DRAFT")
	gold := func(name string) []string { return []string{"packageName=" + shop, name + "=gold"} }
	for name, c := range map[string]struct {
		has   map[string]obj
		id    string
		path  []string
		body  string
		query string
		want  module.Class
	}{
		"a draft beside what is live":        {tracks, "edits.tracks.patch", at("production"), releases(live + "," + rolling + `,{"versionCodes": ["45"], "status": "draft"}`), "", module.ClassOperate},
		"a draft in the place of a draft":    {tracks, "edits.tracks.patch", at("beta"), releases(`{"versionCodes": ["45"], "status": "draft"}`), "", module.ClassOperate},
		"a halt":                             {tracks, "edits.tracks.patch", at("production"), releases(live + "," + halted), "", module.ClassOperate},
		"a halt that changes its share":      {tracks, "edits.tracks.patch", at("production"), releases(live + `,{"versionCodes": ["42"], "status": "halted", "userFraction": 0.2}`), "", module.ClassPublic},
		"a halt of what everyone has":        {tracks, "edits.tracks.patch", at("production"), releases(rolling + `,{"versionCodes": ["41"], "status": "halted"}`), "", module.ClassPublic},
		"a release that is left out":         {tracks, "edits.tracks.patch", at("production"), releases(live + "," + draft), "", module.ClassPublic},
		"a release that goes out":            {tracks, "edits.tracks.patch", at("beta"), releases(`{"versionCodes": ["44"], "status": "completed"}`), "", module.ClassPublic},
		"a wider rollout":                    {tracks, "edits.tracks.patch", at("production"), releases(live + `,{"versionCodes": ["42"], "status": "inProgress", "userFraction": 0.5}`), "", module.ClassPublic},
		"a live release made a draft":        {tracks, "edits.tracks.patch", at("production"), releases(rolling + `,{"versionCodes": ["41"], "status": "draft"}`), "", module.ClassPublic},
		"no release at all":                  {tracks, "edits.tracks.patch", at("beta"), releases(""), "", module.ClassPublic},
		"who tests":                          {tracks, "edits.testers.update", at("beta"), `{"googleGroups": ["testers@example.com"]}`, "", module.ClassOperate},
		"a product that nobody can buy":      {unsold, "inappproducts.patch", gold("sku"), `{"defaultPrice": {"priceMicros": "1"}}`, "", module.ClassOperate},
		"one that can be bought from now on": {unsold, "inappproducts.patch", gold("sku"), `{"status": "active"}`, "", module.ClassPublic},
		"a product on sale":                  {sold, "inappproducts.patch", gold("sku"), `{"status": "inactive"}`, "", module.ClassPublic},
		"its taxes":                          {unsold, "inappproducts.patch", gold("sku"), `{"managed_product_taxes_and_compliance_settings": {}}`, "", module.ClassAdmin},
		"all of it, and so its taxes":        {unsold, "inappproducts.update", gold("sku"), `{"sku": "gold"}`, "", module.ClassAdmin},
		"a subscription that nobody can buy": {unsold, "monetization.subscriptions.patch", gold("productId"), `{"listings": []}`, "updateMask=listings", module.ClassOperate},
		"a subscription on sale":             {sold, "monetization.subscriptions.patch", gold("productId"), `{"listings": []}`, "updateMask=listings", module.ClassPublic},
		"a subscription's taxes":             {unsold, "monetization.subscriptions.patch", gold("productId"), `{"taxAndComplianceSettings": {"isTokenizedDigitalAsset": false}}`, "updateMask=listings,tax_and_compliance_settings", module.ClassAdmin},
		"its taxes taken away":               {unsold, "monetization.subscriptions.patch", gold("productId"), `{"listings": []}`, "updateMask=tax_and_compliance_settings", module.ClassAdmin},
		"a one-time product on sale":         {sold, "monetization.onetimeproducts.patch", gold("productId"), `{"listings": []}`, "updateMask=listings", module.ClassPublic},
		"a one-time product that is new":     {nil, "monetization.onetimeproducts.patch", gold("productId"), `{"listings": []}`, "updateMask=listings", module.ClassPublic},
		"an offer on sale":                   {sold, "monetization.subscriptions.basePlans.offers.patch", append(gold("productId"), "basePlanId=m", "offerId=o"), `{"phases": []}`, "updateMask=phases", module.ClassPublic},
		"an offer that is a draft":           {unsold, "monetization.subscriptions.basePlans.offers.patch", append(gold("productId"), "basePlanId=m", "offerId=o"), `{"phases": []}`, "updateMask=phases", module.ClassOperate},
		"a refund":                           {map[string]obj{"orders/GPA.1": {"orderId": "GPA.1"}}, "orders.refund", []string{"packageName=" + shop, "orderId=GPA.1"}, "", "", module.ClassAdmin},
	} {
		t.Run(name, func(t *testing.T) {
			e, g := working(t, "administer", shop)
			g.apps[shop] = things(c.has).copied()
			if g.apps[shop] == nil {
				g.apps[shop] = things{}
			}
			args := of(c.id, c.path...)
			if c.body != "" {
				args["body"] = c.body
			}
			if c.query != "" {
				args["query"] = []any{c.query}
			}
			tool := "change"
			if c.want == module.ClassAdmin {
				if _, err := e.Plan("ada", "change", args); err == nil {
					t.Error("the tool change makes it too")
				}
				tool = "administer"
			}
			plan, err := e.Plan("ada", tool, args)
			if err != nil || plan.Class != c.want {
				t.Errorf("it is planned as %q, %v, want %q", plan.Class, err, c.want)
			}
		})
	}
}

// An administrator who reads of a refund sees what the buyer paid, and an order can't be refunded
// at a lower level.
func TestARefundSaysWhatWasPaid(t *testing.T) {
	e, g := working(t, "administer", shop)
	g.apps[shop]["orders/GPA.1"] = obj{"orderId": "GPA.1", "state": "PROCESSED", "total": obj{"currencyCode": "EUR", "units": "12", "nanos": 990000000}}
	args := with(of("orders.refund", "packageName="+shop, "orderId=GPA.1"), "query", []any{"revoke=true"})
	plan, err := e.Plan("ada", "administer", args)
	if err != nil {
		t.Fatal(err)
	}
	f := plan.Changes[0].Fields
	if plan.To != "refund the order GPA.1 and take back what it bought for "+shop || !plan.Final || len(plan.Notes) == 0 || len(f) < 2 || f[0].Before != "12.99 EUR" || f[1].Before != "PROCESSED" {
		t.Errorf("an administrator reads %+v", plan)
	}
	if _, err = e.Allow("ada", "administer", args); err != nil || len(g.done) != 1 || g.done[0] != "POST orders/GPA.1:refund?revoke=true" {
		t.Errorf("Google is asked for %q, %v", g.done, err)
	}

	e, _ = working(t, "operate", shop)
	_, err = e.Plan("ada", "administer", args)
	growthtest.Refused(t, err, "administer")
}

// What a change is about is read where Google shows it: a base plan and a purchase option with their
// product, and a thing that does not exist yet nowhere.
func TestWhereWhatIsChangedIsRead(t *testing.T) {
	for id, want := range map[string]string{
		"edits.tracks.patch":                                "edits.tracks.get",
		"edits.images.upload":                               "edits.images.list",
		"edits.images.deleteall":                            "edits.images.list",
		"edits.apks.upload":                                 "",
		"edits.tracks.create":                               "",
		"inappproducts.insert":                              "",
		"inappproducts.batchUpdate":                         "",
		"orders.refund":                                     "orders.get",
		"monetization.onetimeproducts.patch":                "monetization.onetimeproducts.get",
		"monetization.subscriptions.create":                 "",
		"monetization.subscriptions.basePlans.delete":       "monetization.subscriptions.get",
		"monetization.subscriptions.basePlans.activate":     "monetization.subscriptions.get",
		"monetization.subscriptions.basePlans.offers.patch": "monetization.subscriptions.basePlans.offers.get",
	} {
		op, there := catalog.Find(inPublisher + id)
		if !there {
			t.Fatalf("there is no method %s", id)
		}
		by, is := reads(op)
		if is != (want != "") || is && by.ID != inPublisher+want {
			t.Errorf("%s is read by %q, want %q", id, by.ID, want)
		}
	}
}
