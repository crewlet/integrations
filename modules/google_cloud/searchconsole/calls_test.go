package searchconsole

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

func at(site string) string {
	return "searchconsole.googleapis.com/webmasters/v3/sites/" + url.PathEscape(site)
}

// EVERY CALL IS HELD TO THE AGENT'S PROPERTIES, in whichever place the method names one, before
// anything goes out: its account may be a user of more.
func TestACallOutsideTheAgentsPropertiesIsNotMade(t *testing.T) {
	e, g := working(t, "administer", blog, domain)
	g.Gives(g.Accounts[0].Email, theirs, "siteOwner")
	reads := map[string]map[string]any{
		"a property in the address": {"operation": "webmasters.sites.get", "path": []any{"siteUrl=" + theirs}},
		"the one above":             {"operation": "webmasters.sitemaps.list", "path": []any{"siteUrl=" + shop}},
		"a property in the body":    {"operation": "searchconsole.urlInspection.index.inspect", "body": `{"siteUrl": "` + theirs + `", "inspectionUrl": "` + theirs + `a"}`},
		"the other spelling":        {"operation": "searchconsole.urlInspection.index.inspect", "body": `{"site_url": "` + theirs + `", "inspection_url": "` + theirs + `a"}`},
		"both spellings":            {"operation": "searchconsole.urlInspection.index.inspect", "body": `{"siteUrl": "` + blog + `", "site_url": "` + theirs + `", "inspectionUrl": "` + blog + `a"}`},
		"a page of another":         {"operation": "searchconsole.urlInspection.index.inspect", "body": `{"siteUrl": "` + blog + `", "inspectionUrl": "` + theirs + `a"}`},
		"a step up":                 {"operation": "searchconsole.urlInspection.index.inspect", "body": `{"siteUrl": "` + blog + `", "inspectionUrl": "` + blog + `%252e%252e/a"}`},
		"a page in the query":       {"operation": "indexing.urlNotifications.getMetadata", "query": []any{"url=" + shop + "a"}},
		"a resource":                {"operation": "siteVerification.webResource.get", "path": []any{"id=" + url.PathEscape(theirs)}},
		"a domain's resource":       {"operation": "siteVerification.webResource.get", "path": []any{"id=dns://example.net"}},
		"a token":                   {"operation": "siteVerification.webResource.getToken", "body": `{"site": {"type": "SITE", "identifier": "` + theirs + `"}, "verificationMethod": "FILE"}`},
		"no property at all":        {"operation": "siteVerification.webResource.getToken", "body": `{}`},
	}
	for name, args := range reads {
		if _, err := e.Tool("ada", "read", args); err == nil {
			t.Errorf("%s: it is read", name)
		}
	}
	changes := map[string]struct {
		tool string
		args map[string]any
	}{
		"a sitemap":        {"submit_sitemap", map[string]any{"site": theirs, "sitemap": theirs + "s.xml"}},
		"a page":           {"notify_indexing", map[string]any{"url": shop + "jobs"}},
		"ownership":        {"verify_site", map[string]any{"site": theirs, "method": "FILE"}},
		"owners":           {"update_owners", map[string]any{"site": theirs, "add": []any{"jane@example.com"}}},
		"another resource": {"administer", map[string]any{"operation": "siteVerification.webResource.patch", "path": []any{"id=" + blog}, "body": `{"site": {"type": "SITE", "identifier": "` + theirs + `"}}`}},
		"a removal":        {"administer", map[string]any{"operation": "webmasters.sites.delete", "path": []any{"siteUrl=" + theirs}}},
	}
	for name, c := range changes {
		if _, err := e.Plan("ada", c.tool, c.args); err == nil {
			t.Errorf("%s: it is planned", name)
		}
	}
	if len(g.Signed) != 0 {
		t.Errorf("Google was asked %v %v", g.Reads, g.Writes)
	}
}

// A list has the agent's own properties alone, and nothing about the others.
func TestAListIsCutToTheAgentsProperties(t *testing.T) {
	e, g := working(t, "administer", shop)
	g.Gives(g.Accounts[0].Email, theirs, "siteOwner")
	g.Answers["GET www.googleapis.com/siteVerification/v1/webResource"] = obj{"items": []any{
		obj{"id": "x", "site": obj{"type": "SITE", "identifier": "https://www.example.com"}, "owners": []any{"jane@example.com"}},
		obj{"id": "y", "site": obj{"type": "SITE", "identifier": theirs}, "owners": []any{"bob@example.net"}},
	}}
	for _, id := range lists {
		text, err := e.Tool("ada", "read", map[string]any{"operation": id})
		if err != nil || !strings.Contains(text, "www.example.com") || strings.Contains(text, "example.net") {
			t.Errorf("%s reads %s, %v", id, text, err)
		}
	}
	text, err := e.Tool("ada", "sites", nil)
	if err != nil || strings.TrimSpace(text) != shop+" | Owner" {
		t.Errorf("sites says %q, %v", text, err)
	}
}

