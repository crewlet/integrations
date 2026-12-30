package cloud

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

func (g *theirs) of(handle string) (string, *theirAccount) {
	for email, a := range g.accounts {
		if strings.HasPrefix(email, "ca-"+handle+"-") {
			return email, a
		}
	}
	return "", nil
}

// has holds what an agent has on a project to these roles.
func (g *theirs) has(t *testing.T, handle, project string, want ...string) {
	t.Helper()
	email, _ := g.of(handle)
	if got := g.projects[project].policy.all(member(email)); !slices.Equal(got, tidy(want)) {
		t.Errorf("%s has %q on %s, want %q", handle, got, project, tidy(want))
	}
}

func changed(t *testing.T, engine *moduletest.Engine, agent, change string) []module.ChangeAnswer {
	t.Helper()
	did, err := engine.Change(agent, change)
	if err != nil {
		t.Fatalf("%s for %s: %v", change, agent, err)
	}
	return did
}

func read(t *testing.T, engine *moduletest.Engine, agent string) module.Account {
	t.Helper()
	all, err := engine.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	return all[agent]
}

// AN AGENT'S WHOLE LIFE, each change read back as the engine reads it.
func TestAnAgentsAccountFromItsCreateToItsRemoval(t *testing.T) {
	g := newGoogle(t)
	engine := connected(t, g, nil)
	if got := read(t, engine, "bob"); got.There {
		t.Fatalf("before it was made: %+v", got)
	}
	made := changed(t, engine, "bob", "create")
	email, account := g.of("bob")
	if account == nil || made[0].ID != account.id || made[0].Name != email || made[1].Settles != granted || made[2].Settles != granted {
		t.Fatalf("the create says %+v", made)
	}
	if account.about != "Made by Crewlet for its agent bob." || engine.Agents["bob"].Given.Text("account_id") != account.id {
		t.Errorf("the account says %q, and the engine keeps the ID %q", account.about, engine.Agents["bob"].Given.Text("account_id"))
	}
	if got := account.policy.all(prov); !slices.Equal(got, []string{tokenCreator}) || g.projects[identity].policy.all(prov) == nil || slices.Contains(g.projects[identity].policy.all(prov), tokenCreator) {
		t.Errorf("the provisioner has %q on the account", got)
	}
	g.has(t, "bob", shop, append(rolesAt(operator, shop), pubsub)...)
	g.has(t, "bob", lab)

	// What it has beyond the company's word goes with the next change, and what is missing comes back.
	g.projects[lab].policy.give(member(email), rolesAt(viewer, lab))
	account.policy.take(prov, []string{tokenCreator})
	if again := changed(t, engine, "bob", "scope"); again[0].Settles != granted || !slices.Contains(account.policy.all(prov), tokenCreator) {
		t.Errorf("with no right to its token, the change says %+v", again)
	}
	g.has(t, "bob", lab)

	want := module.Account{There: true, On: true, ID: account.id, Name: email, Access: engine.Agents["bob"].Access}
	if got := read(t, engine, "bob"); !reflect.DeepEqual(got, want) {
		t.Errorf("it reads as %+v, want %+v", got, want)
	}

	engine.Agents["bob"].Access = module.Access{Level: administer, Scope: []string{lab}, Grants: []module.Grant{{Permission: reader, Scope: []string{shop}}}}
	changed(t, engine, "bob", "level")
	g.has(t, "bob", lab, rolesAt(administer, lab)...)
	g.has(t, "bob", shop, reader)

	engine.Agents["bob"].Off = true
	off := changed(t, engine, "bob", "disable")
	if !off[0].Off || !account.disabled || off[1].Settles != applied {
		t.Errorf("turned off, it says %+v", off)
	}
	g.has(t, "bob", lab)
	g.has(t, "bob", shop)
	if got := read(t, engine, "bob"); !got.There || got.On || len(got.Scope) > 0 {
		t.Errorf("turned off, it reads as %+v", got)
	}

	engine.Agents["bob"].Off = false
	changed(t, engine, "bob", "enable")
	if got := read(t, engine, "bob"); !got.On || got.Level != administer || got.ID != account.id {
		t.Errorf("turned on again, it reads as %+v", got)
	}

	engine.Agents["bob"].Off = true
	changed(t, engine, "bob", "disable")
	if gone := changed(t, engine, "bob", "remove"); !gone[len(gone)-1].Gone {
		t.Errorf("the removal says %+v", gone)
	}
	if email, _ := g.of("bob"); email != "" {
		t.Errorf("%s is still there", email)
	}
	// What others have, and the settings of the audit logs, are as they were.
	is := g.projects[shop].policy
	if string(is.Audits) != `[{"service":"allServices"}]` || !slices.Equal(is.all("user:bob@example.com"), []string{"roles/logging.viewer"}) || !slices.Equal(is.all("user:ada@example.com"), []string{"roles/owner"}) {
		t.Errorf("the policy of %s is %+v", shop, is)
	}
}

