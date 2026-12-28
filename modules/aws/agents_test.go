package main

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	sqs     = "arn:aws:iam::aws:policy/AmazonSQSFullAccess"
	denyAll = "arn:aws:iam::aws:policy/AWSDenyAll"
)

// levels are the policies of the stack by the ends of their names.
func levels(names ...string) []string {
	var all []string
	for _, name := range names {
		all = append(all, "arn:aws:iam::"+accountID+":policy/crewlet/acme/crewlet-acme-level-"+name)
	}
	return all
}

// of is the role of an agent, whichever short name it has.
func (a *amazon) of(t *testing.T, handle string) (string, *theirRole) {
	t.Helper()
	for name, r := range a.roles {
		if strings.HasPrefix(name, "crewlet-acme-"+handle+"-") {
			return name, r
		}
	}
	return "", nil
}

func (a *amazon) has(t *testing.T, handle string, want ...string) {
	t.Helper()
	_, r := a.of(t, handle)
	if r == nil {
		t.Errorf("%s has no role", handle)
		return
	}
	if got := tidy(r.attached); !slices.Equal(got, tidy(want)) {
		t.Errorf("%s has %q, want %q", handle, got, tidy(want))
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

// AN AGENT'S WHOLE LIFE, each change read back as the engine reads it.
func TestAnAgentsRoleFromItsCreateToItsRemoval(t *testing.T) {
	a := newAmazon(t)
	engine := connected(t, a, module.Values{"iam_read": true})
	read := func() module.Account {
		t.Helper()
		seen, err := engine.Accounts()
		if err != nil {
			t.Fatal(err)
		}
		return seen["ada"]
	}
	if got := read(); got.There {
		t.Fatalf("before it was made: %+v", got)
	}

	made := changed(t, engine, "ada", "create")
	name, role := a.of(t, "ada")
	if len(made) != 2 || made[0].ID != role.id || made[0].Name != name || made[1].Settles != 2*time.Minute {
		t.Errorf("the create says %+v", made)
	}
	if role.path != "/crewlet/acme/seat/" || role.boundary != "arn:aws:iam::"+accountID+":policy/crewlet/acme/crewlet-acme-seat-boundary" ||
		role.tags["crewlet:company"] != "acme" || role.tags["crewlet:managed-by"] != "crewlet" || "crewlet-acme-"+role.tags["crewlet:seat"] != name {
		t.Errorf("the role is %+v", role)
	}
	// Only the broker, and in a session that says it is this agent's.
	arn := "arn:aws:iam::" + accountID + ":role/crewlet/acme/crewlet-acme-broker"
	if s := statements(role.trust); len(s) != 1 || !slices.Equal(texts(s[0]["Principal"].(map[string]any)["AWS"]), []string{arn}) ||
		!says(role.trust, "Allow", "sts:AssumeRole", "", map[string]string{"aws:SourceIdentity": "CN=crewlet-acme-seat-" + role.tags["crewlet:seat"]}) ||
		says(role.trust, "Allow", "sts:AssumeRole", "", map[string]string{"aws:SourceIdentity": "CN=crewlet-acme-seat-bob"}) {
		t.Errorf("the role lets in %s", role.trust)
	}
	a.has(t, "ada", levels("read", "iam-read")...)
	if got := read(); !got.On || got.ID != role.id || got.Name != name || got.Level != "read" || len(got.Grants) > 0 {
		t.Errorf("once it is made: %+v", got)
	}

	before := len(a.asked)
	engine.Agents["ada"].Access = module.Access{Level: "administer", Grants: []module.Grant{{Permission: sqs}}}
	changed(t, engine, "ada", "level")
	a.has(t, "ada", append(levels("read", "operate", "administer", "iam-read"), sqs)...)
	if got := read(); got.Level != "administer" || len(got.Grants) != 1 || got.Grants[0].Permission != sqs {
		t.Errorf("at another level: %+v", got)
	}
	if did := a.did(before); slices.Contains(did, "provisioner DetachRolePolicy") {
		t.Errorf("a raise took something away on the way: %q", did)
	}

	engine.Agents["ada"].Access = module.Access{Level: "operate"}
	changed(t, engine, "ada", "grants")
	a.has(t, "ada", levels("read", "operate", "iam-read")...)

	// A choice of the company that its role doesn't follow yet is a level that is not applied.
	engine.Given["iam_read"] = false
	if got := read(); !got.On || got.Level != "" {
		t.Errorf("once nobody is to read IAM: %+v", got)
	}
	changed(t, engine, "ada", "level")
	a.has(t, "ada", levels("read", "operate")...)
	if got := read(); got.Level != "operate" {
		t.Errorf("once it follows: %+v", got)
	}
	engine.Given["iam_read"] = true
	changed(t, engine, "ada", "level")

	// THE REFUSAL OF EVERYTHING FIRST, and the rest is taken from a role that is off.
	off := changed(t, engine, "ada", "disable")
	if len(off) != 2 || !off[0].Off || off[0].Settles != 2*time.Minute {
		t.Errorf("turned off: %+v", off)
	}
	a.has(t, "ada", denyAll)
	if got := read(); !got.There || got.On || got.ID != role.id {
		t.Errorf("once it is off: %+v", got)
	}

	changed(t, engine, "ada", "enable")
	a.has(t, "ada", levels("read", "operate", "iam-read")...)
	if did := a.did(0); did[len(did)-1] != "provisioner DetachRolePolicy" {
		t.Errorf("the refusal is not what goes last: %q", did)
	}

	// Turned off halfway, with a policy that it may no longer have: that goes, and the refusal after it.
	role.attached = append([]string{denyAll, sqs}, levels("read", "operate", "iam-read")...)
	a.taken = nil
	changed(t, engine, "ada", "enable")
	a.has(t, "ada", levels("read", "operate", "iam-read")...)
	if !slices.Equal(a.taken, []string{sqs, denyAll}) {
		t.Errorf("turned on, it lost %q in that order", a.taken)
	}

	gone := changed(t, engine, "ada", "remove")
	if _, r := a.of(t, "ada"); r != nil || !gone[len(gone)-1].Gone {
		t.Errorf("removed: %+v, %+v", gone, r)
	}
	if got := read(); got.There {
		t.Errorf("once it is removed: %+v", got)
	}
}

// A CHANGE THAT ENDS HALFWAY LEAVES AN AGENT WITH WHAT IT HAD, or off.
func TestAChangeThatFailsTakesNothingAway(t *testing.T) {
	a := newAmazon(t)
	engine := connected(t, a, nil)
	changed(t, engine, "ada", "create")
	engine.Agents["ada"].Access = module.Access{Level: "read", Grants: []module.Grant{{Permission: "arn:aws:iam::aws:policy/AdministratorAccess"}}}
	if _, err := engine.Change("ada", "grants"); refusal(err) == nil || !strings.Contains(refusal(err).Said, "No agent is given AdministratorAccess: it gives every service at once.") {
		t.Errorf("a policy that no agent is given: %v", err)
	}
	a.has(t, "ada", levels("read")...)

	_, role := a.of(t, "ada")
	for i := range 8 {
		role.attached = append(role.attached, "arn:aws:iam::aws:policy/Amazon"+strings.Repeat("x", i+1))
	}
	had := slices.Clone(role.attached)
	engine.Agents["ada"].Access = module.Access{Level: "administer"}
	if _, err := engine.Change("ada", "level"); refusal(err) == nil || !strings.Contains(refusal(err).Said, "PoliciesPerRole") || !strings.Contains(refusal(err).URL, "servicequotas") {
		t.Errorf("past the quota: %v", err)
	}
	for _, arn := range had {
		if !slices.Contains(role.attached, arn) {
			t.Errorf("%s was taken away", arn)
		}
	}
}

// WHAT CREWLET DID NOT MAKE IS NEVER TAKEN FOR AN AGENT'S.
func TestARoleOfSomebodyElses(t *testing.T) {
	a := newAmazon(t)
	engine := connected(t, a, nil)
	changed(t, engine, "ada", "create")
	name, role := a.of(t, "ada")

	// Deleted and made again by hand, with the same name.
	role.id = "AROASOMEBODY"
	seen, err := engine.Accounts()
	if err != nil || seen["ada"].There {
		t.Errorf("another role of its name is taken for its own: %+v, %v", seen["ada"], err)
	}
	engine.Agents["ada"].Account = nil
	if _, err := engine.Change("ada", "create"); refusal(err) == nil || !strings.Contains(refusal(err).Said, "There is a role "+name+" already") {
		t.Errorf("a create beside it: %v", err)
	}

	// Made again after the read, just before a change to it.
	a = newAmazon(t)
	engine = connected(t, a, nil)
	changed(t, engine, "ada", "create")
	_, role = a.of(t, "ada")
	lists := 0
	a.before = func(action string) {
		if action != "ListRoles" {
			return
		}
		if lists++; lists == 2 {
			role.id = "AROASOMEBODY"
		}
	}
	engine.Agents["ada"].Access = module.Access{Level: "administer"}
	before := len(a.asked)
	if did := changed(t, engine, "ada", "level"); lists != 2 || !did[0].Gone || len(a.did(before)) > 0 {
		t.Errorf("a role that is not its own is changed: %+v after %q", did, a.did(before))
	}

	// What somebody gave or opened there is said, and never taken away.
	for want, by := range map[string]func(*theirRole){
		"the policy theirs": func(r *theirRole) { r.attached = append(r.attached, "arn:aws:iam::"+accountID+":policy/theirs") },
		"the policy beside": func(r *theirRole) {
			r.attached = append(r.attached, "arn:aws:iam::"+accountID+":policy/crewlet/acme/beside")
		},
		"the inline policy more":               func(r *theirRole) { r.inline["more"] = "{}" },
		"Somebody changed who may use " + name: func(r *theirRole) { r.trust = strings.Replace(r.trust, "broker", "other", 1) },
	} {
		a := newAmazon(t)
		engine := connected(t, a, nil)
		changed(t, engine, "ada", "create")
		_, role := a.of(t, "ada")
		by(role)
		seen, err := engine.Accounts()
		if err != nil || !seen["ada"].On || seen["ada"].Level != "" {
			t.Errorf("%s: read as %+v, %v", want, seen["ada"], err)
		}
		before := len(a.asked)
		if _, err := engine.Change("ada", "level"); refusal(err) == nil || !strings.Contains(refusal(err).Said, want) || len(a.did(before)) > 0 {
			t.Errorf("%v after %q, want %q", err, a.did(before), want)
		}
		// Nor is it removed with a policy that Crewlet may not take away, and nothing is taken on the way.
		if strings.HasPrefix(want, "the ") {
			had := len(role.attached)
			if _, err := engine.Change("ada", "remove"); refusal(err) == nil || !strings.Contains(refusal(err).Said, want+", which Crewlet may not take away") || len(role.attached) != had {
				t.Errorf("removed with %s: %v, %q", want, err, role.attached)
			}
		}
		// It can be turned off whatever it has.
		if _, err := engine.Change("ada", "disable"); err != nil || !slices.Contains(role.attached, denyAll) {
			t.Errorf("%s: it can't be turned off: %v", want, err)
		}
	}
}

// NOTHING HOLDS A ROLE OUTSIDE THE BOUNDARY, and Crewlet's own role may not touch its policies:
// it has no level, and every change says what a person has to do.
func TestARoleOutsideTheBoundary(t *testing.T) {
	for _, instead := range []string{"", "arn:aws:iam::" + accountID + ":policy/theirs"} {
		a := newAmazon(t)
		engine := connected(t, a, nil)
		changed(t, engine, "ada", "create")
		name, role := a.of(t, "ada")
		held := role.boundary
		role.boundary = instead
		seen, err := engine.Accounts()
		if err != nil || !seen["ada"].On || seen["ada"].Level != "" {
			t.Errorf("read as %+v, %v", seen["ada"], err)
		}
		before := len(a.asked)
		for _, change := range []string{"level", "grants", "enable", "disable", "remove"} {
			no := refusal(func() error { _, err := engine.Change("ada", change); return err }())
			if no == nil || !strings.Contains(no.Said, "the permissions boundary of "+name) || !strings.Contains(no.Remedy, "crewlet-acme-seat-boundary again in IAM, or delete the role there") {
				t.Errorf("%s: %+v", change, no)
			}
		}
		if did := a.did(before); len(did) > 0 {
			t.Errorf("tried all the same: %q", did)
		}

		// Set again, it is as it was. With no policy left on it, it can be deleted without one.
		role.boundary = held
		if seen, err := engine.Accounts(); err != nil || seen["ada"].Level == "" {
			t.Errorf("inside again: %+v, %v", seen["ada"], err)
		}
		role.boundary, role.attached = instead, nil
		if _, err := engine.Change("ada", "remove"); err != nil || a.roles[name] != nil {
			t.Errorf("empty, and not removed: %v", err)
		}
	}
}

// A CREATE THAT WAS NEVER ANSWERED IS FOUND AGAIN by what the role says of itself, and nothing
// less.
func TestALostCreateIsFound(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*theirRole)
		found  bool
	}{
		"as it was made":     {func(*theirRole) {}, true},
		"of another agent":   {func(r *theirRole) { r.about = strings.Replace(r.about, "ada", "eve", 1) }, false},
		"open to another":    {func(r *theirRole) { r.trust = strings.Replace(r.trust, "ada", "eve", 1) }, false},
		"made an hour later": {func(r *theirRole) { r.made = r.made.Add(time.Hour) }, false},
		"made before":        {func(r *theirRole) { r.made = r.made.Add(-time.Minute) }, false},
	} {
		a := newAmazon(t)
		engine := connected(t, a, nil)
		tried := time.Now()
		a.answers["CreateRole"] = answer{status: http.StatusBadGateway, code: "Bad", said: "Gone.", after: true}
		if _, err := engine.Change("ada", "create"); err == nil || refusal(err) != nil {
			t.Fatalf("a create without an answer: %v", err)
		}
		_, role := a.of(t, "ada")
		c.change(role)
		engine.Agents["ada"].Tried = tried
		seen, err := engine.Accounts()
		if err != nil || seen["ada"].There != c.found {
			t.Errorf("one %s: %+v, %v", name, seen["ada"], err)
		}
		engine.Agents["ada"].Tried = time.Time{}
		if seen, _ := engine.Accounts(); seen["ada"].There && !c.found {
			t.Errorf("one %s, and nobody asked for it: %+v", name, seen["ada"])
		}
	}
}

