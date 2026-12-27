package main

import (
	"slices"
	"strings"
)

// permission is one of Cloudflare's permission groups: the name its API gives it, which
// is looked up on the account each time, and the one its token page shows.
type permission struct{ name, shown string }

var (
	zoneRead        = permission{"Zone Read", "Zone: Read"}
	dnsRead         = permission{"DNS Read", "DNS: Read"}
	accountSettings = permission{"Account Settings Read", "Account Settings: Read"}
	tokensWrite     = permission{"Account API Tokens Write", "Account API Tokens: Edit"}
)

// level is what an agent's token may do. It adds to what every level before it may.
type level struct {
	value, label string
	adds         []permission
}

// levels are the definition's own. None writes DNS records or certificates.
var levels = []level{
	// Cloudflare's MCP server finds the account with Account Settings Read. Firewall
	// Services is the old firewall alone: custom rules are read with Zone WAF, and the
	// lists of addresses they name are the account's.
	{"read", "Read", []permission{
		zoneRead,
		{"Zone Settings Read", "Zone Settings: Read"},
		{"Analytics Read", "Analytics: Read"},
		dnsRead,
		{"Cache Settings Read", "Cache Rules: Read"},
		{"Zone Transform Rules Read", "Transform Rules: Read"},
		{"Firewall Services Read", "Firewall Services: Read"},
		{"Zone WAF Read", "Zone WAF: Read"},
		{"SSL and Certificates Read", "SSL and Certificates: Read"},
		{"Account Analytics Read", "Account Analytics: Read"},
		{"Account Rule Lists Read", "Account Filter Lists: Read"},
		accountSettings,
	}},
	{"operate", "Operate", []permission{
		{"Cache Purge", "Cache Purge: Purge"},
		{"Cache Settings Write", "Cache Rules: Edit"},
	}},
	{"configure", "Configure", []permission{
		{"Zone Settings Write", "Zone Settings: Edit"},
		{"Response Compression Write", "Response Compression: Edit"},
		{"Zone Transform Rules Write", "Transform Rules: Edit"},
	}},
	{"secure", "Secure", []permission{
		{"Zone WAF Write", "Zone WAF: Edit"},
		{"Account Rule Lists Write", "Account Filter Lists: Edit"},
	}},
}

// ownPermissions are what the company's token needs for itself: to make and change
// tokens, to read the account and to list its zones.
var ownPermissions = []permission{tokensWrite, accountSettings, zoneRead}

// atlasPermissions are what the company's token may hold as well, and what the atlas
// then shows. No agent is ever given one.
var atlasPermissions = []struct {
	permission
	shows string
}{
	{permission{"Workers Scripts Read", "Workers Scripts: Read"}, "Workers"},
	{permission{"Pages Read", "Cloudflare Pages: Read"}, "Pages projects"},
	{permission{"Workers R2 Storage Read", "Workers R2 Storage: Read"}, "R2 buckets"},
	{permission{"Cloudflare Tunnel Read", "Cloudflare Tunnel: Read"}, "Tunnels"},
}

// at is all that the level of that value may do, its own and what the ones before it add.
func at(value string) []permission {
	var all []permission
	for _, l := range levels {
		all = append(all, l.adds...)
		if l.value == value {
			return all
		}
	}
	return nil
}

// firstWith is the first level that has the permission of that name, and empty for none.
func firstWith(name string) string {
	for _, l := range levels {
		if slices.ContainsFunc(l.adds, func(p permission) bool { return p.name == name }) {
			return l.value
		}
	}
	return ""
}

// shown is the name the token page has for a permission. The page renames some, and has
// the API's own name for any other.
func shown(name string) string {
	all := append(at("secure"), ownPermissions...)
	all = append(all, permission{"Origin Read", "Origin Rules: Read"}, permission{"Origin Write", "Origin Rules: Edit"})
	if i := slices.IndexFunc(all, func(p permission) bool { return p.name == name }); i >= 0 {
		return all[i].shown
	}
	return name
}

// never is whether no agent is given this permission: one that makes tokens, manages the
// account's members, reaches its billing or decides who signs in through Access. What an
// agent did with it would outlive its token, or give it anything.
func never(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "api token") || strings.Contains(n, "member") || strings.Contains(n, "billing") ||
		n == "account settings write" || // Cloudflare has the members under it
		strings.HasPrefix(n, "access: organizations") || strings.HasPrefix(n, "access: identity providers") ||
		strings.HasPrefix(n, "access: groups") || strings.HasPrefix(n, "access: service tokens")
}

// onlyReads is whether a permission changes nothing. One whose name doesn't say so does.
func onlyReads(name string) bool { return strings.HasSuffix(name, " Read") }

// and is several names in a sentence.
func and(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// them is how a sentence speaks of so many again.
func them(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}
