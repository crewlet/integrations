package growth_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
	"github.com/crewlet/integrations/modules/google_cloud/searchconsole"
)

// A product that a person signs in to has its APIs turned on, and no account is made that nobody
// would use.
func TestAProductWithoutAReader(t *testing.T) {
	program := searchconsole.Program()
	program.Company = growth.Setup{At: "Search Console", APIs: []string{"searchconsole.googleapis.com"}, NoReader: true}.Check
	e, g := growthtest.New(t, "..", "search_console", program)
	answer, err := e.Company(false)
	if err != nil || !g.APIs["searchconsole.googleapis.com"] || len(g.Accounts) != 0 || len(answer.Keep) != 0 {
		t.Errorf("it keeps %v, with the accounts %v and the APIs %v: %v", answer.Keep, g.Accounts, g.APIs, err)
	}
}

// A PRODUCT RESTS ON GOOGLE CLOUD'S OWN SIGN-IN. Where that is refused, a person is sent there,
// and not to roles that are as they should be.
func TestAProductWithoutGoogleCloudsSignIn(t *testing.T) {
	e, g := growthtest.New(t, "..", "search_console", searchconsole.Program())
	at := "GET serviceusage.googleapis.com/v1/projects/" + growthtest.Project + "/services:batchGet"
	for name, c := range map[string]struct {
		no        string
		says, not []string
	}{
		"the sign-in": {`401 The target service indicated by the "audience" parameters is invalid.`, []string{"does not let Crewlet in through the Google Cloud connection", "Open Google Cloud", "press Test"}, []string{"its roles", "audience"}},
		"its roles":   {"403 The caller does not have permission.", []string{"look after agents' accounts", "setup script again", "its roles"}, []string{"press Test"}},
	} {
		g.Refuse[at] = c.no
		_, err := e.Company(true)
		r, is := errors.AsType[*module.Refused](err)
		if !is {
			t.Errorf("%s: it says %v, want a refusal", name, err)
			continue
		}
		words := r.Said + " " + r.Remedy
		for _, one := range c.says {
			if !strings.Contains(words, one) {
				t.Errorf("%s: it says %q, want %q", name, words, one)
			}
		}
		for _, one := range c.not {
			if strings.Contains(words, one) {
				t.Errorf("%s: it says %q, with %q", name, words, one)
			}
		}
	}
}

// Google answers some methods with a list, and some with a text.
func TestAnAnswerThatIsNoObject(t *testing.T) {
	const at = "searchconsole.googleapis.com/v1/report"
	table := growth.Catalog{At: "Search Console", Levels: []string{"read"}, Needs: map[growth.Class]string{growth.Read: "read"},
		Operations: func() []growth.Operation {
			return []growth.Operation{
				{ID: "report", Method: "GET", URL: "https://" + at, As: "read"},
				{ID: "csv", Method: "GET", URL: "https://" + at + ":csv", As: "read", Text: true},
			}
		}}
	var cut func(any) (any, error)
	program := searchconsole.Program()
	program.Tools["sites"] = func(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
		call, err := table.New("report", nil, nil, nil)
		if err != nil {
			return nil, err
		}
		return table.Read(ctx, run, growth.Reading{Call: call, Cut: cut, Secrets: []string{"key"}})
	}
	program.Tools["sitemaps"] = func(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
		call, err := table.New("csv", nil, nil, nil)
		if err != nil {
			return nil, err
		}
		return table.Read(ctx, run, growth.Reading{Call: call})
	}
	e, g := growthtest.New(t, "..", "search_console", program)
	e.Agents["ada"] = &moduletest.Agent{Given: module.Values{"read_token": growthtest.SignedIn}, Access: module.Access{Level: "read", Scope: []string{"sc-domain:example.com"}}}

	g.Answers["GET "+at] = []any{growthtest.Obj{"key": "s3cr3t"}, growthtest.Obj{"row": 9007199254740993}}
	text, err := e.Tool("ada", "sites", nil)
	if err != nil || text != "report\n"+`[{"key":"[withheld by Crewlet]"},{"row":9007199254740993}]` {
		t.Errorf("a list reads %q, %v", text, err)
	}
	cut = func(answer any) (any, error) { return slices.Delete(answer.([]any), 0, 1), nil }
	if text, err = e.Tool("ada", "sites", nil); err != nil || strings.Contains(text, "key") || !strings.Contains(text, "row") {
		t.Errorf("a list that is cut reads %q, %v", text, err)
	}
	g.Answers["GET "+at+":csv"] = "day,\"a <b>\"\n1,2\n"
	if text, err = e.Tool("ada", "sitemaps", map[string]any{"site": "sc-domain:example.com"}); err != nil || text != "csv\nday,\"a <b>\"\n1,2\n" {
		t.Errorf("a text reads %q, %v", text, err)
	}
}
