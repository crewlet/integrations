package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// admin is where the APIs of an organization are, and the way to its products for a service
// account.
const admin = "https://api.atlassian.com"

// organization is the company's at Atlassian, as its API key opens it.
//
// THREE OF ITS CALLS ARE PUBLISHED NOWHERE: making and listing service accounts under
// account-management, granting one a product, and making a token for one. The admin console
// makes them. account-management takes only a key that was created without scopes.
type organization struct {
	api
	id string
}

func organizationOf(run *module.Run, v module.Values) organization {
	return organization{api{http: run.HTTP("organization"), name: "Atlassian", root: admin}, strings.TrimSpace(v.Text("org_id"))}
}

func (o organization) accountsPath() string {
	return "/admin/account-management/v1/orgs/" + url.PathEscape(o.id) + "/service-accounts"
}

// console is the organization's page at Atlassian with that end.
func (o organization) console(end string) string {
	return "https://admin.atlassian.com/o/" + url.PathEscape(o.id) + "/" + end
}

// workspace is one product of the organization's.
type workspace struct {
	ID    string `json:"id"` // ari:cloud:<product>::site/<cloud id>, and another for one on no site
	About struct {
		Key  string `json:"typeKey"`
		Type string `json:"type"`
		Host string `json:"hostUrl"` // Confluence's ends with /wiki
	} `json:"attributes"`
}

// cloud is the id of the site that the product is on, and empty for one that is on none.
func (w workspace) cloud() string {
	_, id, _ := strings.Cut(w.ID, "site/")
	return strings.TrimSpace(id)
}

// product is the first word of its key: jira of jira-software, and confluence.
func (w workspace) product() string {
	key := w.About.Key
	if key == "" {
		key, _, _ = strings.Cut(strings.TrimPrefix(w.ID, "ari:cloud:"), ":")
	}
	family, _, _ := strings.Cut(strings.ToLower(key), "-")
	return family
}

// host is the name of the site's address, and empty where it has none.
func (w workspace) host() string { return hostOf(w.About.Host) }

func hostOf(address string) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// workspaces are all products of the organization.
func (o organization) workspaces(ctx context.Context) ([]workspace, error) {
	return pages(func(cursor string) ([]workspace, string, error) {
		body := map[string]string{}
		if cursor != "" {
			body["cursor"] = cursor
		}
		var page struct {
			Data  []workspace `json:"data"`
			Links struct {
				Next string `json:"next"`
			} `json:"links"`
		}
		if err := o.call(ctx, http.MethodPost, "/admin/v2/orgs/"+url.PathEscape(o.id)+"/workspaces", body, &page); err != nil {
			return nil, "", err
		}
		next, err := cursorIn(page.Links.Next)
		return page.Data, next, err
	})
}

// account is a service account.
type account struct {
	ID    string `json:"id"`
	Name  string `json:"displayName"`
	Email string `json:"email"`

	// page is the one of the listing that has it, and at where on that.
	page string
	at   int
}

// nameFor is what an agent's account is called. IT HOLDS THE HANDLE, by which the account is
// found again after an answer that got lost, and by which one product finds what another
// made: Atlassian keeps nothing else of ours. It takes a description and drops it.
func nameFor(a module.Agent) string {
	name := strings.TrimSpace(a.Name)
	if name == "" {
		name = a.Handle
	}
	return name + markOf(a.Handle)
}

func markOf(handle string) string { return " (crewlet:" + handle + ")" }

// isFor is whether the account was made for that agent.
func (a account) isFor(handle string) bool { return strings.HasSuffix(a.Name, markOf(handle)) }

// accountRows is how many accounts a page has, which is the most Atlassian gives.
const accountRows = "80"

// accounts are all service accounts of the organization.
func (o organization) accounts(ctx context.Context) ([]account, error) {
	return pages(func(path string) ([]account, string, error) {
		if path == "" {
			path = o.accountsPath() + "?limit=" + accountRows
		}
		var page struct {
			Items []account `json:"items"`
			Links struct {
				Next string `json:"next"`
			} `json:"links"`
		}
		if err := o.get(ctx, path, &page); err != nil {
			return nil, "", err
		}
		for i := range page.Items {
			page.Items[i].page, page.Items[i].at = path, i
		}
		if page.Links.Next == "" {
			return page.Items, "", nil
		}
		next, err := url.Parse(page.Links.Next)
		if err != nil {
			return nil, "", fmt.Errorf("the link to the next page of service accounts: %w", err)
		}
		return page.Items, next.RequestURI(), nil
	})
}

