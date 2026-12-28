package growth

import (
	"context"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// ads is a table with what no product before it had.
var ads = Catalog{
	At: "Ads", Levels: []string{"read", "operate", "administer"},
	Needs: map[Class]string{Read: "read", Operate: "operate", Admin: "administer"},
	Operations: func() []Operation {
		return []Operation{
			{ID: "ads.report", Method: "GET", URL: "https://ads.googleapis.com/v1/{account}/report", Repeats: []string{"metrics"}, As: "read"},
			{ID: "ads.groups.patch", Method: "PATCH", URL: "https://ads.googleapis.com/v1/{account}/groups/{group}", Class: Operate, As: "manage",
				Fields: []Field{{Path: "lines.state", Class: Admin, Safe: []any{"ENABLED", "DISABLED"}}, {Path: "name", Class: Operate}}},
		}
	},
}

func says(t *testing.T, err error, words string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), words) {
		t.Errorf("it says %v, want %q", err, words)
	}
}

// Only a parameter that Google takes more than once may stand there twice, in one spelling: of
// any other it would read one that nobody looked at.
func TestAParameterStandsTwiceWhereGoogleRepeatsIt(t *testing.T) {
	ask := func(query ...string) (*Call, error) {
		return ads.Call(Asked{Operation: "ads.report", Path: []string{"account=pub-1"}, Query: query}, "read", "read")
	}
	call, err := ask("metrics=CLICKS", "metrics=EARNINGS", "limit=5")
	if err != nil {
		t.Fatal(err)
	}
	req, err := call.Request(context.Background())
	if err != nil || req.URL.RawQuery != "limit=5&metrics=CLICKS&metrics=EARNINGS" {
		t.Errorf("it asks for %v, %v", req.URL, err)
	}
	_, err = ask("limit=5", "limit=6")
	says(t, err, "The query has limit twice")
	_, err = ask("reportName=a", "report_name=b")
	says(t, err, "The query has reportName twice, as report_name too")
	_, err = ads.Call(Asked{Operation: "ads.report", Path: []string{"account=pub-1", "account=pub-2"}}, "read", "read")
	says(t, err, "The path has account twice")
}

// A mask can name a map's key, which only the product reads. What it gives is judged by the same
// table as what a mask says.
func TestWhatTheProductGivesIsJudged(t *testing.T) {
	line := func(before, after string) []Change {
		return []Change{{Path: `lines["12"].state`, Was: before, Now: after}}
	}
	for name, one := range map[string]struct {
		given []Change
		tool  string
		want  module.Class
		no    string
	}{
		"a line is turned off":               {given: line("ENABLED", "DISABLED"), tool: "change", want: module.ClassOperate},
		"a line is removed":                  {given: line("ENABLED", "REMOVED"), tool: "administer", want: module.ClassAdmin},
		"a line is removed by change":        {given: line("ENABLED", "REMOVED"), tool: "change", no: "Call it with the tool administer"},
		"a field nobody thought of":          {given: []Change{{Path: `lines["12"]`, Was: "a", Now: "b"}}, tool: "administer", want: module.ClassAdmin},
		"a line stays as it is":              {given: line("ENABLED", "ENABLED"), tool: "change", no: "It is so already"},
		"it changes nothing":                 {given: []Change{}, tool: "change", no: "It is so already"},
		"nothing given, and the mask counts": {tool: "administer", want: module.ClassAdmin},
	} {
		t.Run(name, func(t *testing.T) {
			call, err := ads.Call(Asked{Operation: "ads.groups.patch", Path: []string{"account=pub-1", "group=7"},
				Query: []string{`updateMask=name,lines["12"].state`}, Body: `{"name":"New","lines":{"12":{"state":"DISABLED"}}}`}, one.tool, "administer")
			if err != nil {
				t.Fatal(err)
			}
			call.Given = one.given
			plan, err := ads.Plan(context.Background(), one.tool, Act{Call: call, To: "change a group", About: "group 7"})
			if one.no != "" {
				says(t, err, one.no)
				return
			}
			if err != nil || plan.Class != one.want {
				t.Fatalf("it is %q, %v, want %q", plan.Class, err, one.want)
			}
			if one.given != nil {
				field := plan.Changes[0].Fields[0]
				if field.Label != one.given[0].Path || field.Before != one.given[0].Was || field.After != one.given[0].Now {
					t.Errorf("an administrator reads %+v", field)
				}
			}
		})
	}
}
