package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// listing is one that the atlas reads, with the permission it takes and its first row.
type listing struct{ name, needs, one string }

var (
	monitorList = listing{"monitors", "monitors_read", "/api/v1/monitor?page=0&page_size=1"}
	serviceList = listing{"service catalogue", "apm_service_catalog_read", "/api/v2/services/definitions?page[size]=1"}
	hostList    = listing{"hosts", "hosts_read", "/api/v1/hosts?count=1"}
	testList    = listing{"Synthetic tests", "synthetics_read", "/api/v1/synthetics/tests?page_size=1"}

	listings = []listing{monitorList, serviceList, hostList, testList}
)

// unread is why l was not read. A NO IS THE PERMISSION'S ONLY WHERE THE KEYS ARE GOOD:
// Datadog says the same of a key that somebody deleted.
func (l listing) unread(ctx context.Context, run *module.Run, q module.Question, err error) error {
	no := faultOf(err, module.OutcomeForbidden)
	if no == nil {
		return err
	}
	if _, dead := proven(ctx, run, q); dead != nil {
		return dead
	}
	return &module.Refused{Said: "The keys may not read the organization's " + l.name + no.reason(), Remedy: "Give the user behind the application key a role with the permission " + l.needs, URL: page(q, "roles")}
}

// account is the entry of the organization, which the engine keys by its region.
func account(q module.Question) module.Target {
	return module.Target{Kind: "vendor_account", Key: "datadog/" + q.Company.Text("site")}
}

func monitorEntry(id int64) module.Target {
	return module.Target{Kind: "monitor", Key: "datadog/monitor/" + strconv.FormatInt(id, 10)}
}

func hostEntry(name string) module.Target {
	return module.Target{Kind: "host", Key: "datadog/host/" + module.KeySegment(name)}
}

// watched is the entry of what a monitor watches, which another part or another
// integration tells the rest of.
func watched(at string, what, monitor module.Target) module.Entry {
	return module.Entry{At: at, Kind: what.Kind, Key: what.Key, Named: true, Relates: []module.Relation{{As: "monitored_by", To: monitor}}}
}

// says are the facts that have a value.
func says(facts map[string]string) map[string]string {
	for name, value := range facts {
		if value == "" {
			delete(facts, name)
		}
	}
	return facts
}

// organization is the account itself.
func organization(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	of, err := proven(ctx, run, q.Question)
	if err != nil {
		return nil, err
	}
	at := account(q.Question)
	return []module.Entry{{At: "org", Kind: at.Kind, Key: at.Key, Says: says(map[string]string{"account_name": of.Name, "account_ref": of.ID})}}, nil
}

// monitor is one monitor, WITHOUT ITS QUERY AND ITS MESSAGE, which people write anything
// into.
type monitor struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Tags     []string `json:"tags"`
	State    string   `json:"overall_state"`
	Modified string   `json:"overall_state_modified"`
}

// state is the atlas's word for how the monitor stands, and empty where Datadog says
// nothing. Ignored, Skipped and what Datadog adds later are all unknown.
func (m monitor) state() string {
	switch m.State {
	case "":
		return ""
	case "OK":
		return "ok"
	case "Warn":
		return "warn"
	case "Alert":
		return "alert"
	case "No Data":
		return "no_data"
	}
	return "unknown"
}

