package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	here      = "https://crewlet.acme.example/webhooks/github"
	elsewhere = "https://ci.example.org/github"
)

// withHooks is GitHub with an organization's webhooks. As theirs does, it takes a change's
// `config` in the place of all that was there, and shows nobody a secret.
type withHooks struct {
	*github
	hooks []hook
	signs map[int64]string // what each signs with
	wrote []string
	late  bool             // somebody else is always faster with a change
	keeps bool             // GitHub takes none away
	no    http.HandlerFunc // in place of every answer about them
}

func newHooks(t *testing.T) *withHooks {
	gh := &withHooks{github: newGitHub(t), signs: map[int64]string{}}
	gh.answers["/user"] = by("acme-owner")
	gh.answers["/orgs/acme"] = obj{"login": "acme"}
	gh.has(elsewhere)
	return gh
}

// has gives the organization one more webhook, as somebody else made it.
func (g *withHooks) has(address string) *hook {
	h := hookAt(address)
	h.ID = int64(500 + len(g.hooks))
	g.signs[h.ID], h.Config.Secret = "a secret of theirs", ""
	h.Events = slices.Clone(h.Events)
	g.hooks = append(g.hooks, h)
	return &g.hooks[len(g.hooks)-1]
}

func (g *withHooks) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path, about := strings.CutPrefix(base+strings.TrimPrefix(r.URL.Path, "/api/v3"), base+"/orgs/acme/hooks")
	if !about || strings.Contains(path, "/deliveries") {
		g.github.ServeHTTP(w, r)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if who := g.who(r); who != "owners-token" {
		g.t.Errorf("%s %s is signed by %q, and only an owner may", r.Method, r.URL, who)
	}
	w.Header().Set("GitHub-Authentication-Token-Expiration", "2027-03-01 09:00:00 UTC")
	if g.no != nil {
		g.no(w, r)
		return
	}
	i := slices.IndexFunc(g.hooks, func(h hook) bool { return path == "/"+strconv.FormatInt(h.ID, 10) })
	if r.Method == http.MethodGet {
		g.page(w, rows{all: many(len(g.hooks), func(i int) any { return g.hooks[i] })}, r.URL.Query().Get("page"), r.URL.Query().Get("per_page"))
		return
	}
	g.wrote = append(g.wrote, r.Method+path)
	if g.late {
		i = -1
	}
	if r.Method == http.MethodDelete && g.keeps {
		g.says(w, no{status: http.StatusForbidden, said: "Must have admin rights"})
		return
	}
	if r.Method == http.MethodDelete && i >= 0 {
		g.hooks = slices.Delete(g.hooks, i, i+1)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost && i < 0 {
		g.says(w, no{status: http.StatusNotFound, said: "Not Found"})
		return
	}
	var h hook
	if err := json.NewDecoder(r.Body).Decode(&h); err != nil || h.Name != "web" {
		g.t.Errorf("a webhook is written as %+v (%v)", h, err)
	}
	if r.Method == http.MethodPost {
		h.ID = int64(500 + len(g.hooks))
		g.hooks, i = append(g.hooks, h), len(g.hooks)
	}
	h.ID = g.hooks[i].ID
	g.signs[h.ID], h.Config.Secret = h.Config.Secret, "********"
	g.hooks[i] = h
	g.github.has(w, h)
}

// everyRepository plays the engine for a company that wants to hear of all of them.
func everyRepository(t *testing.T, vendor http.Handler) *moduletest.Engine {
	e := company(t, vendor)
	e.Given["coverage"], e.Given["token"] = everywhere, "owners-token"
	return e
}

// TestTheOrganizationsWebhook holds that there is one webhook that posts here, with all that
// the definition's events and their proof need, whatever became of it; that nothing is
// written where nothing differs; and that nobody else's is touched.
func TestTheOrganizationsWebhook(t *testing.T) {
	gh := newHooks(t)
	e := everyRepository(t, gh)
	address := here
	after := func(what string, wrote ...string) {
		t.Helper()
		var looks []string
		if look, err := e.Webhook("", module.WantKept, address, true); err != nil || len(look.Found) > 1 {
			t.Errorf("%s, and a look at it: %+v, %v", what, look, err)
		} else if len(look.Found) == 1 {
			looks = append(looks, string(look.Found[0].Kind)+" "+look.Found[0].Said)
		}
		if len(gh.wrote) > 0 {
			t.Errorf("%s, and a mere look wrote %q", what, gh.wrote)
		}
		answer, err := e.Webhook("", module.WantKept, address, false)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if !slices.Equal(gh.wrote, wrote) {
			t.Errorf("%s: it wrote %q, want %q", what, gh.wrote, wrote)
		}
		if len(wrote) == 0 && len(answer.Keep) > 0 {
			t.Errorf("%s: it has the engine keep %q again", what, answer.Keep)
		}
		if found := len(looks) == 1; found != (len(wrote) > 0) {
			t.Errorf("%s: a look found %q before it wrote %q", what, looks, wrote)
		}
		gh.wrote = nil
		want, there := hookAt(address), slices.DeleteFunc(slices.Clone(gh.hooks), func(h hook) bool { return h.Config.URL != address })
		if len(there) != 1 || len(want.unlike(there[0])) > 0 || gh.signs[there[0].ID] != e.Given.Text("webhook_secret") {
			t.Errorf("%s: there is %+v", what, there)
		}
		if gh.hooks[0].Config.URL != elsewhere || gh.signs[500] != "a secret of theirs" {
			t.Errorf("%s: somebody else's webhook is %+v now", what, gh.hooks[0])
		}
	}
	after("there is none", "POST")
	after("it is as it was left")

	ours := func() *hook { return &gh.hooks[1] }
	ours().Active = false
	after("somebody switched it off", "PATCH/501")
	ours().Events = []string{"push", "issues"}
	after("somebody chose other events", "PATCH/501")
	ours().Events = []string{"workflow_run", "issues", "pull_request", "issue_comment", "pull_request_review_comment", "pull_request_review"}
	after("the same events in GitHub's order")
	ours().Config.ContentType = "form"
	after("somebody chose the other format", "PATCH/501")
	ours().Config.InsecureSSL = 1
	after("somebody switched the look at certificates off", "PATCH/501")
	ours().Config.InsecureSSL = 0
	after("the look at certificates is on, written as a number")
	ours().Config.URL = "https://old.acme.example/webhooks/github"
	after("it posts to an address from before", "PATCH/501")
	address = "https://new.acme.example/webhooks/github"
	after("the deployment moved", "PATCH/501")
	e.Given["webhook_secret"] = strings.Repeat("5e", 32)
	after("the engine has a new secret", "PATCH/501")
	delete(e.Given, "registered")
	after("nobody kept its number", "PATCH/501")
	_, with, _ := strings.Cut(e.Given.Text("registered"), " ")
	e.Given["registered"] = "77 " + with
	after("the one on record is gone, and another posts here", "PATCH/501")
}

// TestAWebhookTooMany holds that of two which post here one is left, and that the one on
// record is found however many webhooks an organization has.
func TestAWebhookTooMany(t *testing.T) {
	gh := newHooks(t)
	e := everyRepository(t, gh)
	for i := range 120 {
		gh.has(fmt.Sprintf("https://ci.example.org/%d", i))
	}
	if _, err := e.Webhook("", module.WantKept, here, false); err != nil {
		t.Fatal(err)
	}
	ours := gh.hooks[121]
	gh.has(here)
	gh.wrote = nil
	if _, err := e.Webhook("", module.WantKept, here, false); err != nil || !slices.Equal(gh.wrote, []string{"DELETE/622"}) {
		t.Errorf("one too many: it wrote %q (%v)", gh.wrote, err)
	}
	if len(gh.hooks) != 122 || gh.hooks[121].ID != ours.ID {
		t.Errorf("%d webhooks are left, the last of them %+v", len(gh.hooks), gh.hooks[len(gh.hooks)-1])
	}
}

// TestAWebhookIsTakenAway holds that ours goes with the connection, also where nobody knows
// the address any more, and that one which is gone already is no fault.
func TestAWebhookIsTakenAway(t *testing.T) {
	for what, c := range map[string]struct {
		address string
		before  func(*withHooks, *moduletest.Engine)
		wrote   []string
	}{
		"by its address":        {here, func(_ *withHooks, e *moduletest.Engine) { delete(e.Given, "registered") }, []string{"DELETE/501"}},
		"by its number":         {"", func(*withHooks, *moduletest.Engine) {}, []string{"DELETE/501"}},
		"gone a moment before":  {here, func(gh *withHooks, _ *moduletest.Engine) { gh.late = true }, []string{"DELETE/501"}},
		"gone already":          {here, func(gh *withHooks, _ *moduletest.Engine) { gh.hooks = gh.hooks[:1] }, nil},
		"nobody knows it":       {"", func(_ *withHooks, e *moduletest.Engine) { delete(e.Given, "registered") }, nil},
		"it has a second there": {here, func(gh *withHooks, _ *moduletest.Engine) { gh.has(here) }, []string{"DELETE/501", "DELETE/502"}},
	} {
		gh := newHooks(t)
		e := everyRepository(t, gh)
		if _, err := e.Webhook("", module.WantKept, here, false); err != nil {
			t.Fatal(err)
		}
		gh.wrote = nil
		c.before(gh, e)
		_, err := e.Webhook("", module.WantGone, c.address, false)
		if err != nil || !slices.Equal(gh.wrote, c.wrote) || gh.hooks[0].Config.URL != elsewhere {
			t.Errorf("%s: it wrote %q, and %+v is left (%v)", what, gh.wrote, gh.hooks, err)
		}
	}
	gh := newHooks(t)
	e := everyRepository(t, gh)
	if _, err := e.Webhook("", module.WantKept, here, false); err != nil {
		t.Fatal(err)
	}
	gh.keeps = true
	_, err := e.Webhook("", module.WantGone, here, false)
	refused(t, err, "GitHub refuses the organization token the webhooks of acme: Must have admin rights.",
		"Use a token of an owner of acme with the scope admin:org_hook, or with read and write access to its webhooks")
}

// TestWhatTheOrganizationTokenLacks holds that a person reads what GitHub has against the
// token or the webhook, and what to do about it; and that what is none of theirs is a fault.
func TestWhatTheOrganizationTokenLacks(t *testing.T) {
	const scope = "Use a token of an owner of acme with the scope admin:org_hook, or with read and write access to its webhooks"
	for _, c := range map[string]struct {
		status       int
		body         string
		said, remedy string
	}{
		"it is not good": {401, `{"message": "Bad credentials"}`,
			"GitHub does not accept the organization token: Bad credentials.", "Make a new token and enter it here"},
		"it may not": {403, `{"message": "Resource protected by organization SAML enforcement. You must grant your token access to this organization."}`,
			"GitHub refuses the organization token the webhooks of acme: Resource protected by organization SAML enforcement. " +
				"You must grant your token access to this organization.", scope},
		"GitHub hides it": {404, `{"message": "Not Found"}`, "GitHub does not show the organization token the webhooks of acme.", scope},
		"the address is no good": {422, `{"message": "Validation Failed", "errors": [{"resource": "Hook", "code": "custom", ` +
			`"message": "url is not supported because it isn't reachable over the public Internet"}, "and this", {"code": "invalid"}]}`,
			"GitHub does not take the webhook of acme: Validation Failed: url is not supported because it isn't reachable over the public Internet: and this.", ""},
	} {
		gh := newHooks(t)
		gh.no = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			fmt.Fprint(w, c.body)
		}
		e := everyRepository(t, gh)
		_, err := e.Webhook("", module.WantKept, here, false)
		refused(t, err, c.said, c.remedy)
		_, err = e.Webhook("", module.WantGone, here, false)
		refused(t, err, c.said, c.remedy)
		_, err = e.Company(true)
		refused(t, err, c.said, c.remedy)
	}
	gh := newHooks(t)
	gh.no = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }
	_, err := everyRepository(t, gh).Webhook("", module.WantKept, here, false)
	failed(t, err, "status 503")
}