// keepEmail has the engine keep the address that an account signs in with. There is no way
// to read one account, so the page that has it is read again for that.
func (o organization) keepEmail(ctx context.Context, a account) error {
	if a.page == "" {
		return errors.New("the agent's new account is not listed at Atlassian yet")
	}
	keeping, kept := module.Keep(ctx, "agent.email", fmt.Sprintf("items[%d].email", a.at))
	var page struct {
		Items []account `json:"items"`
	}
	if err := o.get(keeping, a.page, &page); err != nil {
		return err
	}
	if len(page.Items) <= a.at || page.Items[a.at].ID != a.ID {
		return errors.New("the listing of service accounts changed while it was read")
	}
	return kept.Err()
}

// token is an API token of an account's, without its value: Atlassian shows that once.
type token struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Since stamp  `json:"createdAt"`
	Ends  stamp  `json:"expiry"`
}

// stamp is a time as Atlassian writes one.
type stamp string

// at is when that is, and zero for none and for what is no time.
func (s stamp) at() time.Time {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05.999Z0700"} {
		if at, err := time.Parse(layout, string(s)); err == nil {
			return at
		}
	}
	return time.Time{}
}

func tokensPath(account string) string {
	return "/users/" + url.PathEscape(account) + "/manage/api-tokens"
}

func (o organization) tokens(ctx context.Context, account string) ([]token, error) {
	var all []token
	err := o.get(ctx, tokensPath(account), &all)
	return all, err
}

func (o organization) revoke(ctx context.Context, account, id string) error {
	err := o.call(ctx, http.MethodDelete, tokensPath(account)+"/"+url.PathEscape(id), nil, nil)
	if gone(err) {
		return nil
	}
	return err
}

// grant gives an account the product on the site. One that has it already keeps it.
func (o organization) grant(ctx context.Context, account, product, cloud string) error {
	return o.call(ctx, http.MethodPost, o.accountsPath()+"/invite", map[string]any{
		"userIds": []string{account},
		"permissionRules": []map[string]string{{
			"resource": "ari:cloud:" + product + "::site/" + cloud,
			"role":     "ari:cloud:" + product + "::role/product/member",
		}},
	}, nil)
}

func (o organization) delete(ctx context.Context, account string) error {
	return o.call(ctx, http.MethodPost, "/users/"+url.PathEscape(account)+"/manage/lifecycle/delete", map[string]string{"message": "Removed by Crewlet"}, nil)
}

// refused is err as what a person can do about it, where Atlassian said no to the
// organization's key. Anything else is err itself.
func (o organization) refused(err error) error {
	no := denied(err)
	if no == nil {
		return err
	}
	r := &module.Refused{Said: "Atlassian refused the organization's API key" + no.reason(), URL: o.console("admin-api")}
	switch no.outcome {
	case module.OutcomeForbidden:
		r.Remedy = "Create an API key without scopes: one with scopes can't look after the agents' accounts"
	case module.OutcomeRefused:
		r.Remedy = "Create another API key without scopes, and paste it here"
	default:
		r.Said = "Atlassian did not do what Crewlet asked of the organization" + no.reason()
		r.Remedy = "Check the organization's id, which stands in the address of its admin pages after /o/"
	}
	return r
}

// products are the sites of the organization, and what each has.
func products(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	o := organizationOf(run, q.Company)
	all, err := o.workspaces(ctx)
	if err != nil {
		return module.AtlasAnswer{}, o.refused(err)
	}
	slices.SortFunc(all, func(a, b workspace) int { return strings.Compare(a.ID, b.ID) })
	ours := hostOf(q.Company.Text("site"))
	var out module.AtlasAnswer
	for _, w := range all {
		host := w.host()
		if host == "" {
			continue
		}
		entry := module.Entry{At: "workspaces[" + w.ID + "]", Kind: "vendor_account", Says: map[string]string{}}
		if host != ours {
			entry.Key = "atlassian/" + host
			entry.Says["account_name"], entry.Says["site"] = host, "https://"+host
		}
		if id := w.cloud(); id != "" {
			entry.Says["account_ref"] = id
		}
		if does := capabilities[w.product()]; does != "" {
			entry.Says["capability"] = does
		}
		out.Entries = append(out.Entries, entry)
	}
	return out, nil
}

// capabilities are what a product makes of its site's account. Of another one nothing is
// said.
var capabilities = map[string]string{"jira": "tracker", "confluence": "knowledge", "bitbucket": "code_hosting", "opsgenie": "alerting"}
