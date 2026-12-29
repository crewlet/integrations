package main

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	acme  = "100200300" // Ada's ad account
	other = "100200301" // one of the same organization, and not Ada's
	org   = "987654"
	token = "an-access-token"
)

type obj = map[string]any

// ads is the fake Apple Ads. It holds each call to what Apple publishes of the operation, and
// NOT TO THE AD ACCOUNT that the request names, since Apple does not say that it does.
type ads struct {
	t *testing.T

	mu     sync.Mutex
	roles  map[string][]string // by ad account
	things map[string]obj      // by where each is read
	files  map[string]any      // another answer's result, by its path
	refuse map[string]string   // Apple's status, code and message by method and path
	header http.Header
	reads  []string
	bodies map[string][]obj // of the reads that have one
	writes []string
	forms  []*http.Request // the uploads

	unissued string // what Apple says to the engine where it gives out tokens
}

func newAds(t *testing.T) *ads {
	s := &ads{t: t, roles: map[string][]string{acme: {apple.RoleAccountManager}, other: {apple.RoleAccountManager}}, things: map[string]obj{},
		files: map[string]any{}, refuse: map[string]string{}, header: http.Header{}, bodies: map[string][]obj{}}
	s.files["/v1/me"] = obj{"orgId": 987654, "userId": 1}
	s.put("ad-accounts", acme, "", obj{"name": "Acme", "timezone": "America/Los_Angeles", "currency": "EUR", "systemStatus": "ACTIVE"})
	s.put("ad-accounts", other, "", obj{"name": "Acme Maps", "timezone": "Europe/Berlin", "currency": "USD", "systemStatus": "ACTIVE"})
	s.campaign("1", acme, "Summer", apple.Enabled, "50.00")
	s.campaign("2", acme, "Winter", apple.Paused, "20")
	s.campaign("9", other, "Maps", apple.Enabled, "70.00")
	s.put("adgroups", "11", acme, obj{"campaignId": 1, "name": "Search", "status": apple.Enabled, "bidStrategy": obj{"bid": obj{"amount": "1.50", "currency": "EUR"}},
		"cpaCap": obj{"value": obj{"amount": "4", "currency": "EUR"}}, "targeting": obj{"locationGroup": obj{"include": []any{"lg-used"}}}})
	s.put("adgroups", "19", other, obj{"campaignId": 9, "name": "Theirs", "status": apple.Enabled})
	for id, bid := range map[string]string{"111": "1.25", "112": "2"} {
		s.put("keywords", id, acme, obj{"campaignId": 1, "adGroupId": 11, "text": "field notes " + id, "matchType": "EXACT", "status": apple.Enabled,
			"bid": obj{"amount": bid, "currency": "EUR"}})
	}
	s.put("keywords", "119", other, obj{"campaignId": 9, "adGroupId": 19, "text": "theirs", "status": apple.Enabled, "bid": obj{"amount": "1", "currency": "USD"}})
	s.put("negative-keywords", "131", acme, obj{"campaignId": 1, "text": "free", "matchType": "BROAD", "status": apple.Enabled})
	for id, creative := range map[string]string{"121": "cr-used", "122": "cr-used"} {
		s.put("ads", id, acme, obj{"campaignId": 1, "adGroupId": 11, "creativeId": creative, "name": "Ad " + id, "status": apple.Enabled})
	}
	s.put("creatives", "cr-used", acme, obj{"name": "Seen"})
	s.put("creatives", "cr-idle", acme, obj{"name": "Unseen"})
	s.put("location-groups", "lg-used", acme, obj{"name": "Berlin"})
	s.put("location-groups", "lg-idle", acme, obj{"name": "Paris"})
	s.put("shared-budgets", "31", "", obj{"name": "Order", "adAccountIds": []any{100200300}, "value": obj{"amount": "1000", "currency": "EUR"}})
	s.put("shared-budgets", "39", "", obj{"name": "Both", "adAccountIds": []any{100200300, 100200301}, "value": obj{"amount": "1000", "currency": "EUR"}})
	return s
}

// put adds a thing of a kind to an ad account. Apple writes most IDs as numbers.
func (s *ads) put(kind, id, account string, of obj) {
	of["id"] = number(id)
	if account != "" {
		of["adAccountId"] = number(account)
	}
	s.things["/v1/"+kind+"/"+id] = of
}

func number(id string) any {
	if n, err := strconv.Atoi(id); err == nil {
		return n
	}
	return id
}

func (s *ads) campaign(id, account, name, status, budget string) obj {
	currency := map[string]string{acme: "EUR", other: "USD"}[account]
	of := obj{"name": name, "status": status, "deleted": false, "systemStatus": "RUNNING", "modificationTime": "2026-05-01T10:00:00.000",
		"dailyBudget": obj{"value": obj{"amount": budget, "currency": currency}}}
	s.put("campaigns", id, account, of)
	return of
}

