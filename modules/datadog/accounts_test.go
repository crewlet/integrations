package main

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// TestAWrongKeyIsNamed: Datadog says the same of either, and the person has to know which
// one to replace.
func TestAWrongKeyIsNamed(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*datadog)
		said   string
		at     string
	}{
		"the API key":         {func(d *datadog) { d.apiKey = "another" }, "Datadog refused the API key: Forbidden.", "/api-keys"},
		"the application key": {func(d *datadog) { d.appKey = "another" }, "The API key is good, but Datadog refused the application key: Forbidden.", "/application-keys"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDatadog(t)
			c.change(d)
			_, err := connected(t, d).Company(false)
			if no := refusal(t, err); no.Said != c.said || no.URL != "https://app.datadoghq.eu/organization-settings"+c.at {
				t.Errorf("is told %+v", no)
			}
		})
	}
}

// TestATestSaysWhatTheKeysMayNotDo, and writes nothing. What the agents and the webhook
// need refuses it, and what only the atlas needs is said beside a test that passed.
func TestATestSaysWhatTheKeysMayNotDo(t *testing.T) {
	d := newDatadog(t)
	for _, l := range []string{"/api/v1/monitor", "/api/v2/services/definitions", "/api/v1/hosts", "/api/v1/synthetics/tests"} {
		d.lists[l] = nil
	}
	good, err := connected(t, d).Company(true)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "good keys", good, `{"facts":[{"label":"Organization","value":"Acme"},{"label":"Region","value":"datadoghq.eu"}]}`)

	d.deny["GET /api/v1/hosts"] = http.StatusForbidden
	less, err := connected(t, d).Company(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(less.Found) != 1 || less.Found[0].Kind != module.CoveragePartial || !strings.HasSuffix(less.Found[0].Remedy, "the permission hosts_read") {
		t.Errorf("without hosts_read it finds %+v", less.Found)
	}

	for path, needs := range map[string]string{
		"GET /api/v2/users": "User Access Manage", "GET /api/v2/roles": "User Access Manage", "GET /api/v1/integration": "manage integrations",
	} {
		d := newDatadog(t)
		d.deny[path] = http.StatusForbidden
		_, err := connected(t, d).Company(true)
		if no := refusal(t, err); !strings.HasPrefix(no.Said, "Both keys are good, but they may not read ") || !strings.Contains(no.Remedy, needs) {
			t.Errorf("%s denied is told as %+v", path, no)
		}
		if _, err := connected(t, d).Company(false); err != nil {
			t.Errorf("%s denied: a sync that needs it says so itself, and the company's look says %v", path, err)
		}
		if len(d.wrote) > 0 {
			t.Errorf("a look wrote %q", d.wrote)
		}
	}
}

// changed is a change that has to succeed.
func changed(t *testing.T, e *moduletest.Engine, change string) []module.ChangeAnswer {
	t.Helper()
	did, err := e.Change("ada", change)
	if err != nil {
		t.Fatalf("%s: %v", change, err)
	}
	return did
}

// seen is what ada has at Datadog.
func seen(t *testing.T, e *moduletest.Engine) module.Account {
	t.Helper()
	all, err := e.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	return all["ada"]
}

