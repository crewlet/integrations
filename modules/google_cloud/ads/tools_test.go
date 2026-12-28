package ads

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

const searched = "POST " + at + "/" + shop + "/googleAds:search"

// AN AGENT READS A QUERY AS A TABLE, in the order of its SELECT, an empty place where a row has
// nothing, and learns where it goes on.
func TestAQueryIsATable(t *testing.T) {
	e, g := working(t, "read")
	row := func(name, cost string) obj {
		return obj{"campaign": obj{"name": name}, "metrics": obj{"costMicros": cost}}
	}
	g.Answers[searched] = obj{"fieldMask": "campaign.name,metrics.costMicros,campaign.endDateTime", "results": []any{row("Spring\nSale", "5"), row("Summer", "7"), obj{"campaign": obj{"name": "Autumn", "endDateTime": "2027-01-01"}}}}
	ask := func(more map[string]any) (string, error) {
		args := map[string]any{"account": shop, "query": "SELECT campaign.name, metrics.cost_micros, campaign.end_date_time FROM campaign"}
		for k, v := range more {
			args[k] = v
		}
		return e.Tool("ada", "query", args)
	}
	const head = "campaign.name | metrics.cost_micros | campaign.end_date_time\n"
	for want, more := range map[string]map[string]any{
		head + "Spring Sale | 5 | \nSummer | 7 | \nAutumn |  | 2027-01-01\n":                                        nil,
		head + "Spring Sale | 5 | \nSummer | 7 | \nThese are rows 1 to 2, and there are more: go on with from 2.\n": {"limit": 2},
		head + "Autumn |  | 2027-01-01\n":                    {"limit": 2, "from": 2},
		"There is nothing from row 3 on: the query has 3.\n": {"from": 3},
		head + "Spring Sale | 5 | \nSummer | 7 | \nAutumn |  | 2027-01-01\nThese are all 3 that the query's LIMIT lets through.\n": {"query": "SELECT campaign.name FROM campaign LIMIT 3"},
	} {
		if text, err := ask(more); err != nil || text != want {
			t.Errorf("with %v Ada reads\n%s%v\nwant\n%s", more, text, err, want)
		}
	}
	if _, err := ask(map[string]any{"limit": 2, "from": 2}); err != nil || g.Bodies[searched]["query"] != "SELECT campaign.name, metrics.cost_micros, campaign.end_date_time FROM campaign LIMIT 5 " {
		t.Errorf("Google is asked %q, %v", g.Bodies[searched]["query"], err)
	}
	for name, more := range map[string]map[string]any{"too many": {"limit": 1001}, "less than one": {"limit": -1}, "from before the first": {"from": -1}, "too far": {"limit": 1000, "from": 9001}} {
		if text, err := ask(more); err == nil {
			t.Errorf("%s: Ada reads %q", name, text)
		}
	}
	g.Answers[searched] = obj{}
	if text, err := ask(nil); err != nil || text != "Google has no rows for this.\n" {
		t.Errorf("Ada reads %q, %v", text, err)
	}
	g.Refuse[searched] = "400 Unrecognized field in the query: 'campaign.nam'."
	_, err := ask(nil)
	growthtest.Refused(t, err, "Unrecognized field in the query")
}

// GOOGLE ANSWERS WITH NO MORE ROWS THAN AN AGENT IS SHOWN, and a LIMIT in a quoted text is none.
func TestAQueryIsBounded(t *testing.T) {
	const q = "SELECT campaign.name FROM campaign"
	for query, want := range map[string]struct {
		sent string
		own  bool
	}{
		q:                                   {q + " LIMIT 11 ", false},
		" " + q + " ;":                      {q + " LIMIT 11 ", false},
		q + " LIMIT 5":                      {q + " LIMIT 5", true},
		q + " limit 11":                     {q + " limit 11", true},
		q + " LIMIT 5000":                   {q + " LIMIT 11", false},
		q + " LIMIT 5000 PARAMETERS a=true": {q + " LIMIT 11 PARAMETERS a=true", false},
		q + " PARAMETERS a=true":            {q + " LIMIT 11 PARAMETERS a=true", false},
		q + " WHERE a = 'no LIMIT 9'":       {q + " WHERE a = 'no LIMIT 9' LIMIT 11 ", false},
		q + ` WHERE a = 'it\'s LIMIT 9'`:    {q + ` WHERE a = 'it\'s LIMIT 9' LIMIT 11 `, false},
		q + ` WHERE a = "'" LIMIT 5000`:     {q + ` WHERE a = "'" LIMIT 11`, false},
		q + " WHERE a = 'é' LIMIT 5000":     {q + " WHERE a = 'é' LIMIT 11", false},
		q + " WHERE campaign.limit_x = 1":   {q + " WHERE campaign.limit_x = 1 LIMIT 11 ", false},
		q + " WHERE a = 'x PARAMETERS y' ":  {q + " WHERE a = 'x PARAMETERS y' LIMIT 11 ", false},
	} {
		if sent, own := bounded(query, 11); sent != want.sent || own != want.own {
			t.Errorf("%q is sent as %q, own %v", query, sent, own)
		}
	}
}

