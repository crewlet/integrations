package play

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// filled is what a test puts in a method's address, for this app.
func filled(op growth.Operation, app string) (at string, path []string) {
	stands := map[string]string{"developersId": account, "usersId": "jane@example.com", "bucket": files, "object": "stats/installs/installs_" + app + "_202611_overview.csv", "appStorePackageName": app}
	for _, name := range appIn {
		stands[name] = app
	}
	stands["grantsId"] = app
	at = inAddress().ReplaceAllStringFunc(op.URL, func(m string) string {
		name := m[1 : len(m)-1]
		value := stands[name]
		switch {
		case name == "editId":
			return "edit-1"
		case name == "playAppPackageName":
			value = theirs
		case value == "":
			value = "5"
		}
		path = append(path, name+"="+value)
		if name == "object" {
			value = strings.ReplaceAll(value, "/", "%2F")
		}
		return value
	})
	return at, path
}

// Every method is there once, and says what it takes in Play Console and what it does, in words
// that an administrator reads as part of a question.
func TestEveryMethodIsWhole(t *testing.T) {
	seen := map[string]bool{}
	for _, op := range operations() {
		if seen[op.ID] {
			t.Errorf("%s is there twice", op.ID)
		}
		seen[op.ID] = true
		changes := op.Class != growth.Read && op.Class != growth.Never
		says := does()[op.ID]
		if changes != (says != "") || strings.HasSuffix(says, ".") {
			t.Errorf("%s says %q", op.ID, says)
		}
		for _, m := range inAddress().FindAllString(says, -1) {
			if !strings.Contains(op.URL, m) {
				t.Errorf("%s has no %s in its address", op.ID, m)
			}
		}
		if op.Class != growth.Never && op.Role == "" && op.As == asAgent {
			t.Errorf("%s does not say which permission it takes", op.ID)
		}
		if op.Class == growth.Never && op.Why == "" {
			t.Errorf("%s does not say why nobody calls it", op.ID)
		}
		if op.Most != 0 && op.Most <= op.Class {
			t.Errorf("%s is judged, and can come to nothing more", op.ID)
		}
	}
	about := slices.Clone(final)
	for id := range why {
		about = append(about, id)
	}
	for id := range brings {
		about = append(about, id)
	}
	for _, id := range about {
		if !seen[inPublisher+id] {
			t.Errorf("there is no method %s", id)
		}
	}
	for set, id := range metrics {
		if !seen[inReporting+id] {
			t.Errorf("the set %s has no method %s", set, id)
		}
	}
}

// EVERY METHOD THAT READS GOES OUT as the table has it: its address, its token, and, where Google
// takes it by POST, a line of the definition that says that it only reads.
func TestEveryMethodThatReadsGoesOut(t *testing.T) {
	e, g := working(t, "administer", shop, games)
	e.Given["apps"], e.Given["developer_accounts"], e.Given["reports_buckets"] = []any{shop, games}, []any{account}, []any{files}
	for _, op := range operations() {
		if op.Class != growth.Read {
			continue
		}
		at, path := filled(op, shop)
		if !strings.Contains(at, "/edits/edit-1/") {
			g.Answers[op.Method+" "+strings.TrimPrefix(at, "https://")] = obj{"it": "is there"}
		}
		args := map[string]any{"operation": op.ID, "path": path}
		if op.Method == "POST" {
			args["body"] = `{}`
		}
		g.Forget()
		g.made, g.edits = 0, map[string]*edit{}
		for _, name := range []string{"tracks/5", "listings/5", "listings/5/5", "testers/5", "countryAvailability/5", "details", "apks/5/expansionFiles/5", "apks", "bundles"} {
			g.apps[shop][name] = obj{"it": "is there"}
		}
		if _, err := e.Tool("ada", "read", args); err != nil {
			t.Errorf("%s: %v", op.ID, err)
			continue
		}
		who := map[string]string{asAgent: "ada-play", asQuality: "ada-vitals", asBucket: "reader-token"}[op.As]
		want := op.Method + " " + strings.TrimPrefix(at, "https://")
		if !slices.Contains(slices.Concat(g.Reads, g.Writes), want) || slices.ContainsFunc(g.Signed, func(as string) bool { return as != who }) {
			t.Errorf("%s asks %s and %s as %s, want %s as %s", op.ID, g.Reads, g.Writes, g.Signed, want, who)
		}
	}
}

// AN AGENT REACHES ITS OWN APPS ALONE, by whichever method: one of another app is refused before
// anything is sent. Only a store of the company's own, which Google lets in to Google Play, looks
// up other people's apps, by a name beside its own.
func TestNoMethodReachesAnotherApp(t *testing.T) {
	h := holder{level: "administer", apps: []string{shop, games}, companys: []string{shop, games}, developers: []string{account}, buckets: []string{files}}
	for _, op := range operations() {
		if op.Class == growth.Never {
			continue
		}
		tool := "change"
		switch op.Class {
		case growth.Read:
			tool = "read"
		case growth.Admin:
			tool = "administer"
		}
		_, path := filled(op, shop)
		if _, _, err := h.asked(growth.Asked{Operation: op.ID, Path: path}, tool); err != nil {
			t.Errorf("%s for its own app: %v", op.ID, err)
		}
		_, other := filled(op, theirs)
		_, _, err := h.asked(growth.Asked{Operation: op.ID, Path: other}, tool)
		switch reaches := !slices.Equal(path, other); {
		case reaches:
			growthtest.Refused(t, err, theirs+" is not one of your apps")
		case op.Level != "administer" && op.ID != inReporting+"apps.search" && op.Class != growth.Read:
			t.Errorf("%s names no app: %s", op.ID, op.URL)
		}
	}
}