// TestAnAgentsAccountFromItsStartToItsEnd: each change does at Datadog what the person
// was told, and what is read afterwards is what the company wants.
func TestAnAgentsAccountFromItsStartToItsEnd(t *testing.T) {
	d := newDatadog(t)
	e := connected(t, d)
	ada := e.Agents["ada"]
	if a := seen(t, e); a.There {
		t.Fatalf("before anything there is %+v", a)
	}

	changed(t, e, "create")
	same(t, "a create asks for", d.wrote, `["POST /api/v2/service_accounts","POST /api/v2/service_accounts/user-1/application_keys"]`)
	same(t, "the account", d.users[0], `{"ID":"user-1","Email":"crewlet-ada@agents.crewlet.invalid","Name":"Ada (Crewlet)","Disabled":false,"Service":true,"Roles":["role-read"],"Keys":[{"ID":"key-2","Name":"crewlet"}]}`)
	if ada.Given["app_key"] != "value-of-key-2" || ada.Credential.ID != "key-2" {
		t.Errorf("ada works with %v, recorded as %+v", ada.Given["app_key"], ada.Credential)
	}
	same(t, "it reads", seen(t, e), `{"there":true,"on":true,"id":"user-1","name":"crewlet-ada@agents.crewlet.invalid","level":"role-read","credential":"good"}`)

	// ANOTHER ROLE: added before the old one goes, which the stand-in holds.
	ada.Level = standard
	changed(t, e, "level")
	same(t, "the roles after a move", d.users[0].Roles, `["role-standard"]`)

	// A NEW KEY: the old one goes, and one that a person made on the account stays.
	d.users[0].Keys = append(d.users[0].Keys, keyThere{"key-person", "ana's"})
	changed(t, e, "rotate")
	same(t, "the keys after a rotation", d.users[0].Keys, `[{"ID":"key-person","Name":"ana's"},{"ID":"key-3","Name":"crewlet"}]`)
	if ada.Given["app_key"] != "value-of-key-3" {
		t.Errorf("ada works with %v", ada.Given["app_key"])
	}

	// OFF: disabled first, and then no key is left that would work again.
	ada.Off, d.wrote = true, nil
	same(t, "a disable answers", changed(t, e, "disable"), `[{"off":true}]`)
	same(t, "a revoke answers", changed(t, e, "revoke"), `[{"dead":["app_key"]}]`)
	same(t, "turning off asks for", d.wrote, `["DELETE /api/v2/users/user-1","DELETE /api/v2/service_accounts/user-1/application_keys/key-person","DELETE /api/v2/service_accounts/user-1/application_keys/key-3"]`)
	if a := seen(t, e); a.On || !a.There || a.Credential != module.Gone || ada.Given["app_key"] != nil {
		t.Errorf("turned off it is %+v, and ada has %v", a, ada.Given["app_key"])
	}

	// ON AGAIN, with another role by now, and with nobody's help.
	ada.Off, ada.Level = false, reader
	changed(t, e, "enable")
	if u := d.users[0]; u.Disabled || told(t, u.Roles) != `["role-read"]` || len(u.Keys) != 1 || len(d.users) != 1 {
		t.Errorf("turned on again there is %+v of %d", u, len(d.users))
	}
	if a := seen(t, e); !a.On || a.Credential != module.Good || a.Level != reader {
		t.Errorf("turned on again it is %+v", a)
	}

	same(t, "a removal answers", changed(t, e, "remove"), `[{"off":true,"dead":["app_key"]}]`)
	if u := d.users[0]; !u.Disabled || len(u.Keys) > 0 {
		t.Errorf("removed, Datadog keeps %+v", u)
	}
}

// TestWhatSomebodyChangesAtDatadogIsRead, so that the engine can put it right or say so.
func TestWhatSomebodyChangesAtDatadogIsRead(t *testing.T) {
	for name, c := range map[string]struct {
		change func(d *datadog, ada *accountThere)
		want   string
	}{
		"another role": {func(_ *datadog, ada *accountThere) { ada.Roles = []string{admin} },
			`{"there":true,"on":true,"id":"user-1","name":"crewlet-ada@agents.crewlet.invalid","level":"role-admin","credential":"good"}`},
		"a second role": {func(_ *datadog, ada *accountThere) { ada.Roles = append(ada.Roles, admin) },
			`{"there":true,"on":true,"id":"user-1","name":"crewlet-ada@agents.crewlet.invalid","level":"role-admin and 1 more","credential":"good"}`},
		"off": {func(_ *datadog, ada *accountThere) { ada.Disabled = true },
			`{"there":true,"id":"user-1","name":"crewlet-ada@agents.crewlet.invalid","level":"role-read","credential":"good"}`},
		"its key deleted": {func(_ *datadog, ada *accountThere) { ada.Keys = []keyThere{{"key-9", "crewlet"}} },
			`{"there":true,"on":true,"id":"user-1","name":"crewlet-ada@agents.crewlet.invalid","level":"role-read","credential":"gone"}`},
		"gone": {func(d *datadog, _ *accountThere) { d.users = nil }, `{"there":false}`},
		// The company chose another domain since: the recorded id finds it.
		"another address": {func(_ *datadog, ada *accountThere) { ada.Email = "crewlet-ada@old.example.com" },
			`{"there":true,"on":true,"id":"user-1","name":"crewlet-ada@old.example.com","level":"role-read","credential":"good"}`},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDatadog(t)
			e := connected(t, d)
			changed(t, e, "create")
			c.change(d, d.users[0])
			same(t, "it reads", seen(t, e), c.want)
		})
	}
}

