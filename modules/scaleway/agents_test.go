package main

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// TestAnAgentFromItsFirstDayToItsLast: an application of its own with one policy and one key,
// moved in place, and all of it deleted.
func TestAnAgentFromItsFirstDayToItsLast(t *testing.T) { synctest.Test(t, firstDayToLast) }

func firstDayToLast(t *testing.T) {
	d := newDesk(t)
	a := d.created("ada", at("read", shop, backend))
	key := d.signs("ada")
	if key == nil || !key.Ends.Equal(time.Now().Add(90*day)) || key.Project != shop || d.s.apps[key.Application].Name != "crewlet-ada" {
		t.Fatalf("ada signs with %+v", key)
	}
	if given := d.Agents["ada"].Given; given.Text("access_key") != key.Access || given.Text("project") != shop {
		t.Errorf("beside its secret it has %v", given)
	}
	want := module.Account{There: true, On: true, ID: key.Application, Name: "crewlet-ada", Access: at("read", shop, backend), Credential: module.Good, Ends: key.Ends}
	if !reflect.DeepEqual(a, want) {
		t.Errorf("it is read back as\n%+v\nwant\n%+v", a, want)
	}
	if b := d.has("bob"); b.There || b.Failed != "" || b.Refused != nil {
		t.Errorf("an agent without one has %+v", b)
	}
	if did := d.s.did(); !slices.Equal(did, []string{"POST applications", "POST policies", "POST api-keys"}) {
		t.Errorf("made, it did %q", did)
	}

	d.wants("ada", true, at("administer", shop, backend))
	d.does("ada", "level")
	d.wants("ada", true, at("administer", backend))
	d.does("ada", "scope")
	if a = d.has("ada"); a.Level != "administer" || !slices.Equal(a.Scope, []string{backend}) || a.Credential != module.Good || d.signs("ada") != key {
		t.Errorf("moved it is %+v", a)
	}
	// Object Storage works in the key's project, so that one goes along.
	if key.Project != backend || d.Agents["ada"].Given.Text("project") != backend {
		t.Errorf("its key works in %s, and its box in %s", key.Project, d.Agents["ada"].Given.Text("project"))
	}
	if did := d.s.did(); !slices.Equal(did, []string{"PUT rules", "PUT rules", "PATCH api-keys"}) {
		t.Errorf("moved, it did %q", did)
	}

	d.wants("ada", false, at("administer", backend))
	d.does("ada", "disable")
	if len(d.s.apps) != 1 || len(d.s.policies) != 1 || len(d.s.keys) != 1 || d.Agents["ada"].Given.Has("secret_key") || d.has("ada").There {
		t.Errorf("turned off it leaves %d applications, %d policies, %d keys and keeps %v", len(d.s.apps)-1, len(d.s.policies)-1, len(d.s.keys)-1, d.Agents["ada"].Given)
	}
	if did := d.s.did(); !slices.Equal(did, []string{"DELETE api-keys", "DELETE policies", "DELETE applications"}) {
		t.Errorf("turned off, it did %q", did)
	}
	if again := d.created("ada", at("read", shop)); again.ID == a.ID || again.Credential != module.Good {
		t.Errorf("turned on again it has %+v", again)
	}
}

// TestAKeyIsRenewedBesideTheOldOne, which goes once the new one is kept.
func TestAKeyIsRenewedBesideTheOldOne(t *testing.T) { synctest.Test(t, renewed) }

func renewed(t *testing.T) {
	for _, change := range []string{"mint", "rotate"} {
		d := newDesk(t)
		d.created("ada", at("read", shop))
		old := d.signs("ada")
		hand := &apiKey{Access: "SCWBYHAND00000000000", Application: old.Application, Description: "a person's", Ends: old.Ends}
		d.s.keys[hand.Access] = hand
		d.s.did()
		time.Sleep(80 * day)
		d.does("ada", change)
		now := d.signs("ada")
		if now == nil || now == old || !now.Ends.Equal(time.Now().Add(lifetime)) || d.s.keys[old.Access] != nil || d.s.keys[hand.Access] == nil {
			t.Errorf("%s: ada signs with %+v, and the keys are %v", change, now, d.s.keys)
		}
		if did := d.s.did(); !slices.Equal(did, []string{"POST api-keys", "DELETE api-keys"}) {
			t.Errorf("%s: it did %q", change, did)
		}
		if a := d.has("ada"); a.Credential != module.Good || len(a.Retired) != 0 {
			t.Errorf("%s: then it is %+v", change, a)
		}
	}
}