func (s *ads) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.Copy(w.Header(), s.header)
	answers := func(result any) { _ = json.NewEncoder(w).Encode(obj{"result": result}) }
	fail := func(status int, code, message string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(obj{"error": obj{"code": code, "message": message}})
	}
	if s.unissued != "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(obj{"error": s.unissued})
		return
	}
	op, id := s.operation(r)
	account, named := strings.CutPrefix(r.Header.Get("X-AP-Context"), "adAccountId=")
	if r.Host != "api.ads.apple.com" {
		s.t.Errorf("a request goes to %s", r.Host)
	}
	if no, set := s.refuse[r.Method+" "+r.URL.Path]; set {
		part := strings.SplitN(no, " ", 3)
		status, _ := strconv.Atoi(part[0])
		fail(status, part[1], part[2])
		return
	}
	switch {
	case r.Header.Get("Authorization") != "Bearer "+token:
		fail(401, "UNAUTHORIZED", "No such token.")
		return
	case op.ID == "":
		s.t.Errorf("Apple has no %s %s", r.Method, r.URL.Path)
		fail(404, "NOT_FOUND", "There is no such path.")
		return
	case named == op.OfAll():
		s.t.Errorf("%s names the ad account %q", op.ID, account)
	case named && !op.Permits(s.roles[account]):
		fail(403, "FORBIDDEN", "The role does not allow it.")
		return
	}
	if op.ID == upload {
		s.forms, s.writes = append(s.forms, r), append(s.writes, r.Method+" "+r.URL.Path)
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			s.t.Error(err)
		}
		answers(obj{"id": "as-1"})
		return
	}
	content, _ := io.ReadAll(r.Body)
	var body any
	if len(content) > 0 && json.Unmarshal(content, &body) != nil {
		s.t.Errorf("%s has a body that is no JSON: %s", op.ID, content)
	}
	of, _ := body.(obj)
	if op.Class == apple.Read {
		s.reads = append(s.reads, r.Method+" "+r.URL.Path)
		s.bodies[r.URL.Path] = append(s.bodies[r.URL.Path], of)
		s.shows(r.URL, op, of, answers, fail)
		return
	}
	s.writes = append(s.writes, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(content)))
	switch list, listed := body.([]any); {
	case r.Method == http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut:
		is := merged(s.things[r.URL.Path], of)
		s.things[r.URL.Path] = is
		answers(is)
	case strings.Contains(op.Path, "/bulk-"):
		answers([]any{obj{"success": true, "result": obj{"id": 501}}, obj{"success": false, "error": obj{"message": "It is there already."}}})
	case listed:
		answers([]any{obj{"id": "r-" + strconv.Itoa(len(list))}})
	default:
		answers(merged(of, obj{"id": 900, "of": id}))
	}
}

// operation is Apple's for a request, and what stands in the place in its path.
func (s *ads) operation(r *http.Request) (op apple.Operation, id string) {
	for _, one := range apple.Operations() {
		before, rest, places := strings.Cut(one.Path, "{")
		if !places && one.Path != r.URL.Path || one.Method != r.Method {
			continue
		}
		if places {
			_, after, _ := strings.Cut(rest, "}")
			mid, begins := strings.CutPrefix(r.URL.Path, before)
			mid, ends := strings.CutSuffix(mid, after)
			if !begins || !ends || strings.Contains(mid, "/") {
				continue
			}
			id = mid
		}
		if op = one; !places {
			return op, ""
		}
	}
	return op, id
}

// shows answers a read: one thing, a list of what the API user reaches, or a query.
func (s *ads) shows(u *url.URL, op apple.Operation, body obj, answers func(any), fail func(int, string, string)) {
	if is, there := s.files[u.Path]; there {
		answers(is)
		return
	}
	switch {
	case op.ID == "getUserAcls":
		all := []any{}
		for _, id := range slices.Sorted(maps.Keys(s.roles)) {
			all = append(all, obj{"adAccount": obj{"id": number(id), "name": s.things["/v1/ad-accounts/"+id]["name"], "orgId": 987654}, "roles": s.roles[id]})
		}
		answers(obj{"acls": all})
	case op.Method == http.MethodGet:
		is, there := s.things[u.Path]
		if !there {
			fail(404, "NOT_FOUND", "There is no such thing.")
			return
		}
		answers(is)
	default:
		answers(s.lists(strings.TrimSuffix(u.Path, "query"), body))
	}
}

func (s *ads) lists(under string, body obj) []any {
	all := []any{}
	for _, at := range slices.Sorted(maps.Keys(s.things)) {
		if !strings.HasPrefix(at, under) {
			continue
		}
		is := s.things[at]
		filters, _ := body["filters"].([]any)
		if !slices.ContainsFunc(filters, func(f any) bool {
			of, _ := f.(obj)
			return of["operator"] != "EQUALS" || is[of["field"].(string)] != of["value"]
		}) {
			all = append(all, is)
		}
	}
	pages, _ := body["pagination"].(obj)
	offset, _ := pages["offset"].(float64)
	size, _ := pages["pageSize"].(float64)
	first := min(int(offset), len(all))
	return all[first:min(first+int(size), len(all))]
}

// acmes is the company Acme with this Apple. Ada is at that level in one ad account.
func acmes(t *testing.T, s *ads, level string) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, "module.yaml", program, s)
	engine.Given = module.Values{"client_id": "SEARCHADS.abc", "team_id": "SEARCHADS.def", "key_id": "k-1", "token": token}
	engine.Agents["ada"] = &moduletest.Agent{Access: module.Access{Level: level, Scope: []string{acme}}}
	engine.Spend = map[string]moduletest.Limits{acme: {Currency: "EUR", PerChange: 100 * million, Daily: 500 * million}}
	return engine
}

// refusal holds that a call is refused in words that have this in them.
func refusal(t *testing.T, err error, says string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), says) {
		t.Errorf("it is refused as %v, and not with %q", err, says)
	}
}
