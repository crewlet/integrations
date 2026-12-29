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

type row = map[string]any

// stocked is a team with one or two of everything. Each answer has a secret or somebody's
// words beside what the atlas wants of it.
func stocked(t *testing.T) *ocean {
	o := newOcean(t)
	o.rows = map[string][]any{
		"/v2/droplets": {
			row{"id": 7, "name": "web 1", "region": row{"slug": "fra1", "name": "Frankfurt 1"}, "user_data": "a-secret",
				"networks": row{"v4": []row{{"ip_address": "198.51.100.7", "type": "public"}, {"ip_address": "10.0.0.7", "type": "private"}}, "v6": []row{{"ip_address": "2001:DB8:0::7"}}}},
		},
		"/v2/kubernetes/clusters": {row{"id": "k1", "name": "prod", "region": "ams3", "endpoint": "https://k1.example.com", "token": "a-secret"}},
		"/v2/databases": {
			row{"id": "d1", "name": "orders", "engine": "pg", "version": "17", "region": "fra1", "connection": row{"password": "a-secret"}},
			row{"id": "d2", "name": "events", "engine": "kafka", "version": "3.8", "region": "fra1"},
			row{"id": "d3", "name": "odd", "engine": "something-new", "version": "1", "region": "fra1"},
		},
		"/v2/load_balancers": {row{"id": "b1", "name": "front", "ip": "198.51.100.8", "ipv6": "", "region": row{"slug": "fra1"}}},
		"/v2/domains":        {row{"name": "example.com", "zone_file": "a-secret"}, row{"name": "shop.example.com"}},
		"/v2/domains/example.com/records A": {
			row{"id": 1, "type": "A", "name": "@", "data": "198.51.100.8"},
			row{"id": 2, "type": "A", "name": "web", "data": "198.51.100.7"},
			row{"id": 3, "type": "A", "name": "old", "data": "203.0.113.9"},
			row{"id": 4, "type": "A", "name": "inside", "data": "10.0.0.7"},
			row{"id": 11, "type": "A", "name": "Whole.example.com.", "data": "198.51.100.7"},
			row{"id": 9, "type": "TXT", "name": "@", "data": "a-secret"},
		},
		"/v2/domains/example.com/records TXT":  {row{"id": 12, "type": "TXT", "name": "_key", "data": "a-secret"}},
		"/v2/domains/example.com/records AAAA": {row{"id": 5, "type": "AAAA", "name": "web", "data": "2001:db8::7"}},
		"/v2/domains/example.com/records CNAME": {
			row{"id": 6, "type": "CNAME", "name": "www", "data": "@"},
			row{"id": 7, "type": "CNAME", "name": "docs", "data": "pages.example.net."},
			row{"id": 8, "type": "CNAME", "name": "buy", "data": "eu.shop.example.com"},
			row{"id": 10, "type": "CNAME", "name": "*.old", "data": "old"},
		},
		"/v2/apps": {
			row{"id": "a1", "live_url": "https://shop-x1.ondigitalocean.app/", "spec": row{"name": "shop", "envs": []row{{"key": "KEY", "value": "a-secret"}},
				"domains":  []row{{"domain": "Shop.example.com"}, {"domain": "*.shop.example.com"}},
				"services": []row{{"github": row{"repo": "acme/shop"}}, {"github": row{"repo": "acme/shop"}}}, "workers": []row{{"gitlab": row{"repo": "acme/tools/mailer"}}},
				"databases": []row{{"cluster_name": "orders", "production": true}, {"cluster_name": "events", "production": false}, {"cluster_name": "gone", "production": true}}}},
			row{"id": "a2", "spec": row{"name": "job"}},
		},
		"/v2/projects":              {row{"id": "p1"}, row{"id": "p2"}},
		"/v2/projects/p1/resources": {row{"urn": "do:space:media"}, row{"urn": "do:droplet:7"}},
		"/v2/projects/p2/resources": {row{"urn": "do:space:back.ups"}},
	}
	return o
}

