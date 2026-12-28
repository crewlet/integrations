// Package admob is Google AdMob: reports, and every method of its API, v1 and v1beta.
//
// Google lets no service account in, so a person signs in once for the company, and all agents
// share that. See package publisher for what holds an agent to its accounts.
//
// # What a change is judged by
//
// NOTHING IN ADMOB SPENDS. It pays the publisher, so a line or its eCPM moves what is earned.
// What nobody can take back asks an administrator: an app stays linked to its store, a removed
// line can't be enabled again, and an experiment that keeps its treatment removes the lines that
// the treatment lacks.
//
// The mask of a mediation group names a line by its ID, mediation_group_lines["12"].state, which
// is why [changes] reads it. ONLY A PATH THAT GOOGLE DOCUMENTS IS SENT, since any other might be
// read there as something that nobody judged here.
//
// # Keys of other networks
//
// What an ad unit is mapped with are IDs that another network gave, and some are its keys. No
// agent reads one, and an administrator reads only which there are. The request of a plan has
// them, as it has to.
package admob

import (
	"context"
	"net/http"
	"net/url"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/publisher"
)

var product = publisher.Product{
	At: "AdMob", API: "admob.googleapis.com", Home: "https://admob.google.com/", Who: "an Administrator or a Manager",
	List: list, Read: account,
}

// Program answers for the product admob.
func Program() module.Program {
	reads, _ := catalog.Find("admob.accounts.get")
	return module.Program{
		Company: product.Check, Options: product.Offered,
		Tools: map[string]module.Tool{
			"operations":       catalog.Search,
			"accounts":         product.Accounts(reads),
			"apps":             lists("admob.accounts.apps.list"),
			"ad_units":         lists("admob.accounts.adUnits.list"),
			"mediation_groups": lists("admob.accounts.mediationGroups.list"),
			"network_report":   network.run,
			"mediation_report": mediation.run,
			"campaign_report":  campaign.run,
			"read":             read,
		},
		Plans: map[string]module.Plan{
			"create_app":     createApp,
			"create_ad_unit": createAdUnit,
			"map_ad_unit":    mapAdUnit,
			"change_line":    changeLine,
			"change":         change,
			"administer":     change,
		},
	}
}

type publisherAccount struct {
	ID       string `json:"publisherId"`
	Currency string `json:"currencyCode"`
	TimeZone string `json:"reportingTimeZone"`
}

func (a publisherAccount) is() publisher.Account {
	return publisher.Account{ID: a.ID, Currency: a.Currency, TimeZone: a.TimeZone,
		Says: "money in " + growth.Line(a.Currency, 20) + " | days of " + growth.Line(a.TimeZone, 60)}
}

// list are the accounts that Google lists, which is the one that the person opened last.
func list(ctx context.Context, c *http.Client) ([]publisher.Account, error) {
	var out []publisher.Account
	query := url.Values{}
	for {
		var page struct {
			Accounts []publisherAccount `json:"account"`
			Next     string             `json:"nextPageToken"`
		}
		at := api + "/v1/accounts"
		if len(query) > 0 {
			at += "?" + query.Encode()
		}
		if err := growth.Do(ctx, c, http.MethodGet, at, nil, &page); err != nil {
			return nil, err
		}
		for _, a := range page.Accounts {
			out = append(out, a.is())
		}
		if page.Next == "" || page.Next == query.Get("pageToken") {
			return out, nil
		}
		query.Set("pageToken", page.Next)
	}
}

func account(ctx context.Context, c *http.Client, id string) (publisher.Account, error) {
	var a publisherAccount
	err := growth.Do(ctx, c, http.MethodGet, api+"/v1/accounts/"+url.PathEscape(id), nil, &a)
	return a.is(), err
}
