package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// row is one row of a listing.
type row = map[string]any

// watching is a stand-in with something in each listing, and with what is never to leave
// it: queries, messages, people, and what a test sends.
func watching(t *testing.T) *datadog {
	d := newDatadog(t)
	d.lists = map[string][]any{
		"/api/v1/monitor": {
			row{"id": 17, "name": "[prod] API latency", "query": "avg:secret{*}", "message": "secret @ana@example.com", "creator": row{"email": "secret"},
				"tags": []string{"service:shop-api", "host:web-1", "team:secret", "crewlet:ada", "service:"}, "overall_state": "Alert", "overall_state_modified": "2026-12-01T10:00:00+01:00"},
			row{"id": 18, "name": "Queue", "tags": []string{}, "overall_state": "OK", "overall_state_modified": "2026-12-01T10:00:00Z"},
			row{"id": 19, "name": "New", "overall_state": "Skipped"},
		},
		"/api/v2/services/definitions": {
			row{"attributes": row{"schema": row{"dd-service": "shop-api", "team": "secret", "contacts": []any{row{"contact": "secret"}}, "links": []any{
				row{"type": "repo", "url": "https://github.com/acme/shop.git"}, row{"type": "doc", "url": "https://wiki.example.com/secret"}, row{"type": "repo", "url": "shop"},
			}}}},
		},
		"/api/v1/hosts": {
			row{"name": "web-1", "tags_by_source": row{"Datadog": []string{"env:prod", "owner:secret"}, "aws": []string{"env:production"}}, "meta": row{"x": "secret"}},
			row{"name": "web 2", "tags_by_source": row{"Datadog": []string{"env:prod"}, "aws": []string{"env:staging"}}},
		},
		"/api/v1/synthetics/tests": {
			row{"public_id": "abc", "monitor_id": 17, "status": "live", "config": row{"request": row{"url": "https://ana:secret@shop.example.com/health?key=secret#secret", "headers": row{"Authorization": "secret"}, "body": "secret"}}},
			row{"public_id": "def", "monitor_id": 18, "status": "live", "config": row{"request": row{"host": "db.example.com"}}},
			row{"public_id": "ghi", "monitor_id": 18, "status": "live", "config": row{"request": row{"host": "192.0.2.7"}}},
			row{"public_id": "jkl", "monitor_id": 18, "status": "paused", "config": row{"request": row{"url": "https://paused.example.com"}}},
			row{"public_id": "mno", "monitor_id": 18, "status": "live", "config": row{"request": row{"url": "https://shop.example.com/{{ ID }}"}}},
			row{"public_id": "pqr", "monitor_id": 18, "status": "live", "config": row{"request": []any{}}},
		},
	}
	return d
}

// TestWhatTheAtlasShows, and that nothing else of what Datadog answers leaves the program.
func TestWhatTheAtlasShows(t *testing.T) {
	for part, want := range map[string]string{
		"organization": `[{"at":"org","kind":"vendor_account","key":"datadog/datadoghq.eu","says":{"account_name":"Acme","account_ref":"acme-1"}}]`,
		"monitors": `[{"at":"monitors[17]","kind":"monitor","key":"datadog/monitor/17","says":{"monitor_state":"alert","name":"[prod] API latency","state_since":"2026-12-01T09:00:00Z"},` +
			`"relates":[{"as":"belongs_to","to":{"kind":"vendor_account","key":"datadog/datadoghq.eu"}}]},` +
			`{"at":"monitors[17].tags[0]","kind":"service","key":"shop-api","named":true,"relates":[{"as":"monitored_by","to":{"kind":"monitor","key":"datadog/monitor/17"}}]},` +
			`{"at":"monitors[17].tags[1]","kind":"host","key":"datadog/host/web-1","named":true,"relates":[{"as":"monitored_by","to":{"kind":"monitor","key":"datadog/monitor/17"}}]},` +
			`{"at":"monitors[18]","kind":"monitor","key":"datadog/monitor/18","says":{"monitor_state":"ok","name":"Queue"},"relates":[{"as":"belongs_to","to":{"kind":"vendor_account","key":"datadog/datadoghq.eu"}}]},` +
			`{"at":"monitors[19]","kind":"monitor","key":"datadog/monitor/19","says":{"monitor_state":"unknown","name":"New"},"relates":[{"as":"belongs_to","to":{"kind":"vendor_account","key":"datadog/datadoghq.eu"}}]}]`,
		"services": `[{"at":"services[shop-api]","kind":"service","key":"shop-api","relates":[{"as":"monitored_by","to":{"kind":"vendor_account","key":"datadog/datadoghq.eu"}},{"as":"built_from","to":{"kind":"repository","key":"github.com/acme/shop"}}]}]`,
		"hosts": `[{"at":"hosts[web-1]","kind":"host","key":"datadog/host/web-1","says":{"environment":"production","name":"web-1"},"relates":[{"as":"monitored_by","to":{"kind":"vendor_account","key":"datadog/datadoghq.eu"}}]},` +
			`{"at":"hosts[web 2]","kind":"host","key":"datadog/host/web~202","says":{"name":"web 2"},"relates":[{"as":"monitored_by","to":{"kind":"vendor_account","key":"datadog/datadoghq.eu"}}]}]`,
		"tests": `[{"at":"tests[abc].url","kind":"endpoint","key":"https://shop.example.com/health","named":true,"relates":[{"as":"monitored_by","to":{"kind":"monitor","key":"datadog/monitor/17"}}]},` +
			`{"at":"tests[abc].host","kind":"hostname","key":"shop.example.com","named":true,"relates":[{"as":"monitored_by","to":{"kind":"monitor","key":"datadog/monitor/17"}}]},` +
			`{"at":"tests[def].host","kind":"hostname","key":"db.example.com","named":true,"relates":[{"as":"monitored_by","to":{"kind":"monitor","key":"datadog/monitor/18"}}]}]`,
	} {
		t.Run(part, func(t *testing.T) {
			entries, err := connected(t, watching(t)).Atlas(part)
			if err != nil {
				t.Fatal(err)
			}
			same(t, part, entries, want)
			if strings.Contains(told(t, entries), "secret") {
				t.Error("something left the program that never may")
			}
		})
	}
}

