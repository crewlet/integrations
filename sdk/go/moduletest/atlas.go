package moduletest

import (
	"cmp"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/crewlet/integrations/sdk/go/module"
)

// atlasPart is one part of what the company has at the vendor.
type atlasPart struct {
	By, Label, Needs string
	Does             texts
	Holds            holdings
}

// lacks is a key that the engine needs of a part and this one has not, and "" for none.
func (p *atlasPart) lacks() string {
	switch {
	case p == nil || p.By == "":
		return "by"
	case p.Label == "":
		return "label"
	case p.Needs == "":
		return "needs"
	case len(p.Holds) == 0:
		return "holds"
	}
	return ""
}

// holding is what a part can tell of: a kind of entry, or a relation.
type holding struct {
	Kind, Under string
	Relation    string
	From, To    texts
}

// holdings are one, or a list of them.
type holdings []holding

func (h *holdings) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.SequenceNode {
		return n.Decode((*[]holding)(h))
	}
	var one holding
	err := n.Decode(&one)
	*h = holdings{one}
	return err
}

// Atlas reads one part of what the company has at the vendor, as the engine does again and
// again. An account without a key comes back with the key of the one that the connection is
// to. What the atlas would leave out of the part is an error here, for each entry with where
// the vendor's answer has it. A part with more than can be read is a [module.TooMany].
//
// WHERE THE PROGRAM LOOKS AS THE AGENTS and one that is on has no credential yet, the answer
// has More, whatever the program says: the engine takes no part for whole without them all.
func (e *Engine) Atlas(part string) (module.AtlasAnswer, error) {
	e.t.Helper()
	var none module.AtlasAnswer
	p := e.def.Atlas.Parts[part]
	if p == nil || p.By != byProgram {
		return none, fmt.Errorf("the definition has no part %q of the atlas by: program", part)
	}
	asks := map[string]any{"part": part}
	r, every, err := e.looksAs("atlas", 10*time.Minute, asks)
	if err != nil {
		return none, err
	}
	var answer struct {
		Entries []module.Entry  `json:"entries"`
		Unread  []module.Target `json:"unread"`
		More    bool            `json:"more"`
		Over    jsontext.Value  `json:"over"`
		Refused *module.Refused `json:"refused"`
	}
	if err := r.ask(asks, &answer); err != nil {
		return none, err
	}
	if answer.Refused != nil {
		return none, e.refused(answer.Refused)
	}
	if answer.Over != nil {
		over, err := strconv.Atoi(string(answer.Over))
		if err != nil || over < 1 || answer.Entries != nil || answer.Unread != nil || answer.More {
			return none, fmt.Errorf("the engine does not take the answer: over is %s, and it is a number that stands in place of the entries", answer.Over)
		}
		return none, module.TooMany(over)
	}
	if answer.Entries == nil {
		return none, errors.New("the engine does not take the answer: it has no entries, and a part without any is an empty list")
	}
	var all []error
	for i := range answer.Unread {
		of := &answer.Unread[i]
		e.ownAccount(of.Kind, &of.Key)
		if err := e.def.takesKey(of.Kind, of.Key); err != nil {
			all = append(all, fmt.Errorf("unread[%d]: %w", i, err))
		}
	}
	for i := range answer.Entries {
		entry := &answer.Entries[i]
		at := entry.At
		if at == "" {
			at = fmt.Sprintf("entries[%d]", i)
		}
		e.ownAccount(entry.Kind, &entry.Key)
		for i := range entry.Relates {
			e.ownAccount(entry.Relates[i].To.Kind, &entry.Relates[i].To.Key)
		}
		for _, err := range e.def.leavesOut(p, entry) {
			all = append(all, fmt.Errorf("%s: %w", at, err))
		}
	}
	if len(all) > 0 {
		return none, fmt.Errorf("the atlas does not take all of it:\n%w", errors.Join(all...))
	}
	return module.AtlasAnswer{Entries: answer.Entries, Unread: answer.Unread, More: answer.More || !every}, nil
}