// WHAT SOMEBODY CHANGED AT GOOGLE IS SEEN, whatever the company wants.
func TestAnAccessIsReadAtGoogle(t *testing.T) {
	g := newGoogle(t)
	engine := connected(t, g, nil)
	changed(t, engine, "ada", "create")
	email, account := g.of("ada")
	is := &g.projects[shop].policy
	for name, c := range map[string]struct {
		do, undo func()
		want     module.Access
	}{
		"another role": {func() { is.give(member(email), []string{"roles/editor"}) }, func() { is.take(member(email), []string{"roles/editor"}) },
			module.Access{Level: viewer, Scope: []string{lab, shop}, Grants: []module.Grant{{Permission: "roles/editor", Scope: []string{shop}}}}},
		"another role on every project": {func() {
			is.give(member(email), []string{pubsub})
			g.projects[lab].policy.give(member(email), []string{pubsub})
		}, func() {
			is.take(member(email), []string{pubsub})
			g.projects[lab].policy.take(member(email), []string{pubsub})
		}, module.Access{Level: viewer, Scope: []string{lab, shop}, Grants: []module.Grant{{Permission: pubsub}}}},
		"a project at another level": {func() { is.give(member(email), levels[1].on(shop)) }, func() { is.take(member(email), levels[1].on(shop)) },
			module.Access{Scope: []string{lab, shop}}},
		"a role is gone": {func() { is.take(member(email), []string{"roles/browser"}) }, func() { is.give(member(email), []string{"roles/browser"}) },
			module.Access{Level: viewer, Scope: []string{lab}}},
		"no right to its token": {func() { account.policy.take(prov, []string{tokenCreator}) }, func() { account.policy.give(prov, []string{tokenCreator}) },
			module.Access{Scope: []string{shop, lab}}},
	} {
		c.do()
		got := read(t, engine, "ada").Access
		c.undo()
		if name == "a role is gone" {
			got.Grants = nil // the nine others, one by one
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: it reads as %+v, want %+v", name, got, c.want)
		}
	}
	// A project that can't be read is not one where the agent has nothing.
	policyOf := "provisioner POST projects/" + shop + ":getIamPolicy"
	g.closed[policyOf] = answer{403, `{"error":{"code":403,"message":"Permission denied.","status":"PERMISSION_DENIED"}}`}
	if got := read(t, engine, "ada"); got.Refused == nil || !strings.Contains(got.Refused.Said, "who works in "+shop) {
		t.Errorf("with a project that is closed it reads as %+v", got)
	}
	delete(g.closed, policyOf)

	// A role that nobody lists is not Crewlet's to take, and says so once the rest is done.
	is.give(member(email), []string{"roles/editor"})
	engine.Agents["ada"].Access.Level = operator
	_, err := engine.Change("ada", "level")
	refusal(t, err, "roles/editor on "+shop, "may not take it away")
	g.has(t, "ada", shop, append(rolesAt(operator, shop), "roles/editor")...)
}

// NOBODY'S ACCOUNT IS TAKEN FOR AN AGENT'S BY ITS NAME, and one whose making was never answered is
// found by what it says of itself.
func TestAnAccountIsNeverTakenByItsName(t *testing.T) {
	g := newGoogle(t)
	engine := connected(t, g, nil)
	changed(t, engine, "ada", "create")
	email, account := g.of("ada")
	was := *engine.Agents["ada"]
	forget := func(tried time.Time) {
		*engine.Agents["ada"] = moduletest.Agent{Access: was.Access, Tried: tried}
	}
	forget(time.Time{})
	if got := read(t, engine, "ada"); got.There {
		t.Errorf("an account that nobody recorded reads as %+v", got)
	}
	_, err := engine.Change("ada", "create")
	refusal(t, err, email, "Delete it if nobody uses it")

	forget(time.Now())
	if got := read(t, engine, "ada"); got.ID != account.id {
		t.Errorf("the one that a lost create made reads as %+v", got)
	}
	engine.Agents["ada"].Access.Level = operator
	changed(t, engine, "ada", "level")
	if got := engine.Agents["ada"].Given.Text("account_id"); got != account.id {
		t.Errorf("once it was found and changed, the engine keeps the ID %q, want %s", got, account.id)
	}
	forget(time.Now())
	account.about = "Somebody's own"
	if got := read(t, engine, "ada"); got.There {
		t.Errorf("another's account of that name reads as %+v", got)
	}

	// Another account under the same address is another account.
	*engine.Agents["ada"] = was
	delete(g.accounts, email)
	g.make(email, aboutAgent("ada"))
	if got := read(t, engine, "ada"); got.There {
		t.Errorf("an account that was made again reads as %+v", got)
	}
}

// A HANDLE CAN BE LONGER THAN A NAME AT GOOGLE, which is no reason for an agent to go without.
func TestAnAgentWithALongName(t *testing.T) {
	g := newGoogle(t)
	engine := connected(t, g, nil)
	long := strings.Repeat("head-of-", 14) + "sales"
	engine.Agents[long] = &moduletest.Agent{Access: module.Access{Level: viewer, Scope: []string{shop}}}
	changed(t, engine, long, "create")
	if _, account := g.of(long[:20]); account == nil || account.about != aboutAgent(long) {
		t.Errorf("its account is %+v", account)
	}
	if got := read(t, engine, long); !got.There || got.Level != viewer {
		t.Errorf("it reads as %+v", got)
	}
}

// GOOGLE TAKES SOME MINUTES TO KNOW A NEW ACCOUNT EVERYWHERE, which is no failure: the change says
// to look again soon, and what is missing is given then.
func TestAnAccountThatGoogleDoesNotKnowYet(t *testing.T) {
	g := newGoogle(t)
	engine := connected(t, g, nil)
	probe, err := engine.Change("bob", "create")
	if err != nil {
		t.Fatal(err)
	}
	email := probe[0].Name
	delete(g.accounts, email)
	for _, p := range g.projects {
		p.policy.take(member(email), rolesFor(engine.Agents["bob"].Access, shop))
	}
	start := func() { *engine.Agents["bob"] = moduletest.Agent{Access: engine.Agents["bob"].Access} }
	start()

	// It is there, and has no policy yet.
	itsPolicy := "provisioner POST projects/" + identity + "/serviceAccounts/" + email + ":getIamPolicy"
	g.closed[itsPolicy] = answer{404, `{"error":{"code":404,"message":"Unknown service account.","status":"NOT_FOUND"}}`}
	early := changed(t, engine, "bob", "create")
	if last := early[len(early)-1]; last.Settles != known || last.Did == "" {
		t.Errorf("without a policy, the create says %+v", early)
	}
	if got := read(t, engine, "bob"); !got.There || got.Level != "" || got.Refused != nil || got.Failed != "" {
		t.Errorf("without a policy it reads as %+v", got)
	}
	delete(g.closed, itsPolicy)
	delete(g.accounts, email)
	start()

	// It has one, and no project's policy may name it yet.
	g.unsure[email] = 1
	did := changed(t, engine, "bob", "create")
	if last := did[len(did)-1]; last.Settles != known || last.Did == "" {
		t.Errorf("the create says %+v", did)
	}
	if got := read(t, engine, "bob"); got.Level != "" {
		t.Errorf("it reads as %+v, with nothing given yet", got)
	}
	changed(t, engine, "bob", "level")
	g.has(t, "bob", shop, append(rolesAt(operator, shop), pubsub)...)
}

