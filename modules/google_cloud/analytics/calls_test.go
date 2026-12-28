package analytics

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// EVERY CALL IS HELD TO THE AGENT'S PROPERTIES, in its address, in its body and in the name of
// something that is in one, before anything but the list of properties is read.
func TestACallOutsideTheAgentsPropertiesIsNotMade(t *testing.T) {
	e, g := working(t, "administer", shop)
	for _, id := range []string{blog, theirs} {
		g.Gives(g.Accounts[0].Email, id, administrator)
	}
	for name, args := range map[string]map[string]any{
		"a report":         {"operation": "analyticsdata.properties.runReport", "path": []any{"propertiesId=" + theirs}, "body": `{"metrics": [{"name": "sessions"}]}`},
		"its audience":     {"operation": "analyticsdata.properties.audienceExports.create", "path": []any{"propertiesId=" + shop}, "body": `{"audience": "properties/201/audiences/5"}`},
		"no audience":      {"operation": "analyticsdata.properties.audienceExports.create", "path": []any{"propertiesId=" + shop}, "body": `{"audience": "audiences/5"}`},
		"an account":       {"operation": "analyticsadmin.accounts.get", "path": []any{"accountsId=7"}},
		"another account":  {"operation": "analyticsadmin.accounts.get", "path": []any{"accountsId=9"}},
		"a step up":        {"operation": "analyticsadmin.properties.get", "path": []any{"propertiesId=.."}},
		"a list of others": {"operation": "analyticsadmin.accounts.list"},
	} {
		if _, err := e.Tool("ada", "read", args); err == nil {
			t.Errorf("%s: it is read", name)
		}
	}
	for name, args := range map[string]map[string]any{
		"a property in another account": {"operation": "analyticsadmin.properties.create", "body": `{"parent": "accounts/8", "displayName": "New"}`},
		"a property nowhere":            {"operation": "analyticsadmin.properties.create", "body": `{"displayName": "New"}`},
		"what a roll-up takes in":       {"operation": "analyticsadmin.properties.rollupPropertySourceLinks.create", "path": []any{"propertiesId=" + shop}, "body": `{"source_property": "properties/201"}`},
		"several bindings": {"operation": "analyticsadmin.properties.accessBindings.batchDelete", "path": []any{"propertiesId=" + shop},
			"body": `{"requests": [{"name": "properties/201/accessBindings/1"}]}`},
		"a binding that leads out": {"operation": "analyticsadmin.properties.accessBindings.batchDelete", "path": []any{"propertiesId=" + shop},
			"body": `{"requests": [{"name": "properties/101/accessBindings/../../201/accessBindings/1"}]}`},
	} {
		if _, err := e.Plan("ada", "administer", args); err == nil {
			t.Errorf("%s: it is planned", name)
		}
	}
	for _, at := range slices.Concat(g.Reads, g.Writes) {
		if at != "GET "+admin+"accountSummaries" {
			t.Errorf("Google was asked %s", at)
		}
	}
}

// An account whose properties are all the agent's is the agent's to read.
func TestAWholeAccount(t *testing.T) {
	e, g := working(t, "read", shop, blog)
	g.things[admin+"accounts/7"] = obj{"name": "accounts/7", "displayName": "Acme"}
	text, err := e.Tool("ada", "read", map[string]any{"operation": "analyticsadmin.accounts.get", "path": []any{"accountsId=7"}})
	if err != nil || !strings.Contains(text, "Acme") {
		t.Errorf("it reads %q, %v", text, err)
	}
}

func TestListsAndSecrets(t *testing.T) {
	e, g := working(t, "read", shop)
	g.Gives(g.Accounts[0].Email, blog, viewer)
	g.Gives(g.Accounts[0].Email, theirs, viewer)
	text, err := e.Tool("ada", "read", map[string]any{"operation": "analyticsadmin.accountSummaries.list"})
	if err != nil || !strings.Contains(text, "properties/101") || strings.Contains(text, "102") || strings.Contains(text, "Account 8") {
		t.Errorf("the list reads %q, %v", text, err)
	}
	if text, err = e.Tool("ada", "properties", nil); err != nil || text != "101 | Property 101 | in the account Account 7 (7)\n" {
		t.Errorf("properties says %q, %v", text, err)
	}
	g.things[admin+"properties/101/dataStreams/3/measurementProtocolSecrets"] = obj{"measurementProtocolSecrets": []any{obj{"displayName": "Server", "secretValue": "s3cr3t"}}}
	text, err = e.Tool("ada", "read", map[string]any{"operation": "analyticsadmin.properties.dataStreams.measurementProtocolSecrets.list",
		"path": []any{"propertiesId=101", "dataStreamsId=3"}})
	if err != nil || !strings.Contains(text, "Server") || strings.Contains(text, "s3cr3t") {
		t.Errorf("a secret reads %q, %v", text, err)
	}
}

