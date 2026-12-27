package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

const account = "0123456789abcdef0123456789abcdef"

// offered is an account's permissions as Cloudflare lists them: all that a level or the
// company's token needs, and more that stand beside a level.
func offered() []group {
	var all []group
	add := func(name, scope string) {
		all = append(all, group{ID: "g-" + strings.ReplaceAll(strings.ToLower(name), " ", "-"), Name: name, Scopes: []string{scope}})
	}
	ofAccount := []string{"Account Analytics Read", "Account Rule Lists Read", "Account Rule Lists Write", "Account Settings Read", "Account API Tokens Write"}
	for _, p := range append(at("secure"), tokensWrite) {
		scope := onZone
		if slices.Contains(ofAccount, p.name) {
			scope = onAccount
		}
		add(p.name, scope)
	}
	for _, p := range atlasPermissions {
		add(p.name, onAccount)
	}
	for _, name := range []string{"DNS Write", "Origin Read", "Origin Write"} {
		add(name, onZone)
	}
	for _, name := range []string{"Queues Write", "Billing Read", "Account Settings Write", "Access: Service Tokens Write"} {
		add(name, onAccount)
	}
	no := false
	return append(all, group{ID: "g-hidden", Name: "Zone Hidden", Scopes: []string{onZone}, Selectable: &no})
}

var twoZones = []zone{{ID: "z1", Name: "example.com", Status: active}, {ID: "z2", Name: "Example.ORG", Status: "pending"}}