// A POLICY THAT SOMEBODY ELSE WRITES IN BETWEEN is read again, and not for ever.
func TestSomebodyElseWritesThePolicy(t *testing.T) {
	g := newGoogle(t)
	engine := connected(t, g, nil)
	g.clash = writes - 1
	changed(t, engine, "ada", "create")
	g.has(t, "ada", shop, rolesAt(viewer, shop)...)
	g.clash = 100
	engine.Agents["ada"].Access.Level = operator
	if _, err := engine.Change("ada", "level"); err == nil || !strings.Contains(err.Error(), "changed by somebody else") {
		t.Errorf("a policy that never holds still says %v", err)
	}
}

// WHAT SOMEBODY HAS UNDER A CONDITION ENDS WITH IT, so a role is given without one, and nobody
// comes under a condition that is another's.
func TestAPolicyIsChangedForOneAlone(t *testing.T) {
	soon := &condition{Title: "For a week", Expression: "request.time < timestamp('2027-01-01T00:00:00Z')"}
	p := policy{Bindings: []binding{{Role: reader, Members: []string{"user:ada", "user:bob"}, Condition: soon}}}
	want := []binding{{Role: reader, Members: []string{"user:bob"}, Condition: soon}, {Role: reader, Members: []string{"user:ada"}}}
	if changed := p.give("user:ada", []string{reader}); !changed || !reflect.DeepEqual(p.Bindings, want) {
		t.Errorf("the policy is %+v, want %+v", p.Bindings, want)
	}
	if p.give("user:ada", []string{reader}) {
		t.Error("what somebody has already is given again")
	}
	if none, ok := rolesOf("api.getAttribute('iam.googleapis.com/modifiedGrantsByRole', []).hasOnly([])"); !ok || len(none) > 0 {
		t.Errorf("a condition that lets nobody change a role lists %q (%v)", none, ok)
	}
}

// WHAT GOOGLE SAYS NO TO IS SAID AS SOMETHING THAT A PERSON CAN DO.
func TestWhatIsRefused(t *testing.T) {
	const quota = `{"error":{"code":429,"message":"Maximum number of service accounts on project reached.","status":"RESOURCE_EXHAUSTED"}}`
	const domain = `{"error":{"code":400,"message":"One or more users named in the policy do not belong to a permitted customer.","status":"FAILED_PRECONDITION"}}`
	const closed = `{"error":{"code":403,"message":"Permission denied.","status":"PERMISSION_DENIED"}}`
	for name, c := range map[string]struct {
		asked  string
		answer answer
		grants []module.Grant
		says   []string
	}{
		"as many accounts as Google allows": {"provisioner POST projects/" + identity + "/serviceAccounts", answer{429, quota}, nil, []string{"as many service accounts", "Service Account Count", "/quotas"}},
		"no way into the organization":      {"provisioner POST projects/" + shop + ":setIamPolicy", answer{400, domain}, nil, []string{"iam.allowedPolicyMemberDomains", shop}},
		"a project that is closed":          {"provisioner POST projects/" + shop + ":setIamPolicy", answer{403, closed}, nil, []string{"may not change who works in " + shop, "run the setup script again", cloudShell}},
		"accounts that are closed":          {"provisioner POST projects/" + identity + "/serviceAccounts", answer{403, closed}, nil, []string{"may not manage the accounts of " + identity, "Copy the setup script again", cloudShell}},
		"a role that gives access":          {"", answer{}, []module.Grant{{Permission: "roles/storage.admin"}}, []string{"No agent is given roles/storage.admin, which allows storage.buckets.setIamPolicy"}},
		"a role that is not there":          {"", answer{}, []module.Grant{{Permission: "roles/nobody.has"}}, []string{"Google has no role roles/nobody.has"}},
		"a role that no list has":           {"", answer{}, []module.Grant{{Permission: "roles/editor"}}, []string{"does not have roles/editor", "Roles agents may ask for", cloudShell}},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGoogle(t)
			engine := connected(t, g, nil)
			g.closed[c.asked] = c.answer
			if c.grants != nil {
				engine.Agents["ada"].Access.Grants = c.grants
			}
			_, err := engine.Change("ada", "create")
			refusal(t, err, c.says...)
		})
	}
}

