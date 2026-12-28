package growth

import (
	"context"
	"encoding/json"
	"io"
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
			{ID: "ads.pictures.upload", Method: "POST", URL: "https://ads.googleapis.com/upload/v1/{account}/pictures", Class: Operate, Upload: true, As: "manage"},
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

// THE BODY OF AN UPLOAD IS THE FILE ALONE. The engine puts it there as it sends the call, and an
// agent's own words never stand in its place.
func TestAnUploadSendsTheFile(t *testing.T) {
	ask := func(body string) (*Call, error) {
		return ads.Call(Asked{Operation: "ads.pictures.upload", Path: []string{"account=pub-1"}, Query: []string{"uploadType=media"}, Body: body}, "change", "operate")
	}
	_, err := ask(`{"name": "x"}`)
	says(t, err, "takes a file, and no body")
	call, err := ask("")
	if err != nil {
		t.Fatal(err)
	}
	plan := func() (module.PlanAnswer, error) {
		return ads.Plan(context.Background(), "change", Act{Call: call, To: "add a picture", About: "shot.png"})
	}
	_, err = plan()
	says(t, err, "a file goes with an upload")

	call.Place = "args.pictures[1]"
	for kind, want := range map[string]string{"image/png": "image/png", "": "application/octet-stream"} {
		call.File = &module.File{Name: "shot.png", Size: 9, Type: kind}
		is, err := plan()
		if err != nil {
			t.Fatal(err)
		}
		req := is.Writes[0].Request
		body, err := io.ReadAll(req.Body)
		if err != nil || string(body) != module.FileBytes("args.pictures[1]") || req.Header.Get("Content-Type") != want || req.URL.RawQuery != "uploadType=media" {
			t.Errorf("a file of the type %q is sent as %q to %s: %q, %v", kind, req.Header.Get("Content-Type"), req.URL, body, err)
		}
	}

	other, err := ads.New("ads.groups.patch", map[string]string{"account": "pub-1", "group": "7"}, nil, map[string]any{"name": "New"})
	if err != nil {
		t.Fatal(err)
	}
	other.File, other.Place = call.File, call.Place
	_, err = other.Request(context.Background())
	says(t, err, "a file goes with an upload")

	found, err := ads.Search(context.Background(), nil, module.ToolQuestion{Args: json.RawMessage(`{"text": "pictures"}`)})
	if err != nil || !strings.Contains(found.(string), " | sends a file | ") {
		t.Errorf("an agent finds %v, %v", found, err)
	}
}