// TestTheOrganizationToken holds what a test says of a token that works, when it ends
// included, and that a wrong name is told from a token that may not.
func TestTheOrganizationToken(t *testing.T) {
	gh := newHooks(t)
	e := everyRepository(t, gh)
	got, err := e.Company(true)
	if err != nil || !slices.Equal(got.Facts, []module.Fact{{Label: "Signs in as", Value: "acme-owner"}}) ||
		!got.Ends.Equal(time.Date(2027, 3, 1, 9, 0, 0, 0, time.UTC)) || len(got.Found) > 0 {
		t.Errorf("one that works: %+v, %v", got, err)
	}
	gh.answers["/user"] = no{status: http.StatusForbidden, said: "Resource not accessible"}
	if got, err := e.Company(true); err != nil || len(got.Facts) > 0 {
		t.Errorf("one that is no person's: %+v, %v", got, err)
	}
	gh.answers["/user"] = no{status: http.StatusBadGateway}
	_, err = e.Company(true)
	failed(t, err, "status 502")

	delete(gh.answers, "/orgs/acme")
	gh.no = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }
	_, err = e.Company(true)
	refused(t, err, "GitHub has no organization called acme.", "Enter the name that its address on GitHub ends with")
	opens(t, err, "https://github.acme.example/settings/organizations")

	for said, want := range map[string]time.Time{
		"2027-03-01 09:00:00 UTC":   time.Date(2027, 3, 1, 9, 0, 0, 0, time.UTC),
		"2027-03-01 09:00:00 +0200": time.Date(2027, 3, 1, 7, 0, 0, 0, time.UTC),
		"":                          {},
		"never":                     {},
	} {
		if got := endOf(http.Header{"Github-Authentication-Token-Expiration": {said}}); !got.Equal(want) {
			t.Errorf("a token that ends %q ends %s, want %s", said, got, want)
		}
	}
}