// TestAnAccountIsNoAgentsByItsAddressAlone: anybody can give a user that address. Only
// where a create went out and nobody knows its end is it looked for there, and never
// among people.
func TestAnAccountIsNoAgentsByItsAddressAlone(t *testing.T) {
	d := newDatadog(t)
	d.users = []*accountThere{{ID: "user-7", Email: "crewlet-ada@agents.crewlet.invalid", Service: true, Roles: []string{reader}}}
	e := connected(t, d)
	if a := seen(t, e); a.There {
		t.Errorf("nobody asked for an account, and it reads %+v", a)
	}
	e.Agents["ada"].Tried = time.Now()
	if a := seen(t, e); a.ID != "user-7" {
		t.Errorf("after a create that nobody knows the end of it reads %+v", a)
	}
	d.users[0].Service = false
	same(t, "a person at that address", seen(t, e), `{"there":false}`)
}

// TestAnAddressThatIsTaken: an account of ours from before is taken over with its older
// keys deleted. One that is off, and a person, are left for somebody to look at.
func TestAnAddressThatIsTaken(t *testing.T) {
	before := func(d *datadog) *accountThere {
		u := &accountThere{ID: "user-7", Email: "crewlet-ada@agents.crewlet.invalid", Service: true, Roles: []string{admin}, Keys: []keyThere{{"key-old", "crewlet"}, {"key-ana", "ana's"}}}
		d.users = []*accountThere{u}
		return u
	}
	t.Run("by our own from before", func(t *testing.T) {
		d := newDatadog(t)
		u := before(d)
		d.users = []*accountThere{{ID: "user-6", Email: u.Email + ".example.com", Service: true, Roles: []string{reader}}, u}
		did := changed(t, connected(t, d), "create")
		if did[0].ID != "user-7" || did[0].Did == "" {
			t.Errorf("answers %+v", did[0])
		}
		same(t, "the account", u, `{"ID":"user-7","Email":"crewlet-ada@agents.crewlet.invalid","Name":"","Disabled":false,"Service":true,"Roles":["role-read"],"Keys":[{"ID":"key-1","Name":"crewlet"}]}`)
	})
	for name, c := range map[string]struct {
		change func(*accountThere)
		said   string
	}{
		"by one that is off": {func(u *accountThere) { u.Disabled = true }, "This agent's service account, crewlet-ada@agents.crewlet.invalid, is at Datadog already and turned off."},
		"by a person":        {func(u *accountThere) { u.Service = false }, "Another user at Datadog has this agent's address, crewlet-ada@agents.crewlet.invalid: User with that email already exists."},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDatadog(t)
			u := before(d)
			c.change(u)
			was := told(t, u)
			_, err := connected(t, d).Change("ada", "create")
			if no := refusal(t, err); no.Said != c.said || no.URL != "https://app.datadoghq.eu/organization-settings/users" || no.Remedy == "" {
				t.Errorf("is told %+v", no)
			}
			same(t, "the account is left", u, was)
		})
	}
}

