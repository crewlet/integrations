package main

import (
	"context"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// record is one DNS record.
type record struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
	Name string `json:"name"`
	Data string `json:"data"`
}

// domainsPart is every domain, and the names in it that point somewhere.
func domainsPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	const what, scope = "the domains", "domain:read"
	do, _, err := atlas(ctx, run, q.Question)
	if err != nil {
		return nil, err
	}
	rows, err := list[struct {
		Name string `json:"name"`
	}](ctx, do, "/v2/domains", "domains", nil, aPage)
	if err != nil {
		return nil, reading(err, what, scope)
	}
	answers, err := do.whatAnswers(ctx)
	if err != nil {
		return nil, err
	}
	var zones []string
	all := []module.Entry{}
	for _, d := range rows {
		zones = append(zones, wholeName(d.Name))
		all = append(all, module.Entry{At: "domains[" + d.Name + "]", Kind: "domain", Key: wholeName(d.Name),
			Relates: []module.Relation{{As: "served_by", To: ours}, {As: "belongs_to", To: ours}}})
	}
	for _, zone := range zones {
		// The others are not asked for: what a TXT record holds can be a key.
		for _, kind := range []string{"A", "AAAA", "CNAME"} {
			records, err := list[record](ctx, do, "/v2/domains/"+url.PathEscape(zone)+"/records", "domain_records", url.Values{"type": {kind}}, aPage)
			if err != nil {
				return nil, reading(err, what, scope)
			}
			for _, r := range records {
				if r.Type == kind && r.Data != "" {
					all = append(all, r.entries(zone, zones, answers)...)
				}
			}
		}
	}
	return all, nil
}

// whatAnswers is the Droplet or the load balancer behind each public address of the team's. A
// token that may not list them leaves a name pointing at its address, and nothing else is lost.
func (a api) whatAnswers(ctx context.Context) (map[string]module.Target, error) {
	behind := map[string]module.Target{}
	add := func(key string, addresses ...string) {
		for _, raw := range addresses {
			if ip, err := netip.ParseAddr(raw); err == nil && public(ip) && behind[ip.String()].Key == "" {
				behind[ip.String()] = module.Target{Kind: "host", Key: key}
			}
		}
	}
	droplets, err := listDroplets(ctx, a)
	if err != nil && !came(err, module.OutcomeForbidden) {
		return nil, reading(err, "the Droplets", "droplet:read")
	}
	for _, d := range droplets {
		add(d.key(), d.addresses()...)
	}
	balancers, err := listBalancers(ctx, a)
	if err != nil && !came(err, module.OutcomeForbidden) {
		return nil, reading(err, "the load balancers", "load_balancer:read")
	}
	for _, b := range balancers {
		add(b.key(), b.IP, b.IPv6)
	}
	return behind, nil
}

// shared is the range of addresses that carriers use among themselves.
var shared = netip.MustParsePrefix("100.64.0.0/10")

// public is whether an address is one machine's alone, wherever it is asked for.
func public(ip netip.Addr) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !shared.Contains(ip.Unmap())
}

