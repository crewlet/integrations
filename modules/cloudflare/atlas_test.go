package main

import (
	"encoding/json"
	"fmt"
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

func row(id, kind, name, content string, proxied bool) map[string]any {
	return map[string]any{"id": id, "type": kind, "name": name, "content": content, "proxied": proxied, "comment": "a word of its author's"}
}

// TestTheAtlasHasEveryNameThatPointsSomewhere, with who stands in front of it and which
// certificate secures it, and nothing of any other record.
func TestTheAtlasHasEveryNameThatPointsSomewhere(t *testing.T) {
	d := newDesk(t)
	d.c.records["z1"] = []map[string]any{
		row("r1", "A", "www.example.com", "192.0.2.1", true),
		row("r2", "CNAME", "shop.example.com", "store.example.org", false),
		row("r5", "AAAA", "a.b.example.com", "2001:DB8:0::1", false),
		row("r3", "TXT", "example.com", "a-key-of-somebodys", false),
		row("r4", "MX", "example.com", "mail.example.net", false),
	}
	d.c.packs["z1"] = []map[string]any{{"id": "p1", "type": "universal", "status": "active", "hosts": []string{"example.com", "*.example.com"},
		"certificates": []map[string]any{{"id": "c1", "issuer": "Acme CA", "expires_on": "2027-03-01T00:00:00Z"}}}}
	got, err := d.Atlas("zones")
	if err != nil {
		t.Fatal(err)
	}
	at := "vendor_account cloudflare/" + account
	want := []string{
		at, at + " account_name=Acme",
		"certificate cloudflare/p1", "certificate cloudflare/p1 belongs_to " + at, "certificate cloudflare/p1 certificate_type=universal",
		"certificate cloudflare/p1 covers=*.example.com", "certificate cloudflare/p1 covers=example.com", "certificate cloudflare/p1 expires=2027-03-01T00:00:00Z",
		"certificate cloudflare/p1 in_zone domain example.com", "certificate cloudflare/p1 issuer=Acme CA", "certificate cloudflare/p1 validity=active",
		"domain example.com", "domain example.com belongs_to " + at, "domain example.com served_by " + at,
		"domain example.org", "domain example.org belongs_to " + at, "domain example.org served_by " + at,
		"host addr/192.0.2.1", "host addr/192.0.2.1 address=192.0.2.1",
		"host addr/2001:db8::1", "host addr/2001:db8::1 address=2001:DB8:0::1",
		"hostname a.b.example.com", "hostname a.b.example.com in_zone domain example.com", "hostname a.b.example.com resolves_to host addr/2001:db8::1",
		"hostname shop.example.com", "hostname shop.example.com in_zone domain example.com",
		"hostname shop.example.com resolves_to hostname store.example.org", "hostname shop.example.com secured_by certificate cloudflare/p1",
		"hostname store.example.org in_zone domain example.org",
		"hostname www.example.com", "hostname www.example.com fronted_by " + at, "hostname www.example.com in_zone domain example.com",
		"hostname www.example.com resolves_to host addr/192.0.2.1", "hostname www.example.com secured_by certificate cloudflare/p1",
	}
	slices.Sort(want)
	if all := lines(got); !slices.Equal(all, want) {
		t.Errorf("the zones are\n%s\nwant\n%s", strings.Join(all, "\n"), strings.Join(want, "\n"))
	}
}

// TestAPartThatBreaksOffIsNoPart: a zone whose records can't be read would else take its
// names off the atlas.
func TestAPartThatBreaksOffIsNoPart(t *testing.T) {
	d := newDesk(t)
	d.c.answers["GET /zones/z2/dns_records"] = answer{status: http.StatusBadGateway, body: "<html>"}
	if got, err := d.Atlas("zones"); err == nil {
		t.Errorf("without a zone's records the part is %q", lines(got))
	}
}

// TestWhatNeedsAPermissionOfItsOwn is a part of its own, read whole, and says which one
// it lacks. Of a Pages project's variables nothing is ever told.
func TestWhatNeedsAPermissionOfItsOwn(t *testing.T) {
	const at = "vendor_account cloudflare/" + account
	for part, c := range map[string]struct {
		path, kind, under, needs string
		row                      func(i int) map[string]any
	}{
		"workers": {"/workers/scripts", "workload", "workers", "Workers Scripts: Read", func(i int) map[string]any { return map[string]any{"id": fmt.Sprintf("w%02d", i)} }},
		"pages": {"/pages/projects", "workload", "pages", "Cloudflare Pages: Read", func(i int) map[string]any {
			return map[string]any{"id": "an-id", "name": fmt.Sprintf("p%02d", i), "deployment_configs": map[string]any{"production": map[string]any{"env_vars": map[string]any{"KEY": map[string]string{"value": "a-key-of-somebodys"}}}}}
		}},
		"tunnels": {"/cfd_tunnel", "workload", "tunnels", "Cloudflare Tunnel: Read", func(i int) map[string]any {
			return map[string]any{"id": fmt.Sprintf("t%02d", i), "name": "office"}
		}},
		"buckets": {"/r2/buckets", "bucket", "r2", "Workers R2 Storage: Read", func(i int) map[string]any { return map[string]any{"name": fmt.Sprintf("b%02d", i)} }},
	} {
		d := newDesk(t)
		for i := range 23 {
			d.c.things[c.path] = append(d.c.things[c.path], c.row(i))
		}
		got, err := d.Atlas(part)
		if err != nil || len(got) != 23 {
			t.Fatalf("%s: %d of 23 are read: %v", part, len(got), err)
		}
		last := got[22]
		if last.Kind != c.kind || last.Key != "cloudflare/"+c.under+"/"+part[:1]+"22" || last.Says["name"] == "" || last.Relates[0].To.Key != "cloudflare/"+account {
			t.Errorf("%s: the last is %+v beside %s", part, last, at)
		}
		if text, _ := json.Marshal(got); strings.Contains(string(text), "a-key-of-somebodys") {
			t.Errorf("%s: a variable is told of", part)
		}
		d.c.answers["GET "+c.path] = refusal(http.StatusForbidden, 10000, "Authentication error")
		_, err = d.Atlas(part)
		refusedWith(t, err, "Add the permission "+c.needs)
	}
}

// TestAZonesStatus is Cloudflare's own word, and one it waits with is not settled.
func TestAZonesStatus(t *testing.T) {
	d := newDesk(t)
	for name, want := range map[string]module.CheckAnswer{
		"example.com": {Values: map[string]string{"status": "active"}},
		"example.org": {Values: map[string]string{"status": "pending"}, Pending: true},
		"example.net": {},
	} {
		got, err := d.Check("zone_status", map[string]string{"zone": name})
		if err != nil || got.Pending != want.Pending || got.Values["status"] != want.Values["status"] || len(got.Values) != len(want.Values) {
			t.Errorf("%s is %+v, %v, want %+v", name, got, err, want)
		}
	}
}

// TestADNSRecord: whether it is there, and what it points at where that is an address or
// a name. What a TXT record holds is told to nobody.
func TestADNSRecord(t *testing.T) {
	d := newDesk(t)
	d.c.records["z1"] = []map[string]any{
		row("r1", "A", "www.example.com", "192.0.2.1", true),
		row("r2", "A", "two.example.com", "192.0.2.1", true), row("r3", "A", "two.example.com", "192.0.2.2", true),
		row("r4", "TXT", "example.com", "a-key-of-somebodys", false),
	}
	for of, want := range map[string]string{
		"www.example.com A":   `{"content":"192.0.2.1","exists":"true","proxied":"true"}`,
		"two.example.com A":   `{"exists":"true","proxied":"true"}`,
		"example.com TXT":     `{"exists":"true"}`,
		"www.example.com TXT": `{"exists":"false"}`,
	} {
		name, kind, _ := strings.Cut(of, " ")
		got, err := d.Check("dns_record", map[string]string{"zone": "example.com", "name": name, "type": kind})
		if text, _ := json.Marshal(got.Values); err != nil || string(text) != want {
			t.Errorf("%s is %s, %v, want %s", of, text, err, want)
		}
	}
	_, err := d.Check("dns_record", map[string]string{"zone": "example.com", "name": "www.example.org", "type": "A"})
	refusedWith(t, err, "is no name in the zone example.com")
}

// TestACheckIsOfferedWhereItCanBeMade: the company's token has to hold what it reads with.
func TestACheckIsOfferedWhereItCanBeMade(t *testing.T) {
	for what, c := range map[string]struct {
		is           func(*cloudflare)
		zone, record bool
	}{
		"a whole token":          {func(*cloudflare) {}, true, true},
		"one without DNS: Read":  {func(c *cloudflare) { c.lacks("DNS Read") }, true, false},
		"one that shows nothing": {func(c *cloudflare) { c.hides = true }, true, true},
		"one that is disabled":   {func(c *cloudflare) { c.tokens["t-company"].Status = disabled }, false, false},
		"one no longer good":     {func(c *cloudflare) { delete(c.values, companyToken) }, false, false},
	} {
		d := newDesk(t)
		c.is(d.c)
		zone, err := d.Holds("zone_status")
		record, err2 := d.Holds("dns_record")
		if err != nil || err2 != nil || zone != c.zone || record != c.record {
			t.Errorf("%s: %t and %t, want %t and %t (%v, %v)", what, zone, record, c.zone, c.record, err, err2)
		}
	}
}
