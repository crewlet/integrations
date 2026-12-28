package searchconsole

import (
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

// lists are the methods that are about no one property. What they answer is cut to the
// agent's own.
var lists = []string{"webmasters.sites.list", "siteVerification.webResource.list"}

// made is the call of a method in one of an agent's properties, which it answers too: empty for
// a method that lists them.
//
// NOTHING GOES OUT BEFORE THIS. The agent's account may be a user of more properties than the
// company gave the agent, since a person adds it.
func made(mine []string, call *growth.Call, err error) (*growth.Call, string, error) {
	if err != nil {
		return nil, "", err
	}
	if slices.Contains(lists, call.Op.ID) {
		return call, "", nil
	}
	site, err := siteOf(mine, call)
	if err != nil {
		return nil, "", err
	}
	return call, site, holds(mine, site)
}

// holds refuses a property that is not the agent's.
func holds(mine []string, site string) error {
	if slices.Contains(mine, site) {
		return nil
	}
	if len(mine) == 0 {
		return growth.Refuse("You have no property. An administrator gives you one on the Agents tab.")
	}
	return growth.Refuse("%q is none of your properties. Yours are %s.", growth.Line(site, 200), growth.Line(strings.Join(mine, ", "), 1000))
}

// siteOf is the property that a call is about.
func siteOf(mine []string, call *growth.Call) (string, error) {
	switch call.Op.ID {
	case "siteVerification.webResource.getToken", "siteVerification.webResource.insert":
		site := inBody(call.Body)
		if site == "" {
			return "", growth.Refuse("The body says which property in site: a type SITE with its address, or INET_DOMAIN with its domain, as identifier.")
		}
		return site, nil
	case "searchconsole.urlInspection.index.inspect":
		site, _ := call.Field("siteUrl").(string)
		page, _ := call.Field("inspectionUrl").(string)
		if !isSite(site) || !covers(site, page) {
			return "", growth.Refuse("%q is no page of the property %q.", growth.Line(page, 200), growth.Line(site, 200))
		}
		return site, nil
	case "indexing.urlNotifications.publish":
		page, _ := call.Field("url").(string)
		return ofPage(mine, page)
	case "indexing.urlNotifications.getMetadata":
		return ofPage(mine, call.Query.Get("url"))
	}
	if id := call.Path["id"]; id != "" {
		site := ofResource(id)
		if call.Field("site") != nil && inBody(call.Body) != site {
			return "", growth.Refuse("The body names another property in site than the ID %s does.", growth.Line(id, 200))
		}
		return site, nil
	}
	return call.Path["siteUrl"], nil
}

// ofPage is which of the agent's properties a page is in.
func ofPage(mine []string, page string) (string, error) {
	if site := covering(mine, page); site != "" {
		return site, nil
	}
	return "", growth.Refuse("%q is a page of none of your properties.", growth.Line(page, 200))
}

// asked is the call that an agent asks one of the tools for any method for.
func asked(a growth.Asked, tool, level string, mine []string) (*growth.Call, string, error) {
	for i, one := range a.Path {
		// Google hands out the ID of a resource already escaped, and it is escaped here once more.
		if id, is := strings.CutPrefix(one, "id="); is {
			if plain, err := url.PathUnescape(id); err == nil {
				a.Path[i] = "id=" + plain
			}
		}
	}
	call, err := catalog.Call(a, tool, level)
	return made(mine, call, err)
}

// cut leaves of a list the agent's own properties.
func cut(mine []string) func(any) (any, error) {
	return func(all any) (any, error) {
		answer, is := all.(map[string]any)
		if !is {
			return nil, errors.New("the list of Search Console is no JSON object")
		}
		keep := func(name string, siteOf func(map[string]any) string) {
			all, is := answer[name].([]any)
			if !is {
				return
			}
			answer[name] = slices.DeleteFunc(all, func(v any) bool {
				one, _ := v.(map[string]any)
				return !slices.Contains(mine, siteOf(one))
			})
		}
		keep("siteEntry", func(one map[string]any) string { site, _ := one["siteUrl"].(string); return site })
		keep("items", inBody)
		return answer, nil
	}
}