// TestARoleThatIsGoneIsNeverReplaced: nothing is made, and an agent that has an account
// keeps the role it has.
func TestARoleThatIsGoneIsNeverReplaced(t *testing.T) {
	d := newDatadog(t)
	e := connected(t, d)
	e.Agents["ada"].Level = "role-old"
	_, err := e.Change("ada", "create")
	if no := refusal(t, err); !strings.Contains(no.Said, "role-old") || len(d.wrote) > 0 {
		t.Errorf("is told %+v, and wrote %q", no, d.wrote)
	}
	e.Agents["ada"].Level = reader
	changed(t, e, "create")
	e.Agents["ada"].Level, d.wrote = "role-old", nil
	if _, err := e.Change("ada", "level"); refusal(t, err) == nil || len(d.wrote) > 0 || !slices.Equal(d.users[0].Roles, []string{reader}) {
		t.Errorf("a move wrote %q, and leaves %q", d.wrote, d.users[0].Roles)
	}
}

// TestAKeyThatNobodyKeptIsDeleted: Datadog shows a key once, so it would work for ever and
// be known to nobody. The one in use is untouched.
func TestAKeyThatNobodyKeptIsDeleted(t *testing.T) {
	d := newDatadog(t)
	e := connected(t, d)
	changed(t, e, "create")
	d.noValue = true
	if _, err := e.Change("ada", "rotate"); err == nil {
		t.Error("a rotation that brought no key says it is done")
	}
	same(t, "the keys", d.users[0].Keys, `[{"ID":"key-2","Name":"crewlet"}]`)
	if a := seen(t, e); a.Credential != module.Good {
		t.Errorf("the key in use reads %+v", a)
	}
}

// TestAMissingPermissionIsNamed: which one it is, and nothing is said of an account that
// could not be read.
func TestAMissingPermissionIsNamed(t *testing.T) {
	d := newDatadog(t)
	e := connected(t, d)
	d.deny["POST /api/v2/service_accounts"] = http.StatusForbidden
	_, err := e.Change("ada", "create")
	if no := refusal(t, err); !strings.Contains(no.Remedy, "User Access Manage") {
		t.Errorf("a create is told %+v", no)
	}
	delete(d.deny, "POST /api/v2/service_accounts")
	changed(t, e, "create")
	d.deny["GET /api/v2/service_accounts"] = http.StatusForbidden
	if a := seen(t, e); a.Refused == nil || !strings.Contains(a.Refused.Remedy, "Service Account Write") {
		t.Errorf("without a look at the keys it reads %+v", a)
	}
	d.deny["GET /api/v2/users"] = http.StatusForbidden
	_, err = e.Accounts()
	if no := refusal(t, err); !strings.Contains(no.Remedy, "User Access Manage") {
		t.Errorf("without a look at the users it is told %+v", no)
	}
}

// TestALongListIsReadToItsEnd: an account on a later page is as much there as the first.
func TestALongListIsReadToItsEnd(t *testing.T) {
	d := newDatadog(t)
	for range 205 {
		d.users = append(d.users, &accountThere{ID: "person", Email: "crewlet-ada@agents.crewlet.invalid.example.com", Service: true, Roles: []string{reader}})
	}
	d.users = append(d.users, &accountThere{ID: "user-7", Email: "Crewlet-Ada@agents.crewlet.invalid", Service: true, Roles: []string{reader}})
	e := connected(t, d)
	e.Agents["ada"].Tried = time.Now()
	if a := seen(t, e); a.ID != "user-7" {
		t.Errorf("reads %+v", a)
	}
}

// TestTheRolesToChooseFrom: Datadog's own come first with the least of them on top, the
// others by name, and the one that administers is marked.
func TestTheRolesToChooseFrom(t *testing.T) {
	d := newDatadog(t)
	offered, err := connected(t, d).Options()
	if err != nil {
		t.Fatal(err)
	}
	same(t, "the roles", offered.Levels, `[{"value":"role-read","label":"Datadog Read Only Role"},{"value":"role-standard","label":"Datadog Standard Role"},`+
		`{"value":"role-admin","label":"Datadog Admin Role","administers":true},{"value":"role-audit","label":"Audit"},{"value":"role-ops","label":"Ops"}]`)
}