// TestTheOrganizationsName holds what a person's test says of the name where no token does: only
// what GitHub said, and nothing where it did not. A person's account is refused, and a name that
// GitHub may only hide is not. Nobody else asks, and no other server.
func TestTheOrganizationsName(t *testing.T) {
	const (
		org    = "https://api.github.com/orgs/acme"
		person = "https://api.github.com/users/acme"
		page   = "https://github.com/settings/organizations"
	)
	for name, c := range map[string]struct {
		has             map[string]no
		api             string
		pass            bool
		asked           []string
		fact, found, no string
	}{
		"there":            {has: map[string]no{org: {200, `{"login": "acme", "name": "Acme Inc"}`, nil}}, asked: []string{org}, fact: "Acme Inc"},
		"without a name":   {has: map[string]no{org: {200, `{"login": "Acme", "name": null}`, nil}}, asked: []string{org}, fact: "Acme"},
		"made up":          {asked: []string{org, person}, found: "GitHub shows no organization called acme."},
		"a person's":       {has: map[string]no{person: {200, `{"login": "acme"}`, nil}}, asked: []string{org, person}, no: "acme is a person's account at GitHub, and no organization."},
		"asked too often":  {has: map[string]no{org: {403, `{}`, map[string]string{"X-RateLimit-Remaining": "0"}}}, asked: []string{org}, fact: "Not checked, because GitHub did not say"},
		"out of order":     {has: map[string]no{org: {502, "", nil}}, asked: []string{org}, fact: "Not checked, because GitHub did not say"},
		"a pass":           {pass: true},
		"their own server": {api: base},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []string
			e := company(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					t.Errorf("%s was signed", r.URL)
				}
				if at := r.URL.String(); !slices.Contains(asked, at) { // The engine tries again what is out of order.
					asked = append(asked, at)
				}
				answer, ok := c.has[r.URL.String()]
				if !ok {
					answer.status = http.StatusNotFound
				}
				for name, value := range answer.header {
					w.Header().Set(name, value)
				}
				w.WriteHeader(answer.status)
				_, _ = w.Write([]byte(answer.said))
			}))
			e.Given["url"], e.Given["api"] = "https://github.com", cmp.Or(c.api, "https://api.github.com")
			got, err := e.Company(!c.pass)
			if !slices.Equal(asked, c.asked) {
				t.Errorf("GitHub was asked for %q, want %q", asked, c.asked)
			}
			if c.no != "" {
				refused(t, err, c.no, "Enter an organization, which a person can create at GitHub")
				opens(t, err, page)
				return
			}
			var fact, found string
			for _, f := range got.Facts {
				fact += f.Label + ": " + f.Value
			}
			for _, f := range got.Found {
				found += f.Said
				if f.About != "org" || f.Title == "" || f.URL != page || !strings.HasSuffix(f.Remedy, "connect it all the same") {
					t.Errorf("%+v does not say what to do", f)
				}
			}
			if want := strings.Repeat("Organization: ", min(len(c.fact), 1)) + c.fact; err != nil || fact != want || found != c.found {
				t.Errorf("it says %q and finds %q, want %q and %q: %v", fact, found, want, c.found, err)
			}
		})
	}
}