// TestAPartTheKeysMayNotRead names its permission, and only where the keys are good:
// Datadog says the same of a key that somebody deleted.
func TestAPartTheKeysMayNotRead(t *testing.T) {
	for part, c := range map[string]struct{ path, needs string }{
		"monitors": {"/api/v1/monitor", "monitors_read"}, "services": {"/api/v2/services/definitions", "apm_service_catalog_read"},
		"hosts": {"/api/v1/hosts", "hosts_read"}, "tests": {"/api/v1/synthetics/tests", "synthetics_read"},
	} {
		d := watching(t)
		d.deny["GET "+c.path] = http.StatusForbidden
		_, err := connected(t, d).Atlas(part)
		if no := refusal(t, err); !strings.HasSuffix(no.Remedy, "the permission "+c.needs) {
			t.Errorf("%s is told %+v", part, no)
		}
		d.appKey = "another"
		_, err = connected(t, d).Atlas(part)
		if no := refusal(t, err); !strings.HasPrefix(no.Said, "The API key is good, but Datadog refused the application key") {
			t.Errorf("%s with a dead key is told %+v", part, no)
		}
	}
}

// TestAListThatIsTooLongIsLeft whole: half of it would take the other half off the atlas.
func TestAListThatIsTooLongIsLeft(t *testing.T) {
	d := newDatadog(t)
	rows := make([]any, 0, 20_001)
	for i := range cap(rows) {
		rows = append(rows, row{"id": i + 1, "name": "one of many"})
	}
	d.lists["/api/v1/monitor"] = rows
	e := connected(t, d)
	_, err := e.Atlas("monitors")
	if many, ok := errors.AsType[module.TooMany](err); !ok || many != 20_000 {
		t.Errorf("20,001 monitors come to %v", err)
	}
	d.lists["/api/v1/monitor"] = rows[:20_000]
	if entries, err := e.Atlas("monitors"); err != nil || len(entries) != 20_000 {
		t.Errorf("one fewer comes to %d entries, and %v", len(entries), err)
	}
}

// TestAMonitorsStateIsAReading: so is a monitor that is not there, and a key that may not
// look is neither.
func TestAMonitorsStateIsAReading(t *testing.T) {
	d := newDatadog(t)
	d.monitor = row{"id": 17, "name": "API", "overall_state": "No Data"}
	e := connected(t, d)
	for id, want := range map[string]string{"17": `{"values":{"state":"no_data"}}`, "18": `{"values":{}}`} {
		read, err := e.Check("monitor", map[string]string{"monitor": id})
		if err != nil {
			t.Fatal(err)
		}
		same(t, "monitor "+id, read, want)
	}
	_, err := e.Check("monitor", map[string]string{"monitor": "17/../18"})
	refusal(t, err)
	d.deny["GET /api/v1/monitor"] = http.StatusForbidden
	_, err = e.Check("monitor", map[string]string{"monitor": "17"})
	if no := refusal(t, err); !strings.HasSuffix(no.Remedy, "monitors_read") {
		t.Errorf("without the permission it is told %+v", no)
	}
}

// TestTheCheckIsOfferedWhileTheKeysMayReadMonitors: a dead key is no answer to that.
func TestTheCheckIsOfferedWhileTheKeysMayReadMonitors(t *testing.T) {
	d := watching(t)
	e := connected(t, d)
	if holds, err := e.Holds("monitor"); err != nil || !holds {
		t.Errorf("holds %t, %v", holds, err)
	}
	d.deny["GET /api/v1/monitor"] = http.StatusForbidden
	if holds, err := e.Holds("monitor"); err != nil || holds {
		t.Errorf("without the permission it holds %t, %v", holds, err)
	}
	d.appKey = "another"
	if _, err := e.Holds("monitor"); err == nil {
		t.Error("a dead key says whether the check may be made")
	}
}