// A LEVEL IS CLOSED WHILE A ROLE OF IT ALLOWS MORE THAN IT MAY, as when Google changes one.
func TestWhatCanBeGiven(t *testing.T) {
	g := newGoogle(t)
	engine := connected(t, g, nil)
	ask := func() module.OptionsAnswer {
		t.Helper()
		got, err := engine.Options()
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := ask()
	if len(got.Levels) > 0 {
		t.Errorf("levels are closed: %+v", got.Levels)
	}
	if want := []module.ScopeEntry{{Value: lab, Label: "Acme Lab"}, {Value: shop, Label: "Acme Shop"}}; !slices.Equal(got.Scope.Entries, want) || !slices.Equal(got.GrantScope, []string{lab, shop}) {
		t.Errorf("the projects are %+v and %q", got.Scope, got.GrantScope)
	}
	want := []module.GrantOffer{{Value: pubsub, Label: "Pub/Sub Editor", Group: "pubsub"}, {Value: reader, Label: "Pub/Sub Viewer", Group: "pubsub", Reads: true}}
	if !reflect.DeepEqual(got.Grants, want) {
		t.Errorf("the grants are %+v, want %+v", got.Grants, want)
	}

	g.roles["roles/run.viewer"] = role{Name: "roles/run.viewer", Permissions: []string{"cloudsql.sslCerts.create"}}
	closed := ask().Levels
	if len(closed) != 2 || closed[0].Value != viewer || closed[1].Value != operator || !strings.Contains(closed[0].Closed.Why, "cloudsql.sslCerts.create") {
		t.Errorf("with a role that makes certificates, closed are %+v", closed)
	}
	_, err := engine.Change("ada", "create")
	refusal(t, err, "roles/run.viewer allows cloudsql.sslCerts.create now")

	delete(g.roles, "roles/dns.admin")
	g.roles["roles/run.viewer"] = role{Name: "roles/run.viewer", Permissions: []string{"iam.serviceAccounts.actAs"}}
	if closed := ask().Levels; len(closed) != 3 || !strings.Contains(closed[2].Closed.Why, "no role roles/dns.admin") {
		t.Errorf("with a role that acts as others and one that is gone, closed are %+v", closed)
	}
}

// cloudShell is what a person opens where the setup script is what helps.
const cloudShell = "https://shell.cloud.google.com/"

// A PROJECT IS OFFERED ONLY WHILE IT IS SET UP TO THE LETTER, and the test says what it lacks.
func TestAProjectThatIsNotSetUp(t *testing.T) {
	admin := func(g *theirs, expression string) {
		g.projects[lab].policy.Bindings = append(g.projects[lab].policy.Bindings, binding{Role: projectAdmin, Members: []string{prov}, Condition: &condition{Title: "x", Expression: expression}})
	}
	const iam = "https://console.cloud.google.com/iam-admin/iam?project=" + lab
	for name, c := range map[string]struct {
		does func(*theirs)
		says string
		at   string // the page that its remedy opens
	}{
		"a powerful role without a condition": {func(g *theirs) { g.projects[lab].policy.give(prov, []string{"roles/owner"}) }, "roles/owner there without a condition", iam},
		"a condition that says more":          {func(g *theirs) { admin(g, onlyThese(levels[0].roles)+" || true") }, "is no list of roles", iam},
		"a level that nobody may give": {func(g *theirs) {
			g.projects[lab].policy.drop(prov, func(b binding) bool { return b.Condition != nil && b.Condition.Title == "Crewlet Viewer roles only" })
		}, "exactly the roles of Viewer", cloudShell},
		"a level with a role more": {func(g *theirs) {
			more := onlyThese(append(levels[0].on(lab), pubsub))
			for i, b := range g.projects[lab].policy.Bindings {
				if b.Condition != nil && b.Condition.Title == "Crewlet Viewer roles only" {
					g.projects[lab].policy.Bindings[i].Condition = &condition{Title: b.Condition.Title, Expression: more}
				}
			}
		}, "exactly the roles of Viewer", cloudShell},
		"a grant that gives access": {func(g *theirs) { admin(g, onlyThese([]string{"roles/storage.admin"})) }, "roles/storage.admin, which allows storage.buckets.setIamPolicy", iam},
		"a grant that is no role":   {func(g *theirs) { admin(g, onlyThese([]string{"roles/nobody.has"})) }, "Google has no such role", iam},
		"no role to restart with":   {func(g *theirs) { delete(g.roles, operatorOn(lab)) }, "it has no role crewletOperator", cloudShell},
		"a role that restarts and more": {func(g *theirs) {
			r := g.roles[operatorOn(lab)]
			r.Permissions = append(r.Permissions[1:], "compute.instances.setMetadata")
			g.roles[operatorOn(lab)] = r
		}, "allows compute.instances.setMetadata too; its role crewletOperator does not allow cloudsql.instances.restart", cloudShell},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGoogle(t)
			engine := connected(t, g, nil)
			c.does(g)
			options, err := engine.Options()
			if err != nil || len(options.Scope.Entries) != 1 || options.Scope.Entries[0].Value != shop {
				t.Errorf("offered are %+v, %v", options.Scope, err)
			}
			got, err := engine.Company(true)
			if err != nil || len(got.Found) != 1 || got.Found[0].Kind != module.GrantShort || !strings.HasPrefix(got.Found[0].Title, lab) || !strings.Contains(got.Found[0].Said, c.says) || got.Found[0].URL != c.at {
				t.Errorf("the test finds %+v, %v, want %q at %s", got.Found, err, c.says, c.at)
			}
		})
	}
}

// NO AGENT WORKS IN THE IDENTITY PROJECT, whatever somebody prepared there.
func TestTheIdentityProjectIsNotOffered(t *testing.T) {
	g := newGoogle(t)
	engine := connected(t, g, nil)
	for _, b := range g.projects[shop].policy.Bindings {
		if b.Condition != nil {
			g.projects[identity].policy.Bindings = append(g.projects[identity].policy.Bindings, b)
		}
	}
	options, err := engine.Options()
	if err != nil || len(options.Scope.Entries) != 2 {
		t.Errorf("offered are %+v, %v", options.Scope, err)
	}
	if got, err := engine.Company(true); err != nil || len(got.Found) > 0 {
		t.Errorf("the test finds %+v, %v", got.Found, err)
	}
}

