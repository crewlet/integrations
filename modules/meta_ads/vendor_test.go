package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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

	"github.com/crewlet/integrations/modules/meta_ads/meta"
	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	acme   = "act_100200300" // Ada's ad account
	other  = "act_100200301" // one that the same system user reaches, and not Ada's
	app    = "987654321012345"
	secret = "an-app-secret"
)

type obj = map[string]any

// graph is the fake Meta. It holds each call to its table, to the token and to its proof, and NOT
// TO THE AD ACCOUNT of the agent, which Meta knows nothing of.
type graph struct {
	t *testing.T

	mu     sync.Mutex
	things map[string]obj    // by their IDs
	edges  map[string][]obj  // what hangs off a thing, by the path below the version
	files  map[string]any    // another answer, by method and path
	refuse map[string]string // Meta's status, code, subcode and message, by method and path
	tokens map[string]obj    // what Meta says of each, by its name
	header http.Header
	open   bool // Require App Secret is off
	looks  int  // how often a report is not done yet
	calls  []string
	writes []string
	staff  staff
	forms  []url.Values // of the writes
	reads  []*http.Request
}

func newGraph(t *testing.T) *graph {
	s := &graph{t: t, things: map[string]obj{}, edges: map[string][]obj{}, files: map[string]any{}, refuse: map[string]string{},
		tokens: map[string]obj{}, header: http.Header{}}
	for name, scopes := range map[string][]string{
		readToken:    {"ads_read", "pages_read_engagement"},
		operateToken: {"ads_management", "pages_read_engagement", "pages_show_list", "pages_manage_ads", "catalog_management"},
		adminToken:   {"ads_management", "business_management"},
	} {
		s.tokens[name] = obj{"app_id": app, "type": "SYSTEM_USER", "is_valid": true, "expires_at": 0, "scopes": scopes, "user_id": "777"}
	}
	for id, of := range map[string]obj{
		acme:  {"name": "Acme", "currency": "EUR", "timezone_name": "Europe/Berlin", "account_status": 1, "min_daily_budget": 100, "amount_spent": "123456"},
		other: {"name": "Acme Shop", "currency": "JPY", "timezone_name": "Asia/Tokyo", "account_status": 1, "min_daily_budget": 100, "amount_spent": "5000"},
	} {
		s.put("", id, id, of)
		s.edges["me/adaccounts"] = append(s.edges["me/adaccounts"], of)
	}
	slices.SortFunc(s.edges["me/adaccounts"], func(a, b obj) int { return strings.Compare(a["id"].(string), b["id"].(string)) })
	s.put("campaigns", "1", acme, obj{"name": "Summer", "status": active, "effective_status": active, "daily_budget": "5000"})
	s.put("campaigns", "2", acme, obj{"name": "Winter", "status": paused, "effective_status": paused, "daily_budget": "2000"})
	s.put("campaigns", "3", acme, obj{"name": "Sets", "status": active, "effective_status": active})
	s.put("campaigns", "9", other, obj{"name": "Theirs", "status": active, "daily_budget": "700"})
	s.put("adsets", "31", acme, obj{"name": "Berlin", "campaign_id": "3", "status": active, "daily_budget": "1000", "bid_amount": 150,
		"targeting": obj{"geo_locations": obj{"countries": []any{"DE"}, "location_types": []any{"home"}}, "age_min": 18, "publisher_platforms": []any{"facebook"}}})
	s.put("adsets", "32", acme, obj{"name": "Paris", "campaign_id": "3", "status": paused, "daily_budget": "3000", "daily_spend_cap": "4000", "end_time": "2099-01-01T00:00:00+0000"})
	s.put("adsets", "11", acme, obj{"name": "Below", "campaign_id": "1", "status": active})
	s.put("adsets", "91", other, obj{"name": "Tokyo", "campaign_id": "9", "status": active})
	s.put("ads", "311", acme, obj{"name": "Bear", "campaign_id": "3", "adset_id": "31", "status": active, "effective_status": active, "creative": obj{"id": "51"}})
	s.put("ads", "312", acme, obj{"name": "Wall", "campaign_id": "3", "adset_id": "31", "status": paused, "effective_status": paused, "creative": obj{"id": "51"}})
	s.put("adcreatives", "51", acme, obj{"name": "Seen", "status": active})
	s.put("customaudiences", "61", acme, obj{"name": "Buyers"})
	s.put("customaudiences", "62", acme, obj{"name": "Nobody"})
	s.edges["61/ads"] = []obj{s.things["311"]}
	s.edges["62/ads"] = []obj{s.things["312"]}
	s.put("adrules_library", "71", acme, obj{"name": "Stop", "status": "ENABLED", "execution_spec": obj{"execution_type": "PAUSE"}})
	s.put("", "801", "", obj{"name": "Acme Page", "access_token": "a-pages-token"})
	s.put("", "802", "", obj{"name": "Another page"})
	s.put("", "803", "", obj{"name": "Post", "is_published": true, "message": "Hello"})
	s.edges[acme+"/promote_pages"] = []obj{s.things["801"]}
	s.put("", "55", "", obj{"name": "The business"})
	s.edges["55/owned_ad_accounts"] = s.edges["me/adaccounts"]
	return s
}

// put adds a thing to an ad account, and to its list there.
func (s *graph) put(edge, id, account string, of obj) obj {
	of["id"] = id
	if account != "" {
		of["account_id"] = strings.TrimPrefix(account, "act_")
	}
	s.things[id] = of
	if edge != "" {
		s.edges[account+"/"+edge] = append(s.edges[account+"/"+edge], of)
	}
	return of
}