// THE LIST OF ALL THAT AN ACCOUNT GETS IN TO is cut to the agent's own ad accounts.
func TestTheListIsCutToTheAgentsOwn(t *testing.T) {
	e, g := working(t, "read")
	g.Gives(e.Agents["ada"].Account.Name, shop, "READ_ONLY")
	g.Gives(e.Agents["ada"].Account.Name, theirs, "READ_ONLY")
	text, err := e.Tool("ada", "read", map[string]any{"operation": listed})
	if err != nil || !strings.Contains(text, shop) || strings.Contains(text, theirs) || strings.Contains(text, manager) {
		t.Errorf("Ada reads %s, %v", text, err)
	}
}

// EVERY METHOD THAT READS GOES OUT as the table has it: its address, its token, the manager account
// of an ad account, and, where Google takes it by POST, a line of the definition that says that it
// only reads.
func TestEveryMethodThatReadsGoesOut(t *testing.T) {
	e, g := working(t, "read")
	for _, op := range operations() {
		if op.Class != growth.Read {
			continue
		}
		address, path := op.URL, []any{}
		for {
			before, rest, more := strings.Cut(address, "{")
			if !more {
				break
			}
			name, after, _ := strings.Cut(rest, "}")
			value := "5"
			if name == "customersId" {
				value = shop
			}
			address, path = before+value+after, append(path, name+"="+value)
		}
		args := map[string]any{"operation": op.ID, "path": path}
		if op.Method == "POST" {
			args["body"] = `{}`
		}
		g.forget()
		if _, err := e.Tool("ada", "read", args); err != nil {
			t.Errorf("%s: %v", op.ID, err)
			continue
		}
		asked, through := slices.Concat(g.Reads, g.Writes), ""
		if strings.Contains(op.URL, "{customersId}") {
			through = manager
		}
		if want := op.Method + " " + strings.TrimPrefix(address, "https://"); asked[len(asked)-1] != want || g.Signed[len(g.Signed)-1] != "ada-"+signed {
			t.Errorf("%s asks %s as %s, want %s", op.ID, asked[len(asked)-1], g.Signed[len(g.Signed)-1], want)
		}
		if op.ID != listed && g.through[len(g.through)-1] != through {
			t.Errorf("%s goes through %q", op.ID, g.through[len(g.through)-1])
		}
	}
}

// AN AGENT READS WHAT GOOGLE SAYS IS WRONG, which Google Ads puts among an error's details.
func TestAnAgentReadsWhatIsWrong(t *testing.T) {
	e, g := working(t, "read")
	whole := g.Product
	g.Product = func(email, to string, r *http.Request, body obj) (int, any) {
		if to != "POST "+at+"/"+shop+":generateKeywordIdeas" {
			return whole(email, to, r, body)
		}
		return fault(400, "keywordPlanIdeaError", "URL_CRAWL_ERROR", "The page could not be read.")
	}
	_, err := e.Tool("ada", "read", map[string]any{"operation": prefix + "customers.generateKeywordIdeas", "path": []any{"customersId=" + shop}, "body": `{}`})
	growthtest.Refused(t, err, "The page could not be read.")
	if strings.Contains(fmt.Sprint(err), "contains an error") {
		t.Errorf("Ada reads %v", err)
	}
}

// Each level has the tools of its own and of those below it.
func TestWhatEachLevelMay(t *testing.T) {
	pause := map[string]any{"resources": []any{running}}
	lower := map[string]any{"budget": large, "amount": "5"}
	rename := mutate("campaigns", updating(running, "name", `"name": "x"`))
	gone := mutate("campaigns", removing(running))
	for level, may := range map[string][4]bool{"read": {}, "operate": {true, true, true, false}, "administer": {true, true, true, true}} {
		e, _ := working(t, level)
		for i, one := range []struct {
			tool string
			args map[string]any
		}{{"pause", pause}, {"set_budget", lower}, {"change", rename}, {"administer", gone}} {
			if _, err := e.Plan("ada", one.tool, one.args); (err == nil) != may[i] {
				t.Errorf("%s: %s is planned with %v", level, one.tool, err)
			}
		}
	}
}