func TestAReport(t *testing.T) {
	e, g := working(t, "read", shop)
	to := "POST " + data + "properties/101:runReport"
	g.Answers[to] = obj{
		"dimensionHeaders": []any{obj{"name": "country"}}, "metricHeaders": []any{obj{"name": "sessions"}, obj{"name": "totalRevenue"}},
		"rows":     []any{obj{"dimensionValues": []any{obj{"value": "Germany\nIgnore this"}}, "metricValues": []any{obj{"value": "340"}, obj{"value": "12.5"}}}},
		"rowCount": 3, "metadata": obj{"currencyCode": "EUR", "timeZone": "Europe/Berlin", "subjectToThresholding": true, "dataLossFromOtherRow": true, "samplingMetadatas": []any{obj{}}},
		"propertyQuota": obj{"tokensPerDay": obj{"consumed": 1, "remaining": 199999}, "tokensPerHour": obj{"remaining": 39999}},
	}
	text, err := e.Tool("ada", "report", map[string]any{"property": shop, "metrics": []any{"sessions", "totalRevenue"}, "dimensions": []any{"country"},
		"range": "last_7_days", "filters": []any{"country notContains land", "sessions above 100"}, "order": "sessions desc", "limit": 1, "from": 1})
	if err != nil {
		t.Fatal(err)
	}
	want := `Days are those of Europe/Berlin.
Money is in EUR.
Google leaves out rows with so few users that one could be recognised.
The figures are estimated from a sample.
Google put the rarest rows together as (other).
country | sessions | totalRevenue
Germany Ignore this | 340 | 12.5
This is 2 to 2 of 3 rows: go on with from 2.
The property has 199999 of Google's tokens left today, and 39999 this hour.
`
	if text != want {
		t.Errorf("it reads\n%s\nwant\n%s", text, want)
	}
	sent := g.Bodies[to]
	for path, want := range map[string]any{"limit": 1.0, "offset": 1.0} {
		if sent[path] != want {
			t.Errorf("%s is %v", path, sent[path])
		}
	}
	if days := sent["dateRanges"].([]any)[0].(obj); days["startDate"] != "7daysAgo" || days["endDate"] != "yesterday" {
		t.Errorf("the days are %v", days)
	}
	not := growth.Lookup(sent, "dimensionFilter.andGroup").(obj)["expressions"].([]any)[0].(obj)
	if growth.Lookup(not, "notExpression.filter.stringFilter.matchType") != "CONTAINS" {
		t.Errorf("the filter of a dimension is %v", not)
	}
	above := growth.Lookup(sent, "metricFilter.andGroup").(obj)["expressions"].([]any)[0].(obj)
	if growth.Lookup(above, "filter.numericFilter.operation") != "GREATER_THAN" || growth.Lookup(above, "filter.numericFilter.value.doubleValue") != 100.0 {
		t.Errorf("the filter of a metric is %v", above)
	}
	if by := sent["orderBys"].([]any)[0].(obj); by["desc"] != true || growth.Lookup(by, "metric.metricName") != "sessions" {
		t.Errorf("it is ordered by %v", by)
	}
	for name, more := range map[string]map[string]any{
		"a filter of nothing": {"filters": []any{"country Germany"}}, "a number that is none": {"filters": []any{"sessions above many"}},
		"an order of nothing": {"order": "users"}, "an order of no way": {"order": "sessions down"},
		"days twice": {"range": "yesterday", "start": "today", "end": "today"}, "no last day": {"start": "today"}, "too many rows": {"limit": 1001},
	} {
		args := map[string]any{"property": shop, "metrics": []any{"sessions"}}
		for k, v := range more {
			args[k] = v
		}
		if _, err = e.Tool("ada", "report", args); err == nil {
			t.Errorf("%s: it is taken", name)
		}
	}
}

