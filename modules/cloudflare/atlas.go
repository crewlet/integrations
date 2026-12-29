package main

import (
	"context"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

func (a api) owner() module.Target {
	return module.Target{Kind: "vendor_account", Key: "cloudflare/" + a.account}
}

func rel(as, kind, key string) module.Relation {
	return module.Relation{As: as, To: module.Target{Kind: kind, Key: key}}
}

// pack is one certificate pack of a zone.
type pack struct {
	ID           string   `json:"id"`
	Type         string   `json:"type"`
	Status       string   `json:"status"`
	Hosts        []string `json:"hosts"`
	Primary      string   `json:"primary_certificate"`
	Certificates []struct {
		ID     string    `json:"id"`
		Issuer string    `json:"issuer"`
		Ends   time.Time `json:"expires_on,omitzero"`
	} `json:"certificates"`
}

// served is the issuer and the end of the certificate the pack serves: its primary one,
// or else the one that ends first.
func (p pack) served() (issuer string, ends time.Time) {
	for _, c := range p.Certificates {
		if c.ID != "" && c.ID == p.Primary {
			return c.Issuer, c.Ends
		}
		if !c.Ends.IsZero() && (ends.IsZero() || c.Ends.Before(ends)) {
			issuer, ends = c.Issuer, c.Ends
		}
	}
	return issuer, ends
}

// kind and state are the atlas's words for a pack's type and status.
func (p pack) kind() string {
	switch p.Type {
	case "legacy_custom", "sni_custom", "dedicated_custom":
		return "custom"
	}
	return p.Type
}

func (p pack) state() string {
	switch s := p.Status; {
	case s == "", s == "active", s == "expired":
		return s
	case strings.HasSuffix(s, "_timed_out"):
		return "failed"
	case slices.Contains([]string{"deleted", "inactive", "deactivating", "pending_deletion", "pending_cleanup"}, s):
		return "inactive"
	}
	return "pending"
}

// covers is whether the pack is good for a name: that name, or a wildcard one label
// above it.
func (p pack) covers(name string) bool {
	return slices.ContainsFunc(p.Hosts, func(h string) bool {
		h = zoneKey(h)
		rest, wild := strings.CutPrefix(h, "*.")
		label, under, _ := strings.Cut(name, ".")
		return h == name || wild && label != "" && under == rest
	})
}

// zonesPart is the account, its zones, the names in them that point somewhere, and their
// certificates.
func zonesPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	a := apiOf(run, q.Question)
	var account struct {
		Name string `json:"name"`
	}
	if err := a.get(ctx, a.of(""), nil, &account); err != nil {
		return nil, a.reading(err, "the account", accountSettings)
	}
	zones, err := a.zones(ctx)
	if err != nil {
		return nil, a.reading(err, "the account's zones", zoneRead)
	}
	slices.SortFunc(zones, func(x, y zone) int { return strings.Compare(x.Name+" "+x.ID, y.Name+" "+y.ID) })
	owner := a.owner()
	all := []module.Entry{{At: "account", Kind: owner.Kind, Key: owner.Key, Says: map[string]string{"account_name": account.Name}}}
	for _, z := range zones {
		all = append(all, module.Entry{At: "zones[" + z.ID + "]", Kind: "domain", Key: zoneKey(z.Name),
			Relates: []module.Relation{{As: "served_by", To: owner}, {As: "belongs_to", To: owner}}})
	}
	for _, z := range zones {
		names, err := a.names(ctx, z, zones, owner)
		if err != nil {
			return nil, err
		}
		packs, err := list[pack](ctx, a, "/zones/"+url.PathEscape(z.ID)+"/ssl/certificate_packs", url.Values{"status": {"all"}}, aPage)
		if err != nil {
			return nil, a.reading(err, "the certificates of "+z.Name, permission{shown: "SSL and Certificates: Read"})
		}
		for _, p := range packs {
			cert := p.entry(z, owner)
			for i := range names {
				if names[i].Kind == "hostname" && !names[i].Named && p.covers(names[i].Key) {
					names[i].Relates = append(names[i].Relates, rel("secured_by", cert.Kind, cert.Key))
				}
			}
			all = append(all, cert)
			// A FACT HAS ONE VALUE IN AN ENTRY, so each name it covers is a line of its own.
			for i, host := range p.Hosts {
				all = append(all, module.Entry{At: cert.At + ".hosts[" + strconv.Itoa(i) + "]", Kind: cert.Kind, Key: cert.Key,
					Says: map[string]string{"covers": host}})
			}
		}
		all = append(all, names...)
	}
	return all, nil
}