// wholeName is a name as two are compared.
func wholeName(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

// within is a record's name as a whole one: DigitalOcean writes the domain itself as @, and
// leaves it out of the names in it.
func within(name, zone string) string {
	whole := wholeName(name)
	switch {
	case whole == "" || whole == "@":
		return zone
	case strings.HasSuffix(strings.TrimSpace(name), "."), whole == zone, strings.HasSuffix(whole, "."+zone):
		return whole
	}
	return whole + "." + zone
}

// entries are the name that a record gives, and what it points at.
func (r record) entries(zone string, zones []string, answers map[string]module.Target) []module.Entry {
	at := "domains[" + zone + "].records[" + strconv.FormatInt(r.ID, 10) + "]"
	name := module.Entry{At: at, Kind: "hostname", Key: within(r.Name, zone), Relates: []module.Relation{rel("in_zone", "domain", zone)}}
	points := func(to module.Target) {
		name.Relates = append(name.Relates, module.Relation{As: "resolves_to", To: to})
	}
	if r.Type == "CNAME" {
		// ONE WITHOUT A DOT is a name in the domain, and any other is whole.
		other := wholeName(r.Data)
		if !strings.Contains(other, ".") {
			other = within(other, zone)
		}
		target := module.Entry{At: at + ".data", Kind: "hostname", Key: other, Named: true}
		if in := zoneOf(other, zones); in != "" {
			target.Relates = []module.Relation{rel("in_zone", "domain", in)}
		}
		points(module.Target{Kind: target.Kind, Key: target.Key})
		return []module.Entry{name, target}
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(r.Data))
	if err != nil {
		return []module.Entry{name}
	}
	if behind, there := answers[ip.String()]; there {
		points(behind)
		return []module.Entry{name}
	}
	server := module.Entry{At: at + ".data", Kind: "host", Key: "addr/" + ip.String(), Says: map[string]string{"address": ip.String()}}
	points(module.Target{Kind: server.Kind, Key: server.Key})
	return []module.Entry{name, server}
}

// zoneOf is the nearest of these domains that a name is in or is, and empty for none.
func zoneOf(name string, zones []string) string {
	in := ""
	for _, z := range zones {
		if (name == z || strings.HasSuffix(name, "."+z)) && len(z) > len(in) {
			in = z
		}
	}
	return in
}

// component is one of an app's, by the repository it is built from.
type component struct {
	GitHub struct {
		Repo string `json:"repo"`
	} `json:"github"`
	GitLab struct {
		Repo string `json:"repo"`
	} `json:"gitlab"`
}

// app is one of the App Platform's. Its environment is in the same answer, and is not read.
type app struct {
	ID      string `json:"id"`
	LiveURL string `json:"live_url"`
	Spec    struct {
		Name    string `json:"name"`
		Domains []struct {
			Domain string `json:"domain"`
		} `json:"domains"`
		Services    []component `json:"services"`
		StaticSites []component `json:"static_sites"`
		Workers     []component `json:"workers"`
		Jobs        []component `json:"jobs"`
		Functions   []component `json:"functions"`
		Databases   []struct {
			Cluster    string `json:"cluster_name"`
			Production bool   `json:"production"`
		} `json:"databases"`
	} `json:"spec"`
}

func appsPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	do, _, err := atlas(ctx, run, q.Question)
	if err != nil {
		return nil, err
	}
	apps, err := list[app](ctx, do, "/v2/apps", "apps", nil, appsAPage)
	if err != nil {
		return nil, reading(err, "the apps", "app:read")
	}
	databases, err := listDatabases(ctx, do)
	if err != nil && !came(err, module.OutcomeForbidden) {
		return nil, reading(err, "the databases", "database:read")
	}
	stores := map[string]module.Target{}
	for _, d := range databases {
		if _, taken := stores[d.Name]; !taken {
			stores[d.Name] = d.target()
		}
	}
	all := []module.Entry{}
	for _, a := range apps {
		all = append(all, a.entries(stores)...)
	}
	return all, nil
}

// entries are the app as the service its name names, so that what a monitor says of a service
// of that name is said of this one, and each address it answers on.
func (a app) entries(stores map[string]module.Target) []module.Entry {
	at, s := "apps["+a.ID+"]", a.Spec
	service := module.Entry{At: at, Kind: "service", Key: s.Name, Says: map[string]string{"name": s.Name},
		Relates: []module.Relation{{As: "belongs_to", To: ours}, {As: "runs_on", To: ours}}}
	relate := func(r module.Relation) {
		if !slices.Contains(service.Relates, r) {
			service.Relates = append(service.Relates, r)
		}
	}
	var endpoints []module.Entry
	expose := func(at, address string) {
		relate(rel("exposes", "endpoint", address))
		endpoints = append(endpoints, module.Entry{At: at, Kind: "endpoint", Key: address, Relates: []module.Relation{{As: "belongs_to", To: ours}}})
	}
	if a.LiveURL != "" {
		expose(at+".live_url", strings.TrimSuffix(a.LiveURL, "/"))
	}
	for i, d := range s.Domains {
		// A name with a * is no address that anything answers on.
		if name := wholeName(d.Domain); name != "" && !strings.Contains(name, "*") {
			expose(at+".spec.domains["+strconv.Itoa(i)+"]", "https://"+name)
		}
	}
	for _, c := range slices.Concat(s.Services, s.StaticSites, s.Workers, s.Jobs, s.Functions) {
		for forge, repo := range map[string]string{"github.com/": c.GitHub.Repo, "gitlab.com/": c.GitLab.Repo} {
			if repo != "" {
				relate(rel("built_from", "repository", forge+repo))
			}
		}
	}
	for _, d := range s.Databases {
		// One that is no production database lives in the app, and is none of the team's.
		if store, there := stores[d.Cluster]; there && d.Production {
			relate(module.Relation{As: "depends_on", To: store})
		}
	}
	return append([]module.Entry{service}, endpoints...)
}