// TestTheAtlasHasWhatTheTeamRuns, and nothing else of what DigitalOcean answers.
func TestTheAtlasHasWhatTheTeamRuns(t *testing.T) {
	const us = "vendor_account digitalocean/example-team"
	for part, want := range map[string][]string{
		"team": {us, us + " account_name=Example Team"},
		"droplets": {
			"host digitalocean/droplet/7", "host digitalocean/droplet/7 address=10.0.0.7", "host digitalocean/droplet/7 address=198.51.100.7",
			"host digitalocean/droplet/7 address=2001:db8::7", "host digitalocean/droplet/7 belongs_to " + us, "host digitalocean/droplet/7 name=web 1", "host digitalocean/droplet/7 region=fra1",
		},
		"clusters": {"host digitalocean/kubernetes/k1", "host digitalocean/kubernetes/k1 belongs_to " + us, "host digitalocean/kubernetes/k1 name=prod", "host digitalocean/kubernetes/k1 region=ams3"},
		"balancers": {"host digitalocean/load-balancer/b1", "host digitalocean/load-balancer/b1 address=198.51.100.8", "host digitalocean/load-balancer/b1 belongs_to " + us,
			"host digitalocean/load-balancer/b1 name=front", "host digitalocean/load-balancer/b1 region=fra1"},
		"databases": {
			"datastore digitalocean/database/d1", "datastore digitalocean/database/d1 belongs_to " + us, "datastore digitalocean/database/d1 engine=postgres",
			"datastore digitalocean/database/d1 engine_version=17", "datastore digitalocean/database/d1 name=orders", "datastore digitalocean/database/d1 region=fra1", "datastore digitalocean/database/d1 runs_on " + us,
			"datastore digitalocean/database/d3", "datastore digitalocean/database/d3 belongs_to " + us, "datastore digitalocean/database/d3 engine=other",
			"datastore digitalocean/database/d3 engine_version=1", "datastore digitalocean/database/d3 name=odd", "datastore digitalocean/database/d3 region=fra1", "datastore digitalocean/database/d3 runs_on " + us,
			"queue digitalocean/database/d2", "queue digitalocean/database/d2 belongs_to " + us, "queue digitalocean/database/d2 engine=kafka",
			"queue digitalocean/database/d2 engine_version=3.8", "queue digitalocean/database/d2 name=events", "queue digitalocean/database/d2 region=fra1", "queue digitalocean/database/d2 runs_on " + us,
		},
		"buckets": {"bucket digitalocean/space/back.ups", "bucket digitalocean/space/back.ups belongs_to " + us, "bucket digitalocean/space/back.ups name=back.ups",
			"bucket digitalocean/space/media", "bucket digitalocean/space/media belongs_to " + us, "bucket digitalocean/space/media name=media"},
		"domains": {
			"domain example.com", "domain example.com belongs_to " + us, "domain example.com served_by " + us,
			"domain shop.example.com", "domain shop.example.com belongs_to " + us, "domain shop.example.com served_by " + us,
			"host addr/10.0.0.7", "host addr/10.0.0.7 address=10.0.0.7", "host addr/203.0.113.9", "host addr/203.0.113.9 address=203.0.113.9",
			"hostname *.old.example.com", "hostname *.old.example.com in_zone domain example.com", "hostname *.old.example.com resolves_to hostname old.example.com",
			"hostname buy.example.com", "hostname buy.example.com in_zone domain example.com", "hostname buy.example.com resolves_to hostname eu.shop.example.com",
			"hostname docs.example.com", "hostname docs.example.com in_zone domain example.com", "hostname docs.example.com resolves_to hostname pages.example.net",
			"hostname eu.shop.example.com in_zone domain shop.example.com",
			"hostname example.com", "hostname example.com in_zone domain example.com", "hostname example.com resolves_to host digitalocean/load-balancer/b1",
			"hostname inside.example.com", "hostname inside.example.com in_zone domain example.com", "hostname inside.example.com resolves_to host addr/10.0.0.7",
			"hostname old.example.com", "hostname old.example.com in_zone domain example.com", "hostname old.example.com resolves_to host addr/203.0.113.9",
			"hostname web.example.com", "hostname web.example.com in_zone domain example.com", "hostname web.example.com resolves_to host digitalocean/droplet/7",
			"hostname whole.example.com", "hostname whole.example.com in_zone domain example.com", "hostname whole.example.com resolves_to host digitalocean/droplet/7",
			"hostname www.example.com", "hostname www.example.com in_zone domain example.com", "hostname www.example.com resolves_to hostname example.com",
		},
		"apps": {
			"endpoint https://shop-x1.ondigitalocean.app", "endpoint https://shop-x1.ondigitalocean.app belongs_to " + us,
			"endpoint https://shop.example.com", "endpoint https://shop.example.com belongs_to " + us,
			"service job", "service job belongs_to " + us, "service job name=job", "service job runs_on " + us,
			"service shop", "service shop belongs_to " + us, "service shop built_from repository github.com/acme/shop", "service shop built_from repository gitlab.com/acme/tools/mailer",
			"service shop depends_on datastore digitalocean/database/d1", "service shop exposes endpoint https://shop-x1.ondigitalocean.app",
			"service shop exposes endpoint https://shop.example.com", "service shop name=shop", "service shop runs_on " + us,
		},
	} {
		got, err := connected(t, stocked(t)).Atlas(part)
		if err != nil {
			t.Errorf("%s: %v", part, err)
			continue
		}
		slices.Sort(want)
		if all := lines(got); !slices.Equal(all, want) {
			t.Errorf("%s has\n%s\nwant\n%s", part, strings.Join(all, "\n"), strings.Join(want, "\n"))
		}
	}
}