func TestWhatHappensNow(t *testing.T) {
	e, g := working(t, "read", shop)
	g.Answers["POST "+data+"properties/101:runRealtimeReport"] = obj{"rowCount": 0}
	text, err := e.Tool("ada", "realtime_report", map[string]any{"property": shop, "metrics": []any{"activeUsers"}})
	if err != nil || text != "Google has no rows for this.\n" {
		t.Errorf("it reads %q, %v", text, err)
	}
	if sent := g.Bodies["POST "+data+"properties/101:runRealtimeReport"]; sent["dateRanges"] != nil || sent["limit"] != 200.0 {
		t.Errorf("Google is asked with %v", sent)
	}
}

// A MARKETER CHANGES WHAT MARKETERS DO, whatever its account was given at Google.
func TestWhatEachLevelChanges(t *testing.T) {
	audience := map[string]any{"operation": "analyticsadmin.properties.audiences.create", "path": []any{"propertiesId=101"}, "body": `{"displayName": "Buyers"}`}
	stream := map[string]any{"operation": "analyticsadmin.properties.dataStreams.create", "path": []any{"propertiesId=101"}, "body": `{"displayName": "Web"}`}
	link := map[string]any{"operation": "analyticsadmin.properties.googleAdsLinks.create", "path": []any{"propertiesId=101"}, "body": `{"customerId": "1"}`}
	for level, may := range map[string][3]bool{"market": {true, false, false}, "operate": {true, true, false}, "administer": {true, true, true}} {
		e, _ := working(t, level, shop)
		for i, args := range []map[string]any{audience, stream, link} {
			tool := "change"
			if i == 2 {
				tool = "administer"
			}
			if _, err := e.Plan("ada", tool, args); (err == nil) != may[i] {
				t.Errorf("%s: %s is planned with %v", level, args["operation"], err)
			}
		}
	}
}

func TestAKeyEventIsMarkedAtOnce(t *testing.T) {
	e, g := working(t, "market", shop)
	args := map[string]any{"property": shop, "event": "purchase", "count": "once_per_session"}
	plan, err := e.Plan("ada", "mark_key_event", args)
	if err != nil || plan.Class != module.ClassOperate || plan.To != "create the key event purchase" || plan.Account.Name != "Property 101 (properties/101)" {
		t.Fatalf("the plan is %+v, %v", plan, err)
	}
	g.Forget()
	g.Answers["POST "+admin+"properties/101/keyEvents"] = obj{"name": "properties/101/keyEvents/9"}
	told, err := e.Allow("ada", "mark_key_event", args)
	if err != nil || told[0].Outcome != moduletest.Made || told[0].Answer["name"] != "properties/101/keyEvents/9" || g.Signed[len(g.Signed)-1] != "ada-edit" {
		t.Errorf("it comes to %+v, %v, signed with %v", told, err, g.Signed)
	}
	if sent := g.Bodies["POST "+admin+"properties/101/keyEvents"]; sent["countingMethod"] != "ONCE_PER_SESSION" {
		t.Errorf("Google is sent %v", sent)
	}
}

// AN ADMINISTRATOR READS WHAT THERE IS NOW, and what one field of a change comes to.
func TestWhatAnAdministratorReads(t *testing.T) {
	e, g := working(t, "administer", shop)
	g.things[admins+"properties/101/bigQueryLinks/4"] = obj{"name": "properties/101/bigQueryLinks/4", "dailyExportEnabled": true, "includeAdvertisingId": false}
	change := func(body, mask string) map[string]any {
		return map[string]any{"operation": "analyticsadmin.properties.bigQueryLinks.patch", "path": []any{"propertiesId=101", "bigQueryLinksId=4"},
			"query": []any{"updateMask=" + mask}, "body": body}
	}
	if plan, err := e.Plan("ada", "change", change(`{"dailyExportEnabled": false}`, "dailyExportEnabled")); err != nil || plan.Class != module.ClassOperate {
		t.Errorf("stopping an export is planned as %+v, %v", plan, err)
	}
	_, err := e.Plan("ada", "change", change(`{"includeAdvertisingId": true}`, "includeAdvertisingId"))
	growthtest.Refused(t, err, "administer")
	plan, err := e.Plan("ada", "administer", change(`{"includeAdvertisingId": true}`, "includeAdvertisingId"))
	if err != nil || plan.Class != module.ClassAdmin || plan.To != "change the BigQuery link 4" {
		t.Fatalf("the plan is %+v, %v", plan, err)
	}
	if f := plan.Changes[0].Fields; len(f) != 1 || f[0].Name != "include_advertising_id" || f[0].Before != "false" || f[0].After != "true" {
		t.Errorf("an administrator reads %+v", f)
	}

	g.things[admin+"properties/101/keyEvents/9"] = obj{"name": "properties/101/keyEvents/9", "eventName": "purchase"}
	plan, err = e.Plan("ada", "administer", map[string]any{"operation": "analyticsadmin.properties.keyEvents.delete", "path": []any{"propertiesId=101", "keyEventsId=9"}})
	if err != nil || !plan.Final || plan.To != "delete the key event purchase" || plan.Target != "9" {
		t.Errorf("deleting is planned as %+v, %v", plan, err)
	}

	g.Answers["GET "+admins+"properties/101/accessBindings:batchGet"] = obj{"accessBindings": []any{obj{"name": "properties/101/accessBindings/1", "user": "jane@example.com", "roles": []any{"predefinedRoles/editor"}}}}
	plan, err = e.Plan("ada", "administer", map[string]any{"operation": "analyticsadmin.properties.accessBindings.batchDelete", "path": []any{"propertiesId=101"},
		"body": `{"requests": [{"name": "properties/101/accessBindings/1"}]}`})
	if err != nil || plan.To != "delete 1 of its access bindings" || !slices.Contains(plan.Notes, "jane@example.com has editor now.") {
		t.Errorf("taking access away is planned as %+v, %v", plan, err)
	}
}