// THE TEST GOES THROUGH WHAT THE CONNECTION NEEDS, and changes nothing.
func TestTheConnection(t *testing.T) {
	g := newGoogle(t)
	engine := connected(t, g, nil)
	wrote := g.projects[shop].wrote
	got, err := engine.Company(true)
	want := []module.Fact{{Label: "Acts as", Value: strings.TrimPrefix(prov, "serviceAccount:")}, {Label: "Service accounts", Value: "1, and Google allows 100 unless you asked for more"}, {Label: "Agents may use", Value: lab + " and " + shop}}
	if err != nil || len(got.Found) > 0 || !slices.Equal(got.Facts, want) || g.projects[shop].wrote != wrote {
		t.Errorf("a connection that works says %+v, %v", got, err)
	}

	changed(t, engine, "ada", "create")
	g.make("ca-old@"+identity+".iam.gserviceaccount.com", "Somebody's own")
	g.make("builds@"+identity+".iam.gserviceaccount.com", "")
	engine.Given["projects"] = []string{shop, lab, "acme-new"}
	got, err = engine.Company(true)
	if err != nil || len(got.Found) != 2 || got.Found[0].Kind != module.GrantExcess || !strings.Contains(got.Found[0].Said, "builds@") || !strings.Contains(got.Found[0].Said, "ca-old@") ||
		strings.Contains(got.Found[0].Said, "ca-ada") || got.Found[1].Title != "acme-new isn't prepared" || got.Found[1].URL != cloudShell {
		t.Errorf("with others' accounts and a project that is not there it finds %+v, %v", got.Found, err)
	}

	for name, c := range map[string]struct {
		does func()
		says []string
	}{
		"an API that is off": {func() { p := g.projects[identity]; p.apis = without(p.apis, []string{"sts.googleapis.com"}) }, []string{"lacks what it needs: sts.googleapis.com", "Copy the setup script again", "turns on what is off", cloudShell}},
		"no right to turn on an API": {func() {
			g.projects[identity].policy.take(prov, []string{"projects/" + identity + "/roles/crewletApiEnabler"})
		}, []string{"it lacks " + enable, "Copy the setup script again", cloudShell}},
	} {
		apis, is := g.projects[identity].apis, g.projects[identity].policy
		is.Bindings = slices.Clone(is.Bindings)
		c.does()
		_, err := engine.Company(true)
		t.Log(name)
		refusal(t, err, c.says...)
		g.projects[identity].apis, g.projects[identity].policy = apis, is
	}
}

// EVERY NO OF GOOGLE'S TO THE SIGN-IN SAYS WHAT IS WRONG AND WHAT TO DO ABOUT IT, and only a
// Google that did not answer leaves the test without a word. The kit fetches no token, so what
// Google says to that stands here as the answer to the first request: with Google's own status
// where the definition has to know it for a no, and with 401 where the engine has made it one.
func TestASignInThatGoogleRefuses(t *testing.T) {
	const pools, scripts = "https://console.cloud.google.com/iam-admin/workload-identity-pools?project=" + identity, "Copy the setup script again"
	const accounts = "https://console.cloud.google.com/iam-admin/serviceaccounts?project=" + identity
	acts := "crewlet-provisioner@" + identity + ".iam.gserviceaccount.com"
	info := func(reason, service string) string {
		return `{"error":{"code":403,"message":"Google's words.","status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"` + reason +
			`","domain":"googleapis.com","metadata":{"consumer":"projects/4821","service":"` + service + `"}}]}}`
	}
	g := newGoogle(t)
	engine := connected(t, g, nil)
	first := "provisioner GET projects/" + identity + "/services"
	for name, c := range map[string]struct {
		no   answer
		says []string // nil where nobody can say whether it works
		not  string
	}{
		"no such provider, or one that is off": {
			answer{400, `{"error":"invalid_target","error_description":"The target service indicated by the \"audience\" parameters is invalid. This might either be because the pool or provider is disabled or deleted or because it doesn't exist."}`},
			[]string{"no provider with this name", "turned off or deleted", "the whole last line", pools}, "audience",
		},
		"a provider of another project": {
			answer{400, `{"error":"invalid_grant","error_description":"The issuer in ID Token https://crewlet.invalid/` + identity + ` does not match the expected ones: https://crewlet.invalid/crewlet-other-1."}`},
			[]string{"another identity project than " + identity, "https://crewlet.invalid/crewlet-other-1", "Identity project ID", pools}, "",
		},
		// Google writes nowhere what it says of a key, so nothing hangs on the words.
		"another key":                   {answer{400, `{"error":"invalid_grant","error_description":"Some words about a key."}`}, []string{"does not trust what Crewlet signs: Some words about a key.", scripts, "this connection's key", cloudShell}, ""},
		"no word about it":              {answer{400, `{"error":"invalid_grant"}`}, []string{"does not trust what Crewlet signs", scripts, cloudShell}, "invalid_grant"},
		"a condition that does not fit": {answer{400, `{"error":"unauthorized_client","error_description":"Some words about a condition."}`}, []string{"does not trust what Crewlet signs", scripts, cloudShell}, ""},
		"a token that is not taken":     {answer{400, `{"error":"invalid_request","error_description":"Some words about the token."}`}, []string{"does not trust what Crewlet signs", scripts, cloudShell}, ""},

		"no right to act as it, or no such account": {
			answer{401, `{"error":{"code":403,"message":"Permission 'iam.serviceAccounts.getAccessToken' denied on resource (or it may not exist).","status":"PERMISSION_DENIED","details":[{"reason":"IAM_PERMISSION_DENIED"}]}}`},
			[]string{"does not let it act as " + acts, "or it may not exist", scripts, "some minutes", cloudShell}, "",
		},
		"no account":                {answer{401, `{"error":{"code":404,"message":"Google's words.","status":"NOT_FOUND"}}`}, []string{"no account " + acts, scripts, "makes the account again", cloudShell}, ""},
		"an account that is off":    {answer{401, info("ACCOUNT_STATE_INVALID", "serviceusage.googleapis.com")}, []string{acts + " is turned off or deleted", "Turn it on", accounts}, scripts},
		"an API that is off":        {answer{401, info("SERVICE_DISABLED", "iamcredentials.googleapis.com")}, []string{"iamcredentials.googleapis.com is off in " + identity, scripts, "turns the API on", cloudShell}, ""},
		"the API that lists APIs":   {answer{403, info("SERVICE_DISABLED", "serviceusage.googleapis.com")}, []string{"serviceusage.googleapis.com is off in " + identity, scripts, cloudShell}, "may not read"},
		"no right to list the APIs": {answer{403, `{"error":{"code":403,"message":"Google's words.","status":"PERMISSION_DENIED"}}`}, []string{"may not read the APIs that are on in " + identity, scripts, cloudShell}, ""},
		"a project that is gone":    {answer{401, info("CONSUMER_INVALID", "iamcredentials.googleapis.com")}, []string{"no project " + identity, "Identity project ID", "https://console.cloud.google.com/cloud-resource-manager"}, ""},
		"a project that was there":  {answer{403, info("CONSUMER_INVALID", "serviceusage.googleapis.com")}, []string{"no project " + identity, "Identity project ID"}, "may not read"},

		"Google is down":         {answer{503, `{"error":{"code":503,"message":"The service is currently unavailable.","status":"UNAVAILABLE"}}`}, nil, ""},
		"Google was asked a lot": {answer{429, `{"error":"quota_exceeded","error_description":"The request was throttled due to rate limit: sts.googleapis.com/requests. Please retry after a few seconds."}`}, nil, ""},
		"no request of Google's": {answer{502, `<html>Bad gateway</html>`}, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			g.closed[first] = c.no
			_, err := engine.Company(true)
			if c.says == nil {
				if r, is := errors.AsType[*module.Refused](err); err == nil || is {
					t.Errorf("it says %+v (%v), and nobody knows", r, err)
				}
				return
			}
			refusal(t, err, c.says...)
			if r, is := errors.AsType[*module.Refused](err); is && c.not != "" && strings.Contains(r.Said+r.Remedy, c.not) {
				t.Errorf("a person reads %q in %+v", c.not, *r)
			}
		})
	}
}

