package main

import (
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// desk is a company with a connection to c and two agents.
type desk struct {
	*moduletest.Engine
	t *testing.T
	c *cloudflare
}

var read = module.Access{Level: "read"}

func newDesk(t *testing.T) *desk {
	t.Helper()
	c := newCloudflare(t, time.Now)
	d := &desk{Engine: connected(t, c), t: t, c: c}
	d.Agents["ada"], d.Agents["bob"] = &moduletest.Agent{Given: module.Values{}}, &moduletest.Agent{Given: module.Values{}}
	return d
}

const day = 24 * time.Hour

func (d *desk) wants(agent string, on bool, access module.Access) {
	d.Agents[agent].Off, d.Agents[agent].Access = !on, access
}

func (d *desk) has(agent string) module.Account {
	d.t.Helper()
	all, err := d.Accounts()
	if err != nil {
		d.t.Fatal(err)
	}
	return all[agent]
}

func (d *desk) made(agent string, access module.Access) *token {
	d.t.Helper()
	d.wants(agent, true, access)
	if _, err := d.Change(agent, "create"); err != nil {
		d.t.Fatal(err)
	}
	return d.c.tokens[d.has(agent).ID]
}

// signs is the token that an agent's kept value signs in as.
func (d *desk) signs(agent string) *token {
	return d.c.tokens[d.c.values[d.Agents[agent].Given.Text("token")]]
}

func refusedWith(t *testing.T, err error, want string) {
	t.Helper()
	var r *module.Refused
	if !errors.As(err, &r) || !strings.Contains(r.Said+" "+r.Remedy, want) {
		t.Errorf("it comes to %v, want a refusal with %q", err, want)
	}
}

// TestAnAgentsTokenFromItsFirstDayToItsLast: made at its level under its own name and
// with an end, moved in place, disabled, deleted, and made anew.
func TestAnAgentsTokenFromItsFirstDayToItsLast(t *testing.T) { synctest.Test(t, firstDayToLast) }

func firstDayToLast(t *testing.T) {
	d := newDesk(t)
	made := d.made("ada", read)
	if made.Name != "crewlet-ada" || made.Status != active || !made.Ends.Equal(time.Now().Add(90*day)) || d.signs("ada") != made {
		t.Fatalf("it made %+v, and ada signs in as %+v", made, d.signs("ada"))
	}
	if a := d.has("ada"); !a.There || !a.On || a.Name != "crewlet-ada" || a.Level != "read" || a.Credential != module.Good || !a.Ends.Equal(made.Ends) {
		t.Errorf("it is read back as %+v", a)
	}
	if b := d.has("bob"); b.There || b.Failed != "" || b.Refused != nil {
		t.Errorf("an agent without one has %+v", b)
	}

	d.wants("ada", true, module.Access{Level: "configure"})
	if _, err := d.Change("ada", "level"); err != nil {
		t.Fatal(err)
	}
	if a := d.has("ada"); a.ID != made.ID || a.Level != "configure" || !a.Ends.Equal(made.Ends) || d.signs("ada") == nil {
		t.Errorf("moved to another level it is %+v", a)
	}

	d.wants("ada", false, module.Access{Level: "configure"})
	if _, err := d.Change("ada", "disable"); err != nil {
		t.Fatal(err)
	}
	if len(d.c.tokens) != 1 || d.Agents["ada"].Given.Has("token") || d.has("ada").There {
		t.Errorf("turned off it leaves %d tokens and keeps a value: %t", len(d.c.tokens)-1, d.Agents["ada"].Given.Has("token"))
	}
	if again := d.made("ada", read); again.ID == made.ID || d.signs("ada") != again {
		t.Errorf("turned on again it has %+v", again)
	}
	want := []string{"POST /tokens", "PUT /tokens/" + made.ID, "PUT /tokens/" + made.ID, "DELETE /tokens/" + made.ID, "POST /tokens"}
	if did := d.c.did(); !slices.Equal(did, want) {
		t.Errorf("it did %q, want %q", did, want)
	}
}

// TestATokenIsRenewedInPlace: the value first and then the end, and the old value works
// no longer. One without an end gets one.
func TestATokenIsRenewedInPlace(t *testing.T) { synctest.Test(t, renewedInPlace) }

func renewedInPlace(t *testing.T) {
	d := newDesk(t)
	made := d.made("ada", read)
	old := d.Agents["ada"].Given.Text("token")
	time.Sleep(80 * day)
	if a := d.has("ada"); a.Credential != module.Good || !a.Ends.Equal(made.Ends) {
		t.Errorf("before it, it is %+v", a)
	}
	made.Ends = time.Time{}
	if a := d.has("ada"); !a.There || !a.On || a.Credential != module.Gone {
		t.Errorf("without an end it is %+v", a)
	}
	if _, err := d.Change("ada", "mint"); err != nil {
		t.Fatal(err)
	}
	a := d.has("ada")
	if a.ID != made.ID || a.Credential != module.Good || !a.Ends.Equal(time.Now().Add(lifetime)) || d.signs("ada") != made || d.c.values[old] != "" || made.Status != active || a.Level != "read" {
		t.Errorf("renewed it is %+v", a)
	}
}

// TestATokenThatEndedIsMadeAnew: it comes back from nothing.
func TestATokenThatEndedIsMadeAnew(t *testing.T) { synctest.Test(t, endedIsMadeAnew) }

func endedIsMadeAnew(t *testing.T) {
	d := newDesk(t)
	old := d.made("ada", read).ID
	time.Sleep(lifetime)
	if a := d.has("ada"); a.There {
		t.Fatalf("one that has ended is %+v", a)
	}
	now := d.made("ada", read)
	if now.ID == old || d.signs("ada") != now || d.has("ada").Credential != module.Good {
		t.Errorf("after it there is %+v", now)
	}
}

// TestATokenWhoseMakingWasNotAnswered is found by its name and its moment, gets a new
// value, and never is anybody else's.
func TestATokenWhoseMakingWasNotAnswered(t *testing.T) { synctest.Test(t, makingNotAnswered) }

func makingNotAnswered(t *testing.T) {
	d := newDesk(t)
	d.c.tokens["theirs"] = &token{ID: "theirs", Name: "crewlet-ada", Status: active, Made: time.Now().Add(-time.Hour), Policies: d.c.whole()}
	d.c.answers["POST /tokens"] = answer{cut: true, after: true}
	d.wants("ada", true, read)
	if _, err := d.Change("ada", "create"); err == nil {
		t.Fatal("a create that was not answered is done")
	}
	delete(d.c.answers, "POST /tokens")
	time.Sleep(10 * time.Minute)
	d.c.tokens["bobs"] = &token{ID: "bobs", Name: "crewlet-bob", Status: active, Made: d.c.tokens["t-1"].Made, Policies: d.c.whole()}
	if a := d.has("ada"); !a.There || a.ID != "t-1" || a.Credential != module.Gone {
		t.Fatalf("it is found as %+v", a)
	}
	d.c.tokens["other"] = &token{ID: "other", Name: "crewlet-ada", Status: active, Made: d.c.tokens["t-1"].Made, Policies: d.c.whole()}
	if a := d.has("ada"); a.There {
		t.Errorf("one of two that could be it is taken: %+v", a)
	}
}

// TestATokenNobodyGotIsDeleted: its value can't be read again.
func TestATokenNobodyGotIsDeleted(t *testing.T) {
	d := newDesk(t)
	d.c.answers["POST /tokens"] = answer{status: http.StatusOK, body: `{"success":true,"result":{"id":"t-1","name":"crewlet-ada"}}`, after: true}
	d.wants("ada", true, read)
	if _, err := d.Change("ada", "create"); err == nil || d.c.tokens["t-1"] != nil {
		t.Errorf("a token without a value comes to %v, and is there still: %t", err, d.c.tokens["t-1"] != nil)
	}
}

// TestWhatSomebodyDidAtCloudflareIsSeen, and nothing is done about it in a look.
func TestWhatSomebodyDidAtCloudflareIsSeen(t *testing.T) {
	d := newDesk(t)
	ada := d.made("ada", read)
	d.made("bob", read)
	has := newCatalogue(account, d.c.groups, d.c.zones, nil)
	ada.Policies = given(t, has, module.Access{Level: "secure"})
	if a := d.has("ada"); a.Level != "secure" {
		t.Errorf("one given more is %+v", a)
	}
	ada.Status = "expired"
	if a := d.has("ada"); a.There {
		t.Errorf("one that Cloudflare says has expired is %+v", a)
	}
	ada.Status = disabled
	if a := d.has("ada"); !a.There || a.On {
		t.Errorf("one disabled is %+v", a)
	}
	d.c.answers["GET /tokens/"+ada.ID] = answer{status: http.StatusBadGateway, body: "<html>"}
	if a, b := d.has("ada"), d.has("bob"); a.Failed == "" || a.There || b.Level != "read" {
		t.Errorf("one that can't be read is %+v, and the other %+v", a, b)
	}
	delete(d.c.answers, "GET /tokens/"+ada.ID)
	delete(d.c.tokens, ada.ID)
	if a := d.has("ada"); a.There || a.Failed != "" {
		t.Errorf("one deleted is %+v", a)
	}
	if did := d.c.did(); len(did) != 2 {
		t.Errorf("looking did %q", did[2:])
	}
}

// TestAGrantStandsBesideTheLevel, on the zones it names, and goes as it came.
func TestAGrantStandsBesideTheLevel(t *testing.T) {
	d := newDesk(t)
	made := d.made("ada", read)
	want := module.Access{Level: "read", Grants: []module.Grant{{Permission: "Origin Write", Scope: []string{"example.com"}}}}
	for _, access := range []module.Access{want, read} {
		d.wants("ada", true, access)
		if _, err := d.Change("ada", "grants"); err != nil {
			t.Fatal(err)
		}
		if a := d.has("ada"); a.ID != made.ID || !reflect.DeepEqual(a.Access, access) {
			t.Errorf("it is %+v, want %+v", a.Access, access)
		}
	}
}

// TestWhatCantBeGivenIsRefusedAndNothingIsMade, with what to do about it.
func TestWhatCantBeGivenIsRefusedAndNothingIsMade(t *testing.T) {
	grant := func(of string) module.Access {
		return module.Access{Level: "read", Grants: []module.Grant{{Permission: of}}}
	}
	for what, c := range map[string]struct {
		is     func(*cloudflare)
		access module.Access
		want   string
	}{
		"a level the company's token lacks": {func(c *cloudflare) { c.lacks("Zone WAF Write") }, module.Access{Level: "secure"}, "does not hold Zone WAF: Edit. Add it to the token"},
		"a grant it lacks":                  {func(c *cloudflare) { c.lacks("Origin Write") }, grant("Origin Write"), "does not hold Origin Rules: Edit. Add it to the token at Cloudflare, or take the grant off"},
		"a grant no agent has":              {func(*cloudflare) {}, grant("Account API Tokens Write"), "is given to no agent"},
		"what Cloudflare refuses": {func(c *cloudflare) {
			c.answers["POST /tokens"] = refusal(http.StatusBadRequest, 1016, "You have reached the limit of tokens")
		}, read, "You have reached the limit of tokens. Settle what Cloudflare names there"},
		"a company's token that ended": {func(c *cloudflare) { delete(c.values, companyToken) }, read, "did not accept the company's token"},
	} {
		t.Run(what, func(t *testing.T) {
			d := newDesk(t)
			c.is(d.c)
			d.wants("ada", true, c.access)
			_, err := d.Change("ada", "create")
			refusedWith(t, err, c.want)
			if d.c.made != 0 || d.Agents["ada"].Given.Has("token") {
				t.Errorf("%d tokens are made", d.c.made)
			}
		})
	}
}

// TestADeleteThatFailedIsTakenUpAgain: the token is off already, and one that is gone by
// then is what was asked for.
func TestADeleteThatFailedIsTakenUpAgain(t *testing.T) {
	d := newDesk(t)
	made := d.made("ada", read)
	d.c.answers["DELETE /tokens/"+made.ID] = answer{status: http.StatusServiceUnavailable, body: "<html>"}
	d.wants("ada", false, read)
	if _, err := d.Change("ada", "disable"); err == nil {
		t.Error("a delete that failed is done")
	}
	if a := d.has("ada"); !a.There || a.On {
		t.Errorf("after it the token is %+v", a)
	}
	delete(d.c.answers, "DELETE /tokens/"+made.ID)
	if _, err := d.Change("ada", "revoke"); err != nil || len(d.c.tokens) != 1 || d.Agents["ada"].Given.Has("token") {
		t.Errorf("the second time comes to %v, and %d tokens", err, len(d.c.tokens)-1)
	}
	bob := d.made("bob", read)
	d.c.answers["DELETE /tokens/"+bob.ID] = refusal(http.StatusNotFound, 1001, "Token not found")
	if _, err := d.Change("bob", "remove"); err != nil || d.Agents["bob"].Given.Has("token") {
		t.Errorf("one that is gone by then comes to %v", err)
	}
}

// TestWhatCanBeGivenIsWhatTheCompanysTokenHolds: the rest is shown closed, with what
// opens it, and what no agent is given is not shown at all.
func TestWhatCanBeGivenIsWhatTheCompanysTokenHolds(t *testing.T) {
	d := newDesk(t)
	d.Given["zones"] = []string{"example.com"}
	d.c.lacks("Zone WAF Write", "Queues Write")
	got, err := d.Options()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Levels) != 1 || got.Levels[0].Value != "secure" || got.Levels[0].Closed == nil || !strings.Contains(got.Levels[0].Closed.Why, "Zone WAF: Edit") {
		t.Errorf("the levels that can't be given are %+v", got.Levels)
	}
	if !slices.Equal(got.GrantScope, []string{"example.com"}) || !strings.Contains(got.Where, account) {
		t.Errorf("a grant may name %q, and it is done at %s", got.GrantScope, got.Where)
	}
	offers := map[string]module.GrantOffer{}
	for _, g := range got.Grants {
		if offers[g.Value] = g; never(g.Value) || g.Value == "Zone Hidden" {
			t.Errorf("%s is offered", g.Value)
		}
	}
	if g := offers["Origin Write"]; g.Label != "Origin Rules: Edit" || g.Group != "Zone" || g.Account || g.Reads || g.InLevel != "" || g.Closed != nil {
		t.Errorf("Origin Write is offered as %+v", g)
	}
	if g := offers["Cache Purge"]; g.InLevel != "operate" || g.Reads {
		t.Errorf("Cache Purge is offered as %+v", g)
	}
	if g := offers["DNS Read"]; g.InLevel != "read" || !g.Reads {
		t.Errorf("DNS Read is offered as %+v", g)
	}
	if g := offers["Queues Write"]; !g.Account || g.Group != "Account" || g.Closed == nil || g.Closed.URL == "" {
		t.Errorf("Queues Write is offered as %+v", g)
	}
	d.c.hides = true
	if got, err = d.Options(); err != nil || len(got.Levels) != 0 || slices.ContainsFunc(got.Grants, func(g module.GrantOffer) bool {
		return g.Closed == nil || !strings.Contains(g.Closed.Why, "does not show what")
	}) {
		t.Errorf("where Cloudflare doesn't show what the token holds: %+v, %v", got, err)
	}
}