// TestAKeyThatIsGoneIsSaidToBe, whatever took it, and nothing is done about it in a look.
func TestAKeyThatIsGoneIsSaidToBe(t *testing.T) { synctest.Test(t, keyGone) }

func keyGone(t *testing.T) {
	for what, is := range map[string]func(*desk, *apiKey){
		"deleted":                func(d *desk, k *apiKey) { delete(d.s.keys, k.Access) },
		"ended":                  func(_ *desk, k *apiKey) { k.Ends = time.Now() },
		"without an end":         func(_ *desk, k *apiKey) { k.Ends = time.Time{} },
		"in another project":     func(_ *desk, k *apiKey) { k.Project = backend },
		"unknown to the company": func(d *desk, _ *apiKey) { delete(d.Agents["ada"].Given, "access_key") },
	} {
		d := newDesk(t)
		d.created("ada", at("read", shop))
		is(d, d.signs("ada"))
		d.s.did()
		if a := d.has("ada"); !a.There || !a.On || a.Credential != module.Gone || len(a.Retired) != 0 {
			t.Errorf("%s: it is %+v", what, a)
		}
		if did := d.s.did(); len(did) != 0 {
			t.Errorf("%s: a look did %q", what, did)
		}
		d.does("ada", "mint")
		if a := d.has("ada"); a.Credential != module.Good || len(a.Retired) != 0 || len(d.s.keys) != 2 {
			t.Errorf("%s: with a new one it is %+v, among %d keys", what, a, len(d.s.keys)-1)
		}
	}
}

// TestAKeyInUseNoLongerIsDeleted, and one that a person made stays.
func TestAKeyInUseNoLongerIsDeleted(t *testing.T) {
	d := newDesk(t)
	d.created("ada", at("read", shop))
	now := d.signs("ada")
	left := *now
	left.Access = "SCWLEFTOVER000000000"
	hand := left
	hand.Access, hand.Description = "SCWBYHAND00000000000", "a person's"
	d.s.keys[left.Access], d.s.keys[hand.Access] = &left, &hand
	if a := d.has("ada"); len(a.Retired) != 1 || a.Retired[0].Label != left.Access || a.Credential != module.Good {
		t.Fatalf("it is %+v", a)
	}
	d.does("ada", "retire")
	if d.s.keys[left.Access] != nil || d.s.keys[hand.Access] == nil || d.s.keys[now.Access] == nil {
		t.Errorf("it leaves %v", d.s.keys)
	}

	// Where nobody knows which key it uses, any of them may be the one.
	d.s.keys[left.Access] = &left
	delete(d.Agents["ada"].Given, "access_key")
	if _, err := d.Change("ada", "retire"); err == nil || d.s.keys[left.Access] == nil || d.s.keys[now.Access] == nil {
		t.Errorf("without its key it comes to %v and leaves %v", err, d.s.keys)
	}
}

// TestAnApplicationWhoseMakingWasNotAnswered is found by what is written beside it and by its
// moment, is given what it lacks, and is never anybody else's.
func TestAnApplicationWhoseMakingWasNotAnswered(t *testing.T) { synctest.Test(t, makingNotAnswered) }

