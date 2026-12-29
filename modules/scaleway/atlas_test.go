package main

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// lines are entries as text, each fact and each relation one line.
func lines(of []module.Entry) []string {
	var out []string
	for _, e := range of {
		name := e.Kind + " " + e.Key
		if !e.Named {
			out = append(out, name)
		}
		for f, v := range e.Says {
			if v != "" {
				out = append(out, name+" "+f+"="+v)
			}
		}
		for _, r := range e.Relates {
			out = append(out, name+" "+r.As+" "+r.To.Kind+" "+r.To.Key)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

const (
	mainAt = "vendor_account scaleway/" + org
	shopAt = "vendor_account scaleway/" + shop
)

// furnished has something of every product.
func furnished(t *testing.T) *desk {
	d := newDesk(t)
	sets := slices.Clone(needed)
	for _, p := range forAtlas {
		sets = append(sets, p.set)
	}
	d.s.holds(rule{Sets: sets, Organization: org})
	type row = map[string]any
	for path, rows := range map[string][]row{
		"/instance/v1/zones/fr-par-1/servers": {
			{"id": "s1", "name": "web 1", "project": shop, "zone": "fr-par-1", "public_ip": row{"address": "192.0.2.1"}, "private_ip": "10.0.0.7",
				"public_ips": []row{{"address": "192.0.2.1"}, {"address": "2001:db8::1"}}, "admin_password_encrypted_value": "somebody's"},
			{"id": "s2", "name": "twin", "project": org, "zone": "fr-par-1", "public_ips": []row{{"address": "192.0.2.9"}}},
		},
		"/instance/v1/zones/it-mil-1/servers": {{"id": "s3", "name": "twin", "project": org, "zone": "it-mil-1", "public_ips": []row{{"address": "192.0.2.9"}}}},
		"/k8s/v1/regions/nl-ams/clusters":     {{"id": "k1", "name": "main", "project_id": shop, "region": "nl-ams", "cluster_url": "https://k1.example.com"}},
		"/lb/v1/zones/pl-waw-3/lbs":           {{"id": "l1", "name": "front", "project_id": shop, "zone": "pl-waw-3", "ip": []row{{"ip_address": "192.0.2.2"}}}},
		"/rdb/v1/regions/fr-par/instances": {
			{"id": "d1", "name": "orders", "project_id": shop, "region": "fr-par", "engine": "PostgreSQL-15", "endpoint": row{"ip": "192.0.2.77"}},
			{"id": "d2", "name": "old", "project_id": shop, "region": "fr-par", "engine": "MySQL-8"},
			{"id": "d3", "name": "odd", "project_id": shop, "region": "fr-par", "engine": "Other-1"},
		},
		"/redis/v1/zones/fr-par-1/clusters":             {{"id": "r1", "name": "cache", "project_id": org, "zone": "fr-par-1", "version": "7.2.5"}},
		"/containers/v1beta1/regions/fr-par/namespaces": {{"id": "n1", "project_id": shop}},
		"/containers/v1beta1/regions/fr-par/containers": {{"id": "c1", "name": "mailer", "namespace_id": "n1", "environment_variables": row{"KEY": "somebody's"}}},
		"/functions/v1beta1/regions/fr-par/namespaces":  {{"id": "n2", "project_id": org}},
		"/functions/v1beta1/regions/fr-par/functions":   {{"id": "f1", "name": "resize", "namespace_id": "n2"}, {"id": "f2", "name": "stray", "namespace_id": "n9"}},
		"/domain/v2beta1/dns-zones":                     {{"domain": "example.com", "subdomain": "", "project_id": shop}, {"domain": "example.com", "subdomain": "eu", "project_id": shop}},
		"/domain/v2beta1/dns-zones/example.com/records": {
			{"id": "1", "type": "A", "name": "", "data": "192.0.2.1"},
			{"id": "2", "type": "A", "name": "www", "data": "192.0.2.2"},
			{"id": "3", "type": "A", "name": "twins", "data": "192.0.2.9"},
			{"id": "4", "type": "CNAME", "name": "shop", "data": "Store.example.org."},
			{"id": "5", "type": "CNAME", "name": "old", "data": "www"},
			{"id": "6", "type": "TXT", "name": "_key", "data": "a-key-of-somebodys"},
		},
		"/domain/v2beta1/dns-zones/eu.example.com/records": {{"id": "7", "type": "AAAA", "name": "www", "data": "2001:db8::1"}, {"id": "8", "type": "CNAME", "name": "a", "data": "b.eu.example.com."}},
	} {
		d.s.rows[path] = rows
	}
	d.s.buckets[shop+" fr-par"], d.s.buckets[org+" fr-par"], d.s.buckets[shop+" pl-waw"] = []string{"assets", "logs"}, []string{"backups"}, []string{"assets"}
	return d
}

// TestTheAtlasHasWhatTheProjectsHold, each thing in its project, and nothing of what stands
// beside it in Scaleway's answers.
func TestTheAtlasHasWhatTheProjectsHold(t *testing.T) {
	d := furnished(t)
	for part, want := range map[string][]string{
		"projects": {
			"vendor_account scaleway/" + backend, "vendor_account scaleway/" + backend + " account_name=Backend", "vendor_account scaleway/" + backend + " account_ref=" + backend, "vendor_account scaleway/" + backend + " name=Backend",
			shopAt, shopAt + " account_name=Shop", shopAt + " account_ref=" + shop, shopAt + " name=Shop",
		},
		"servers": {
			"host scaleway/instances/s1", "host scaleway/instances/s1 address=10.0.0.7", "host scaleway/instances/s1 address=192.0.2.1", "host scaleway/instances/s1 address=2001:db8::1",
			"host scaleway/instances/s1 belongs_to " + shopAt, "host scaleway/instances/s1 name=web 1", "host scaleway/instances/s1 region=fr-par-1",
			"host scaleway/instances/s2", "host scaleway/instances/s2 address=192.0.2.9", "host scaleway/instances/s2 belongs_to " + mainAt, "host scaleway/instances/s2 name=twin", "host scaleway/instances/s2 region=fr-par-1",
			"host scaleway/instances/s3", "host scaleway/instances/s3 address=192.0.2.9", "host scaleway/instances/s3 belongs_to " + mainAt, "host scaleway/instances/s3 name=twin", "host scaleway/instances/s3 region=it-mil-1",
		},
		"clusters": {"host scaleway/kubernetes/k1", "host scaleway/kubernetes/k1 belongs_to " + shopAt, "host scaleway/kubernetes/k1 name=main", "host scaleway/kubernetes/k1 region=nl-ams"},
		"balancers": {"host scaleway/load-balancers/l1", "host scaleway/load-balancers/l1 address=192.0.2.2", "host scaleway/load-balancers/l1 belongs_to " + shopAt,
			"host scaleway/load-balancers/l1 name=front", "host scaleway/load-balancers/l1 region=pl-waw-3"},
		"databases": {
			"datastore scaleway/databases/d1", "datastore scaleway/databases/d1 belongs_to " + shopAt, "datastore scaleway/databases/d1 engine=postgres", "datastore scaleway/databases/d1 engine_version=15",
			"datastore scaleway/databases/d1 name=orders", "datastore scaleway/databases/d1 region=fr-par", "datastore scaleway/databases/d1 runs_on " + shopAt,
			"datastore scaleway/databases/d2", "datastore scaleway/databases/d2 belongs_to " + shopAt, "datastore scaleway/databases/d2 engine=mysql", "datastore scaleway/databases/d2 engine_version=8",
			"datastore scaleway/databases/d2 name=old", "datastore scaleway/databases/d2 region=fr-par", "datastore scaleway/databases/d2 runs_on " + shopAt,
			"datastore scaleway/databases/d3", "datastore scaleway/databases/d3 belongs_to " + shopAt, "datastore scaleway/databases/d3 engine=other",
			"datastore scaleway/databases/d3 name=odd", "datastore scaleway/databases/d3 region=fr-par", "datastore scaleway/databases/d3 runs_on " + shopAt,
		},
		"redis": {"datastore scaleway/redis/r1", "datastore scaleway/redis/r1 belongs_to " + mainAt, "datastore scaleway/redis/r1 engine=redis",
			"datastore scaleway/redis/r1 engine_version=7.2.5", "datastore scaleway/redis/r1 name=cache", "datastore scaleway/redis/r1 region=fr-par-1", "datastore scaleway/redis/r1 runs_on " + mainAt},
		"buckets": {
			"bucket scaleway/buckets/fr-par/assets", "bucket scaleway/buckets/fr-par/assets belongs_to " + shopAt, "bucket scaleway/buckets/fr-par/assets name=assets", "bucket scaleway/buckets/fr-par/assets region=fr-par",
			"bucket scaleway/buckets/fr-par/backups", "bucket scaleway/buckets/fr-par/backups belongs_to " + mainAt, "bucket scaleway/buckets/fr-par/backups name=backups", "bucket scaleway/buckets/fr-par/backups region=fr-par",
			"bucket scaleway/buckets/fr-par/logs", "bucket scaleway/buckets/fr-par/logs belongs_to " + shopAt, "bucket scaleway/buckets/fr-par/logs name=logs", "bucket scaleway/buckets/fr-par/logs region=fr-par",
			"bucket scaleway/buckets/pl-waw/assets", "bucket scaleway/buckets/pl-waw/assets belongs_to " + shopAt, "bucket scaleway/buckets/pl-waw/assets name=assets", "bucket scaleway/buckets/pl-waw/assets region=pl-waw",
		},
		"containers": {"workload scaleway/containers/c1", "workload scaleway/containers/c1 name=mailer", "workload scaleway/containers/c1 runs_on " + shopAt},
		"functions": {"workload scaleway/functions/f1", "workload scaleway/functions/f1 name=resize", "workload scaleway/functions/f1 runs_on " + mainAt,
			"workload scaleway/functions/f2", "workload scaleway/functions/f2 name=stray"},
		"dns": {
			"domain example.com", "domain example.com belongs_to " + shopAt, "domain example.com served_by " + shopAt,
			"domain eu.example.com", "domain eu.example.com belongs_to " + shopAt, "domain eu.example.com served_by " + shopAt,
			"hostname example.com", "hostname example.com in_zone domain example.com", "hostname example.com resolves_to host scaleway/instances/s1",
			"hostname www.example.com", "hostname www.example.com in_zone domain example.com", "hostname www.example.com resolves_to host scaleway/load-balancers/l1",
			// Two servers have this address, so it is neither's.
			"hostname twins.example.com", "hostname twins.example.com in_zone domain example.com", "hostname twins.example.com resolves_to host addr/192.0.2.9", "host addr/192.0.2.9", "host addr/192.0.2.9 address=192.0.2.9",
			"hostname shop.example.com", "hostname shop.example.com in_zone domain example.com", "hostname shop.example.com resolves_to hostname store.example.org",
			"hostname old.example.com", "hostname old.example.com in_zone domain example.com", "hostname old.example.com resolves_to hostname www.example.com",
			"hostname www.eu.example.com", "hostname www.eu.example.com in_zone domain eu.example.com", "hostname www.eu.example.com resolves_to host scaleway/instances/s1",
			"hostname a.eu.example.com", "hostname a.eu.example.com in_zone domain eu.example.com", "hostname a.eu.example.com resolves_to hostname b.eu.example.com", "hostname b.eu.example.com in_zone domain eu.example.com",
		},
	} {
		got, err := d.Atlas(part)
		if err != nil {
			t.Errorf("%s: %v", part, err)
			continue
		}
		slices.Sort(want)
		if have := lines(got.Entries); !slices.Equal(have, want) {
			t.Errorf("%s has\n%s\nwant\n%s", part, strings.Join(have, "\n"), strings.Join(want, "\n"))
		}
	}
	if done := d.s.did(); len(done) != 0 {
		t.Errorf("reading it did %q", done)
	}
}

// TestAPartWithoutItsSetIsNotRead, says which set it is, and the others are read.
func TestAPartWithoutItsSetIsNotRead(t *testing.T) {
	parts := map[string]string{"servers": "InstancesReadOnly", "clusters": "KubernetesReadOnly", "balancers": "LoadBalancersReadOnly", "databases": "RelationalDatabasesReadOnly",
		"redis": "RedisReadOnly", "buckets": "ObjectStorageBucketsRead", "dns": "DomainsDNSReadOnly", "containers": "ContainersReadOnly", "functions": "FunctionsReadOnly"}
	d := furnished(t)
	whole := d.s.policies["pol-company"].rules[0].Sets
	for part, set := range parts {
		d.s.holds(rule{Sets: slices.DeleteFunc(slices.Clone(whole), func(s string) bool { return s == set }), Organization: org})
		_, err := d.Atlas(part)
		refusedWith(t, err, "lacks "+set)
		for other := range parts {
			if got, err := d.Atlas(other); other != part && (err != nil || len(got.Entries) == 0) {
				t.Errorf("without %s the part %s comes to %d entries, %v", set, other, len(got.Entries), err)
			}
		}
	}
	d.s.holds(rule{Sets: []string{"DomainsDNSReadOnly"}, Organization: org})
	got, err := d.Atlas("dns")
	if have := lines(got.Entries); err != nil || !slices.Contains(have, "hostname www.example.com resolves_to host addr/192.0.2.2") {
		t.Errorf("with nothing that says whose an address is, it is %q, %v", have, err)
	}
}

// TestAPartIsReadWholeOrNotAtAll: over many pages, and never as far as it came.
func TestAPartIsReadWholeOrNotAtAll(t *testing.T) {
	d := furnished(t)
	var many []map[string]any
	for i := range 120 {
		many = append(many, map[string]any{"id": "m" + strings.Repeat("x", i), "name": "one", "project": shop, "project_id": shop})
	}
	paths := map[string]string{"servers": "/instance/v1/zones/fr-par-2/servers", "clusters": "/k8s/v1/regions/pl-waw/clusters"}
	for part, path := range paths {
		before, err := d.Atlas(part)
		if err != nil {
			t.Fatal(err)
		}
		d.s.rows[path] = many
		if got, err := d.Atlas(part); err != nil || len(got.Entries) != len(before.Entries)+len(many) {
			t.Errorf("%s: of %d more there are %d, %v", part, len(many), len(got.Entries)-len(before.Entries), err)
		}
		d.s.answers["GET "+path] = answer{status: http.StatusBadGateway, body: "oops"}
		if got, err := d.Atlas(part); err == nil {
			t.Errorf("%s: one place that is down leaves %d", part, len(got.Entries))
		}
		delete(d.s.answers, "GET "+path)
	}
	d.s.endless = true
	for part := range paths {
		_, err := d.Atlas(part)
		if many, ok := errors.AsType[module.TooMany](err); !ok || many != maxPages*aPage {
			t.Errorf("%s: a list without an end comes to %v", part, err)
		}
	}
}

// TestTheBucketsAreReadWholeOrNotAtAll: where one project's in one region can't be read, or the
// projects can't, none are, and the atlas keeps what it had.
func TestTheBucketsAreReadWholeOrNotAtAll(t *testing.T) {
	for body, c := range map[string]struct {
		status int
		want   string
	}{
		"<Error><Code>SlowDown</Code><Message>Please reduce your request rate.</Message></Error>": {http.StatusBadRequest, "Please reduce your request rate."},
		"<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>":                {http.StatusForbidden, "lacks ObjectStorageBucketsRead"},
		"<html>somebody else's</html>":                       {http.StatusOK, "reading the buckets of nl-ams"},
		"<ListAllMyBucketsResult><Buckets><Bucket><Name>cut": {http.StatusOK, "reading the buckets of nl-ams"},
	} {
		d := furnished(t)
		d.s.answers["GET s3 "+backend+" nl-ams"] = answer{status: c.status, body: body}
		if got, err := d.Atlas("buckets"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%.30s leaves %d, %v, want %q", body, len(got.Entries), err, c.want)
		}
	}
	d := furnished(t)
	d.s.answers["GET /account/v3/projects"] = answer{status: http.StatusForbidden, body: "{}"}
	_, err := d.Atlas("buckets")
	refusedWith(t, err, "does not let the company's API key read the Organization's projects")
}