// ownAccount fills in the key of the account that the connection is to, which a program
// leaves out: the vendor's name, and what atlas.account makes of the settings, in lower case
// as the atlas has every account. One that is no key, as a team's name with a space in it, has
// a hyphen for what does not fit. Where that is nothing the engine takes the connection's
// name, unless that is the module's, as here.
func (e *Engine) ownAccount(kind string, key *string) {
	if kind != "vendor_account" || *key != "" {
		return
	}
	*key = e.def.vendor()
	name, _, _ := e.def.Atlas.Account.text(func(place string) (any, error) {
		of, name := e.def.half(place)
		if of == nil {
			return nil, missing(place)
		}
		return of.value(name, e.companys(of))
	})
	name = strings.ToLower(strings.TrimSpace(name))
	if !account().fits(name) {
		name = strings.Trim(unkeyed.ReplaceAllString(name, "-"), "-")
	}
	if name != "" {
		*key += "/" + name
	}
}

// unkeyed is what an account's name has a hyphen for.
var unkeyed = regexp.MustCompile(`[^a-z0-9]+`)

// vendor is the word for it on the atlas.
func (d *definition) vendor() string { return cmp.Or(d.Atlas.Vendor, d.Name) }

// leavesOut is what the atlas leaves out of an entry.
func (d *definition) leavesOut(p *atlasPart, entry *module.Entry) (all []error) {
	if err := d.takesKey(entry.Kind, entry.Key); err != nil {
		return []error{err}
	}
	holds := slices.ContainsFunc(p.Holds, func(h holding) bool { return h.holds(entry.Kind, entry.Key) })
	if !holds && (!entry.Named || len(entry.Says) > 0) {
		return []error{fmt.Errorf("the part does not hold the %s %s: write it under the part's holds", entry.Kind, entry.Key)}
	}
	// partThat is the part whose definition says something, nil where none does.
	partThat := func(says func(*atlasPart) bool) *atlasPart {
		for _, one := range d.Atlas.Parts {
			if says(one) {
				return one
			}
		}
		return nil
	}
	for _, fact := range slices.Sorted(maps.Keys(entry.Says)) {
		takes, is := kinds()[entry.Kind].facts[fact]
		if !is {
			takes, is = everywhere()[fact]
		}
		value := strings.TrimSpace(entry.Says[fact])
		does := partThat(func(one *atlasPart) bool { return fact == "capability" && slices.Contains(one.Does, value) })
		switch {
		case does != nil && does != p:
			all = append(all, fmt.Errorf("another part of the definition says that the vendor does %s for the company", value))
		case !is:
			all = append(all, fmt.Errorf("the atlas has no fact %q of a %s", fact, entry.Kind))
		case value != "" && !takes.fits(value): // an empty one says nothing
			all = append(all, fmt.Errorf("%s is %.120q, and it is %s", fact, value, takes.says))
		}
	}
	for _, r := range entry.Relates {
		joins, is := relations()[r.As]
		switch {
		case !is:
			all = append(all, fmt.Errorf("the atlas has no relation %q", r.As))
			continue
		case !slices.Contains(joins.from, entry.Kind), !slices.Contains(joins.to, r.To.Kind):
			all = append(all, fmt.Errorf("a %s is not %s a %s", entry.Kind, r.As, r.To.Kind))
			continue
		}
		if err := d.takesKey(r.To.Kind, r.To.Key); err != nil {
			all = append(all, fmt.Errorf("%s: %w", r.As, err))
		}
		names := partThat(func(one *atlasPart) bool {
			return slices.ContainsFunc(one.Holds, func(h holding) bool {
				return h.Relation == r.As && slices.Contains(h.From, entry.Kind) && (len(h.To) == 0 || slices.Contains(h.To, r.To.Kind))
			})
		})
		if names != p && (names != nil || !holds) {
			all = append(all, fmt.Errorf("the part does not hold that a %s is %s a %s: write it under the part's holds", entry.Kind, r.As, r.To.Kind))
		}
	}
	return all
}

// holds is whether an entry is one that h tells of.
func (h *holding) holds(kind, key string) bool {
	if h.Under == "" || h.Kind != kind {
		return h.Kind == kind
	}
	if kind == "pipeline" { // whose key has the code host in the vendor's place
		_, name, _ := strings.Cut(key, "#")
		begins, _, _ := strings.Cut(name, ":")
		return begins == h.Under
	}
	first, own, _ := strings.Cut(key, "/")
	if kind == "host" && first == "addr" { // one that only its address names
		own = key
	}
	return strings.HasPrefix(own, h.Under+"/")
}