// THE SCRIPT IS WRITTEN ONCE IT CAN WORK: the identity project's ID is all through it.
func TestThereIsNoScriptWithoutAnIdentityProject(t *testing.T) {
	engine := unset(t, newGoogle(t), nil)
	for _, none := range []any{nil, ""} {
		if engine.Given["identity_project"] = none; none == nil {
			delete(engine.Given, "identity_project")
		}
		script, err := engine.Draw("provider")
		refusal(t, err, "Identity project ID", "Type")
		if script.Text != "" {
			t.Errorf("without one it is %.80q", script.Text)
		}
	}
	engine.Given["identity_project"] = identity
	if script, err := engine.Draw("provider"); err != nil || !strings.Contains(script.Text, "IDENTITY="+identity+"\n") {
		t.Errorf("with one it is %.80q, %v", script.Text, err)
	}
}

// THE SCRIPT CAN RUN AS OFTEN AS SOMEBODY LIKES. It brings back what was changed, leaves what
// others have, and passes over a project that is not theirs to change.
func TestTheScript(t *testing.T) {
	g := newGoogle(t)
	engine := connected(t, g, nil)
	if want := `https://crewlet.invalid/` + identity + ` assertion.sub == 'crewlet:` + identity + `'`; g.trusts != want || !strings.Contains(g.jwks, `"keys"`) || strings.Contains(g.jwks, `"d"`) {
		t.Errorf("the provider trusts %q with %s", g.trusts, g.jwks)
	}
	if got := g.accounts[strings.TrimPrefix(prov, "serviceAccount:")].policy.all("principal://iam.googleapis.com/projects/4821/locations/global/workloadIdentityPools/crewlet/subject/crewlet:" + identity); !slices.Equal(got, []string{"roles/iam.workloadIdentityUser"}) {
		t.Errorf("what Crewlet signs has %q on the provisioner", got)
	}
	if g.accounts[strings.TrimPrefix(atlas, "serviceAccount:")] != nil {
		t.Error("the atlas's account is there, and nobody asked for it")
	}
	again := func(with module.Values) string {
		t.Helper()
		for name, value := range with {
			engine.Given[name] = value
		}
		script, err := engine.Draw("provider")
		if err != nil {
			t.Fatal(err)
		}
		out, said, err := g.run(script.Text)
		if err != nil || !strings.HasSuffix(strings.TrimSpace(out), engine.Given.Text("provider")) {
			t.Fatalf("run again it says %q and %s, %v", out, said, err)
		}
		return said
	}
	was := len(g.projects[shop].policy.Bindings)
	again(nil)
	if is := len(g.projects[shop].policy.Bindings); is != was {
		t.Errorf("run again it leaves %d bindings on %s, and there were %d", is, shop, was)
	}

	// Another list of roles takes the place of the one before, and only on the projects named.
	again(module.Values{"grant_roles": []string{reader}, "projects": []string{shop}})
	for project, want := range map[string][]string{shop: {reader}, lab: {pubsub, reader}} {
		if got := g.projects[project].policy.holds(prov).beside(project); !slices.Equal(got, want) {
			t.Errorf("agents may ask for %q on %s, want %q", got, project, want)
		}
	}
	again(module.Values{"grant_roles": []string(nil)})
	if got := g.projects[shop].policy.holds(prov).beside(shop); len(got) > 0 {
		t.Errorf("with no role to ask for there is still %q", got)
	}

	// The atlas's account searches every project of Crewlet's, whichever are named now.
	g.owner = func(project string) bool { return project != lab }
	said := again(module.Values{"atlas_read": true, "projects": []string{shop, lab}})
	if !strings.Contains(said, lab+" could not be prepared") || !strings.Contains(said, "The atlas reads "+shop) || !strings.Contains(said, "The atlas can't read "+lab) {
		t.Errorf("with a project that isn't theirs it says %q", said)
	}
	if got := g.roles["projects/"+shop+"/roles/crewletAtlasReader"].Permissions; !slices.Equal(got, []string{"cloudasset.assets.searchAllResources"}) {
		t.Errorf("the atlas's account may %q", got)
	}
}