// names are what a zone's A, AAAA and CNAME records say. The others are not asked for:
// what a TXT record holds can be a key.
func (a api) names(ctx context.Context, z zone, zones []zone, owner module.Target) ([]module.Entry, error) {
	var out []module.Entry
	for _, kind := range []string{"A", "AAAA", "CNAME"} {
		records, err := list[record](ctx, a, "/zones/"+url.PathEscape(z.ID)+"/dns_records", url.Values{"type": {kind}}, recordsAPage)
		if err != nil {
			return nil, a.reading(err, "the records of "+z.Name, dnsRead)
		}
		for _, r := range records {
			if r.Type != kind || r.Content == "" {
				continue
			}
			at := "zones[" + z.ID + "].dns_records[" + r.ID + "]"
			name := module.Entry{At: at, Kind: "hostname", Key: strings.ToLower(r.Name), Relates: []module.Relation{rel("in_zone", "domain", zoneKey(z.Name))}}
			if r.Proxied {
				name.Relates = append(name.Relates, module.Relation{As: "fronted_by", To: owner})
			}
			points := module.Entry{At: at + ".content", Kind: "host", Key: "addr/" + address(r.Content), Says: map[string]string{"address": r.Content}}
			if kind == "CNAME" {
				points = module.Entry{At: at + ".content", Kind: "hostname", Key: zoneKey(r.Content), Named: true}
				if in := zoneOf(points.Key, zones); in != "" {
					points.Relates = []module.Relation{rel("in_zone", "domain", in)}
				}
			}
			name.Relates = append(name.Relates, rel("resolves_to", points.Kind, points.Key))
			out = append(out, name, points)
		}
	}
	return out, nil
}

// address is an IP address as the atlas writes one, however Cloudflare did.
func address(text string) string {
	if ip, err := netip.ParseAddr(text); err == nil {
		return ip.String()
	}
	return text
}

// zoneOf is the nearest of these zones that a name is in, and empty for none.
func zoneOf(name string, zones []zone) string {
	in := ""
	for _, z := range zones {
		if k := zoneKey(z.Name); strings.HasSuffix(name, "."+k) && len(k) > len(in) {
			in = k
		}
	}
	return in
}

func (p pack) entry(z zone, owner module.Target) module.Entry {
	says := map[string]string{"certificate_type": p.kind(), "validity": p.state()}
	issuer, ends := p.served()
	if says["issuer"] = issuer; !ends.IsZero() {
		says["expires"] = ends.UTC().Format(time.RFC3339)
	}
	return module.Entry{At: "zones[" + z.ID + "].certificate_packs[" + p.ID + "]", Kind: "certificate", Key: "cloudflare/" + p.ID, Says: says,
		Relates: []module.Relation{rel("in_zone", "domain", zoneKey(z.Name)), {As: "belongs_to", To: owner}}}
}

// named is one row of a listing behind a permission of its own. NOTHING ELSE OF A ROW IS
// READ: a Pages project's has its environment.
type named struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// things are a listing's rows as entries of one kind, each by the name that Cloudflare
// has for it.
func (a api) things(rows []named, at, kind, under, as string) []module.Entry {
	var out []module.Entry
	for i, r := range rows {
		out = append(out, module.Entry{At: at + "[" + strconv.Itoa(i) + "]", Kind: kind, Key: "cloudflare/" + under + "/" + module.KeySegment(r.ID),
			Says: map[string]string{"name": r.Name}, Relates: []module.Relation{{As: as, To: a.owner()}}})
	}
	return out
}

func workersPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	a := apiOf(run, q.Question)
	var rows []named // all of them in one answer
	if err := a.get(ctx, a.of("/workers/scripts"), nil, &rows); err != nil {
		return nil, a.reading(err, "the account's Workers", atlasPermissions[0].permission)
	}
	for i := range rows {
		rows[i].Name = rows[i].ID
	}
	return a.things(rows, "workers.scripts", "workload", "workers", "runs_on"), nil
}

func pagesPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	a := apiOf(run, q.Question)
	rows, err := list[named](ctx, a, a.of("/pages/projects"), nil, pagesAPage)
	if err != nil {
		return nil, a.reading(err, "the account's Pages projects", atlasPermissions[1].permission)
	}
	for i := range rows {
		rows[i].ID = rows[i].Name // which is what an address has
	}
	return a.things(rows, "pages.projects", "workload", "pages", "runs_on"), nil
}

func tunnelsPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	a := apiOf(run, q.Question)
	rows, err := list[named](ctx, a, a.of("/cfd_tunnel"), url.Values{"is_deleted": {"false"}}, aPage)
	if err != nil {
		return nil, a.reading(err, "the account's Tunnels", atlasPermissions[3].permission)
	}
	return a.things(rows, "tunnels", "workload", "tunnels", "runs_on"), nil
}

// bucketsPart reads the one listing that goes on from a cursor.
func bucketsPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	a := apiOf(run, q.Question)
	var rows []named
	query := url.Values{"per_page": {"1000"}}
	for range maxPages {
		var got struct {
			Buckets []named `json:"buckets"`
		}
		of, err := a.do(ctx, "GET", a.of("/r2/buckets"), query, nil, &got)
		if err != nil {
			return nil, a.reading(err, "the account's R2 buckets", atlasPermissions[2].permission)
		}
		for _, b := range got.Buckets {
			rows = append(rows, named{ID: b.Name, Name: b.Name})
		}
		if of.Cursor == "" || len(got.Buckets) == 0 {
			return a.things(rows, "r2.buckets", "bucket", "r2", "belongs_to"), nil
		}
		query.Set("cursor", of.Cursor)
	}
	return nil, unending("/r2/buckets", len(rows))
}