// TestWithoutTheWholeOrganization holds that a company whose agents hear through their own
// apps has nothing asked of its own server in its name.
func TestWithoutTheWholeOrganization(t *testing.T) {
	gh := newHooks(t)
	e := company(t, gh)
	checked, err := e.Company(true)
	if err != nil || len(checked.Facts)+len(checked.Found) > 0 {
		t.Errorf("its test: %+v, %v", checked, err)
	}
	for _, want := range []module.Want{module.WantKept, module.WantGone} {
		if got, err := e.Webhook("", want, here, false); err != nil || len(got.Found)+len(got.Keep) > 0 {
			t.Errorf("a webhook wanted %s: %+v, %v", want, got, err)
		}
	}
	if asked := gh.were(); len(asked)+len(gh.wrote) > 0 {
		t.Errorf("GitHub was asked %q, and told %q", asked, gh.wrote)
	}
}

// TestAWebhookThatIsLeftBehind holds that a person hears for a month of the webhook that
// Crewlet can delete no longer, and then no more; and that it is looked after again once the
// company wants it back.
func TestAWebhookThatIsLeftBehind(t *testing.T) {
	gh := newHooks(t)
	e := everyRepository(t, gh)
	if _, err := e.Webhook("", module.WantKept, here, false); err != nil {
		t.Fatal(err)
	}
	gh.wrote = nil
	e.Given["coverage"] = "apps"
	delete(e.Given, "token")
	day := func(in int) time.Time { return time.Now().UTC().AddDate(0, 0, in) }

	told := func(what string, last time.Time) {
		t.Helper()
		got, err := e.Webhook("", module.WantKept, here, false)
		want := module.Found{
			Kind: module.RegistrationOrphaned, Title: "Webhook left at GitHub", About: "coverage",
			Said: "GitHub still sends what happens in all of acme, and without the organization token Crewlet can't stop it. " +
				"This note goes away after " + last.Format("2 January 2006") + ".",
			Remedy: "Delete the organization's webhook at GitHub",
			URL:    "https://github.acme.example/organizations/acme/settings/hooks/501",
		}
		if err != nil || !slices.Equal(got.Found, []module.Found{want}) {
			t.Errorf("%s: %+v (%v)\nwant %+v", what, got.Found, err, want)
		}
		if kept := e.Given.Text("registered"); kept != "501 "+last.Format(time.DateOnly) {
			t.Errorf("%s: on record is %q", what, kept)
		}
	}
	told("the first look", day(aNote))
	told("the next one", day(aNote))
	e.Given["registered"] = "501 " + day(0).Format(time.DateOnly)
	told("the last day", day(0))

	e.Given["registered"] = "501 " + day(-1).Format(time.DateOnly)
	for range 2 {
		if got, err := e.Webhook("", module.WantKept, here, false); err != nil || len(got.Found) > 0 || e.Given.Text("registered") != "0" {
			t.Errorf("a day later: %+v, %v, and %q is on record", got, err, e.Given.Text("registered"))
		}
	}
	if len(gh.wrote) > 0 {
		t.Errorf("it wrote %q", gh.wrote)
	}

	for _, on := range []string{"0", "501 " + day(3).Format(time.DateOnly)} {
		e.Given["registered"], e.Given["coverage"], e.Given["token"] = on, everywhere, "owners-token"
		if _, err := e.Webhook("", module.WantKept, here, false); err != nil || !slices.Equal(gh.wrote, []string{"PATCH/501"}) {
			t.Errorf("wanted again, with %q on record: it wrote %q (%v)", on, gh.wrote, err)
		}
		gh.wrote = nil
	}
}