// THE SCRIPT STOPS BEFORE IT CHANGES ANYTHING in a project that is not Crewlet's alone.
func TestTheScriptStops(t *testing.T) {
	for name, c := range map[string]struct {
		does func(*theirs)
		says string
	}{
		"it runs something":           {func(g *theirs) { g.projects[identity].apis = append(g.projects[identity].apis, "run.googleapis.com") }, "runs workloads (Cloud Run)"},
		"it has others' accounts":     {func(g *theirs) { g.make("builds@"+identity+".iam.gserviceaccount.com", "") }, "holds service accounts that Crewlet did not make: 1, such as builds@"},
		"one is only named like ours": {func(g *theirs) { g.make("ca-x@"+identity+".iam.gserviceaccount.com", "Mine") }, "such as ca-x@"},
		"it is being deleted":         {func(g *theirs) { g.projects[identity].state = "DELETE_REQUESTED" }, "is being deleted"},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGoogle(t)
			engine := unset(t, g, nil)
			g.projects[identity] = &theirProject{state: "ACTIVE", apis: []string{"iam.googleapis.com"}, policy: policy{Etag: "i0"}}
			g.make("ca-ada-fdee43@"+identity+".iam.gserviceaccount.com", aboutAgent("ada")) // which is Crewlet's own
			c.does(g)
			script, err := engine.Draw("provider")
			if err != nil {
				t.Fatal(err)
			}
			out, said, err := g.run(script.Text)
			if err == nil || !strings.Contains(said, "Crewlet setup stopped: ") || !strings.Contains(said, c.says) {
				t.Errorf("it says %q and %q, %v", out, said, err)
			}
			if g.trusts != "" || len(g.projects[identity].policy.Bindings) > 0 || g.projects[shop].policy.holds(prov).lists != nil {
				t.Error("it stopped after it had changed something")
			}
		})
	}
}

// alone is what the script does for one project, for an Owner of it who is none of the identity
// project's. The README has it for a project that is made up.
func alone(identity, project string, grants []string) string {
	const who = "PROV=crewlet-provisioner@@identity@.iam.gserviceaccount.com\n"
	return "(\n" + written(strings.Join([]string{helpersPart, who, preparePart}, "\n"), identity, "", []string{project}, grants) + ")\n"
}

// WHOEVER MAY NOT RUN THE SCRIPT HAS ITS PART FOR ONE PROJECT IN THE README, which is that part.
func TestTheReadmeHasThePartForOneProject(t *testing.T) {
	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	if want := alone(identity, shop, []string{pubsub}); !strings.Contains(string(readme), "```sh\n"+want+"```\n") {
		t.Errorf("the README lacks this:\n%s", want)
	}
	g := newGoogle(t)
	engine := unset(t, g, module.Values{"projects": []string(nil)})
	script, err := engine.Draw("provider")
	if err != nil {
		t.Fatal(err)
	}
	out, said, err := g.run(script.Text)
	if err != nil {
		t.Fatalf("%v: %s", err, said)
	}
	engine.Given["provider"] = strings.TrimSpace(out)
	if _, said, err = g.run(alone(identity, shop, []string{pubsub})); err != nil {
		t.Fatalf("%v: %s", err, said)
	}
	got, err := engine.Options()
	if err != nil || len(got.Scope.Entries) != 1 || got.Scope.Entries[0].Value != shop || len(got.Grants) != 1 {
		t.Errorf("after it agents can be given %+v and %+v, %v", got.Scope, got.Grants, err)
	}
}

func TestTheCheck(t *testing.T) {
	g := newGoogle(t)
	engine := connected(t, g, nil)
	for service, want := range map[string]string{"storage.googleapis.com": "ENABLED", "compute.googleapis.com": "DISABLED"} {
		got, err := engine.Check("api_enabled", map[string]string{"project": "google_cloud/" + shop, "service": service})
		if err != nil || got.Values["state"] != want {
			t.Errorf("%s reads as %+v, %v, want %s", service, got, err, want)
		}
	}
	if holds, err := engine.Holds("api_enabled"); err != nil || !holds {
		t.Errorf("the check can't be made: %v", err)
	}
	asks := "provisioner POST projects/" + lab + ":testIamPermissions"
	g.closed[asks] = answer{403, `{"error":{"code":403,"message":"Permission denied.","status":"PERMISSION_DENIED"}}`}
	if holds, err := engine.Holds("api_enabled"); err != nil || holds {
		t.Errorf("the check can be made on a project that is closed: %v, %v", holds, err)
	}
	delete(g.closed, asks)
	g.projects[lab].policy.take(prov, []string{"roles/serviceusage.serviceUsageViewer"})
	if holds, err := engine.Holds("api_enabled"); err != nil || holds {
		t.Errorf("the check can be made on a project whose APIs nobody may list: %v", err)
	}
}

func entry(all []module.Entry, kind, key string) (says map[string]string, there bool) {
	says = map[string]string{}
	for _, e := range all {
		if e.Kind == kind && e.Key == key {
			there = true
			for name, value := range e.Says {
				if says[name] != "" && says[name] != value {
					value = says[name] + " " + value
				}
				says[name] = value
			}
		}
	}
	return says, there
}