func given(t *testing.T, c catalogue, want module.Access) []policy {
	t.Helper()
	got, err := c.policies(want)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestALevelIsWholeAndAddsToTheOneBefore, and is one statement for the account and one for
// the zones.
func TestALevelIsWholeAndAddsToTheOneBefore(t *testing.T) {
	c := newCatalogue(account, offered(), twoZones, nil)
	var before []string
	for _, l := range levels {
		of := given(t, c, module.Access{Level: l.value})
		if len(of) != 2 || of[0].Effect != "allow" || of[1].Effect != "allow" {
			t.Fatalf("%s is %+v", l.value, of)
		}
		var ids []string
		for _, p := range of {
			for _, g := range p.Groups {
				ids = append(ids, g.ID)
			}
		}
		for _, id := range before {
			if !slices.Contains(ids, id) {
				t.Errorf("%s lacks %s, which the level before it has", l.value, id)
			}
		}
		if len(ids) != len(before)+len(l.adds) {
			t.Errorf("%s holds %d permissions, want the %d before it and %d of its own", l.value, len(ids), len(before), len(l.adds))
		}
		before = ids
	}
}

// TestAZoneThatIsNotThereIsNeverEveryZone: a company that names only such zones gives its
// agents none.
func TestAZoneThatIsNotThereIsNeverEveryZone(t *testing.T) {
	for what, c := range map[string]struct {
		named []string
		want  string
	}{
		"none named":        {nil, `{"com.cloudflare.api.account.` + account + `":{"com.cloudflare.api.account.zone.*":"*"}}`},
		"one of two":        {[]string{"EXAMPLE.org."}, `{"com.cloudflare.api.account.zone.z2":"*"}`},
		"one and a mistake": {[]string{"example.com", "exmaple.com"}, `{"com.cloudflare.api.account.zone.z1":"*"}`},
		"only a mistake":    {[]string{"exmaple.com"}, ""},
	} {
		got := ""
		for _, p := range given(t, newCatalogue(account, offered(), twoZones, c.named), module.Access{Level: "read"}) {
			if k := key(p.Resources); k != `{"com.cloudflare.api.account.`+account+`":"*"}` {
				got += k
			}
		}
		if got != c.want {
			t.Errorf("%s: the zones are %s, want %s", what, got, c.want)
		}
	}
}

// TestATokenIsReadAsWhatItWasGiven, whatever the grants beside its level add up to, and as
// what it holds once somebody has changed it.
func TestATokenIsReadAsWhatItWasGiven(t *testing.T) {
	c := newCatalogue(account, offered(), twoZones, nil)
	origin := module.Grant{Permission: "Origin Write", Scope: []string{"example.org"}}
	configure := module.Access{Level: "operate", Grants: []module.Grant{
		{Permission: "Response Compression Write"}, {Permission: "Zone Settings Write"}, {Permission: "Zone Transform Rules Write"}}}
	for what, want := range map[string]module.Access{
		"a level":                    {Level: "secure"},
		"a grant on one zone":        {Level: "read", Grants: []module.Grant{origin}},
		"grants of the next level's": configure,
	} {
		held := given(t, c, want)
		slices.Reverse(held) // Cloudflare keeps no order
		if got := c.access(held, &want); !reflect.DeepEqual(got, want) {
			t.Errorf("%s is read as %+v, want %+v", what, got, want)
		}
	}
	held := given(t, c, configure)
	if got := c.access(held, nil); got.Level != "configure" || got.Grants != nil {
		t.Errorf("the same with nothing known of it is %+v, want the level it comes to", got)
	}
	if got := c.access(given(t, c, module.Access{Level: "read", Grants: []module.Grant{origin}}), &module.Access{Level: "read"}); got.Level != "read" || !reflect.DeepEqual(got.Grants, []module.Grant{origin}) {
		t.Errorf("one given more at Cloudflare is read as %+v", got)
	}
	held = given(t, c, module.Access{Level: "read"})
	held[1].Groups = held[1].Groups[1:]
	if got := c.access(held, &module.Access{Level: "read"}); got.Level != "" || len(got.Grants) == 0 {
		t.Errorf("one that lost a permission of its level is read as %+v", got)
	}
	held = append(given(t, c, module.Access{Level: "read"}), policy{Effect: "deny", Groups: []groupRef{{ID: "g-dns-read"}}, Resources: c.companyZones()})
	if got := c.access(held, &module.Access{Level: "read"}); got.Level != "" {
		t.Errorf("one that something is taken from again is read as %+v", got)
	}
}

// TestWhatNoAgentIsGiven is refused by name even where the company's token has it, and so
// is a zone that is not the company's.
func TestWhatNoAgentIsGiven(t *testing.T) {
	c := newCatalogue(account, offered(), twoZones, []string{"example.com"})
	for _, g := range []struct {
		grant module.Grant
		want  string
	}{
		{module.Grant{Permission: "Account API Tokens Write"}, "is given to no agent"},
		{module.Grant{Permission: "Account Settings Write"}, "is given to no agent"},
		{module.Grant{Permission: "Billing Read"}, "is given to no agent"},
		{module.Grant{Permission: "Access: Service Tokens Write"}, "is given to no agent"},
		{module.Grant{Permission: "Zone Hidden"}, "is offered no permission"},
		{module.Grant{Permission: "Queues Write", Scope: []string{"example.com"}}, "takes no zone"},
		{module.Grant{Permission: "DNS Write", Scope: []string{"example.org"}}, "not one of the company's zones"},
		{module.Grant{Permission: "DNS Write", Scope: []string{"example.net"}}, "not one of the company's zones"},
	} {
		if got, err := c.policies(module.Access{Level: "read", Grants: []module.Grant{g.grant}}); err == nil || !strings.Contains(err.Error(), g.want) {
			t.Errorf("%+v came to %+v and %v, want %q", g.grant, got, err, g.want)
		}
	}
	for name, no := range map[string]bool{"Memberships Read": true, "Access: Groups Write": true, "Access: Identity Providers Read": true,
		"Access: Organizations Write": true, "Access: Apps and Policies Write": false, "Account Settings Read": false, "DNS Write": false} {
		if never(name) != no {
			t.Errorf("%s is given to no agent: %t, want %t", name, !no, no)
		}
	}
}

// TestACertificateIsReadAsItIsServed: which one of a pack, its state, and the names it is
// good for.
func TestACertificateIsReadAsItIsServed(t *testing.T) {
	var p pack
	if err := json.Unmarshal([]byte(`{"id":"p1","type":"sni_custom","status":"active","hosts":["*.example.com","Example.com"],"primary_certificate":"c2",
		"certificates":[{"id":"c1","issuer":"Old","expires_on":"2027-01-01T00:00:00Z"},{"id":"c2","issuer":"New","expires_on":"2027-06-01T00:00:00Z"}]}`), &p); err != nil {
		t.Fatal(err)
	}
	if issuer, ends := p.served(); issuer != "New" || ends.Month() != time.June {
		t.Errorf("the primary one is %s until %s", issuer, ends)
	}
	p.Primary = ""
	if issuer, _ := p.served(); issuer != "Old" {
		t.Errorf("without one it is %s, want the one that ends first", issuer)
	}
	for name, is := range map[string]bool{"example.com": true, "www.example.com": true, "a.b.example.com": false, "notexample.com": false, "example.org": false} {
		if p.covers(name) != is {
			t.Errorf("it is good for %s: %t", name, !is)
		}
	}
	for status, want := range map[string]string{"active": "active", "expired": "expired", "initializing_timed_out": "failed", "pending_deletion": "inactive",
		"pending_validation": "pending", "": ""} {
		if got := (pack{Status: status}).state(); got != want {
			t.Errorf("the status %q is %q, want %q", status, got, want)
		}
	}
	if p.kind() != "custom" || (pack{Type: "universal"}).kind() != "universal" {
		t.Errorf("its type is %q", p.kind())
	}
}
