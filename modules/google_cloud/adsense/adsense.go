// Package adsense is Google AdSense: reports, and every method of its Management API (v2) and of
// its Platform API, on v1 where that has it and else on v1alpha.
//
// Google lets no service account in, so a person signs in once for the company, and all agents
// share that. See package publisher for what holds an agent to its accounts.
//
// # What a change is judged by
//
// NOTHING IN ADSENSE SPENDS, since it pays the publisher. A live ad unit's size and type are what
// every visitor of a page sees, and Google's review of a platform's site starts ads on it, so an
// administrator is asked about both as about anything public. What can't be undone and whatever
// has to do with other people's accounts asks as the administration that it is. So does a site's
// move to another group, which changes what its owner is paid.
//
// # A platform
//
// Its accounts are under it, and an agent that has the platform's own account reaches them. The
// method that reports who signed up there is not offered: it takes a person's email and address,
// which a platform's own server has and no agent needs.
package adsense

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/publisher"
)

var product = publisher.Product{
	At: "AdSense", API: "adsense.googleapis.com", Home: "https://adsense.google.com/", Who: "an Administrator or a Standard user",
	List: list, Read: account,
}

// Program answers for the product adsense.
func Program() module.Program {
	reads, _ := catalog.Find("adsense.accounts.get")
	return module.Program{
		Company: product.Check, Options: product.Offered,
		Tools: map[string]module.Tool{
			"operations":      catalog.Search,
			"accounts":        product.Accounts(reads),
			"ad_clients":      lists("adsense.accounts.adclients.list"),
			"ad_units":        lists("adsense.accounts.adclients.adunits.list"),
			"custom_channels": lists("adsense.accounts.adclients.customchannels.list"),
			"sites":           lists("adsense.accounts.sites.list"),
			"alerts":          lists("adsense.accounts.alerts.list"),
			"policy_issues":   lists("adsense.accounts.policyIssues.list"),
			"payments":        lists("adsense.accounts.payments.list"),
			"saved_reports":   lists("adsense.accounts.reports.saved.list"),
			"ad_code":         adCode,
			"report":          report,
			"saved_report":    report,
			"read":            read,
		},
		Plans: map[string]module.Plan{
			"create_ad_unit": createAdUnit,
			"change_ad_unit": changeAdUnit,
			"create_channel": createChannel,
			"change_channel": changeChannel,
			"change":         change,
			"administer":     change,
		},
	}
}

type publisherAccount struct {
	Name    string   `json:"name"`
	Called  string   `json:"displayName"`
	State   string   `json:"state"`
	Pending []string `json:"pendingTasks"`
	Zone    struct {
		ID string `json:"id"`
	} `json:"timeZone"`
}

func (a publisherAccount) is() publisher.Account {
	says := []string{growth.Line(a.Called, 120), growth.Line(a.State, 40), "days of " + growth.Line(a.Zone.ID, 60)}
	if len(a.Pending) > 0 {
		says = append(says, "still to do in AdSense: "+growth.Line(strings.Join(a.Pending, ", "), 300))
	}
	return publisher.Account{ID: strings.TrimPrefix(a.Name, "accounts/"), Name: a.Called, TimeZone: a.Zone.ID, Says: strings.Join(says, " | ")}
}

func list(ctx context.Context, c *http.Client) ([]publisher.Account, error) {
	var out []publisher.Account
	query := url.Values{"pageSize": {"100"}}
	for {
		var page struct {
			Accounts []publisherAccount `json:"accounts"`
			Next     string             `json:"nextPageToken"`
		}
		if err := growth.Do(ctx, c, http.MethodGet, management+"/accounts?"+query.Encode(), nil, &page); err != nil {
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
	err := growth.Do(ctx, c, http.MethodGet, management+"/accounts/"+url.PathEscape(id), nil, &a)
	return a.is(), err
}