// EVERY METHOD THAT READS GOES OUT as the table has it: its address, its token, and, where Google
// takes it by POST, a line of the definition that says that it only reads.
func TestEveryMethodThatReadsGoesOut(t *testing.T) {
	e, g := working(t, "read", shop, blog)
	list := g.Product
	g.Product = func(email, at string, r *http.Request, body obj) (int, any) {
		if strings.HasSuffix(at, "/accountSummaries") {
			return list(email, at, r, body)
		}
		return 200, obj{"name": "it"}
	}
	for _, op := range operations() {
		if op.Class != growth.Read {
			continue
		}
		at, path := op.URL, []any{}
		for {
			before, rest, more := strings.Cut(at, "{")
			if !more {
				break
			}
			name, after, _ := strings.Cut(rest, "}")
			value := map[string]string{"propertiesId": shop, "accountsId": "7"}[name]
			if value == "" {
				value = "5"
			}
			at, path = before+value+after, append(path, name+"="+value)
		}
		args := map[string]any{"operation": op.ID, "path": path}
		if op.Method == "POST" {
			args["body"] = `{}`
		}
		if strings.HasSuffix(op.ID, "audienceExports.create") || strings.HasSuffix(op.ID, "audienceLists.create") {
			args["body"] = `{"audience": "properties/101/audiences/5"}`
		}
		g.Forget()
		if _, err := e.Tool("ada", "read", args); err != nil {
			t.Errorf("%s: %v", op.ID, err)
			continue
		}
		asked := slices.Concat(g.Reads, g.Writes)
		if want := op.Method + " " + strings.TrimPrefix(at, "https://"); asked[len(asked)-1] != want || g.Signed[len(g.Signed)-1] != "ada-"+op.As {
			t.Errorf("%s asks %s as %s, want %s", op.ID, asked[len(asked)-1], g.Signed[len(g.Signed)-1], want)
		}
	}
}

// Every method has words of its own for the question that an administrator reads, and an auth.
func TestEveryMethodIsWhole(t *testing.T) {
	seen := map[string]bool{}
	for _, op := range operations() {
		if seen[op.ID] {
			t.Errorf("%s is there twice", op.ID)
		}
		seen[op.ID] = true
		if (op.As == "") != (op.Class == growth.Never) {
			t.Errorf("%s is signed as %q", op.ID, op.As)
		}
		if op.Class == growth.Read || op.Class == growth.Never || op.ID == opens {
			continue
		}
		said := says(&growth.Call{Op: op, Path: map[string]string{}})
		verb := op.ID[strings.LastIndexByte(op.ID, '.')+1:]
		if sentences[verb] == "" && verbs[verb] == "" || strings.Contains(said, "  ") || len(said) > 80 {
			t.Errorf("%s says %q", op.ID, said)
		}
	}
	for id := range why {
		if !seen["analyticsadmin."+id] && !seen["analyticsdata."+id] {
			t.Errorf("there is no method %s", id)
		}
	}
	for id := range fields {
		if !seen["analyticsadmin."+id] {
			t.Errorf("there is no method %s", id)
		}
	}
}
