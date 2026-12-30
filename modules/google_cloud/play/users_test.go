package play

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// member is a user of a developer account.
type member struct {
	all     []string
	apps    map[string][]string
	state   string
	partial bool
}

// other is a second developer account, and it has [theirs].
const other = "2222"

// managed answers whoever signed in for the company about users.
func (p *play) managed(at string, r *http.Request, body obj) (int, any) {
	parts := strings.Split(at, "/")
	dev := parts[0]
	if !p.admins[dev] {
		return growthtest.Fault(403, "The caller does not have permission")
	}
	all := p.users[dev]
	texts := func(v any) []string {
		var out []string
		list, _ := v.([]any)
		for _, one := range list {
			out = append(out, one.(string))
		}
		return out
	}
	email := ""
	if len(parts) > 2 {
		email = parts[2]
	}
	u := all[email]
	switch what := r.Method + " " + strings.Join(parts[1:min(len(parts), 2)], "/") + strings.Repeat("/", len(parts)-2); {
	case what == "GET users":
		return 200, p.listed(dev, r.URL.Query().Get("pageToken"))
	case what == "POST users":
		email = body["email"].(string)
		if all[email] != nil {
			return growthtest.Fault(409, "The user already exists.")
		}
		if body["name"] != "developers/"+dev+"/users/"+email || len(body) != 2 {
			return growthtest.Fault(400, "The user is not whole.")
		}
		all[email] = &member{apps: map[string][]string{}, state: "ACCESS_GRANTED"}
	case u == nil:
		return growthtest.Fault(404, "Requested entity was not found.")
	case what == "DELETE users/":
		delete(all, email)
	case what == "POST users//":
		app := body["packageName"].(string)
		switch {
		case p.in[app] != dev:
			return growthtest.Fault(404, "Requested entity was not found.")
		case u.apps[app] != nil || body["name"] != "developers/"+dev+"/users/"+email+"/grants/"+app:
			return growthtest.Fault(400, "The grant is not whole, or is there.")
		}
		if u.apps == nil {
			u.apps = map[string][]string{}
		}
		u.apps[app] = texts(body["appLevelPermissions"])
	case u.apps[parts[len(parts)-1]] == nil:
		return growthtest.Fault(404, "Requested entity was not found.")
	case what == "PATCH users///" && r.URL.Query().Get("updateMask") == "appLevelPermissions":
		u.apps[parts[4]] = texts(body["appLevelPermissions"])
	case what == "DELETE users///":
		delete(u.apps, parts[4])
	default:
		p.T.Errorf("Google Play has no %s %s", r.Method, r.URL)
	}
	p.settle(email)
	return 200, nil
}

// listed is one user at a time, in order.
func (p *play) listed(dev, after string) obj {
	var emails []string
	for email := range p.users[dev] {
		emails = append(emails, email)
	}
	slices.Sort(emails)
	for i, email := range emails {
		if email <= after {
			continue
		}
		u := p.users[dev][email]
		grants := []any{}
		for app, may := range u.apps {
			grants = append(grants, obj{"name": "developers/" + dev + "/users/" + email + "/grants/" + app, "packageName": app, "appLevelPermissions": may})
		}
		out := obj{"users": []any{obj{"name": "developers/" + dev + "/users/" + email, "email": email, "accessState": u.state, "partial": u.partial, "developerAccountPermissions": u.all, "grants": grants}}}
		if i < len(emails)-1 {
			out["nextPageToken"] = email
		}
		return out
	}
	return obj{}
}

// settle has an account see the apps that it is a user for.
func (p *play) settle(email string) {
	delete(p.Rights, email)
	for app, dev := range p.in {
		if u := p.users[dev][email]; u != nil && !strings.HasSuffix(u.state, "EXPIRED") && (len(u.apps[app]) > 0 || len(u.all) > 0) {
			p.Gives(email, app, "sees")
		}
	}
}

// signedIn is Acme with an admin of its developer account signed in, and Ada who is to be on it.
func signedIn(t *testing.T, access module.Access) (*moduletest.Engine, *play, *moduletest.Agent) {
	t.Helper()
	e, g := company(t)
	e.Given[asAdministrator], e.Given["developer_accounts"] = growthtest.SignedIn, []any{account}
	g.in = map[string]string{shop: account, games: account, theirs: other}
	g.admins = map[string]bool{account: true}
	g.users = map[string]map[string]*member{account: {"a@example.com": {all: []string{everything + "_GLOBAL"}}, "zoe@example.com": {}}, other: {}}
	ada := &moduletest.Agent{Given: growthtest.Tokens("ada", asAgent, asQuality), Access: access}
	e.Agents["ada"] = ada
	return e, g, ada
}

