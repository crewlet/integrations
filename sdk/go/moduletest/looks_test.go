package moduletest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// WHAT AN AGENT CAN BE GIVEN IS HELD TO THE DEFINITION, and a person reads the words.
func TestWhatCanBeGiven(t *testing.T) {
	var answer module.OptionsAnswer
	p := idle()
	p.Options = func(context.Context, *module.Run, module.OptionsQuestion) (module.OptionsAnswer, error) {
		return answer, nil
	}
	engine := racks(t, p, http.HandlerFunc(nobody))
	levels := func(all ...module.LevelOffer) module.OptionsAnswer { return module.OptionsAnswer{Levels: all} }
	grants := func(all ...module.GrantOffer) module.OptionsAnswer { return module.OptionsAnswer{Grants: all} }
	entries := func(all ...module.ScopeEntry) module.OptionsAnswer {
		return module.OptionsAnswer{Scope: &module.ScopeOffer{Entries: all}}
	}
	for want, given := range map[string]module.OptionsAnswer{
		"it offers 501 of one thing, and the most is 500":                                                     levels(make([]module.LevelOffer, 501)...),
		`it offers the level "", which is no name`:                                                            levels(module.LevelOffer{}),
		`it offers the level "read" twice`:                                                                    levels(module.LevelOffer{Value: "read"}, module.LevelOffer{Value: "read"}),
		`it offers the level "root", and the definition has no such level`:                                    levels(module.LevelOffer{Value: "root"}),
		"it closes something, and does not say why":                                                           levels(module.LevelOffer{Value: "read", Closed: &module.Closed{Fix: "Do it."}}),
		"it lists 501 entries of the scope, and the most is 500: list the likeliest, and say that it is open": entries(make([]module.ScopeEntry, 501)...),
		`it offers the entry "a\nb", which is no name`:                                                        entries(module.ScopeEntry{Value: "a\nb"}),
		"it offers 2001 grants, and the most is 2000":                                                         grants(make([]module.GrantOffer, 2001)...),
		`it offers the grant "dns" twice`:                                                                     grants(module.GrantOffer{Value: "dns"}, module.GrantOffer{Value: "dns"}),
		`it says that the level "root" has "dns" already, and there is no such level`:                         grants(module.GrantOffer{Value: "dns", InLevel: "root"}),
		`it offers "dns" for -1 hours`:                                                                        grants(module.GrantOffer{Value: "dns", AtMostHours: -1}),
		"it has something in grant_scope that is no name":                                                     {GrantScope: []string{""}},
	} {
		answer = given
		if _, err := engine.Options(); err == nil || err.Error() != "the engine does not take the answer: "+want {
			t.Errorf("it says %v, want %s", err, want)
		}
	}

	answer = module.OptionsAnswer{
		Levels:     []module.LevelOffer{{Value: "write", Closed: &module.Closed{Why: "The plan\nhas none.", Fix: "Buy another.", URL: "http://rack.example.com"}}},
		Scope:      &module.ScopeOffer{Entries: []module.ScopeEntry{{Value: "p1", Label: " Web "}}, Open: true},
		Grants:     []module.GrantOffer{{Value: "dns", InLevel: "write", Reads: true, AtMostHours: 2}},
		GrantScope: []string{"p1"}, Where: "https://rack.example.com/users", VendorAccount: "Acme",
	}
	got, err := engine.Options()
	if err != nil || *got.Levels[0].Closed != (module.Closed{Why: "The plan has none.", Fix: "Buy another."}) || got.Scope.Entries[0].Label != "Web" ||
		got.Where != "https://rack.example.com/users" || got.VendorAccount != "Acme" || !got.Grants[0].Reads {
		t.Errorf("a person reads %+v, %v", got, err)
	}

	p.Options = func(context.Context, *module.Run, module.OptionsQuestion) (module.OptionsAnswer, error) {
		return module.OptionsAnswer{}, &module.Refused{Said: "The key may not list projects."}
	}
	if _, err := racks(t, p, http.HandlerFunc(nobody)).Options(); err == nil || err.Error() != "The key may not list projects." {
		t.Errorf("a refusal is %v", err)
	}
	if _, err := plays(t, does(nil), nobody).Options(); err == nil || err.Error() != "agent.access leaves the program nothing to offer, and there is no spend, so the engine does not ask" {
		t.Errorf("a definition with nothing to choose: %v", err)
	}
}

