package searchconsole

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const (
	domainPrefix = "sc-domain:"

	// What Site Verification calls the two kinds of property.
	ofPrefix = "SITE"
	ofDomain = "INET_DOMAIN"
)

var domainShape = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
})

// isSite reports whether s is a property as Google writes it: sc-domain: and a domain, or an
// address that ends in a slash.
func isSite(s string) bool {
	if domain, is := strings.CutPrefix(s, domainPrefix); is {
		return len(domain) <= 253 && domainShape().MatchString(domain)
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.Opaque != "" ||
		u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || !strings.HasSuffix(u.Path, "/") {
		return false
	}
	return domainShape().MatchString(u.Hostname()) && u.String() == s
}

// covers reports whether a page is one of the property's: the property's address begins it, or
// its host is the domain or one below it.
//
// AN ADDRESS THAT A SERVER COULD READ AS ANOTHER ONE is no page of any property ([pageAt]).
func covers(site, page string) bool {
	u, is := pageAt(page)
	if !is {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if domain, is := strings.CutPrefix(site, domainPrefix); is {
		return host == domain || strings.HasSuffix(host, "."+domain)
	}
	s, err := url.Parse(site)
	return err == nil && strings.HasSuffix(s.EscapedPath(), "/") && strings.EqualFold(u.Scheme, s.Scheme) &&
		strings.EqualFold(u.Host, s.Host) && strings.HasPrefix(u.EscapedPath(), s.EscapedPath())
}

// pageAt reads the address of a page. It takes none with a step up in it, however often that is
// escaped, and none with a backslash, which servers read as a slash.
func pageAt(page string) (*url.URL, bool) {
	u, err := url.Parse(page)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || strings.ContainsRune(page, '\\') {
		return nil, false
	}
	path := u.EscapedPath()
	for range 4 {
		if strings.ContainsRune(path, '\\') || slices.ContainsFunc(strings.Split(path, "/"), func(s string) bool { return s == "." || s == ".." }) {
			return nil, false
		}
		plain, err := url.PathUnescape(path)
		if err != nil {
			return nil, false
		}
		if plain == path {
			return u, true
		}
		path = plain
	}
	return nil, false // No page needs to be escaped so often.
}

// covering is which of these properties a page belongs to, the narrowest where several have it.
func covering(all []string, page string) string {
	best := ""
	for _, s := range all {
		if covers(s, page) && (best == "" || narrower(s, best)) {
			best = s
		}
	}
	return best
}

// narrower reports whether a is: an address before any domain, and the longer of two alike.
func narrower(a, b string) bool {
	if ofA, ofB := strings.HasPrefix(a, domainPrefix), strings.HasPrefix(b, domainPrefix); ofA != ofB {
		return ofB
	}
	return len(a) > len(b)
}

// verified is the property that Site Verification means. It may leave the last slash of an
// address off.
func verified(kind, identifier string) string {
	site := identifier
	switch kind {
	case ofDomain:
		site = domainPrefix + identifier
	case ofPrefix:
		if u, err := url.Parse(identifier); err == nil && u.Path == "" {
			site += "/"
		}
	default:
		return ""
	}
	if !isSite(site) || kind == ofPrefix && strings.HasPrefix(site, domainPrefix) {
		return ""
	}
	return site
}

// ofResource is the property that a resource's ID stands for, and empty for none.
func ofResource(id string) string {
	if domain, is := strings.CutPrefix(id, "dns://"); is {
		return verified(ofDomain, domain)
	}
	return verified(ofPrefix, id)
}

// resource is what Site Verification calls a property: its kind, its name there, and its ID.
func resource(site string) (kind, identifier, id string) {
	if domain, is := strings.CutPrefix(site, domainPrefix); is {
		return ofDomain, domain, "dns://" + domain
	}
	return ofPrefix, site, site
}

// inBody is the property that a body of Site Verification names, and empty for none.
func inBody(body map[string]any) string {
	kind, _ := growth.Lookup(body, "site.type").(string)
	identifier, _ := growth.Lookup(body, "site.identifier").(string)
	return verified(kind, identifier)
}

// isAddress reports whether s is where a sitemap can be.
func isAddress(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
}

// valid says what may stand in the address of a method.
func valid(name, value string) bool {
	switch name {
	case "siteUrl":
		return isSite(value)
	case "feedpath":
		return isAddress(value)
	case "id":
		return ofResource(value) != ""
	}
	return false
}
