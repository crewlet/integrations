package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// TestWhatTheSiteIsToldOf: the key, the site and the administrator's sign-in, each with what
// to do about it.
func TestWhatTheSiteIsToldOf(t *testing.T) {
	a := newAtlassian(t)
	site, _, _ := connected(t, a)
	delete(site.Given, "cloud_id")
	good, err := site.Company(false)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "a good connection", good, `{"keep":{"cloud_id":"c10d-1d"},"facts":[{"label":"Signed in as","value":"Ana"},{"label":"On the site","value":"Jira and Confluence"}]}`)
	for what, c := range map[string]struct {
		change func(*atlassian, module.Values)
		said   string
	}{
		"a wrong key":          {func(_ *atlassian, v module.Values) { v["org_key"] = "another" }, "Atlassian refused the organization's API key: Unauthorized."},
		"a key with scopes":    {func(a *atlassian, _ module.Values) { a.scoped = true }, "Atlassian refused the organization's API key: a key with scopes is not taken."},
		"another's site":       {func(_ *atlassian, v module.Values) { v["site"] = "https://else.atlassian.net" }, "The organization has no site at https://else.atlassian.net. It has acme.atlassian.net, old.atlassian.net."},
		"a wrong token":        {func(_ *atlassian, v module.Values) { v["token"] = "another" }, "Jira refused the administrator's email address and API token: Client must be authenticated to access this resource."},
		"neither of the two":   {func(a *atlassian, _ module.Values) { a.products = []string{"opsgenie"} }, "The site https://acme.atlassian.net has neither Jira nor Confluence."},
		"another organization": {func(_ *atlassian, v module.Values) { v["org_id"] = "org-2" }, "Atlassian did not do what Crewlet asked of the organization: Request failed to match any route."},
	} {
		a := newAtlassian(t)
		site, _, _ := connected(t, a)
		c.change(a, site.Given)
		_, err := site.Company(true)
		if no := refusal(t, err); no.Said != c.said || no.Remedy == "" {
			t.Errorf("%s is told %+v", what, no)
		}
		if len(a.wrote) > 0 {
			t.Errorf("%s: a test wrote %q", what, a.wrote)
		}
	}
}

// TestWhatAProductIsToldOf: that the site has it, that the administrator may do what has to be
// done, and which places are not there.
func TestWhatAProductIsToldOf(t *testing.T) {
	a := newAtlassian(t)
	_, jira, wiki := connected(t, a)
	good, err := jira.Company(true)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "a good Jira", good, `{"facts":[{"label":"Projects","value":"Project ENG, Project OPS"}]}`)

	a.admin = false
	jira.Given["projects"], wiki.Given["spaces"] = []string{"eng", "GONE"}, []string{"GONE"}
	for name, e := range map[string]interface {
		Company(bool) (module.CompanyAnswer, error)
	}{"Jira": jira, "Confluence": wiki} {
		less, err := e.Company(true)
		if err != nil {
			t.Fatal(err)
		}
		if len(less.Found) != 2 || less.Found[0].Kind != module.GrantShort || !strings.Contains(less.Found[1].Said, name+" shows no") || !strings.Contains(less.Found[1].Said, "GONE") {
			t.Errorf("%s finds %+v", name, less.Found)
		}
	}
	a.products = []string{"jira-software"}
	if _, err := wiki.Company(true); !strings.Contains(refusal(t, err).Said, "has no Confluence") {
		t.Errorf("a site without Confluence is told %v", err)
	}
	a.deny["GET /rest/api/3/mypermissions"] = http.StatusUnauthorized
	if _, err := jira.Company(true); !strings.Contains(refusal(t, err).Said, "refused the administrator's") {
		t.Errorf("a token that ended is told %v", err)
	}
}

// TestTheSitesOnTheAtlas: the company's own under the key that the engine gives this
// connection, any other under one of its own.
func TestTheSitesOnTheAtlas(t *testing.T) {
	a := newAtlassian(t)
	site, _, _ := connected(t, a)
	got, err := site.Atlas("products")
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, e := range got.Entries {
		said = append(said, strings.Join([]string{e.Key, e.Says["account_ref"], e.Says["capability"], e.Says["site"]}, " "))
	}
	same(t, "the atlas has", said, `["atlassian/https-acme-atlassian-net c10d-1d knowledge ","atlassian/https-acme-atlassian-net c10d-1d tracker ","atlassian/old.atlassian.net other-id tracker https://old.atlassian.net"]`)
}