// Where the definition has no scope, no grants or another's levels, nothing of them is
// offered. The levels that a program lists are its own to name.
func TestOnlyWhatTheDefinitionHasIsOffered(t *testing.T) {
	const reach = "    scope: {label: Projects, one: project, empty: every project}\n    grants: {whole: every project, account: the account}\n"
	fixed := "    levels:\n      - {value: read, label: Read, note: Sees the servers.}\n      - {value: write, label: Write, note: Changes them too.}\n"
	for name, c := range map[string]struct {
		old, now string
		answer   module.OptionsAnswer
		want     string
	}{
		"a scope": {reach, "", module.OptionsAnswer{Scope: &module.ScopeOffer{}}, "the engine does not take the answer: it offers a scope, and the definition has none"},
		"grants": {reach, "", module.OptionsAnswer{Grants: []module.GrantOffer{{Value: "dns"}}},
			"the engine does not take the answer: it offers grants, and the definition has none"},
		"accounts to limit": {"", "", module.OptionsAnswer{Spend: []module.SpendAccount{{ID: "act_7"}}},
			"the engine does not take the answer: it lists accounts under spend, and the definition has no spend"},
		"levels of its own": {fixed, "    levels: program\n", module.OptionsAnswer{Levels: []module.LevelOffer{{Value: "root", Label: "Root"}},
			Grants: []module.GrantOffer{{Value: "dns", InLevel: "root"}}}, ""},
		"none of its levels": {fixed, "    levels: program\n", module.OptionsAnswer{Grants: []module.GrantOffer{{Value: "dns", InLevel: "read"}}},
			`the engine does not take the answer: it says that the level "read" has "dns" already, and there is no such level`},
	} {
		p := idle()
		p.Options = func(context.Context, *module.Run, module.OptionsQuestion) (module.OptionsAnswer, error) {
			return c.answer, nil
		}
		engine := moduletest.New(t, definedFrom(t, rack, c.old, c.now), p, http.HandlerFunc(nobody))
		engine.Given["key"] = "company-key"
		if _, err := engine.Options(); (err == nil) != (c.want == "") || err != nil && err.Error() != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
}

// A check's answer is one line for each field, and nothing there is an answer as well.
func TestACheck(t *testing.T) {
	var answer module.CheckAnswer
	var asked module.CheckQuestion
	p := idle()
	read := func(_ context.Context, _ *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
		asked = q
		return answer, nil
	}
	p.Checks = map[string]module.Check{"build": {Read: read, Holds: p.Checks["build"].Holds}}
	engine := racks(t, p, http.HandlerFunc(nobody))
	server := map[string]string{"server": "rack/h-1"}

	for name, c := range map[string]struct {
		check string
		args  map[string]string
		want  string
	}{
		"no such check":     {"deploy", server, `the definition has no check "deploy" by: program`},
		"an argument short": {"build", nil, "the engine does not make this check: server is missing"},
		"an empty one":      {"build", map[string]string{"server": "rack/h-1", "image": ""}, "the engine does not make this check: image is missing"},
		"one too many":      {"build", map[string]string{"server": "rack/h-1", "x": "1"}, "the engine does not make this check: x is none of its arguments"},
		"one misshapen": {"build", map[string]string{"server": "rack/h-1", "image": "Web 1"},
			`the engine does not make this check: image is "Web 1", and has to be the image's name`},
	} {
		if _, err := engine.Check(c.check, c.args); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
	if asked.Check != "" {
		t.Errorf("the program was asked for %+v", asked)
	}

	for want, values := range map[string]map[string]string{
		`the check has no field "size"`:                                                                                     {"size": "1"},
		`state is "", and a value is one line of 1 to 200 characters`:                                                       {"state": ""},
		`state is "a\nb", and a value is one line of 1 to 200 characters`:                                                   {"state": "a\nb"},
		"digest is " + fmt.Sprintf("%.120q", strings.Repeat("a", 201)) + ", and a value is one line of 1 to 200 characters": {"digest": strings.Repeat("a", 201)},
	} {
		answer = module.CheckAnswer{Values: values}
		if _, err := engine.Check("build", server); err == nil || err.Error() != "the engine does not take the answer: "+want {
			t.Errorf("it says %v, want %s", err, want)
		}
	}

	answer = module.CheckAnswer{Values: map[string]string{"state": "running"}, Pending: true}
	server["image"] = "web"
	got, err := engine.Check("build", server)
	if err != nil || got.Values["state"] != "running" || !got.Pending || asked.Check != "build" || !maps.Equal(asked.Args, server) {
		t.Errorf("asked for %+v it says %+v, %v", asked, got, err)
	}
	answer = module.CheckAnswer{}
	if got, err := engine.Check("build", server); err != nil || len(got.Values) != 0 {
		t.Errorf("nothing there is %+v, %v", got, err)
	}
}

// Whether a check can be made is a yes or a no, and a vendor that refuses says no.
func TestWhetherACheckHolds(t *testing.T) {
	for name, c := range map[string]struct {
		holds bool
		err   error
		want  string
	}{
		"yes":       {true, nil, ""},
		"no":        {false, nil, ""},
		"a refusal": {false, &module.Refused{Said: "The key may not read builds."}, ""},
		"a failure": {false, errors.New("it is down"), "the program failed: it is down"},
		"no word":   {false, &module.Refused{}, "the engine does not take the answer: it refuses without a word about why"},
	} {
		p := idle()
		holds := func(_ context.Context, _ *module.Run, q module.HoldsQuestion) (bool, error) {
			if q.Check != "build" {
				t.Errorf("it is asked about %q", q.Check)
			}
			return c.holds, c.err
		}
		p.Checks = map[string]module.Check{"build": {Read: p.Checks["build"].Read, Holds: holds}}
		got, err := racks(t, p, http.HandlerFunc(nobody)).Holds("build")
		if got != c.holds || (err == nil) != (c.want == "") || err != nil && err.Error() != c.want {
			t.Errorf("%s: %v, %v, want %s", name, got, err, c.want)
		}
	}
	if _, err := plays(t, does(nil), nobody).Holds("build"); err == nil || err.Error() != `the definition has no check "build" with holds: {by: program}` {
		t.Errorf("a check there is not: %v", err)
	}
}

// ownKey is what the kit says a key has to be that a vendor's own id is in.
const ownKey = "the vendor's name, a slash and the vendor's own id for it, each part of letters, digits and . _ ~ : + -"

// WHAT THE ATLAS LEAVES OUT IS AN ERROR IN A TEST, with where the vendor's answer has it:
// under the engine the entry is only not there.
func TestWhatTheAtlasLeavesOut(t *testing.T) {
	const anywhere = "https://api.example.com/v1"
	host := func(says map[string]string, relates ...module.Relation) module.Entry {
		return module.Entry{At: "hosts[0]", Kind: "host", Key: "rack/h-1", Says: says, Relates: relates}
	}
	to := func(as, kind, key string) module.Relation {
		return module.Relation{As: as, To: module.Target{Kind: kind, Key: key}}
	}
	for name, c := range map[string]struct {
		part  string
		entry module.Entry
		want  string // nothing where the atlas takes it
	}{
		"a host":                 {"servers", host(map[string]string{"name": "web 1", "address": "10.0.0.7", "port": "22", "containers": "yes", "environment": "production", "region": ""}), ""},
		"a store under its path": {"servers", module.Entry{Kind: "datastore", Key: "rack/db/main", Says: map[string]string{"engine": "postgres", "engine_version": "17.2"}}, ""},
		"what is said elsewhere": {"servers", module.Entry{Kind: "host", Key: "addr/10.0.0.7"}, ""},
		"a host name":            {"names", module.Entry{Kind: "hostname", Key: "*.shop.example.com", Relates: []module.Relation{to("in_zone", "domain", "example.com"), to("resolves_to", "host", "addr/10.0.0.7")}}, ""},
		"one that is only named": {"names", module.Entry{Kind: "domain", Key: "example.com", Named: true}, ""},

		"no kind":               {"servers", module.Entry{Kind: "server", Key: "rack/1"}, `entries[0]: the atlas has no kind "server"`},
		"no key":                {"servers", module.Entry{At: "hosts[7]", Kind: "host", Key: "h-1"}, `hosts[7]: "h-1" is no key of a host, which is ` + ownKey},
		"none at all":           {"servers", module.Entry{Kind: "host"}, `entries[0]: "" is no key of a host, which is ` + ownKey},
		"no account's":          {"servers", module.Entry{Kind: "vendor_account", Key: "rack/acme//eu"}, `entries[0]: "rack/acme//eu" is no key of a vendor_account, which is the vendor's name, and after a slash the company's account there`},
		"a key with a space":    {"servers", module.Entry{Kind: "host", Key: "rack/h 1"}, `entries[0]: "rack/h 1" is no key of a host, which is ` + ownKey},
		"another vendor's":      {"servers", module.Entry{Kind: "host", Key: "desk/h-1"}, "entries[0]: the host desk/h-1 is another vendor's: a key of this one's begins with rack/"},
		"the engine's own":      {"servers", module.Entry{Kind: "host", Key: "ssh/h-1"}, "entries[0]: the engine itself tells of the host ssh/h-1"},
		"a queue of the engine": {"servers", module.Entry{Kind: "queue", Key: "crewlet/q"}, "entries[0]: the engine itself tells of the queue crewlet/q"},
		"a store elsewhere":     {"servers", module.Entry{Kind: "datastore", Key: "rack/cache/main"}, "entries[0]: the part does not hold the datastore rack/cache/main: write it under the part's holds"},
		"what the part has not": {"names", module.Entry{Kind: "host", Key: "rack/h-1"}, "entries[0]: the part does not hold the host rack/h-1: write it under the part's holds"},
		"named, and with facts": {"names", module.Entry{Kind: "domain", Key: "example.com", Named: true, Says: map[string]string{"name": "Ours"}},
			"entries[0]: the part does not hold the domain example.com: write it under the part's holds"},
		"no fact":       {"servers", host(map[string]string{"size": "1"}), `hosts[0]: the atlas has no fact "size" of a host`},
		"no port":       {"servers", host(map[string]string{"port": "0"}), `hosts[0]: port is "0", and it is a whole number from 1 to 65535`},
		"no address":    {"servers", host(map[string]string{"address": "10.0.0.7/24"}), `hosts[0]: address is "10.0.0.7/24", and it is a host's name or an IP address`},
		"no such place": {"servers", host(map[string]string{"environment": "live"}), `hosts[0]: environment is "live", and it is one of production, staging, development, test`},
		"what it does":  {"servers", host(map[string]string{"capability": "dns"}), "hosts[0]: another part of the definition says that the vendor does dns for the company"},
		"no relation":   {"servers", host(nil, to("sits_on", "host", "rack/h-2")), `hosts[0]: the atlas has no relation "sits_on"`},
		"not to that":   {"servers", host(nil, to("monitored_by", "domain", "example.com")), "hosts[0]: a host is not monitored_by a domain"},
		"to no key":     {"servers", host(nil, to("monitored_by", "monitor", "m")), `hosts[0]: monitored_by: "m" is no key of a monitor, which is ` + ownKey},
		"another part's": {"names", module.Entry{Kind: "host", Key: "rack/h-1", Named: true, Relates: []module.Relation{to("monitored_by", "monitor", "rack/m-1")}},
			"entries[0]: the part does not hold that a host is monitored_by a monitor: write it under the part's holds"},
		"another part's, of its own": {"names", module.Entry{Kind: "hostname", Key: "shop.example.com", Relates: []module.Relation{to("fronted_by", "vendor_account", "rack/acme")}},
			"entries[0]: the part does not hold that a hostname is fronted_by a vendor_account: write it under the part's holds"},
		"nobody's": {"names", module.Entry{Kind: "service", Key: "shop", Named: true, Relates: []module.Relation{to("exposes", "endpoint", anywhere)}},
			"entries[0]: the part does not hold that a service is exposes a endpoint: write it under the part's holds"},
	} {
		t.Run(name, func(t *testing.T) {
			p := idle()
			tells := func(_ context.Context, _ *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
				if q.Part != c.part || q.Agents != nil {
					t.Errorf("it is asked for %q as %v", q.Part, q.Agents)
				}
				return module.AtlasAnswer{Entries: []module.Entry{c.entry}}, nil
			}
			p.Atlas = map[string]module.AtlasPart{"servers": tells, "names": tells}
			got, err := racks(t, p, http.HandlerFunc(nobody)).Atlas(c.part)
			switch {
			case c.want == "" && (err != nil || len(got.Entries) != 1):
				t.Errorf("the atlas has %+v, %v", got, err)
			case c.want != "" && (err == nil || err.Error() != "the atlas does not take all of it:\n"+c.want || got.Entries != nil):
				t.Errorf("it says\n%v\nwant\n%s", err, c.want)
			}
		})
	}
}

// THE ACCOUNT THAT THE CONNECTION IS TO needs no key from the program, and a test sees the
// one that the engine makes of the settings. One with a key is another account.
func TestTheConnectionsOwnAccount(t *testing.T) {
	const named = "  account: \"{company.site}\"\n"
	for name, c := range map[string]struct{ atlas, site, own, other string }{
		"named by a setting":          {named, " Acme ", "rack/acme", "rack/other"},
		"a name that is no key":       {named, "Acme (EU) & more ", "rack/acme-eu-more", "rack/other"},
		"a name without a letter":     {named, "!", "rack", "rack/other"},
		"a setting nobody answered":   {named, "", "rack", "rack/other"},
		"one that stands among words": {"  account: \"{company.site}-eu\"\n", "", "rack", "rack/other"},
		"named by nothing":            {"", "acme", "rack", "rack/other"},
		"the vendor by another word":  {"  vendor: google\n" + named, "acme", "google/acme", "google/other"},
	} {
		p := idle()
		p.Atlas = map[string]module.AtlasPart{"names": nothing, "servers": func(context.Context, *module.Run, module.AtlasQuestion) (module.AtlasAnswer, error) {
			at := func(key string) []module.Relation {
				return []module.Relation{{As: "monitored_by", To: module.Target{Kind: "vendor_account", Key: key}}}
			}
			return module.AtlasAnswer{Unread: []module.Target{{Kind: "vendor_account"}}, Entries: []module.Entry{
				{Kind: "vendor_account"}, {Kind: "host", Key: "addr/10.0.0.7", Relates: at("")}, {Kind: "host", Key: "addr/10.0.0.8", Relates: at(c.other)}}}, nil
		}}
		engine := moduletest.New(t, definedFrom(t, rack, named, c.atlas), p, http.HandlerFunc(nobody))
		engine.Given = module.Values{"key": "company-key", "site": c.site}
		got, err := engine.Atlas("servers")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		keys := []string{got.Unread[0].Key, got.Entries[0].Key, got.Entries[1].Relates[0].To.Key, got.Entries[2].Relates[0].To.Key}
		if !slices.Equal(keys, []string{c.own, c.own, c.own, c.other}) {
			t.Errorf("%s: the accounts are %q, want %q three times and then %q", name, keys, c.own, c.other)
		}
	}
}

// Each kind takes the facts and the key that sdk/protocol.md has for it.
func TestTheAtlassWords(t *testing.T) {
	const at = "https://git.example.com/acme/shop"
	for kind, c := range map[string]struct {
		key         string
		says, wrong map[string]string
	}{
		"vendor_account": {"rack/acme", map[string]string{"account_ref": "acme", "account_name": "Acme", "site": at, "inbound_url": at, "region": "eu-west-1", "capability": "compute"},
			map[string]string{"account_ref": "a..b", "site": "ftp://a.example.com", "inbound_url": at + "?key=1", "region": "EU", "capability": "magic"}},
		"domain":   {"example.com", map[string]string{"purpose": "Our shop"}, map[string]string{"url": at, "importance": "high"}},
		"hostname": {"shop.example.com", map[string]string{"url": at}, map[string]string{"url": "https://ada:pw@example.com"}},
		"endpoint": {"https://shop.example.com/api", nil, map[string]string{"url": at}},
		"service":  {"shop", map[string]string{"importance": "critical"}, map[string]string{"image": "shop"}},
		"certificate": {"rack/c-1", map[string]string{"covers": "*.example.com", "expires": "2027-01-01T00:00:00Z", "issuer": "Acme CA", "validity": "active", "certificate_type": "custom"},
			map[string]string{"covers": "a b", "expires": "tomorrow", "issuer": "\u200b", "validity": "good", "certificate_type": "free"}},
		"workload": {"rack/w-1", map[string]string{"image": "registry.example.com/acme/shop:1.2"}, map[string]string{"image": "a b"}},
		"host":     {"rack/h-1", map[string]string{"open_port": "443", "address": "h1.example.com"}, map[string]string{"open_port": "70000", "containers": "true"}},
		"datastore": {"rack/d-1", map[string]string{"engine": "valkey", "engine_version": "9.0", "port": "6379", "region": "fra"},
			map[string]string{"engine": "oracle", "engine_version": "9 0"}},
		"queue":  {"rack/q-1", map[string]string{"engine": "nats"}, map[string]string{"address": "10.0.0.7"}},
		"bucket": {"rack/b-1", map[string]string{"region": "fra"}, map[string]string{"engine": "nats"}},
		"repository": {"git.example.com/acme/shop", map[string]string{"default_branch": "main", "visibility": "private", "status": "active", "pull_mirror_of": at, "push_mirror_to": at, "imported_from": at},
			map[string]string{"default_branch": "my branch", "visibility": "secret", "status": "gone", "pull_mirror_of": "git.example.com", "push_mirror_to": at + "#a", "imported_from": "x"}},
		"pipeline": {"git.example.com/acme/shop#ci.yml", map[string]string{"last_result": "passed", "runner": "external", "required": "no", "pipeline_state": "active"},
			map[string]string{"last_result": "ok", "runner": "github", "required": "maybe", "pipeline_state": "on"}},
		"monitor": {"rack/m-1", map[string]string{"monitor_state": "alert", "state_since": "2026-12-27T08:00:00Z"}, map[string]string{"monitor_state": "red", "state_since": "8:00"}},
	} {
		tells := func(says map[string]string) error {
			p := idle()
			p.Atlas = map[string]module.AtlasPart{"servers": nothing, "names": func(context.Context, *module.Run, module.AtlasQuestion) (module.AtlasAnswer, error) {
				return module.AtlasAnswer{Entries: []module.Entry{{Kind: kind, Key: c.key, Says: says}}}, nil
			}}
			engine := moduletest.New(t, definedFrom(t, rack, "      does: dns\n      holds: {kind: hostname}\n", "      holds: {kind: "+kind+"}\n"), p, http.HandlerFunc(nobody))
			engine.Given["key"] = "company-key"
			_, err := engine.Atlas("names")
			return err
		}
		if err := tells(c.says); err != nil {
			t.Errorf("a %s: %v", kind, err)
		}
		for fact, value := range c.wrong {
			if err := tells(map[string]string{fact: value}); err == nil || !strings.Contains(err.Error(), fact) {
				t.Errorf("a %s whose %s is %q: %v", kind, fact, value, err)
			}
		}
	}
}

// A part is all of what there is but for what it says it did not read, and one that has more
// than can be read says only so.
func TestAWholePart(t *testing.T) {
	over := func(answer string) moduletest.Program { return script(`{"answer":` + answer + `}`) }
	for name, c := range map[string]struct {
		program moduletest.Program
		want    string
	}{
		"nothing there":    {over(`{"entries":[]}`), ""},
		"no word of any":   {over(`{}`), "the engine does not take the answer: it has no entries, and a part without any is an empty list"},
		"only that":        {over(`{"more":true}`), "the engine does not take the answer: it has no entries, and a part without any is an empty list"},
		"both":             {over(`{"entries":[],"over":7}`), "the engine does not take the answer: over is 7, and it is a number that stands in place of the entries"},
		"over, and more":   {over(`{"more":true,"over":7}`), "the engine does not take the answer: over is 7, and it is a number that stands in place of the entries"},
		"over, and unread": {over(`{"unread":[],"over":7}`), "the engine does not take the answer: over is 7, and it is a number that stands in place of the entries"},
		"unread nonsense": {over(`{"entries":[],"unread":[{"kind":"host","key":"rack/h-1"},{"kind":"gadget","key":"a"},{"kind":"host","key":"h-1"}]}`),
			"the atlas does not take all of it:\nunread[1]: the atlas has no kind \"gadget\"\nunread[2]: \"h-1\" is no key of a host, which is " + ownKey},
		"no number": {over(`{"over":"many"}`), `the engine does not take the answer: over is "many", and it is a number that stands in place of the entries`},
		"none":      {over(`{"over":0}`), "the engine does not take the answer: over is 0, and it is a number that stands in place of the entries"},
		"refused":   {over(`{"refused":{"said":"The key may not list servers."}}`), "The key may not list servers."},
	} {
		got, err := racks(t, c.program, http.HandlerFunc(nobody)).Atlas("servers")
		if len(got.Entries) != 0 || (err == nil) != (c.want == "") || err != nil && err.Error() != c.want {
			t.Errorf("%s: %v, %v, want %s", name, got, err, c.want)
		}
	}
	less := over(`{"entries":[],"unread":[{"kind":"repository","key":"github.com/acme/shop"}],"more":true}`)
	got, err := racks(t, less, http.HandlerFunc(nobody)).Atlas("servers")
	if want := []module.Target{{Kind: "repository", Key: "github.com/acme/shop"}}; err != nil || !got.More || !slices.Equal(got.Unread, want) {
		t.Errorf("what was not read is %+v, %v", got, err)
	}
	p := idle()
	p.Atlas = map[string]module.AtlasPart{"names": nothing, "servers": func(context.Context, *module.Run, module.AtlasQuestion) (module.AtlasAnswer, error) {
		return module.AtlasAnswer{}, fmt.Errorf("listing servers: %w", module.TooMany(5000))
	}}
	engine := racks(t, p, http.HandlerFunc(nobody))
	if _, err := engine.Atlas("servers"); !errors.Is(err, module.TooMany(5000)) {
		t.Errorf("too many are %v", err)
	}
	if got, err := engine.Atlas("names"); err != nil || got.Entries == nil || len(got.Entries) != 0 || got.More {
		t.Errorf("a part without anything is %v, %v", got, err)
	}
	if _, err := engine.Atlas("rooms"); err == nil || err.Error() != `the definition has no part "rooms" of the atlas by: program` {
		t.Errorf("a part there is not: %v", err)
	}
}

// THE SECRET THAT PROVES THE VENDOR'S EVENTS REACHES THE VENDOR AND NOBODY ELSE: the
// program puts it into a body without having it, and reads "[withheld]" where the vendor
// tells it again.
func TestAWebhookIsKept(t *testing.T) {
	const hooks = "https://api.rack.example.com/v1/webhooks"
	var read string
	secret := module.Secret("company.hook_secret")
	bodies := map[string]func() (string, string){
		"in a form": func() (string, string) {
			return "application/x-www-form-urlencoded", url.Values{"address": {"https://example.com/w"}, "secret": {secret}}.Encode()
		},
		"in JSON": func() (string, string) {
			body, _ := json.Marshal(map[string]any{"address": "https://example.com/w", "secret": secret, "tags": []string{"a"}})
			return "application/json", string(body)
		},
		"in JSON in JSON": func() (string, string) {
			inside, _ := json.Marshal(map[string]string{"secret": secret})
			body, _ := json.Marshal(map[string]string{"headers": string(inside)})
			return "application/json", string(body)
		},
	}
	p := idle()
	var sends func() (string, string)
	p.Webhook = func(_ context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
		if q.Test || q.Want == module.WantGone {
			return module.WebhookAnswer{}, nil
		}
		kind, body := sends()
		resp, err := run.HTTP("company").Post(hooks, kind, strings.NewReader(body))
		if err != nil {
			return module.WebhookAnswer{}, err
		}
		defer resp.Body.Close()
		said, err := io.ReadAll(resp.Body)
		read = string(said)
		return module.WebhookAnswer{Keep: map[string]string{"hook": "w-1"}, Found: []module.Found{
			{Kind: module.IngressPending, Title: "Not proved yet", Said: "The rack has sent nothing yet."}}}, err
	}
	for name, body := range bodies {
		var got string
		engine := racks(t, p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			text, _ := io.ReadAll(r.Body)
			switch r.Header.Get("Content-Type") {
			case "application/json":
				var plain struct{ Secret, Headers string }
				_ = json.Unmarshal(text, &plain)
				if plain.Headers != "" {
					_ = json.Unmarshal([]byte(plain.Headers), &plain)
				}
				got = plain.Secret
			default:
				form, _ := url.ParseQuery(string(text))
				got = form.Get("secret")
			}
			fmt.Fprintf(w, `{"id":"w-1","secret":%q}`, got)
		}))
		sends = body
		answer, err := engine.Webhook("", module.WantKept, "https://example.com/w", false)
		if err != nil || len(answer.Found) != 1 || engine.Given["hook"] != "w-1" || read != `{"id":"w-1","secret":"[withheld]"}` {
			t.Errorf("%s: %+v, %v, the program reads %s, and kept is %v", name, answer, err, read, engine.Given["hook"])
		}
		if made := engine.Given["hook_secret"]; got == "" || got != made {
			t.Errorf("%s: the vendor has the secret %q, and the engine %q", name, got, made)
		}
		engine.Given["hook_secret"] = `a "secret" & more=\`
		if _, err := engine.Webhook("", module.WantKept, "https://example.com/w", false); name != "in JSON in JSON" && (err != nil || got != `a "secret" & more=\`) {
			t.Errorf("%s: a secret of another shape reaches the vendor as %q, %v", name, got, err)
		}
		for _, want := range []struct {
			want module.Want
			test bool
		}{{module.WantKept, true}, {module.WantGone, false}} {
			if _, err := engine.Webhook("", want.want, "https://example.com/w", want.test); err != nil {
				t.Errorf("%s: %+v: %v", name, want, err)
			}
		}
	}
}

// A program sees by the fingerprint that the vendor has an older secret, in a look too.
// Nothing is told of one that a program brought, or of a webhook that is to go.
func TestAFingerprintChangesWithTheSecret(t *testing.T) {
	p := idle()
	var told string
	p.Webhook = func(_ context.Context, _ *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
		told = q.Fingerprint
		return module.WebhookAnswer{}, nil
	}
	of := func(engine *moduletest.Engine, want module.Want, test bool) string {
		t.Helper()
		if _, err := engine.Webhook("", want, "https://example.com/w", test); err != nil {
			t.Fatal(err)
		}
		return told
	}
	engine := racks(t, p, http.HandlerFunc(nobody))
	first := of(engine, module.WantKept, false)
	if len(first) != 12 || of(engine, module.WantKept, true) != first {
		t.Errorf("a sync is told %q, and a look %q", first, told)
	}
	engine.Given["hook_secret"] = "another"
	if of(engine, module.WantKept, false) == first || len(told) != 12 {
		t.Errorf("another secret has %q, and the first %q", told, first)
	}
	if of(engine, module.WantGone, false) != "" {
		t.Errorf("a webhook that goes is told %q", told)
	}
	engine = moduletest.New(t, definedFrom(t, rack, "secret: true, make: token", "secret: true, by: program"), p, http.HandlerFunc(nobody))
	engine.Given["key"], engine.Given["hook_secret"] = "company-key", "the-vendors-own"
	if of(engine, module.WantKept, false) != "" {
		t.Errorf("a secret that the vendor made is told as %q", told)
	}
}

// The engine makes the secret in the form that the definition asks for, once.
func TestTheSecretTheEngineMakes(t *testing.T) {
	for form, want := range map[string]string{"token": `^[\w-]{43}$`, "hex": `^[0-9a-f]{64}$`, "whsec": `^whsec_[\w+/]{43}=$`} {
		engine := moduletest.New(t, definedFrom(t, rack, "make: token", "make: "+form), idle(), http.HandlerFunc(nobody))
		engine.Given["key"] = "company-key"
		var made []any
		for range 2 {
			if _, err := engine.Webhook("", module.WantKept, "https://example.com/w", false); err != nil {
				t.Fatal(err)
			}
			made = append(made, engine.Given["hook_secret"])
		}
		if secret, _ := made[0].(string); !regexp.MustCompile(want).MatchString(secret) || made[0] != made[1] {
			t.Errorf("%s: it makes %q", form, made)
		}
	}
}

// tries ends what is said of the definition's own part.
const tries = "`crewlet module try` shows what the definition does alone"

// makes ends why there is no secret for a body.
const makes = ": the engine writes one that it made itself (make: under keeps), for a webhook that is to be kept, and in no test. " +
	"One that the vendor makes is kept from its answer, with Keep"

// Where a request may have no secret, or asks for another one, nothing is sent.
func TestNoOtherSecretIsWritten(t *testing.T) {
	const at = "https://api.rack.example.com/v1/webhooks"
	for name, c := range map[string]struct {
		want  module.Want
		test  bool
		place string
		says  string
	}{
		"another one":       {module.WantKept, false, "company.key", `"company.key" is written into no body: only company.hook_secret is, which the engine made for the vendor`},
		"in a test":         {module.WantKept, true, "company.hook_secret", `the question "webhook" has no secret to write into a body` + makes},
		"when it is to go":  {module.WantGone, false, "company.hook_secret", `the question "webhook" has no secret to write into a body` + makes},
		"to nowhere at all": {module.WantKept, false, "", `"" is written into no body: only company.hook_secret is, which the engine made for the vendor`},
	} {
		p := idle()
		p.Webhook = func(_ context.Context, run *module.Run, _ module.WebhookQuestion) (module.WebhookAnswer, error) {
			_, err := run.HTTP("company").Post(at, "application/json", strings.NewReader(`{"secret":"`+module.Secret(c.place)+`"}`))
			return module.WebhookAnswer{}, err
		}
		engine := racks(t, p, http.HandlerFunc(nobody))
		if _, err := engine.Webhook("", c.want, "https://example.com/w", c.test); err == nil || !strings.HasSuffix(err.Error(), c.says) {
			t.Errorf("%s: %v, want %s", name, err, c.says)
		}
	}
	p := idle()
	p.Webhook = func(_ context.Context, run *module.Run, _ module.WebhookQuestion) (module.WebhookAnswer, error) {
		_, err := run.HTTP("company").Get(at + "?secret=" + module.Secret("company.hook_secret"))
		return module.WebhookAnswer{}, err
	}
	if _, err := racks(t, p, http.HandlerFunc(nobody)).Webhook("", module.WantKept, "https://example.com/w", false); err == nil ||
		!strings.HasSuffix(err.Error(), "a Secret stands in the body of a request alone, and this one has it in its address or in a header") {
		t.Errorf("one in an address: %v", err)
	}
}

// What a program says of the webhook is held to what the engine takes, and what the
// engine never asks is an error.
func TestAnAnswerAboutTheWebhook(t *testing.T) {
	var answer module.WebhookAnswer
	var refused error
	p := idle()
	p.Webhook = func(context.Context, *module.Run, module.WebhookQuestion) (module.WebhookAnswer, error) {
		return answer, refused
	}
	engine := racks(t, p, http.HandlerFunc(nobody))
	for name, c := range map[string]struct {
		want    module.Want
		address string
		test    bool
		says    string
	}{
		"a test of its going":     {module.WantGone, "https://example.com/w", true, "the engine does not try out how a webhook goes"},
		"kept at no address":      {module.WantKept, "", false, "the engine asks for no webhook without a public address"},
		"in another way":          {"paused", "https://example.com/w", false, "a webhook is wanted kept or gone"},
		"gone, and at no address": {module.WantGone, "", false, ""},
	} {
		if _, err := engine.Webhook("", c.want, c.address, c.test); (err == nil) != (c.says == "") || err != nil && err.Error() != c.says {
			t.Errorf("%s: %v, want %s", name, err, c.says)
		}
	}
	if _, err := plays(t, does(nil), nobody).Webhook("", module.WantKept, "https://example.com/w", false); err == nil ||
		err.Error() != "webhook.register is not by: program, so the engine does not ask for it" {
		t.Errorf("a definition that registers its own: %v", err)
	}

	answer = module.WebhookAnswer{Found: []module.Found{{Kind: module.GrantShort, Title: "A title", Said: "A sentence."}}}
	if _, err := engine.Webhook("", module.WantKept, "https://example.com/w", false); err == nil || err.Error() != `"grant_short" is no kind of thing that this answer finds: it finds ["ingress_blocked" "ingress_pending" "deliveries_missed" "approval_required" "registration_orphaned" "coverage_partial"]` {
		t.Errorf("a thing found that is another's: %v", err)
	}
	answer = module.WebhookAnswer{Found: []module.Found{{Kind: module.IngressBlocked, Title: "A title", Said: "A sentence.", About: "key"}}}
	if _, err := engine.Webhook("", module.WantKept, "https://example.com/w", false); err != nil {
		t.Errorf("a thing found about a setting of the company's: %v", err)
	}
	answer = module.WebhookAnswer{Keep: map[string]string{"hook": "w-1"}}
	refused = &module.Refused{Said: "The plan has no webhooks."}
	if _, err := engine.Webhook("", module.WantKept, "https://example.com/w", true); err == nil || engine.Given["hook"] != nil {
		t.Errorf("a look keeps %v, %v", engine.Given["hook"], err)
	}
	got, err := engine.Webhook("", module.WantKept, "https://example.com/w", false)
	if err == nil || err.Error() != "The plan has no webhooks." || got.Keep["hook"] != "w-1" || engine.Given["hook"] != "w-1" {
		t.Errorf("a refusal is %+v, %v, and kept is %v", got, err, engine.Given["hook"])
	}
}

// A HANDLER THAT IS MISSING, OR THAT NOBODY ASKS, IS SEEN AT ONCE, for each question.
func TestEachQuestionHasItsHandler(t *testing.T) {
	bare := idle()
	coded, filed := idle(), idle()
	coded.Code.Contains = has[module.CodeContainsQuestion](true)
	filed.Code.Commit = has[module.CodeCommitQuestion]("")
	bare.Checks, bare.Atlas = map[string]module.Check{"deploy": idle().Checks["build"]}, map[string]module.AtlasPart{"names": nothing, "rooms": nothing}
	for name, c := range map[string]struct {
		file    string
		program module.Program
		want    []string
	}{
		"none": {rack, module.Program{}, []string{
			"webhook.register is by: program, and the program has no Webhook",
			"agent.access or agent.check is by: program, and the program has no Accounts",
			"what agent.access or spend has to choose from is by: program, and the program has no Options",
			"agent.access is by: program, and the program has no Change",
			`checks.build is by: program, and the program has no Checks["build"].Read`,
			`checks.build.holds is by: program, and the program has no Checks["build"].Holds`,
			`atlas.parts.names is by: program, and the program has no Atlas["names"]`,
			`atlas.parts.servers is by: program, and the program has no Atlas["servers"]`,
		}},
		"others": {rack, bare, []string{
			`checks.build is by: program, and the program has no Checks["build"].Read`,
			`the program has Checks["deploy"].Read, and checks.deploy is not by: program`,
			`checks.build.holds is by: program, and the program has no Checks["build"].Holds`,
			`the program has Checks["deploy"].Holds, and checks.deploy.holds is not by: program`,
			`the program has Atlas["rooms"], and atlas.parts.rooms is not by: program`,
			`atlas.parts.servers is by: program, and the program has no Atlas["servers"]`,
		}},
		"none about code": {shelf, module.Program{}, []string{
			`atlas.parts.repositories is by: program, and the program has no Atlas["repositories"]`,
			"jobs.code_host is by: program, and the program has no Code.Change",
			"jobs.code_host is by: program, and the program has no Code.Checks",
			"jobs.code_host is by: program, and the program has no Code.Contains",
			"jobs.code_host is by: program, and the program has no Code.Merge",
			"jobs.code_host is by: program, and the program has no Code.Repositories",
			"jobs.code_host is by: program, and the program has no Code.Branches",
			"jobs.code_host says files: true, and the program has no Code.Commit",
			"jobs.code_host says files: true, and the program has no Code.Files",
			"jobs.code_host says files: true, and the program has no Code.File",
		}},
		"one about code":  {rack, coded, []string{"the program has Code.Contains, and jobs.code_host is not by: program"}},
		"one about files": {rack, filed, []string{"the program has Code.Commit, and jobs.code_host is not by: program"}},
		"files that nobody hands over": {definedFrom(t, shelf, "    files: true\n", ""), shelved(module.Code{}), []string{
			"the program has Code.Commit, and jobs.code_host does not say files: true",
			"the program has Code.Files, and jobs.code_host does not say files: true",
			"the program has Code.File, and jobs.code_host does not say files: true",
		}},
		"none about pages": {binder, module.Program{}, []string{
			"jobs.knowledge is by: program, and the program has no Knowledge.Search",
			"jobs.knowledge is by: program, and the program has no Knowledge.Pages",
			"jobs.knowledge is by: program, and the program has no Knowledge.Read",
			"jobs.knowledge is by: program, and the program has no Knowledge.Spaces",
		}},
		"pages of no wiki": {lounge, module.Program{ChatThread: recalls(module.ChatThreadAnswer{}).ChatThread, Knowledge: bound(module.Knowledge{}).Knowledge}, []string{
			"the program has Knowledge.Search, and jobs.knowledge is not by: program",
			"the program has Knowledge.Pages, and jobs.knowledge is not by: program",
			"the program has Knowledge.Read, and jobs.knowledge is not by: program",
			"the program has Knowledge.Spaces, and jobs.knowledge is not by: program",
		}},
		"none about projects": {tracks(t), module.Program{}, []string{"jobs.tracker is by: program, and the program has no TrackerProjects"}},
		"none about an event": {fetchingBoard(t), fetching(nil), []string{"an event's fetch is by: program, and the program has no Fetch"}},
		"one about an event that asks for none": {board, fetching(has[module.FetchQuestion](module.FetchAnswer{})), []string{
			"the program has Fetch, and an event's fetch is not by: program",
		}},
		"none about a thread": {lounge, module.Program{}, []string{"jobs.chat.thread is by: program, and the program has no ChatThread"}},
		"one that is not asked": {definedFrom(t, lounge, "    thread: {by: program}\n", ""), recalls(module.ChatThreadAnswer{}), []string{
			"the program has ChatThread, and jobs.chat.thread is not by: program",
		}},
	} {
		failed := make(chan string, 1)
		go func() {
			defer close(failed)
			moduletest.New(&fatal{TB: t, said: failed}, c.file, c.program, nil)
		}()
		if said := strings.Split(strings.TrimPrefix(<-failed, c.file+": "), "\n"); !slices.Equal(said, c.want) {
			t.Errorf("%s: it says\n%s\nwant\n%s", name, strings.Join(said, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

// TestAPartHoldsWhatIsUnderItsName: a server that only its address names has no vendor in its
// key, so a part holds those under the word before the address. A pipeline has none either,
// and is held by what its name begins with.
func TestAPartHoldsWhatIsUnderItsName(t *testing.T) {
	const all, rest = "        - {kind: host}\n        - {kind: vendor_account}\n", "        - {kind: vendor_account}\n"
	for under, keys := range map[string]map[string]bool{
		"kind: host, under: addr":         {"addr/192.0.2.7": true, "rack/addr/7": true, "rack/vm/7": false},
		"kind: pipeline, under: workflow": {"github.com/acme/shop#workflow:ci.yml": true, "github.com/acme/shop#workflow": true, "github.com/acme/shop#workflows:ci.yml": false, "github.com/acme/workflow#deploy:workflow": false},
	} {
		kind, _, _ := strings.Cut(strings.TrimPrefix(under, "kind: "), ",")
		for key, holds := range keys {
			p := idle()
			p.Atlas = map[string]module.AtlasPart{"names": nothing, "servers": tells(module.Entry{Kind: kind, Key: key})}
			engine := moduletest.New(t, definedFrom(t, rack, all, "        - {"+under+"}\n"+rest), p, http.HandlerFunc(nobody))
			engine.Given["key"] = "company-key"
			if _, err := engine.Atlas("servers"); (err == nil) != holds {
				t.Errorf("a part with {%s} holds %s: %v", under, key, err)
			}
		}
	}
}

// A PROGRAM LOOKS AS THE AGENTS WHERE ITS DEFINITION SAYS SO: the questions with which it
// looks at something for the engine name those who are on and can sign in, and each request
// is signed with the one's own that it names. What signs for one is shown as none of theirs.
func TestAProgramLooksAsTheAgents(t *testing.T) {
	vendor := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s of ada-token, bo-token", r.Header.Get("Authorization"))
	})
	var told []string
	look := func(ctx context.Context, run *module.Run, as []module.Agent) error {
		for _, a := range as {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, users, nil)
			if err != nil {
				return err
			}
			got := says(run.For(a.Handle).HTTP("agent").Do(req))
			told = append(told, fmt.Sprintf("%s (%s, %v): %s", a.Handle, a.Name, a.Settings["token"], got))
		}
		return nil
	}
	p := idle()
	p.Checks = map[string]module.Check{"build": {
		Read: func(ctx context.Context, run *module.Run, q module.CheckQuestion) (module.CheckAnswer, error) {
			return module.CheckAnswer{}, look(ctx, run, q.Agents)
		},
		Holds: func(ctx context.Context, run *module.Run, q module.HoldsQuestion) (bool, error) {
			return true, look(ctx, run, q.Agents)
		},
	}}
	p.Atlas = map[string]module.AtlasPart{"names": nothing, "servers": func(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
		return module.AtlasAnswer{}, look(ctx, run, q.Agents)
	}}
	p.Options = func(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
		return module.OptionsAnswer{Scope: &module.ScopeOffer{}}, look(ctx, run, q.Agents)
	}
	engine := moduletest.New(t, definedFrom(t, rack, "  protocol: 1\n", "  protocol: 1\n  looks_as: agents\n"), p, vendor)
	engine.Given["key"] = "company-key"
	ask := map[string]func() (more, ok bool, err error){
		"a check": func() (bool, bool, error) {
			_, err := engine.Check("build", map[string]string{"server": "rack/h-1"})
			return false, true, err
		},
		"whether it may":  func() (bool, bool, error) { ok, err := engine.Holds("build"); return false, ok, err },
		"a part of there": func() (bool, bool, error) { got, err := engine.Atlas("servers"); return got.More, true, err },
		"what to choose": func() (bool, bool, error) {
			got, err := engine.Options()
			return got.Scope != nil && got.Scope.Open, true, err
		},
	}
	sees := func(name string) string {
		return strings.ToLower(name) + " (" + name + ", true): Bearer [withheld] of [withheld], [withheld]"
	}
	engine.Agents = map[string]*moduletest.Agent{
		"cy": {Off: true, Given: module.Values{"token": "cy-token"}}, "bo": {Given: module.Values{"token": "bo-token"}},
		"ada": {Given: module.Values{"token": "ada-token"}},
	}
	for what, asks := range ask {
		told = nil
		if more, _, err := asks(); err != nil || more || !slices.Equal(told, []string{sees("Ada"), sees("Bo")}) {
			t.Errorf("%s has more: %v, and it saw %q, %v", what, more, told, err)
		}
	}
	// One that is on and has no account yet may show more than the others do.
	engine.Agents["bo"].Given = nil
	for what, asks := range ask {
		told = nil
		if more, _, err := asks(); err != nil || more != (what == "a part of there" || what == "what to choose") || len(told) != 1 {
			t.Errorf("without one of them, %s has more: %v, and it saw %q, %v", what, more, told, err)
		}
	}
	engine.Agents = map[string]*moduletest.Agent{"bo": {}, "cy": {Off: true, Given: module.Values{"token": "cy-token"}}}
	for what, asks := range ask {
		told = nil
		_, ok, err := asks()
		if no := what == "whether it may"; told != nil || no && (ok || err != nil) ||
			!no && (err == nil || err.Error() != "the engine does not ask: the program looks as the agents, and none is on that can sign in") {
			t.Errorf("with nobody, %s is %v, %v", what, ok, err)
		}
	}
}