// takesKey holds an entry's kind and key to the atlas's.
func (d *definition) takesKey(kind, key string) error {
	k, is := kinds()[kind]
	if !is {
		return fmt.Errorf("the atlas has no kind %q", kind)
	}
	if len(key) > 512 || !k.key.fits(key) {
		return fmt.Errorf("%.120q is no key of a %s, which is %s", key, kind, k.key.says)
	}
	vendor := d.vendor()
	first, _, _ := strings.Cut(key, "/")
	switch {
	case kind == "host" && first == "ssh", first == "gitlet" && (kind == "repository" || kind == "pipeline"),
		first == "crewlet" && slices.Contains([]string{"host", "queue", "bucket"}, kind):
		return fmt.Errorf("the engine itself tells of the %s %s", kind, key)
	case kind == "host" && first == "addr", kind == "bucket" && first == "s3":
	case !k.shared && first != vendor:
		return fmt.Errorf("the %s %s is another vendor's: a key of this one's begins with %s/", kind, key, vendor)
	}
	return nil
}

// value is what a fact or a key takes, and how a person is told.
type value struct {
	fits func(string) bool
	says string
}

// kind is a kind of entry that a program can tell of.
type kind struct {
	key   value
	facts map[string]value

	// shared is whether two vendors tell of the same one by the same key, which then has
	// no vendor's name in it.
	shared bool
}

// joins are the kinds that a relation goes from and to.
type joins struct{ from, to []string }

func matches(pattern, says string) value {
	return value{sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile("^(?:" + pattern + ")$") })().MatchString, says}
}

func word(of ...string) value {
	return value{func(s string) bool { return slices.Contains(of, s) }, "one of " + strings.Join(of, ", ")}
}

// The values that facts and keys have.
const segment = `[A-Za-z0-9_~:+-][A-Za-z0-9._~:+-]{0,127}`

func label() value {
	return value{func(s string) bool { return inLine(s) != "" }, "a name"}
}

// account is the vendor's id for one.
func account() value {
	id := matches(`[A-Za-z0-9]([A-Za-z0-9._:/-]{0,126}[A-Za-z0-9])?`, "the vendor's id for the account")
	return value{func(s string) bool { return id.fits(s) && !strings.Contains(s, "..") && !strings.Contains(s, "//") }, id.says}
}

func accountKey() value {
	return value{func(s string) bool {
		_, id, more := strings.Cut(s, "/")
		return !more || account().fits(id)
	}, "the vendor's name, and after a slash the company's account there"}
}

func instant() value {
	return value{func(s string) bool { _, err := time.Parse(time.RFC3339, s); return err == nil }, "a time such as 2026-03-01T09:30:00Z"}
}

func number(from, to int) value {
	return value{func(s string) bool { n, err := strconv.Atoi(s); return err == nil && n >= from && n <= to },
		fmt.Sprintf("a whole number from %d to %d", from, to)}
}

func hostname() value {
	return value{isHostname, "a host's name"}
}

func isHostname(s string) bool {
	s = strings.TrimPrefix(strings.TrimSuffix(s, "."), "*.")
	return len(s) <= 253 && hostnames().MatchString(s)
}