func done(t *testing.T, e *moduletest.Engine, what string) module.ChangeAnswer {
	t.Helper()
	all, err := e.Change("ada", what)
	if err != nil || len(all) == 0 {
		t.Fatalf("%s: %+v, %v", what, all, err)
	}
	return all[len(all)-1]
}

func look(t *testing.T, e *moduletest.Engine) module.Access {
	t.Helper()
	all, err := e.Accounts()
	if err != nil || all["ada"].Refused != nil || all["ada"].Failed != "" {
		t.Fatalf("Ada's account can't be read: %+v, %v", all["ada"], err)
	}
	return all["ada"].Access
}

func alikeIn(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// WITH AN ADMIN SIGNED IN NOBODY DOES ANYTHING FOR AN AGENT: its account is invited with the
// permissions of its level and no others, they follow the level both ways, and what no level has
// stays.
func TestCrewletInvitesAnAgentItself(t *testing.T) {
	e, g, ada := signedIn(t, module.Access{Level: "read", Scope: []string{shop, games}})
	if d := done(t, e, "create"); d.Waits != nil || d.Did != "" || d.Settles == 0 {
		t.Fatalf("a person reads %+v", d)
	}
	email := g.Accounts[0].Email
	u := g.users[account][email]
	if u == nil || !slices.Equal(u.apps[shop], []string{"CAN_VIEW_NON_FINANCIAL_DATA"}) || !slices.Equal(u.apps[games], u.apps[shop]) || len(u.all) != 0 {
		t.Fatalf("she is %+v", u)
	}
	if h := look(t, e); h.Level != "read" || !slices.Equal(h.Scope, []string{shop, games}) {
		t.Errorf("she has %+v", h)
	}
	operate := []string{"CAN_VIEW_NON_FINANCIAL_DATA", "CAN_REPLY_TO_REVIEWS", "CAN_MANAGE_PUBLIC_LISTING", "CAN_MANAGE_TRACK_APKS", "CAN_MANAGE_TRACK_USERS", "CAN_MANAGE_PUBLIC_APKS"}
	for _, c := range []struct {
		level string
		want  []string
	}{
		{"operate", operate},
		{"administer", append(slices.Clone(operate), "CAN_VIEW_FINANCIAL_DATA", "CAN_MANAGE_ORDERS")},
		{"operate", operate},
		{"read", operate[:1]},
	} {
		u.apps[shop] = append(u.apps[shop], "CAN_MANAGE_APP_CONTENT")
		ada.Applied, ada.Level = &module.Access{Level: ada.Level, Scope: ada.Scope}, c.level
		if h := look(t, e); h.Level == c.level {
			t.Errorf("before she has %s she has it: %+v", c.level, h)
		}
		if d := done(t, e, "level"); d.Waits != nil || d.Did != "" {
			t.Errorf("for %s a person reads %+v", c.level, d)
		}
		if !alikeIn(u.apps[games], c.want) || !alikeIn(u.apps[shop], append(slices.Clone(c.want), "CAN_MANAGE_APP_CONTENT")) {
			t.Errorf("for %s she may do %v", c.level, u.apps)
		}
		if h := look(t, e); h.Level != c.level {
			t.Errorf("with %s she has %+v", c.level, h)
		}
		u.apps[shop] = slices.DeleteFunc(u.apps[shop], func(one string) bool { return one == "CAN_MANAGE_APP_CONTENT" })
	}

	// None of what she does herself goes out with that sign-in, and what is right is not sent again.
	g.Forget()
	if _, err := e.Tool("ada", "apps", nil); err != nil || slices.Contains(g.Signed, growthtest.SignedIn) || len(g.Signed) == 0 {
		t.Errorf("her call was signed by %v, %v", g.Signed, err)
	}
	g.Forget()
	delete(g.Rights, email) // Google takes its time until it lets her in
	if h := look(t, e); len(h.Scope) != 0 {
		t.Errorf("before Google lets her in she has %+v", h)
	}
	if d := done(t, e, "scope"); d.Waits != nil || len(g.Writes) != 0 {
		t.Errorf("it asks Google for %v, and a person reads %+v", g.Writes, d)
	}
}

// AN APP THAT IS TAKEN FROM AN AGENT IS TAKEN FROM ITS ACCOUNT AT GOOGLE TOO, and once the agent is
// off its account is no user there, but where a person gave it more.
func TestAnAgentLosesTheAppsItNoLongerHas(t *testing.T) {
	e, g, ada := signedIn(t, module.Access{Level: "read", Scope: []string{shop, games}})
	done(t, e, "create")
	email := g.Accounts[0].Email
	ada.Applied, ada.Scope = &module.Access{Level: "read", Scope: []string{shop, games}}, []string{shop}
	if h := look(t, e); !slices.Equal(h.Scope, []string{shop, games}) {
		t.Fatalf("nobody would take the games from her: she has %v", h.Scope)
	}
	if d := done(t, e, "scope"); d.Waits != nil || g.users[account][email].apps[games] != nil || g.users[account][email].apps[shop] == nil {
		t.Errorf("she is %+v, and a person reads %+v", g.users[account][email], d)
	}
	if h := look(t, e); !slices.Equal(h.Scope, []string{shop}) {
		t.Errorf("she has %v", h.Scope)
	}

	ada.Off = true
	const out = "Turned its Google account off, and took it out of its apps"
	for name, c := range map[string]struct {
		was  member
		want bool
	}{
		"no more than its apps":  {member{apps: map[string][]string{shop: {"CAN_ACCESS_APP"}}}, false},
		"nothing at all":         {member{}, false},
		"another app":            {member{apps: map[string][]string{shop: {"CAN_ACCESS_APP"}, "com.example.more": {"CAN_ACCESS_APP"}}}, true},
		"every app":              {member{apps: map[string][]string{shop: {"CAN_ACCESS_APP"}}, all: []string{"CAN_SEE_ALL_APPS"}}, true},
		"more than Google shows": {member{apps: map[string][]string{shop: {"CAN_ACCESS_APP"}}, partial: true}, true},
	} {
		g.Accounts[0].Off = false
		g.users[account][email] = &c.was
		if d := done(t, e, "disable"); !d.Off || d.Did != out || !g.Accounts[0].Off {
			t.Errorf("%s: it did %+v", name, d)
		}
		if is := g.users[account][email]; (is != nil) != c.want || is != nil && is.apps[shop] != nil {
			t.Errorf("%s: she is still %+v", name, is)
		}
	}

	// Nobody is asked to take out one that is no user, or that somebody has just taken out.
	g.Accounts[0].Off = false
	delete(g.users[account], email)
	g.Forget()
	if d := done(t, e, "disable"); d.Did != out || slices.ContainsFunc(g.Writes, func(at string) bool { return strings.HasPrefix(at, "DELETE ") }) {
		t.Errorf("of no user it did %+v by %v", d, g.Writes)
	}
	g.Accounts[0].Off = false
	g.users[account][email] = &member{apps: map[string][]string{shop: {"CAN_ACCESS_APP"}}}
	g.Refuse["DELETE androidpublisher.googleapis.com/androidpublisher/v3/developers/"+account+"/users/"+email] = "404 Requested entity was not found."
	if d := done(t, e, "disable"); d.Did != out {
		t.Errorf("of one that is gone it did %+v", d)
	}

	// The agent is off while Google is down, and a person is told what is left to do.
	g.Accounts[0].Off = false
	g.Refuse["GET androidpublisher.googleapis.com/androidpublisher/v3/developers/"+account+"/users"] = "503 The service is currently unavailable."
	if d := done(t, e, "disable"); !d.Off || d.Did != "Turned its Google account off. Crewlet could not take it out of its apps. Take the permissions for "+shop+" from "+email {
		t.Errorf("while Google is down it did %+v", d)
	}
}

// Without the sign-in a person does all of it, and nobody asks Google who is a user.
func TestNobodyIsSignedIn(t *testing.T) {
	e, g, _ := signedIn(t, module.Access{Level: "read", Scope: []string{shop}})
	delete(e.Given, asAdministrator)
	d := done(t, e, "create")
	email := g.Accounts[0].Email
	if d.Waits == nil || d.Waits.For != "Invite "+email+" as a user with these permissions for "+shop+": View app information" {
		t.Errorf("a person reads %+v", d.Waits)
	}
	g.Gives(email, shop, "sees")
	if h := look(t, e); h.Level != "read" || len(h.Scope) != 1 {
		t.Errorf("she has %+v", h)
	}
	if slices.ContainsFunc(slices.Concat(g.Reads, g.Writes), func(at string) bool { return strings.Contains(at, "/developers/") }) {
		t.Errorf("Google is asked for %v and %v", g.Reads, g.Writes)
	}
}

// EACH APP IS IN ONE OF THE COMPANY'S DEVELOPER ACCOUNTS, and Google says of no app in which. So
// Crewlet finds it, and leaves no user behind in one that has none of them.
func TestTheDeveloperAccountThatHasAnApp(t *testing.T) {
	e, g, ada := signedIn(t, module.Access{Level: "read", Scope: []string{theirs}})
	e.Given["developer_accounts"] = []any{account, other}
	g.admins[other] = true
	if d := done(t, e, "create"); d.Waits != nil || d.Did != "" {
		t.Fatalf("a person reads %+v", d)
	}
	email := g.Accounts[0].Email
	if g.users[account][email] != nil || g.users[other][email] == nil || g.users[other][email].apps[theirs] == nil {
		t.Errorf("she is %+v and %+v", g.users[account][email], g.users[other][email])
	}
	ada.Applied, ada.Scope = &module.Access{Level: "read", Scope: ada.Scope}, []string{shop, theirs}
	if d := done(t, e, "scope"); d.Waits != nil || g.users[account][email].apps[shop] == nil {
		t.Errorf("she is %+v, and a person reads %+v", g.users[account][email], d)
	}
	if h := look(t, e); h.Level != "read" || !slices.Equal(h.Scope, []string{shop, theirs}) {
		t.Errorf("she has %+v", h)
	}

	// One that none of them has is a person's, and is not waited for as if Google did not know her yet.
	ada.Scope = []string{shop, "com.example.none"}
	if d := done(t, e, "scope"); d.Waits == nil || d.Waits.For != "Invite "+email+" as a user with these permissions for com.example.none: View app information. "+nowhere {
		t.Errorf("a person reads %+v", d.Waits)
	}
	if g.users[account][email] == nil || g.users[other][email] != nil {
		t.Errorf("she is %+v and %+v", g.users[account][email], g.users[other][email])
	}
}

// A no to the person who signed in is told as theirs, though it is an agent that waits for it.
func TestASignInThatCannotTakeAUserAway(t *testing.T) {
	e, g, _ := signedIn(t, module.Access{Level: "read", Scope: []string{theirs}})
	done(t, e, "create")
	at := "DELETE androidpublisher.googleapis.com/androidpublisher/v3/developers/" + account + "/users/" + g.Accounts[0].Email
	for no, want := range map[string]module.Refused{
		"403 No.": {Said: "Google Play does not let the person who signed in do that: No.", Remedy: "Sign in as the owner or an admin of the developer account on the connection's settings"},
		"401 No.": {Said: "Google does not take the company's sign-in: No.", Remedy: "Sign in again on the connection's settings"},
	} {
		g.Refuse[at] = no
		_, err := e.Change("ada", "scope")
		if r, is := errors.AsType[*module.Refused](err); !is || *r != want {
			t.Errorf("at %q a person reads %+v, want %+v", no, err, want)
		}
	}
}

// WHAT CREWLET CAN'T DO IS A PERSON'S, WITH THE REASON: no account is named, Google says no, or
// somebody let the access end.
func TestAPersonInvitesWhomCrewletCannot(t *testing.T) {
	const invited = " as a user with these permissions for " + shop + ": View app information. "
	for name, c := range map[string]struct {
		set  func(e *moduletest.Engine, g *play, email string)
		says string
		gone string
	}{
		"no account is named": {func(e *moduletest.Engine, _ *play, _ string) { delete(e.Given, "developer_accounts") }, unnamed, unnamed},
		"not an admin":        {func(_ *moduletest.Engine, g *play, _ string) { g.admins[account] = false }, "Google did not let Crewlet do it: The caller does not have permission", "Google did not let Crewlet do it: The caller does not have permission"},
		"its access has expired": {func(_ *moduletest.Engine, g *play, email string) {
			g.users[account][email] = &member{state: "ACCESS_EXPIRED"}
		}, ended, ""},
		"its invitation has expired": {func(_ *moduletest.Engine, g *play, email string) {
			g.users[account][email] = &member{state: "INVITATION_EXPIRED"}
		}, ended, ""},
	} {
		e, g, ada := signedIn(t, module.Access{Level: "read", Scope: []string{shop}})
		if _, err := e.Change("ada", "create"); err != nil {
			t.Fatal(err)
		}
		email := g.Accounts[0].Email
		delete(g.users[account], email)
		c.set(e, g, email)
		g.settle(email)
		g.Forget()
		if h := look(t, e); len(h.Scope) != 0 {
			t.Errorf("%s: she has %+v", name, h)
		}
		if d := done(t, e, "scope"); d.Waits == nil || d.Waits.For != "Invite "+email+invited+c.says || d.Waits.URL != users || len(g.Writes) != 0 {
			t.Errorf("%s: a person reads %+v after %v", name, d.Waits, g.Writes)
		}
		ada.Off = true
		want := "Turned its Google account off, and took it out of its apps"
		if c.gone != "" {
			want = "Turned its Google account off. Take the permissions for " + shop + " from " + email + ". " + c.gone
		}
		if d := done(t, e, "disable"); !d.Off || d.Did != want {
			t.Errorf("%s: turned off it did %q, want %q", name, d.Did, want)
		}
	}
}

// What Crewlet will not do later either is a person's from the start.
func TestANewAccountThatAPersonInvites(t *testing.T) {
	for _, why := range []string{unnamed, nowhere} {
		e, _, _ := signedIn(t, module.Access{Level: "read", Scope: []string{"com.example.none"}})
		if why == unnamed {
			delete(e.Given, "developer_accounts")
		}
		if d := done(t, e, "create"); d.Waits == nil || !strings.HasSuffix(d.Waits.For, ". "+why) {
			t.Errorf("a person reads %+v, want %s", d, why)
		}
	}
}

// An admin of one developer account of two does what they can there, and the rest is a person's.
func TestAnAdminOfOneAccount(t *testing.T) {
	e, g, ada := signedIn(t, module.Access{Level: "read", Scope: []string{shop, theirs}})
	e.Given["developer_accounts"] = []any{other, account}
	d := done(t, e, "create")
	email := g.Accounts[0].Email
	const no = ". Google did not let Crewlet do it: The caller does not have permission"
	if d.Waits == nil || !strings.Contains(d.Waits.For, " for "+theirs+": ") || !strings.HasSuffix(d.Waits.For, no) || g.users[account][email].apps[shop] == nil {
		t.Fatalf("she is %+v, and a person reads %+v", g.users[account][email], d.Waits)
	}
	g.Gives(email, theirs, "sees")
	if h := look(t, e); h.Level != "read" || len(h.Scope) != 2 {
		t.Errorf("she has %+v", h)
	}
	ada.Off = true
	if d = done(t, e, "disable"); d.Did != "Turned its Google account off. Take the permissions for "+theirs+" from "+email+no || g.users[account][email] != nil {
		t.Errorf("she is %+v, and it did %q", g.users[account][email], d.Did)
	}
}

// One that Google does not know yet, since it was made a moment ago, is no work for a person, and
// an outage of Google's is tried again.
func TestAnAccountThatGoogleDoesNotKnowYet(t *testing.T) {
	e, g, _ := signedIn(t, module.Access{Level: "read", Scope: []string{shop}})
	at := "POST androidpublisher.googleapis.com/androidpublisher/v3/developers/" + account + "/users"
	g.Refuse[at] = "400 The user does not exist."
	if d := done(t, e, "create"); d.Waits != nil || !strings.HasPrefix(d.Did, "Waited for Google to know the new account") {
		t.Errorf("it did %+v", d)
	}
	g.Refuse[at] = "503 The service is currently unavailable."
	if all, err := e.Change("ada", "scope"); err == nil {
		t.Errorf("a person reads %+v", all)
	}
	users := "GET " + strings.TrimPrefix(at, "POST ")
	g.Refuse[users] = g.Refuse[at]
	g.Gives(g.Accounts[0].Email, shop, "sees")
	if all, err := e.Accounts(); err == nil && all["ada"].Failed == "" {
		t.Errorf("while Google is down she has %+v", all["ada"].Access)
	}
	delete(g.Rights, g.Accounts[0].Email)
	delete(g.Refuse, users)
	delete(g.Refuse, at)
	if d := done(t, e, "scope"); d.Waits != nil || g.users[account][g.Accounts[0].Email].apps[shop] == nil {
		t.Errorf("once Google knows it, it did %+v", d)
	}
}

// WHAT AN ACCOUNT MAY DO WITH EVERY APP COUNTS, and is not lowered here. What it may do with this one
// is what its level needs, or is said to be another.
func TestWhatPermissionsComeTo(t *testing.T) {
	const view, reply, money, policy = "CAN_VIEW_NON_FINANCIAL_DATA", "CAN_REPLY_TO_REVIEWS", "CAN_MANAGE_ORDERS", "CAN_MANAGE_APP_CONTENT"
	for name, c := range map[string]struct {
		level    string
		own, all []string
		want     string
		then     []string // what a grant is to hold
	}{
		"what it needs":              {"operate", needs("operate"), nil, "operate", needs("operate")},
		"the older name":             {"read", []string{"CAN_ACCESS_APP"}, nil, "read", needs("read")},
		"one too few":                {"operate", needs("operate")[1:], nil, "read", needs("operate")},
		"one too many":               {"read", []string{view, reply}, nil, "operate", needs("read")},
		"one of the last level":      {"read", []string{view, money}, nil, "administer", needs("read")},
		"all of the last level":      {"read", needs("administer"), nil, "administer", needs("read")},
		"too many and too few":       {"operate", []string{view, money}, nil, "administer", needs("operate")},
		"one that no level has":      {"read", []string{view, policy}, nil, "read", []string{view, policy}},
		"an Admin":                   {"administer", []string{everything}, nil, "administer", append(needs("administer"), everything)},
		"an Admin that only reads":   {"read", []string{everything, policy}, nil, "administer", []string{view, policy}},
		"with every app, enough":     {"operate", nil, []string{everything + "_GLOBAL"}, "operate", needs("operate")},
		"with every app, too much":   {"read", []string{view}, []string{money + "_GLOBAL"}, "read", needs("read")},
		"with every app, the rest":   {"operate", needs("operate")[1:], []string{"CAN_SEE_ALL_APPS"}, "operate", needs("operate")},
		"with every app, too little": {"operate", nil, []string{view + "_GLOBAL"}, "read", needs("operate")},
	} {
		if got := comesTo(c.level, c.own, c.all); got != c.want {
			t.Errorf("%s: %s with %v and %v comes to %q, want %q", name, c.level, c.own, c.all, got, c.want)
		}
		if got := wanted(c.level, c.own); !alikeIn(got, c.then) {
			t.Errorf("%s: a grant is to hold %v, want %v", name, got, c.then)
		}
	}
	for level, all := range gives {
		if len(needs(level)) != len(all) || slices.Contains(needs(level), "") {
			t.Errorf("the API has no name for one of %v", all)
		}
	}
	if !slices.Equal(ranks, []string{"read", "operate", "administer"}) || len(ranks) != len(gives) {
		t.Errorf("the levels are %v", ranks)
	}
}

// Without a grant for an app, an account that may do something with every app is judged by that.
func TestAnAccountOfEveryApp(t *testing.T) {
	e, g, ada := signedIn(t, module.Access{Level: "read", Scope: []string{shop}})
	done(t, e, "create")
	email := g.Accounts[0].Email
	g.users[account][email] = &member{all: []string{"CAN_VIEW_NON_FINANCIAL_DATA_GLOBAL"}}
	ada.Applied, ada.Level = &module.Access{Level: "operate", Scope: []string{shop}}, "operate"
	if h := look(t, e); h.Level != "read" || len(h.Scope) != 1 {
		t.Errorf("she has %+v", h)
	}

	// Of two accounts, that says nothing about an app which the other may have.
	e.Given["developer_accounts"] = []any{account, other}
	if h := look(t, e); h.Level != "operate" {
		t.Errorf("where nobody shows it she has %+v, and not what she was given last", h)
	}
	e.Given["developer_accounts"] = []any{account}
	if d := done(t, e, "level"); d.Waits != nil || !alikeIn(g.users[account][email].apps[shop], needs("operate")) || len(g.users[account][email].all) != 1 {
		t.Errorf("she is %+v, and a person reads %+v", g.users[account][email], d)
	}
	if h := look(t, e); h.Level != "operate" {
		t.Errorf("she has %+v", h)
	}
}