// TestAListingIsReadToItsEnd, page by page, and one without an end is no shorter one.
func TestAListingIsReadToItsEnd(t *testing.T) {
	o := newOcean(t)
	for i := range 41 {
		o.rows["/v2/apps"] = append(o.rows["/v2/apps"], row{"id": string(rune('a' + i)), "spec": row{"name": "app-" + strings.Repeat("x", i%20+1) + strings.Repeat("y", i/20)}})
	}
	got, err := connected(t, o).Atlas("apps")
	if err != nil || len(got) != 41 {
		t.Errorf("it has %d of 41 apps, %v", len(got), err)
	}
	o.endless = true
	got, err = connected(t, o).Atlas("apps")
	if many, ok := errors.AsType[module.TooMany](err); !ok || many != 41 {
		t.Errorf("without an end: %d apps, %v", len(got), err)
	}
}

// TestAPartWithoutItsScopeIsNotRead, and the others are. What a second listing would add to a
// part is left out without its scope, and fails the part where DigitalOcean is away.
func TestAPartWithoutItsScopeIsNotRead(t *testing.T) {
	for part, scope := range map[string]string{"droplets": "droplet:read", "clusters": "kubernetes:read", "databases": "database:read",
		"balancers": "load_balancer:read", "domains": "domain:read", "apps": "app:read", "buckets": "project:read"} {
		o := stocked(t)
		o.tokens[atlasToken].scopes = slices.DeleteFunc(o.tokens[atlasToken].scopes, func(s string) bool { return s == scope })
		engine := connected(t, o)
		if got, err := engine.Atlas(part); err == nil || !strings.Contains(err.Error(), "The atlas's token lacks "+scope) {
			t.Errorf("%s without %s: %v, %v", part, scope, lines(got), err)
		}
		if _, err := engine.Atlas("team"); err != nil {
			t.Errorf("without %s the team is not read: %v", scope, err)
		}
	}
	for listing, c := range map[string]struct{ part, scope, with, without string }{
		"droplets":       {"domains", "droplet:read", "hostname web.example.com resolves_to host digitalocean/droplet/7", "hostname web.example.com resolves_to host addr/198.51.100.7"},
		"load_balancers": {"domains", "load_balancer:read", "hostname example.com resolves_to host digitalocean/load-balancer/b1", "hostname example.com resolves_to host addr/198.51.100.8"},
		"databases":      {"apps", "database:read", "service shop depends_on datastore digitalocean/database/d1", "service shop exposes endpoint https://shop.example.com"},
	} {
		o := stocked(t)
		o.tokens[atlasToken].scopes = slices.DeleteFunc(o.tokens[atlasToken].scopes, func(s string) bool { return s == c.scope })
		got, err := connected(t, o).Atlas(c.part)
		if all := lines(got); err != nil || slices.Contains(all, c.with) || !slices.Contains(all, c.without) {
			t.Errorf("%s without %s: %v\n%s", c.part, c.scope, err, strings.Join(all, "\n"))
		}
		o = stocked(t)
		o.answers["GET /v2/"+listing] = http.StatusBadGateway
		if got, err := connected(t, o).Atlas(c.part); err == nil {
			t.Errorf("%s while DigitalOcean gives no %s: %s", c.part, listing, strings.Join(lines(got), "\n"))
		}
	}
}