var hostnames = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[\pL\pN]([\pL\pN-]{0,61}[\pL\pN])?(\.[\pL\pN]([\pL\pN-]{0,61}[\pL\pN])?)*$`)
})

func isIP(s string) bool {
	ip, err := netip.ParseAddr(s)
	return err == nil && ip.Zone() == ""
}

func address() value {
	return value{func(s string) bool { return isIP(s) || isHostname(s) }, "a host's name or an IP address"}
}

func link() value {
	return value{func(s string) bool {
		u, err := url.Parse(s)
		return err == nil && len(s) <= 512 && slices.Contains([]string{"http", "https", "ws", "wss", "grpc", "grpcs", "tcp"}, strings.ToLower(u.Scheme)) &&
			(isIP(u.Hostname()) || isHostname(u.Hostname())) && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
	}, "an address with its scheme and host, without a query or a password"}
}

// everywhere are the facts that an entry of every kind can have.
var everywhere = sync.OnceValue(func() map[string]value {
	return map[string]value{
		"name": label(), "purpose": label(),
		"environment": word("production", "staging", "development", "test"),
		"importance":  word("critical", "standard", "experimental"),
	}
})

// kinds are the atlas's, as sdk/protocol.md has them.
var kinds = sync.OnceValue(func() map[string]kind {
	var (
		own     = matches(segment+"(/"+segment+")+", "the vendor's name, a slash and the vendor's own id for it, each part of letters, digits and . _ ~ : + -")
		region  = matches(`[a-z][a-z0-9-]{1,31}`, "a region's code, such as eu-west-1")
		version = matches(`[A-Za-z0-9.+-]{1,32}`, "a version")
		yesNo   = word("yes", "no")
		port    = number(1, 65535)
		engine  = word("postgres", "mysql", "mariadb", "sqlite", "redis", "valkey", "mongodb", "elasticsearch", "opensearch",
			"clickhouse", "nats", "kafka", "rabbitmq", "other")
		data = map[string]value{"port": port, "region": region, "engine_version": version, "engine": engine}
		does = word("chat", "tracker", "knowledge", "code_hosting", "ci", "monitoring", "alerting", "dns", "cdn", "compute",
			"object_storage", "database", "email", "model_api", "app_delivery", "identity", "analytics", "monetization", "advertising")
		repo = `[^/#:\s]+(/` + segment + `){2,}`
	)
	return map[string]kind{
		"vendor_account": {
			key: accountKey(),
			facts: map[string]value{"capability": does, "account_ref": account(),
				"account_name": label(), "site": link(), "region": region, "inbound_url": link()}},
		"domain":   {shared: true, key: value{func(s string) bool { return isHostname(s) && !strings.HasPrefix(s, "*.") }, "a zone's name"}},
		"hostname": {shared: true, key: hostname(), facts: map[string]value{"url": link()}},
		"endpoint": {shared: true, key: link()},
		"service":  {shared: true, key: matches(`[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?`, "1 to 40 lowercase letters, digits and hyphens")},
		"certificate": {key: own, facts: map[string]value{"covers": hostname(), "expires": instant(), "issuer": label(),
			"validity": word("active", "pending", "failed", "expired", "inactive"), "certificate_type": word("universal", "advanced", "custom")}},
		"workload":  {key: own, facts: map[string]value{"image": matches(`[a-z0-9][A-Za-z0-9._/:@-]{0,254}`, "an image as its registry names it")}},
		"host":      {key: own, facts: map[string]value{"address": address(), "port": port, "containers": yesNo, "open_port": port, "region": region}},
		"datastore": {key: own, facts: data},
		"queue":     {key: own, facts: data},
		"bucket":    {key: own, facts: map[string]value{"region": region}},
		"repository": {shared: true, key: matches(repo, "its host and its path, such as github.com/acme/shop"), facts: map[string]value{
			"default_branch": matches(`\S+`, "a branch"), "visibility": word("public", "private", "internal"),
			"status": word("importing", "active", "archived"), "pull_mirror_of": link(), "push_mirror_to": link(), "imported_from": link()}},
		"pipeline": {shared: true, key: matches(repo+"#"+segment, "the key of the repository that it builds, # and its own name"), facts: map[string]value{
			"last_result": word("queued", "running", "passed", "failed", "errored", "cancelled", "skipped"),
			"runner":      word("external"), "required": yesNo, "pipeline_state": word("active", "disabled")}},
		"monitor": {key: own, facts: map[string]value{"monitor_state": word("ok", "warn", "alert", "no_data", "unknown"), "state_since": instant()}},
	}
})

// relations are the atlas's, each with what it goes from and to.
var relations = sync.OnceValue(func() map[string]joins {
	return map[string]joins{
		"runs_on":      {[]string{"service", "workload", "datastore", "queue"}, []string{"host", "vendor_account"}},
		"depends_on":   {[]string{"service"}, []string{"service", "datastore", "queue", "bucket", "endpoint", "vendor_account"}},
		"exposes":      {[]string{"service"}, []string{"endpoint"}},
		"resolves_to":  {[]string{"hostname"}, []string{"host", "endpoint", "hostname"}},
		"in_zone":      {[]string{"hostname", "certificate"}, []string{"domain"}},
		"served_by":    {[]string{"domain"}, []string{"vendor_account"}},
		"fronted_by":   {[]string{"hostname", "endpoint", "service"}, []string{"vendor_account"}},
		"built_from":   {[]string{"service", "pipeline"}, []string{"repository"}},
		"deployed_by":  {[]string{"service", "endpoint", "hostname"}, []string{"pipeline"}},
		"monitored_by": {[]string{"service", "endpoint", "hostname", "host", "datastore", "queue"}, []string{"monitor", "vendor_account"}},
		"secured_by":   {[]string{"hostname"}, []string{"certificate"}},
		"belongs_to": {[]string{"domain", "hostname", "endpoint", "service", "host", "datastore", "queue", "bucket", "repository", "pipeline",
			"monitor", "certificate"}, []string{"vendor_account"}},
	}
})