func TestASearchReport(t *testing.T) {
	e, g := working(t, "read", shop)
	to := "POST " + at(shop) + "/searchAnalytics/query"
	g.Answers[to] = obj{"rows": []any{obj{"keys": []any{"red shoes"}, "clicks": 12, "impressions": 340, "ctr": 0.03529, "position": 4.26}},
		"metadata": obj{"firstIncompleteDate": "2026-12-27"}}
	text, err := e.Tool("ada", "search_analytics", map[string]any{"site": shop, "start": "2026-12-01", "end": "2026-12-28",
		"dimensions": []any{"query"}, "filters": []any{"query contains red shoes", "country equals deu"}, "type": "image", "limit": 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{shop + ", 2026-12-01 to 2026-12-28, in Pacific time", "What is from 2026-12-27 on may still change.",
		"query | clicks | impressions | ctr | position", "red shoes | 12 | 340 | 3.53% | 4.3", "There may be more: go on with from 1."} {
		if !strings.Contains(text, line+"\n") {
			t.Errorf("it reads\n%s\nwithout %q", text, line)
		}
	}
	sent := g.Bodies[to]
	filters := sent["dimensionFilterGroups"].([]any)[0].(obj)["filters"].([]any)
	if sent["type"] != "image" || sent["rowLimit"] != 1.0 || filters[0].(obj)["expression"] != "red shoes" || filters[1].(obj)["operator"] != "equals" {
		t.Errorf("Google is asked with %v", sent)
	}
	if g.Signed[len(g.Signed)-1] != "ada-read" {
		t.Errorf("it is signed with %v", g.Signed)
	}
	for _, no := range []map[string]any{{"site": shop, "filters": []any{"query shoes"}}, {"site": shop, "limit": 1001}, {"site": shop, "range": "yesterday", "start": "2026-12-01"},
		{"site": shop, "start": "2026-12-02", "end": "2026-12-01"}} {
		if _, err = e.Tool("ada", "search_analytics", no); err == nil {
			t.Errorf("%v is taken", no)
		}
	}
}

// Of the changes, those that nobody has to allow are made at once, each with the narrowest scope.
func TestWhatIsDoneAtOnce(t *testing.T) {
	e, g := working(t, "operate", shop)
	for name, c := range map[string]struct {
		tool, at, as string
		args         map[string]any
	}{
		"a sitemap": {"submit_sitemap", "PUT " + at(shop) + "/sitemaps/" + url.PathEscape(shop+"s.xml"), "ada-manage", map[string]any{"site": shop, "sitemap": shop + "s.xml"}},
		"a page":    {"notify_indexing", "POST indexing.googleapis.com/v3/urlNotifications:publish", "ada-index", map[string]any{"url": shop + "jobs/1", "gone": true}},
		"another": {"change", "DELETE " + at(shop) + "/sitemaps/" + url.PathEscape(shop+"s.xml"), "ada-manage",
			map[string]any{"operation": "webmasters.sitemaps.delete", "path": []any{"siteUrl=" + shop, "feedpath=" + shop + "s.xml"}}},
	} {
		plan, err := e.Plan("ada", c.tool, c.args)
		if err != nil || plan.Class != module.ClassOperate {
			t.Errorf("%s: the plan is %+v, %v", name, plan, err)
			continue
		}
		g.Writes, g.Signed = nil, nil
		told, err := e.Allow("ada", c.tool, c.args)
		if err != nil || told[0].Outcome != moduletest.Made || !slices.Equal(g.Writes, []string{c.at}) || !slices.Equal(g.Signed, []string{c.as}) {
			t.Errorf("%s: %+v, %v, with %v signed by %v", name, told, err, g.Writes, g.Signed)
		}
	}
	if sent := g.Bodies["POST indexing.googleapis.com/v3/urlNotifications:publish"]; sent["type"] != "URL_DELETED" {
		t.Errorf("Google is told %v", sent)
	}
}

// WHO OWNS A PROPERTY IS AN ADMINISTRATOR'S TO ALLOW, who reads the owners before and after. The
// agent's own account goes off them by a call of its own alone.
func TestOwnersAreAnAdministratorsToAllow(t *testing.T) {
	e, g := working(t, "administer", shop)
	self := g.Accounts[0].Email
	g.owners[shop] = []string{self, "jane@example.com"}
	args := map[string]any{"site": shop, "add": []any{"Bob@example.com"}, "remove": []any{"JANE@example.com"}}
	plan, err := e.Plan("ada", "update_owners", args)
	if err != nil || plan.Class != module.ClassAdmin || len(plan.Changes[0].Fields) != 1 {
		t.Fatalf("the plan is %+v, %v", plan, err)
	}
	if f := plan.Changes[0].Fields[0]; f.Before != `["`+self+`","jane@example.com"]` || f.After != `["`+self+`","Bob@example.com"]` {
		t.Errorf("an administrator reads %+v", f)
	}
	if _, err = e.Allow("ada", "update_owners", args); err != nil {
		t.Fatal(err)
	}
	sent := g.Bodies["PUT www.googleapis.com/siteVerification/v1/webResource/"+url.PathEscape(shop)]
	if site := sent["site"].(obj); site["identifier"] != shop || len(sent["owners"].([]any)) != 2 {
		t.Errorf("Google is sent %v", sent)
	}
	for name, c := range map[string]struct {
		tool, says string
		args       map[string]any
	}{
		"nobody":            {"update_owners", "whose email", map[string]any{"site": shop}},
		"no owner":          {"update_owners", "is no owner", map[string]any{"site": shop, "remove": []any{"eve@example.com"}}},
		"an owner already":  {"update_owners", "It is so already", map[string]any{"site": shop, "add": []any{"jane@example.com"}}},
		"itself":            {"update_owners", "your own account", map[string]any{"site": shop, "remove": []any{self}}},
		"itself in a body":  {"administer", "your own account", map[string]any{"operation": "siteVerification.webResource.patch", "path": []any{"id=" + url.PathEscape(shop)}, "body": `{"owners": ["jane@example.com"]}`}},
		"by the wrong tool": {"change", "administer", map[string]any{"operation": "webmasters.sites.delete", "path": []any{"siteUrl=" + shop}}},
	} {
		if _, err := e.Plan("ada", c.tool, c.args); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: it says %v, want %q", name, err, c.says)
		}
	}
	final, err := e.Plan("ada", "administer", map[string]any{"operation": "siteVerification.webResource.delete", "path": []any{"id=" + url.PathEscape(shop)}})
	if err != nil || !final.Final || final.To != "stop being an owner of "+shop {
		t.Errorf("giving it up is planned as %+v, %v", final, err)
	}
}

// A property is proven by what fits it, and the token is the agent's own to read.
func TestVerifyingAProperty(t *testing.T) {
	e, g := working(t, "administer", shop, domain)
	g.Answers["POST www.googleapis.com/siteVerification/v1/token"] = obj{"token": "google1234.html"}
	text, err := e.Tool("ada", "verification_token", map[string]any{"site": shop, "method": "FILE"})
	if err != nil || !strings.HasPrefix(text, "google1234.html\n") || g.Signed[len(g.Signed)-1] != "ada-prove" {
		t.Errorf("it reads %q, %v, signed with %v", text, err, g.Signed)
	}
	plan, err := e.Plan("ada", "verify_site", map[string]any{"site": domain, "method": "DNS_TXT"})
	if err != nil || plan.Class != module.ClassAdmin || plan.To != "become an owner of "+domain {
		t.Errorf("the plan is %+v, %v", plan, err)
	}
	_, err = e.Tool("ada", "verification_token", map[string]any{"site": domain, "method": "FILE"})
	growthtest.Refused(t, err, "does not prove")
}

// THE DEFINITION AND THE TABLE SAY THE SAME of which methods only read, and each method of the
// table names its class's level.
func TestTheTableFitsTheDefinition(t *testing.T) {
	e, _ := working(t, "read", shop)
	text, err := e.Tool("ada", "operations", nil)
	if err != nil || strings.Count(text, "\n") != len(operations()) {
		t.Fatalf("it lists %q, %v", text, err)
	}
	for _, line := range []string{
		"webmasters.sites.delete | DELETE " + sites + "/{siteUrl} | administer | asks an administrator | can't be undone | role: any | needs the level administer | The agent's access goes with it, and only an owner gives it back.",
		"webmasters.sitemaps.submit | PUT " + sites + "/{siteUrl}/sitemaps/{feedpath} | change | at once | role: Full user | needs the level operate",
		"searchconsole.urlTestingTools.mobileFriendlyTest.run | POST " + inspects + "/urlTestingTools/mobileFriendlyTest:run | not offered: Google took this test away on December 1, 2023.",
	} {
		if !strings.Contains(text, line+"\n") {
			t.Errorf("it lists\n%s\nwithout %q", text, line)
		}
	}
	for _, op := range operations() {
		if op.Reads != (op.Method == "POST" && op.Class == 0) {
			t.Errorf("%s: that it reads is told as %v", op.ID, op.Reads)
		}
		if (op.As == "") != (op.Class > 4) {
			t.Errorf("%s is signed as %q", op.ID, op.As)
		}
	}
	if text, err = e.Tool("ada", "operations", map[string]any{"text": "sitemaps", "kind": "read"}); err != nil || strings.Count(text, "\n") != 2 {
		t.Errorf("sitemaps finds %q, %v", text, err)
	}
	_, err = e.Tool("ada", "read", map[string]any{"operation": "searchconsole.urlTestingTools.mobileFriendlyTest.run"})
	growthtest.Refused(t, err, "not offered")
}