// What an agent can reach beside its apps is what the company has named, and never by a name in
// the body alone.
func TestWhatAnAgentIsHeldTo(t *testing.T) {
	one := holder{level: "administer", apps: []string{shop}, companys: []string{shop, games}, developers: []string{account}, buckets: []string{files}}
	both := one
	both.apps = []string{shop, games}
	unnamed := both
	unnamed.companys = nil
	reader := both
	reader.level = "read"
	user := []string{"developersId=" + account}
	report := func(name string) []string { return []string{"bucket=" + files, "object=" + name} }
	for name, c := range map[string]struct {
		h    holder
		tool string
		a    growth.Asked
		no   string
	}{
		"its own app":              {one, "read", growth.Asked{Operation: "reviews.list", Path: []string{"packageName=" + shop}}, ""},
		"no app yet":               {holder{level: "read"}, "read", growth.Asked{Operation: "reviews.list", Path: []string{"packageName=" + shop}}, "You have no app"},
		"an app by a step":         {one, "read", growth.Asked{Operation: "reviews.list", Path: []string{"packageName=com.example/shop"}}, "is none"},
		"a step in an ID":          {one, "read", growth.Asked{Operation: "reviews.get", Path: []string{"packageName=" + shop, "reviewId=1/../2"}}, "is none"},
		"another app in a body":    {both, "administer", growth.Asked{Operation: "users.create", Path: user, Body: `{"grants":[{"package_name":"` + theirs + `"}]}`}, theirs + " is not one of your apps"},
		"users with one app":       {one, "administer", growth.Asked{Operation: "users.create", Path: user}, "games is not one of yours"},
		"users with all apps":      {both, "administer", growth.Asked{Operation: "users.create", Path: user}, ""},
		"users where none is said": {unnamed, "administer", growth.Asked{Operation: "users.create", Path: user}, "first names the company's apps"},
		"another account's users":  {both, "administer", growth.Asked{Operation: "users.create", Path: []string{"developersId=99"}}, "is not one that the company names"},
		"another bucket":           {both, "read", growth.Asked{Operation: "storage.objects.get", Path: []string{"bucket=somebodys", "object=a.csv"}}, "is not one of the buckets"},
		"the bucket's whole list":  {both, "read", growth.Asked{Operation: "storage.objects.list", Path: []string{"bucket=" + files}}, "the tool report lists"},
		"another app's report":     {one, "read", growth.Asked{Operation: "storage.objects.get", Path: report("reviews/reviews_" + theirs + "_202611.csv")}, "is not one of your apps"},
		"all of the sales":         {both, "read", growth.Asked{Operation: "storage.objects.get", Path: report("sales/salesreport_202611.zip")}, ""},
		"sales with one app":       {one, "read", growth.Asked{Operation: "storage.objects.get", Path: report("sales/salesreport_202611.zip")}, "games is not one of yours"},
		"sales at the level read":  {reader, "read", growth.Asked{Operation: "storage.objects.get", Path: report("sales/salesreport_202611.zip")}, "takes the level administer"},
		"a token of its own":       {one, "read", growth.Asked{Operation: "reviews.list", Path: []string{"packageName=" + shop}, Query: []string{"access_token=x"}}, "Leave access_token out"},
		"another way to answer":    {one, "read", growth.Asked{Operation: "reviews.list", Path: []string{"packageName=" + shop}, Query: []string{"alt=media"}}, "Leave alt out"},
		"an edit of its own":       {one, "read", growth.Asked{Operation: "edits.tracks.list", Path: []string{"packageName=" + shop, "editId=7"}}, "Leave editId out"},
		"the commit itself":        {one, "change", growth.Asked{Operation: "edits.commit", Path: []string{"packageName=" + shop}}, "Crewlet opens, commits"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.HasPrefix(c.a.Operation, "storage.") {
				c.a.Operation = inPublisher + c.a.Operation
			}
			switch _, _, err := c.h.asked(c.a, c.tool); {
			case c.no != "":
				growthtest.Refused(t, err, c.no)
			case err != nil:
				t.Error(err)
			}
		})
	}
}

// NOTHING THAT TAKES EFFECT IS SENT AS IF IT READ. In an edit nothing does before its commit, so
// the definition lets the program put changes in one, but not commit it.
func TestTheDefinitionLetsNoChangeThrough(t *testing.T) {
	text, err := os.ReadFile("../products/google_play.yaml")
	if err != nil {
		t.Fatal(err)
	}
	lines := regexp.MustCompile(`(?m)^    - \{([a-z]+): "(https://[^"]+)"\}$`).FindAllStringSubmatch(string(text), -1)
	if len(lines) < 20 {
		t.Fatalf("the test reads %d lines of program.reads", len(lines))
	}
	allowed := func(method, at string) bool {
		return slices.ContainsFunc(lines, func(line []string) bool {
			pattern := "^" + strings.ReplaceAll(regexp.QuoteMeta(line[2]), `\*`, `[^/]+`) + "$"
			return strings.EqualFold(line[1], method) && regexp.MustCompile(pattern).MatchString(at)
		})
	}
	for _, op := range operations() {
		at, _ := filled(op, shop)
		passes := op.Method != "GET" && allowed(op.Method, at)
		reads := op.Reads || staged(op) && !op.Upload || slices.Contains([]string{"edits.insert", "edits.delete", "edits.validate"}, strings.TrimPrefix(op.ID, inPublisher))
		if op.Method != "GET" && passes != reads {
			t.Errorf("the definition lets %s through: %v, want %v", op.ID, passes, reads)
		}
	}
}
