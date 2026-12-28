package searchconsole

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

const (
	shop   = "https://www.example.com/"
	blog   = "https://www.example.com/blog/"
	domain = "sc-domain:example.org"
	theirs = "https://other.example.net/"
)

type obj = growthtest.Obj

// console is a Google with Search Console, and who owns each property.
type console struct {
	*growthtest.Google
	owners map[string][]string
}

func (c *console) answer(email, at string, r *http.Request, _ obj) (int, any) {
	switch {
	case at == "GET searchconsole.googleapis.com/webmasters/v3/sites":
		list := []obj{}
		for _, site := range slices.Sorted(maps.Keys(c.Rights[email])) {
			list = append(list, obj{"siteUrl": site, "permissionLevel": c.Rights[email][site]})
		}
		return 200, obj{"siteEntry": list}
	case strings.HasPrefix(at, "GET www.googleapis.com/siteVerification/v1/webResource/"):
		id, _ := url.PathUnescape(strings.TrimPrefix(r.URL.EscapedPath(), "/siteVerification/v1/webResource/"))
		site := ofResource(id)
		if c.owners[site] == nil {
			return growthtest.Fault(404, "Requested entity was not found.")
		}
		kind, name, _ := resource(site)
		return 200, obj{"id": url.PathEscape(id), "site": obj{"type": kind, "identifier": name}, "owners": c.owners[site]}
	}
	return 200, nil
}

// company is Acme with Search Console connected and nobody on it yet.
func company(t *testing.T) (*moduletest.Engine, *console) {
	t.Helper()
	e, g := growthtest.New(t, "..", "search_console", Program())
	c := &console{Google: g, owners: map[string][]string{}}
	g.Product = c.answer
	return e, c
}

func signs(handle string) module.Values {
	return growthtest.Tokens(handle, asReader, asManager, asProver, asOwner, asIndexer)
}

// working is Acme with Ada on it, whose account a person has added to these properties.
func working(t *testing.T, level string, sites ...string) (*moduletest.Engine, *console) {
	t.Helper()
	e, g := company(t)
	e.Agents["ada"] = &moduletest.Agent{Given: signs("ada"), Access: module.Access{Level: level, Scope: sites}}
	did, err := e.Change("ada", "create")
	if err != nil || len(did) != 3 || did[2].Waits == nil {
		t.Fatalf("Ada is set up with %+v, %v", did, err)
	}
	for _, site := range sites {
		g.Gives(did[0].Name, site, map[string]string{"read": "siteRestrictedUser", "operate": "siteFullUser", "administer": "siteOwner"}[level])
	}
	g.Forget()
	return e, g
}