// IAM ANSWERS FROM PLACES THAT DON'T KNOW A NEW ROLE YET, for some seconds.
func TestANewRoleTakesItsPoliciesOnceItIsKnown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAmazon(t)
		engine := connected(t, a, nil)
		a.young = 3
		changed(t, engine, "ada", "create")
		a.has(t, "ada", levels("read")...)

		a.young = 1 << 20
		if _, err := engine.Change("bob", "create"); err == nil {
			t.Error("one that never comes up is no error")
		}
	})
}

// WHAT CAN BE GIVEN IS AWS'S OWN LIST, less what no agent is given.
func TestWhatCanStandBesideALevel(t *testing.T) {
	a := newAmazon(t)
	engine := connected(t, a, nil)
	got, err := engine.Options()
	if err != nil {
		t.Fatal(err)
	}
	want := []module.GrantOffer{
		{Value: "arn:aws:iam::aws:policy/job-function/ViewOnlyAccess", Label: "ViewOnlyAccess", Group: "Job functions", Reads: true, Account: true},
		{Value: sqs, Label: "AmazonSQSFullAccess", Account: true},
		{Value: "arn:aws:iam::aws:policy/CloudWatchReadOnlyAccess", Label: "CloudWatchReadOnlyAccess", Reads: true, Account: true},
	}
	if !slices.Equal(got.Grants, want) || got.VendorAccount != accountID {
		t.Errorf("it offers %+v in %s, want %+v", got.Grants, got.VendorAccount, want)
	}
	a.answers["ListPolicies"] = answer{status: http.StatusForbidden, code: "AccessDenied", said: "No."}
	if _, err := engine.Options(); refusal(err) == nil || !strings.Contains(refusal(err).Remedy, "script again") {
		t.Errorf("where AWS refuses the list: %v", err)
	}
	for arn, why := range map[string]string{
		"arn:aws:iam::" + accountID + ":policy/theirs":             "is none of the policies that AWS writes",
		"arn:aws:iam::aws:policy/service-role/AWSBatchServiceRole": "is for a service of AWS's to act as itself",
		denyAll: "is what turns an agent off", sqs: "",
	} {
		if got := (account{partition: "aws"}).never(arn); got != why {
			t.Errorf("%s: %q, want %q", arn, got, why)
		}
	}
}
