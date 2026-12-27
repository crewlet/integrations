package main

import (
	"context"
	"net/netip"
	"net/url"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// zone is a DNS zone: a domain, or a subdomain of it.
type zone struct {
	Domain    string `json:"domain"`
	Subdomain string `json:"subdomain"`
	Project   string `json:"project_id"`
}

func (z zone) name() string { return within(z.Subdomain, wholeName(z.Domain)) }

// record is one DNS record. Its name is one in the zone, and empty for the zone itself.
type record struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Name string `json:"name"`
	Data string `json:"data"`
}

// dnsPart is every zone, and the names in it that point somewhere.
func dnsPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	const what, set = "the DNS zones", "DomainsDNSReadOnly"
	a := apiOf(run, q.Question)
	rows, err := list[zone](ctx, a, "/domain/v2beta1/dns-zones", "dns_zones", a.ours())
	if err != nil {
		return nil, cannot(err, what, set)
	}
	answers, err := a.whatAnswers(ctx)
	if err != nil {
		return nil, err
	}
	var zones []string
	all, seen := []module.Entry{}, map[string]bool{}
	for _, z := range rows {
		at := "dns_zones[" + z.name() + "]"
		zones = append(zones, z.name())
		is := module.Entry{At: at, Kind: "domain", Key: z.name()}
		if z.Project != "" {
			in := a.projectAt(z.Project)
			is.Relates = []module.Relation{{As: "served_by", To: in}, {As: "belongs_to", To: in}}
			if !seen[z.Project] {
				seen[z.Project] = true
				all = append(all, doing(at, in, "dns"))
			}
		}
		all = append(all, is)
	}
	for _, zone := range zones {
		// The others are not asked for: what a TXT record holds can be a key.
		for _, kind := range []string{"A", "AAAA", "CNAME"} {
			records, err := list[record](ctx, a, "/domain/v2beta1/dns-zones/"+url.PathEscape(zone)+"/records", "records", url.Values{"type": {kind}})
			if err != nil {
				return nil, cannot(err, what, set)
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

// whatAnswers is the server or the Load Balancer behind each public address of the
// Organization's. AN ADDRESS THAT TWO OF THEM HAVE is neither's, since a name that points at it
// says nothing of which. A key that may not list them leaves a name pointing at its address, and
// nothing else is lost.
func (a api) whatAnswers(ctx context.Context) (map[string]module.Target, error) {
	behind := map[string]module.Target{}
	add := func(key string, addresses []string) {
		for _, raw := range addresses {
			ip, err := netip.ParseAddr(raw)
			if err != nil {
				continue
			}
			to := module.Target{Kind: "host", Key: key}
			if _, taken := behind[ip.String()]; taken {
				to = module.Target{}
			}
			behind[ip.String()] = to
		}
	}
	servers, err := listServers(ctx, a)
	if err != nil && !came(err, module.OutcomeForbidden) {
		return nil, reading(err, "the servers", "InstancesReadOnly")
	}
	for _, s := range servers {
		add(s.key(), s.public())
	}
	balancers, err := listBalancers(ctx, a)
	if err != nil && !came(err, module.OutcomeForbidden) {
		return nil, reading(err, "the Load Balancers", "LoadBalancersReadOnly")
	}
	for _, b := range balancers {
		add(b.key(), b.public())
	}
	return behind, nil
}

// wholeName is a name as two are compared.
func wholeName(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

// within is a name in a zone as a whole one, and the zone for none.
func within(name, zone string) string {
	if name = wholeName(name); name == "" || name == "@" {
		return zone
	}
	return name + "." + zone
}

// entries are the name that a record gives, and what it points at.
func (r record) entries(zone string, zones []string, answers map[string]module.Target) []module.Entry {
	at := "dns_zones[" + zone + "].records[" + r.ID + "]"
	name := module.Entry{At: at, Kind: "hostname", Key: within(r.Name, zone), Relates: []module.Relation{rel("in_zone", "domain", zone)}}
	points := func(to module.Target) {
		name.Relates = append(name.Relates, module.Relation{As: "resolves_to", To: to})
	}
	if r.Type == "CNAME" {
		// ONE WITHOUT A DOT is a name in the zone, and any other is whole.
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
	if behind := answers[ip.String()]; behind.Key != "" {
		points(behind)
		return []module.Entry{name}
	}
	target := module.Entry{At: at + ".data", Kind: "host", Key: "addr/" + ip.String(), Says: map[string]string{"address": ip.String()}}
	points(module.Target{Kind: target.Kind, Key: target.Key})
	return []module.Entry{name, target}
}

// zoneOf is the nearest of these zones that a name is in or is, and empty for none.
func zoneOf(name string, zones []string) string {
	in := ""
	for _, z := range zones {
		if (name == z || strings.HasSuffix(name, "."+z)) && len(z) > len(in) {
			in = z
		}
	}
	return in
}