func makingNotAnswered(t *testing.T) {
	d := newDesk(t)
	d.s.apps["theirs"] = &application{ID: "theirs", Name: "crewlet-ada", Description: describe("ada"), Organization: org, Made: time.Now().Add(-time.Hour)}
	d.s.answers["POST "+iam+"/applications"] = answer{cut: true, after: true}
	d.wants("ada", true, at("read", shop))
	if _, err := d.Change("ada", "create"); err == nil {
		t.Fatal("a create that was not answered is done")
	}
	delete(d.s.answers, "POST "+iam+"/applications")
	d.s.apps["named"] = &application{ID: "named", Name: "crewlet-ada", Organization: org, Made: time.Now()}
	d.s.apps["bobs"] = &application{ID: "bobs", Name: "crewlet-bob", Description: describe("bob"), Organization: org, Made: time.Now()}
	time.Sleep(10 * time.Minute)
	d.s.apps["later"] = &application{ID: "later", Name: "crewlet-ada", Description: describe("ada"), Organization: org, Made: time.Now()}
	a := d.has("ada")
	if !a.There || a.On || slices.Contains([]string{"theirs", "named", "bobs", "later"}, a.ID) || a.Credential != module.Gone {
		t.Fatalf("it is found as %+v", a)
	}
	made := *d.s.apps[a.ID]
	made.ID = "second"
	d.s.apps["second"] = &made
	if b := d.has("ada"); b.There {
		t.Errorf("one of two that could be it is taken: %+v", b)
	}
	delete(d.s.apps, "second")
	d.does("ada", "enable")
	if b := d.has("ada"); b.ID != a.ID || !b.On || b.Level != "read" || b.Credential != module.Good {
		t.Errorf("turned on it is %+v", b)
	}
}

// TestWhatCantBeUsedIsTakenBack: an application without a policy, and a key that nobody got.
func TestWhatCantBeUsedIsTakenBack(t *testing.T) {
	d := newDesk(t)
	d.wants("ada", true, at("read", shop))
	d.s.answers["POST "+iam+"/policies"] = answer{status: http.StatusForbidden, body: `{"type":"quotas_exceeded","message":"quota exceeded"}`}
	_, err := d.Change("ada", "create")
	if refusedWith(t, err, "have the quota raised"); len(d.s.apps) != 1 {
		t.Errorf("there are %d applications left", len(d.s.apps)-1)
	}
	d.Agents["ada"].Tried = time.Time{}
	delete(d.s.answers, "POST "+iam+"/policies")
	d.s.keys["SCWLOST0000000000000"] = &apiKey{Access: "SCWLOST0000000000000", Application: "app-company"}
	d.s.answers["POST "+iam+"/api-keys"] = answer{status: http.StatusOK, body: `{"access_key":"SCWLOST0000000000000"}`}
	if _, err := d.Change("ada", "create"); err == nil || d.s.keys["SCWLOST0000000000000"] != nil || d.Agents["ada"].Given.Has("secret_key") {
		t.Errorf("a key without its secret comes to %v, and is there still: %t", err, d.s.keys["SCWLOST0000000000000"] != nil)
	}
}

// TestWhatSomebodyDidAtScalewayIsPutRight: a policy that was changed, one that is there twice
// and one that is gone.
func TestWhatSomebodyDidAtScalewayIsPutRight(t *testing.T) { synctest.Test(t, putRight) }