// since is when the monitor came into a state that somebody has to look at.
func (m monitor) since() string {
	at, err := time.Parse(time.RFC3339, m.Modified)
	if err != nil || !slices.Contains([]string{"warn", "alert", "no_data"}, m.state()) {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}

// monitors are the organization's monitors. What a monitor's `service:` and `host:` tags
// name is watched by it.
func monitors(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	dd := asCompany(run, q.Question)
	var out []module.Entry
	err := eachPage(func(page int) (int, error) {
		var all []monitor
		if err := dd.get(ctx, fmt.Sprintf("/api/v1/monitor?page=%d&page_size=%d", page, rowsAPage), &all); err != nil {
			return 0, err
		}
		for _, m := range all {
			at, entry := "monitors["+strconv.FormatInt(m.ID, 10)+"]", monitorEntry(m.ID)
			out = append(out, module.Entry{At: at, Kind: entry.Kind, Key: entry.Key,
				Says:    says(map[string]string{"name": m.Name, "monitor_state": m.state(), "state_since": m.since()}),
				Relates: []module.Relation{{As: "belongs_to", To: account(q.Question)}}})
			for i, tag := range m.Tags {
				tagged := at + ".tags[" + strconv.Itoa(i) + "]"
				switch key, value, _ := strings.Cut(tag, ":"); {
				case value == "":
				case key == "service":
					out = append(out, watched(tagged, module.Target{Kind: "service", Key: value}, entry))
				case key == "host":
					out = append(out, watched(tagged, hostEntry(value), entry))
				}
			}
		}
		return len(all), nil
	})
	if err != nil {
		return nil, monitorList.unread(ctx, run, q.Question, err)
	}
	return out, nil
}

// services are those of the service catalogue, each built from the repositories that its
// definition links. A contact, a team and every other link are never read.
func services(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	dd := asCompany(run, q.Question)
	var out []module.Entry
	err := eachPage(func(page int) (int, error) {
		var body struct {
			Data []struct {
				Attributes struct {
					Schema struct {
						Service string `json:"dd-service"`
						Links   []struct {
							Type string `json:"type"`
							URL  string `json:"url"`
						} `json:"links"`
					} `json:"schema"`
				} `json:"attributes"`
			} `json:"data"`
		}
		if err := dd.get(ctx, paged("/api/v2/services/definitions", page)+"&schema_version=v2.2", &body); err != nil {
			return 0, err
		}
		for _, d := range body.Data {
			schema := d.Attributes.Schema
			entry := module.Entry{At: "services[" + schema.Service + "]", Kind: "service", Key: schema.Service,
				Relates: []module.Relation{{As: "monitored_by", To: account(q.Question)}}}
			for _, l := range schema.Links {
				if repo := repository(l.URL); l.Type == "repo" && repo != "" {
					entry.Relates = append(entry.Relates, module.Relation{As: "built_from", To: module.Target{Kind: "repository", Key: repo}})
				}
			}
			out = append(out, entry)
		}
		return len(body.Data), nil
	})
	if err != nil {
		return nil, serviceList.unread(ctx, run, q.Question, err)
	}
	return out, nil
}

// hosts are those that reported in the last three hours, which is what Datadog lists.
func hosts(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	dd := asCompany(run, q.Question)
	var out []module.Entry
	err := eachPage(func(int) (int, error) {
		var body struct {
			Hosts []struct {
				Name string              `json:"name"`
				Tags map[string][]string `json:"tags_by_source"`
			} `json:"host_list"`
		}
		if err := dd.get(ctx, fmt.Sprintf("/api/v1/hosts?start=%d&count=%d", len(out), rowsAPage), &body); err != nil {
			return 0, err
		}
		for _, h := range body.Hosts {
			entry := hostEntry(h.Name)
			out = append(out, module.Entry{At: "hosts[" + h.Name + "]", Kind: entry.Kind, Key: entry.Key,
				Says:    says(map[string]string{"name": h.Name, "environment": environment(h.Tags)}),
				Relates: []module.Relation{{As: "monitored_by", To: account(q.Question)}}})
		}
		return len(body.Hosts), nil
	})
	if err != nil {
		return nil, hostList.unread(ctx, run, q.Question, err)
	}
	return out, nil
}

// environments are the atlas's words for the names that an `env:` tag has.
var environments = map[string]string{
	"prod": "production", "production": "production", "staging": "staging",
	"dev": "development", "development": "development", "test": "test",
}

// environment is where a host runs, where all that tag it agree.
func environment(bySource map[string][]string) string {
	var found string
	for _, tags := range bySource {
		for _, tag := range tags {
			name, is := strings.CutPrefix(tag, "env:")
			switch word := environments[name]; {
			case !is || word == "":
			case found != "" && found != word:
				return ""
			default:
				found = word
			}
		}
	}
	return found
}

// tests are the addresses that a running Synthetic test asks, each watched by the test's
// monitor. The rest of a request, its headers and its body, may hold a credential and is
// never read.
func tests(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	dd := asCompany(run, q.Question)
	var out []module.Entry
	err := eachPage(func(page int) (int, error) {
		var body struct {
			Tests []struct {
				ID      string `json:"public_id"`
				Monitor int64  `json:"monitor_id"`
				Status  string `json:"status"`
				Config  struct {
					// A browser test's request is read as one without an address.
					Request json.RawMessage `json:"request"`
				} `json:"config"`
			} `json:"tests"`
		}
		if err := dd.get(ctx, fmt.Sprintf("/api/v1/synthetics/tests?page_size=%d&page_number=%d", rowsAPage, page), &body); err != nil {
			return 0, err
		}
		for _, t := range body.Tests {
			if t.Status != "live" || t.Monitor == 0 {
				continue
			}
			var asks struct{ URL, Host string }
			if json.Unmarshal(t.Config.Request, &asks) != nil {
				continue
			}
			at, by := "tests["+t.ID+"]", monitorEntry(t.Monitor)
			if asks.URL != "" {
				address, host := plain(asks.URL)
				if address == "" {
					continue
				}
				out, asks.Host = append(out, watched(at+".url", module.Target{Kind: "endpoint", Key: address}, by)), host
			}
			if _, err := netip.ParseAddr(asks.Host); asks.Host != "" && err != nil {
				out = append(out, watched(at+".host", module.Target{Kind: "hostname", Key: asks.Host}, by))
			}
		}
		return len(body.Tests), nil
	})
	if err != nil {
		return nil, testList.unread(ctx, run, q.Question, err)
	}
	return out, nil
}

// plain is an address WITHOUT ITS USER, QUERY AND FRAGMENT, where a copy of one carries a
// credential, and its host. Both are empty for a template, which names no place.
func plain(raw string) (address, host string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Hostname() == "" || u.Opaque != "" || strings.Contains(raw, "{{") {
		return "", ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}).String(), u.Hostname()
}

// repository is the key of the repository at an address: its host and its path.
func repository(raw string) string {
	address, host := plain(raw)
	if address == "" {
		return ""
	}
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(host+"/"+strings.Trim(u.Path, "/"), ".git")
}