func proofOf(token string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(token))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *graph) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	maps.Copy(w.Header(), s.header)
	answers := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	fail := func(status, code, subcode int, message string) {
		w.WriteHeader(status)
		answers(obj{"error": obj{"message": message, "type": "OAuthException", "code": code, "error_subcode": subcode}})
	}
	path, below := strings.CutPrefix(r.URL.Path, "/"+meta.Version+"/")
	query := r.URL.Query()
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if r.Host != "graph.facebook.com" || !below {
		s.t.Errorf("a request goes to %s%s", r.Host, r.URL.Path)
	}
	if query.Has("access_token") || strings.Contains(r.URL.RawQuery, "_token}") {
		s.t.Errorf("%s has a token in its address", path)
	}
	proof := query.Get("appsecret_proof")
	if proof == "" && !s.open {
		fail(400, 100, 0, "API calls from the server require an appsecret_proof argument")
		return
	}
	if proof != "" && proof != proofOf(token) {
		s.t.Errorf("%s %s is signed with the wrong proof", r.Method, path)
	}
	s.calls = append(s.calls, r.Method+" "+path)
	if no, set := s.refuse[r.Method+" "+path]; set {
		part := strings.SplitN(no, " ", 4)
		var n [3]int
		for i := range n {
			n[i], _ = strconv.Atoi(part[i])
		}
		fail(n[0], n[1], n[2], part[3])
		return
	}
	if path == "debug_token" {
		if token != app+"|"+secret {
			fail(400, 190, 0, "Invalid OAuth access token signature.")
			return
		}
		answers(obj{"data": s.tokens[strings.TrimSuffix(query.Get("input_token"), "-token")]})
		return
	}
	of, there := s.tokens[strings.TrimSuffix(token, "-token")]
	if !there || of["is_valid"] != true {
		fail(400, 190, 463, "Error validating access token")
		return
	}
	content, _ := io.ReadAll(r.Body)
	form, err := url.ParseQuery(string(content))
	if err != nil {
		s.t.Error(err)
	}
	for name := range form {
		if slices.Contains(unsent, strings.ToLower(name)) {
			s.t.Errorf("%s has %s in its body", path, name)
		}
	}
	if s.staff.answers(s, r.Method, path, token, query, form, answers, fail) {
		return
	}
	if is, set := s.files[r.Method+" "+path]; set {
		if r.Method == http.MethodGet || strings.HasSuffix(path, "/insights") {
			s.reads = append(s.reads, r)
		} else {
			s.writes, s.forms = append(s.writes, r.Method+" "+path), append(s.forms, form)
		}
		answers(is)
		return
	}
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/insights"):
		s.forms = append(s.forms, form)
		s.put("", "5001", acme, obj{"async_status": "Job Running", "async_percent_completion": 40})
		answers(obj{"report_run_id": "5001"})
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		s.writes, s.forms = append(s.writes, r.Method+" "+path+" "+token), append(s.forms, form)
		if _, edge, ok := strings.Cut(path, "/"); ok && r.Method == http.MethodPost {
			id := strconv.Itoa(9000 + len(s.writes))
			if edge == "copies" {
				answers(obj{"copied_campaign_id": id, "ad_object_ids": []any{}})
				return
			}
			answers(obj{"id": id})
			return
		}
		answers(obj{"success": true})
	default:
		s.reads = append(s.reads, r)
		s.shows(path, query, answers, fail)
	}
}

// shows answers a read: a thing with the fields that were asked for, or a page of a list.
func (s *graph) shows(path string, query url.Values, answers func(any), fail func(int, int, int, string)) {
	fields := strings.Split(query.Get("fields"), ",")
	only := func(of obj, strict bool) (obj, string) {
		out := obj{"id": of["id"]}
		for _, f := range fields {
			v, there := of[f]
			if !there && f == "account_id" && strict {
				return nil, f
			}
			if there {
				out[f] = v
			}
		}
		return out, ""
	}
	if of, there := s.things[path]; there {
		if path == "5001" {
			if s.looks--; s.looks < 0 {
				of["async_status"] = "Job Completed"
			}
		}
		out, no := only(of, true)
		if no != "" {
			fail(400, 100, 0, "(#100) Tried accessing nonexisting field ("+no+")")
			return
		}
		answers(out)
		return
	}
	if path == "me" {
		answers(obj{"id": "777"})
		return
	}
	id, _, isEdge := strings.Cut(path, "/")
	if _, there := s.things[id]; !isEdge || !there && id != "me" && s.edges[path] == nil {
		fail(400, 100, 33, "Unsupported get request. Object with ID '"+id+"' does not exist")
		return
	}
	limit, first := 25, 0
	if n, err := strconv.Atoi(query.Get("limit")); err == nil {
		limit = n
	}
	if n, err := strconv.Atoi(query.Get("after")); err == nil {
		first = n
	}
	all := s.edges[path]
	last := min(first+limit, len(all))
	data := []any{}
	for _, of := range all[min(first, last):last] {
		out, _ := only(of, false)
		if strings.HasSuffix(path, "insights") {
			out = of
		}
		data = append(data, out)
	}
	paging := obj{"cursors": obj{"before": "0", "after": strconv.Itoa(last)}}
	if last < len(all) {
		paging["next"] = "https://graph.facebook.com/" + meta.Version + "/" + path + "?access_token=read-token&after=" + strconv.Itoa(last)
	}
	answers(obj{"data": data, "paging": paging})
}

// acmes is the company Acme with this Meta. Ada is at that level in one ad account.
func acmes(t *testing.T, s *graph, level string) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, "module.yaml", program, s)
	engine.Given = module.Values{"app_id": app, "app_secret": secret, "read_token": "read-token", "operate_token": "operate-token", "admin_token": "admin-token"}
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