func putRight(t *testing.T) {
	d := newDesk(t)
	d.created("ada", at("operate", shop))
	mine := func() *theirs {
		for _, p := range d.s.policies {
			if p.ID != "pol-company" {
				return p
			}
		}
		return nil
	}
	first := mine()
	first.rules[0].Sets = append(first.rules[0].Sets, "FunctionsFullAccess")
	if a := d.has("ada"); a.Level != "operate" || len(a.Grants) != 1 || a.Grants[0].Permission != "FunctionsFullAccess" || a.Grants[0].Scope != nil {
		t.Errorf("with one more set it is %+v", a)
	}
	first.rules[0].Condition = `request.ip == "192.0.2.1"`
	if a := d.has("ada"); !a.On || a.Level != "" {
		t.Errorf("under a condition it is %+v", a)
	}
	time.Sleep(time.Hour)
	d.s.policies["pol-0"] = &theirs{policy{ID: "pol-0", Name: "crewlet-ada", Application: first.Application, Made: time.Now()}, []rule{{Sets: setsAt("administer"), Projects: []string{backend}}}}
	d.s.policies["pol-hand"] = &theirs{policy{ID: "pol-hand", Name: "by hand", Application: first.Application, Made: time.Now()}, []rule{{Sets: []string{"FunctionsFullAccess"}, Projects: []string{shop}}}}
	d.does("ada", "level")
	if a := d.has("ada"); a.Level != "operate" || len(a.Grants) != 0 || !slices.Equal(a.Scope, []string{shop}) {
		t.Errorf("put right it is %+v", a)
	}
	if d.s.policies["pol-0"] != nil || d.s.policies["pol-hand"] == nil || d.s.policies[first.ID] == nil {
		t.Errorf("it leaves %v", d.s.policies)
	}
	delete(d.s.policies, first.ID)
	key := d.signs("ada")
	if a := d.has("ada"); !a.There || a.On || a.Credential != module.Good {
		t.Errorf("without its policy it is %+v", a)
	}
	d.does("ada", "enable")
	if a := d.has("ada"); !a.On || a.Level != "operate" || d.signs("ada") != key || len(d.s.keys) != 2 {
		t.Errorf("turned on again it is %+v", a)
	}
	delete(d.s.apps, first.Application)
	if a := d.has("ada"); a.There {
		t.Errorf("without its application it is %+v", a)
	}
}

// TestARefusalSaysWhatToDo at Scaleway, and what is only down says nothing to a person.
func TestARefusalSaysWhatToDo(t *testing.T) {
	for what, c := range map[string]struct {
		at   string
		is   answer
		want string
	}{
		"a key may not live so long": {"/api-keys", answer{status: 400, body: `{"type":"invalid_arguments","message":"invalid argument(s)","details":[{"argument_name":"expires_at","reason":"constraint"}]}`}, "Let it live for 90"},
		"the key may not do that":    {"/api-keys", answer{status: 403, body: `{"type":"permissions_denied","message":"insufficient permissions"}`}, "insufficient permissions. Add the permission sets IAMApplicationManager, IAMPolicyManager and ProjectReadOnly to the policy of the key's application"},
		"the key is good no longer":  {"/api-keys", answer{status: 401, body: `{"message":"authentication is denied"}`}, "Generate a new key"},
		"Scaleway takes none of it":  {"/applications", answer{status: 400, body: `{"message":"name is taken"}`}, "name is taken. Settle what Scaleway names there"},
		"Scaleway is down":           {"/applications", answer{status: 503, body: `oops`}, ""},
	} {
		d := newDesk(t)
		d.wants("ada", true, at("read", shop))
		d.s.answers["POST "+iam+c.at] = c.is
		_, err := d.Change("ada", "create")
		if c.want != "" {
			refusedWith(t, err, c.want)
		} else if err == nil || strings.Contains(err.Error(), "Settle") {
			t.Errorf("%s: it comes to %v", what, err)
		}
	}
	d := newDesk(t)
	d.s.sets = slices.DeleteFunc(d.s.sets, func(s set) bool { return s.Name == "KubernetesFullAccess" })
	d.wants("ada", true, at("administer", shop))
	_, err := d.Change("ada", "create")
	refusedWith(t, err, "no permission set KubernetesFullAccess")
	for _, never := range []string{"ObjectStorageObjectsRead", "IAMManager", "NoSuchSet"} {
		access := at("read", shop)
		access.Grants = []module.Grant{{Permission: never}}
		d.wants("ada", true, access)
		_, err = d.Change("ada", "create")
		refusedWith(t, err, never)
	}
	if len(d.s.apps) != 1 {
		t.Errorf("%d applications were made", len(d.s.apps)-1)
	}
}

// TestALongHandleFits what Scaleway takes for a name, and is found again.
func TestALongHandleFits(t *testing.T) {
	d := newDesk(t)
	long := strings.Repeat("a", 55) + "-" + strings.Repeat("b", 30)
	d.Agents[long] = d.Agents["ada"]
	if a := d.created(long, at("read", shop)); a.Name != "crewlet-"+strings.Repeat("a", 55) || !a.On || a.Level != "read" {
		t.Errorf("it is %+v", a)
	}
}
