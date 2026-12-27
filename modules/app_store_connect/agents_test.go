package main

import (
	"slices"
	"testing"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

func TestAKeyIsForItsAgentsLevel(t *testing.T) {
	for _, c := range []struct {
		role, level, vendor string
		says                string // empty for a key that is good
	}{
		{apple.RoleMarketing, "read", "", ""},
		{apple.RoleAppManager, "read", "", ""},
		{apple.RoleDeveloper, "read", "", ""},
		{apple.RoleSales, "read", "80012345", ""},
		{apple.RoleSales, "read", "", "only the team's vendor number tells which"},
		{apple.RoleFinance, "read", "80012345", "has the role Finance"},
		{apple.RoleAppManager, "operate", "", ""},
		{apple.RoleCustomerSupport, "operate", "80012345", ""},
		{apple.RoleMarketing, "operate", "", "needs App Manager"},
		{apple.RoleAppManager, "administer", "", ""},
		{apple.RoleCustomerSupport, "administer", "80012345", "needs App Manager"},
		{apple.RoleAdmin, "administer", "80012345", "the role Admin, which no agent may have"},
		{"", "read", "", "does not take the key"},
	} {
		t.Run(c.role+" to "+c.level+" "+c.vendor, func(t *testing.T) {
			s := newStore(t)
			s.roles[adas] = c.role
			for _, id := range []string{notes, atlas} {
				s.things[ref{"apps", id}] = thing{s.things[ref{"apps", id}].attributes, map[string]any{}}
				s.files["/v1/apps/"+id+"/perfPowerMetrics"] = []byte("{}")
			}
			s.files["/v1/financeReports"] = zipped(t, "x")
			engine := company(t, s, c.level)
			if c.vendor != "" {
				engine.Given["vendor_number"] = c.vendor
			}
			answer, err := engine.Accounts()
			if err != nil {
				t.Fatal(err)
			}
			ada := answer["ada"]
			if c.says != "" {
				if ada.Refused == nil {
					t.Fatalf("the key is taken: %+v", ada)
				}
				refusal(t, ada.Refused, c.says)
				return
			}
			if ada.Refused != nil || ada.Failed != "" || !ada.There || !ada.On || ada.ID != adas || ada.Level != c.level || !slices.Equal(ada.Scope, []string{notes}) {
				t.Errorf("the key is read as %+v (%v)", ada, ada.Refused)
			}
		})
	}
}

func TestAKeyOfAnotherTeamIsNoGood(t *testing.T) {
	s := newStore(t)
	delete(s.things, ref{"apps", notes})
	answer, err := company(t, s, "read").Accounts()
	if err != nil {
		t.Fatal(err)
	}
	if r := answer["ada"].Refused; r == nil || r.Said != "The team of this key does not have the app "+notes+"." {
		t.Errorf("it is refused with %+v", r)
	}
	s.refuse["/v1/appCategories"] = "503 UNAVAILABLE"
	answer, err = company(t, s, "read").Accounts()
	if err != nil || answer["ada"].Failed == "" || answer["ada"].Refused != nil {
		t.Errorf("Apple being down is told as %+v: %v", answer["ada"], err)
	}
}

func TestAKeysRoleIsHeldBeforeAnybodyIsAsked(t *testing.T) {
	s := listing(t)
	s.roles[adas] = apple.RoleCustomerSupport
	s.files["/v1/apps/"+notes+"/perfPowerMetrics"] = []byte("{}")
	engine := company(t, s, "operate")
	if _, err := engine.Accounts(); err != nil {
		t.Fatal(err)
	}
	_, err := engine.Plan("ada", "change", map[string]any{"operation": "appStoreVersions_deleteInstance", "id": "draft"})
	refusal(t, err, "Your key has the role")
}

func TestTheTeamsAppsAreListedWithAnAgentsKey(t *testing.T) {
	s := newStore(t)
	engine := company(t, s, "read")
	engine.Agents["aaron"] = &moduletest.Agent{Given: module.Values{"key": pemKey(), "key_id": "REVOKED001"}, Access: module.Access{Level: "read", Scope: []string{notes}}}
	answer, err := engine.Options()
	if err != nil {
		t.Fatal(err)
	}
	want := []module.ScopeEntry{{Value: atlas, Label: "Field Maps", Detail: "com.example.maps"}, {Value: notes, Label: "Field Notes", Detail: "com.example.notes"}}
	if answer.Scope == nil || !slices.Equal(answer.Scope.Entries, want) {
		t.Errorf("the apps are %+v", answer.Scope)
	}
	delete(engine.Agents, "ada")
	if answer, err = engine.Options(); err != nil || answer.Scope.WhyNot == "" || !answer.Scope.Open {
		t.Errorf("with a dead key alone it says %+v: %v", answer.Scope, err)
	}
}