func TestTheAtlas(t *testing.T) {
	g := newGoogle(t)
	engine := connected(t, g, module.Values{"atlas_read": true})
	g.projects[shop].apis = append(g.projects[shop].apis, "compute.googleapis.com", "sqladmin.googleapis.com")
	at := func(kind, where, name string) string {
		return "//" + kind + ".googleapis.com/projects/" + shop + "/" + where + "/" + name
	}
	g.found[shop] = []resource{
		{Name: at("compute", "zones/europe-west1-b/instances", "web-1"), Type: "compute.googleapis.com/Instance", Shown: "web-1", Location: "europe-west1-b"},
		{Name: at("alloydb", "locations/europe-west1/clusters", "orders"), Type: "alloydb.googleapis.com/Cluster", Location: "europe-west1"},
		{Name: at("run", "locations/europe-west1/services", "shop"), Type: "run.googleapis.com/Service", Location: "europe-west1"},
		{Name: "//storage.googleapis.com/acme-files", Type: "storage.googleapis.com/Bucket", Location: "eu"},
		{Name: at("pubsub", "topics", "orders"), Type: "pubsub.googleapis.com/Topic", Location: "global"},
		{Name: at("run", "locations/europe-west1/services", "old"), Type: "run.googleapis.com/Service", Location: "europe-west1", State: "DELETING"},
	}
	g.found[shop][0].More.Internal, g.found[shop][0].More.External = []string{"192.0.2.7"}, []string{"198.51.100.7"}

	projects, err := engine.Atlas("projects")
	if err != nil {
		t.Fatal(err)
	}
	if says, _ := entry(projects.Entries, "vendor_account", "google_cloud/"+shop); says["name"] != "Acme Shop" || says["account_ref"] != shop || says["capability"] != "compute database object_storage" {
		t.Errorf("%s says %v", shop, says)
	}
	all, err := engine.Atlas("resources")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind, key string
		says      map[string]string
	}{
		{"host", "google_cloud/" + shop + "/europe-west1-b/web-1", map[string]string{"name": "web-1", "region": "europe-west1", "address": "192.0.2.7 198.51.100.7"}},
		{"datastore", "google_cloud/" + shop + "/europe-west1/orders", map[string]string{"name": "orders", "region": "europe-west1", "engine": "postgres"}},
		{"workload", "google_cloud/" + shop + "/europe-west1/shop", map[string]string{"name": "shop"}},
		{"bucket", "google_cloud/gcs/acme-files", map[string]string{"name": "acme-files", "region": "eu"}},
		{"queue", "google_cloud/" + shop + "/global/orders", map[string]string{"name": "orders"}},
	} {
		says, there := entry(all.Entries, c.kind, c.key)
		if !there || !reflect.DeepEqual(says, c.says) {
			t.Errorf("%s %s says %v, want %v", c.kind, c.key, says, c.says)
		}
	}
	if _, there := entry(all.Entries, "workload", "google_cloud/"+shop+"/europe-west1/old"); there || all.More {
		t.Errorf("one that is being deleted is there, or the read says that there is more: %v", all.More)
	}
	for _, said := range g.asked {
		if strings.HasPrefix(said, "atlas ") != strings.HasSuffix(said, ":searchAllResources") {
			t.Errorf("%q was not asked by the one who may do that alone", said)
		}
	}

	// A project whose buckets nobody may look for is not one without any, and where the atlas has
	// no account nobody looks.
	buckets := "atlas GET projects/" + lab + ":searchAllResources"
	unread := func(on bool) []module.Target {
		t.Helper()
		engine.Given["atlas_read"] = on
		got, err := engine.Atlas("projects")
		if err != nil {
			t.Fatal(err)
		}
		return got.Unread
	}
	g.closed[buckets] = answer{403, `{"error":{"code":403,"message":"Permission denied.","status":"PERMISSION_DENIED"}}`}
	if got := unread(true); len(got) != 1 || got[0].Key != "google_cloud/"+lab {
		t.Errorf("with a project that nobody may search, unread are %+v", got)
	}
	if got := unread(false); len(got) > 0 {
		t.Errorf("without the atlas's account, unread are %+v", got)
	}
	engine.Given["atlas_read"] = true
	delete(g.closed, buckets)

	// What nobody may read stays as it was, and is no empty project.
	g.projects[lab].policy.take(prov, []string{"roles/serviceusage.serviceUsageViewer"})
	g.projects[lab].policy.take(atlas, []string{"projects/" + lab + "/roles/crewletAtlasReader"})
	if projects, err := engine.Atlas("projects"); err != nil || !slices.Contains(projects.Unread, module.Target{Kind: "vendor_account", Key: "google_cloud/" + lab}) {
		t.Errorf("a project whose APIs nobody may list gives %+v, %v", projects.Unread, err)
	}
	if all, err := engine.Atlas("resources"); err != nil || !all.More {
		t.Errorf("a project that nobody may search gives %+v, %v", all, err)
	}
	search := "atlas GET projects/" + lab + ":searchAllResources"
	g.closed[search] = answer{403, `{"error":{"code":403,"message":"Cloud Asset API has not been used in project 4821 before or it is disabled.","status":"PERMISSION_DENIED","details":[{"reason":"SERVICE_DISABLED"}]}}`}
	_, err = engine.Atlas("resources")
	refusal(t, err, "can't search yet", "Copy the setup script again", cloudShell)
}

func TestWhatARoleMay(t *testing.T) {
	for permission, want := range map[string][3]bool{ // at Viewer, at Operator, at Administer
		"compute.instances.get":                 {true, true, true},
		"storage.buckets.setIamPolicy":          {false, false, true},
		"container.clusters.getCredentials":     {false, false, true},
		"iam.serviceAccounts.actAs":             {},
		"iam.serviceAccountKeys.create":         {},
		"resourcemanager.projects.setIamPolicy": {},
		"secretmanager.versions.access":         {},
		"container.pods.exec":                   {},
		"container.deployments.update":          {},
		"billing.accounts.get":                  {},
		"container.deployments.updateScale":     {true, true, true},
	} {
		for i, l := range levels {
			if got := len(barred(l.value, []string{permission})) == 0; got != want[i] {
				t.Errorf("%s at %s: %v, want %v", permission, l.label, got, want[i])
			}
		}
	}
	for _, p := range operatorMay {
		if len(barred(operator, []string{p})) > 0 {
			t.Errorf("Crewlet's own role allows %s, which Operator may not", p)
		}
	}
	for _, l := range levels {
		if len(l.on(shop)) > 10 {
			t.Errorf("%s has %d roles, and a condition of Google's lists ten", l.label, len(l.on(shop)))
		}
	}
}
