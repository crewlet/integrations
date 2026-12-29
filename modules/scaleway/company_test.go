package main

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// TestACompanysKeyIsHeldToWhatItHasToDo: what stops everything is refused with what to do, and
// what stops a part, or is more than the key needs, is said beside a key that works.
func TestACompanysKeyIsHeldToWhatItHasToDo(t *testing.T) { synctest.Test(t, companysKey) }

func companysKey(t *testing.T) {
	const more = "coverage_partial: See more in the atlas: "
	all := rule{Projects: []string{shop, backend}}
	for _, p := range forAtlas {
		all.Sets = append(all.Sets, p.set)
	}
	for what, c := range map[string]struct {
		is      func(*scaleway)
		refused string   // what it says and what to do, empty where it works
		found   []string // how each finding begins
	}{
		"one that has all it needs": {is: func(*scaleway) {}, found: []string{more + "The key can show servers, Kubernetes clusters, Load Balancers, databases, Redis clusters, Object Storage buckets, DNS zones, Serverless Containers and Serverless Functions as well."}},
		"one for the atlas too":     {is: func(s *scaleway) { s.holds(rule{Sets: needed, Organization: org}, all) }},
		"one with all but one": {is: func(s *scaleway) {
			s.holds(rule{Sets: needed, Organization: org}, rule{Sets: all.Sets[1:], Organization: org})
		},
			found: []string{more + "The key can show servers as well. Everything else works without that. Give its application InstancesReadOnly on all"}},
		"one with more than it needs": {is: func(s *scaleway) { s.holds(rule{Sets: []string{"IAMManager"}, Organization: org}, all) },
			found: []string{"grant_excess: The key holds more than it needs: Its application holds IAMManager as well"}},
		"one that looks at the address": {is: func(s *scaleway) {
			s.holds(rule{Sets: needed, Organization: org, Condition: `request.ip == "192.0.2.7"`}, all)
		}},
		"one under a condition": {is: func(s *scaleway) {
			s.holds(rule{Sets: needed[:1], Organization: org, Condition: `resource.name.startsWith("crewlet-")`}, rule{Sets: needed[1:], Organization: org})
		}, refused: "does not hold IAMApplicationManager, or holds it under a condition"},
		"one in some projects": {is: func(s *scaleway) {
			s.holds(rule{Sets: needed[:2], Organization: org}, rule{Sets: needed[2:], Projects: []string{shop}})
		}, refused: "does not hold ProjectReadOnly"},
		"one that can't see itself": {is: func(s *scaleway) { s.holds(rule{Sets: needed[1:], Organization: org}) },
			refused: "Crewlet can't see what the company's API key may do: Scaleway does not let it read its own details. Add the permission set IAMApplicationManager to the policy of the key's application, in the rule whose scope is the Organization, with no condition on the resource"},
		"one that can't see its policies": {is: func(s *scaleway) { s.holds(rule{Sets: []string{needed[0], needed[2]}, Organization: org}) },
			refused: "Crewlet can't see what the company's API key may do: Scaleway does not let it read its own policies. Add the permission set IAMPolicyManager to the policy of the key's application"},
		"one no longer good": {is: func(s *scaleway) { delete(s.secrets, companySecret) }, refused: "does not accept this secret key"},
		"halves of two keys": {is: func(s *scaleway) {
			s.keys["SCWOTHER000000000000"] = &apiKey{Access: "SCWOTHER000000000000", Application: "app-company"}
			s.secrets[companySecret] = "SCWOTHER000000000000"
			delete(s.keys, companyAccess)
		}, refused: "no API key with this access key"},
		"a user's": {is: func(s *scaleway) {
			s.answers["GET "+iam+"/api-keys/"+companyAccess] = answer{status: 200, body: `{"user_id":"u-1"}`}
		}, refused: "This API key is a user's"},
		"another Organization's": {is: func(s *scaleway) { s.apps["app-company"].Organization = shop }, refused: "belongs to another Organization"},
		"no level to give": {is: func(s *scaleway) { s.lacks("VPCReadOnly") },
			refused: "No agent can be given a level yet. Scaleway offers this Organization no permission set VPCReadOnly."},
		"a level less": {is: func(s *scaleway) {
			s.holds(rule{Sets: needed, Organization: org}, all)
			s.lacks("VPCFullAccess", "InstancesIpWrite")
		},
			found: []string{"level_unavailable: The level Operate can't be given: Scaleway offers this Organization no permission set InstancesIpWrite and VPCFullAccess."}},
	} {
		d := newDesk(t)
		c.is(d.s)
		got, err := d.Company(false)
		if c.refused != "" {
			var r *module.Refused
			if !errors.As(err, &r) || !strings.Contains(r.Said+" "+r.Remedy, c.refused) {
				t.Errorf("%s: it comes to %v, want a refusal with %q", what, err, c.refused)
			}
			continue
		}
		var found []string
		for _, f := range got.Found {
			found = append(found, string(f.Kind)+": "+f.Title+": "+f.Said+" "+f.Remedy)
		}
		if err != nil || !slices.EqualFunc(found, c.found, strings.HasPrefix) {
			t.Errorf("%s: it finds %q, %v", what, found, err)
		}
		if want := []module.Fact{{Label: "Application", Value: "crewlet-provisioner"}, {Label: "Projects", Value: "3"}}; !slices.Equal(got.Facts, want) {
			t.Errorf("%s: it says %v", what, got.Facts)
		}
	}
	d := newDesk(t)
	d.s.keys[companyAccess].Ends = time.Now().Add(day)
	if got, err := d.Company(true); err != nil || !got.Ends.Equal(time.Now().Add(day)) {
		t.Errorf("its end is %v, %v", got.Ends, err)
	}
}

// lacks takes sets out of what Scaleway offers.
func (s *scaleway) lacks(names ...string) {
	s.sets = slices.DeleteFunc(s.sets, func(o set) bool { return slices.Contains(names, o.Name) })
}

// TestWhatSomebodyGaveAnAgentIsFound, which nothing here takes away.
func TestWhatSomebodyGaveAnAgentIsFound(t *testing.T) {
	d := newDesk(t)
	id := d.created("ada", at("read", shop)).ID
	title := func() string {
		got, err := d.Company(false)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range got.Found {
			if f.Kind == module.GrantExcess {
				return f.Said
			}
		}
		return ""
	}
	if got := title(); got != "" {
		t.Errorf("of its own it says %q", got)
	}
	d.s.policies["pol-hand"] = &theirs{policy{ID: "pol-hand", Name: "by hand", Application: id}, nil}
	d.s.keys["SCWBYHAND00000000000"] = &apiKey{Access: "SCWBYHAND00000000000", Application: id}
	d.s.keys["SCWELSEWHERE00000000"] = &apiKey{Access: "SCWELSEWHERE00000000", Application: "app-elsewhere"}
	if got := title(); !strings.HasPrefix(got, "On the agents' applications there is the key SCWBYHAND00000000000 on crewlet-ada and the policy by hand on crewlet-ada, which somebody made") {
		t.Errorf("it says %q", got)
	}
}

// TestWhatAnAgentCanBeGiven: the levels that can't be, every project, and each set that can
// stand beside a level.
func TestWhatAnAgentCanBeGiven(t *testing.T) {
	d := newDesk(t)
	got, err := d.Options()
	if err != nil {
		t.Fatal(err)
	}
	if want := []module.ScopeEntry{{Value: backend, Label: "Backend"}, {Value: shop, Label: "Shop"}, {Value: org, Label: "default"}}; got.Scope == nil || !slices.Equal(got.Scope.Entries, want) || got.Scope.Open {
		t.Errorf("the projects are %+v", got.Scope)
	}
	if len(got.Levels) != 0 || got.Where != applicationsPage {
		t.Errorf("the levels are %+v, at %s", got.Levels, got.Where)
	}
	offers := map[string]module.GrantOffer{}
	for _, g := range got.Grants {
		offers[g.Value] = g
	}
	for _, want := range []module.GrantOffer{
		{Value: "AuditTrailFullAccess", Label: "AuditTrailFullAccess", Group: "Security", Account: true},
		{Value: "OrganizationReadOnly", Label: "OrganizationReadOnly", Group: "Security", Account: true, Reads: true, InLevel: "read"},
		{Value: "KubernetesFullAccess", Label: "KubernetesFullAccess", Group: "Compute", InLevel: "administer"},
		{Value: "ObjectStorageBucketsRead", Label: "ObjectStorageBucketsRead", Group: "Compute", Reads: true, InLevel: "read"},
		{Value: bucketsWrite, Label: bucketsWrite, Note: bucketsWriteNote, AtMostHours: 4},
		{Value: "ContainersReadOnly", Label: "ContainersReadOnly", Reads: true},
	} {
		if offers[want.Value] != want {
			t.Errorf("it offers %+v, want %+v", offers[want.Value], want)
		}
	}
	for _, no := range []string{"IAMManager", "ObjectStorageObjectsRead", "ElsewhereReadOnly"} {
		if _, there := offers[no]; there {
			t.Errorf("it offers %s", no)
		}
	}
	d.s.lacks("RedisFullAccess")
	got, err = d.Options()
	if err != nil || len(got.Levels) != 1 || got.Levels[0].Value != "administer" || got.Levels[0].Closed == nil {
		t.Errorf("without a set of it Administer is %+v, %v", got.Levels, err)
	}
	for path, want := range map[string]string{iam + "/permission-sets": "does not let the company's API key read the Organization's permission sets", "/account/v3/projects": "does not let the company's API key read the Organization's projects"} {
		d := newDesk(t)
		d.s.answers["GET "+path] = answer{status: http.StatusForbidden, body: `{}`}
		_, err := d.Options()
		refusedWith(t, err, want)
	}
}

// TestGrantsStandBesideALevel, each where it holds, and are read back as they were given even
// where they add up to a higher level.
func TestGrantsStandBesideALevel(t *testing.T) {
	d := newDesk(t)
	access := at("read", shop)
	access.Grants = []module.Grant{
		{Permission: "AuditTrailFullAccess"},
		{Permission: "FunctionsFullAccess"},
		{Permission: "KubernetesFullAccess", Scope: []string{backend}},
		{Permission: bucketsWrite, Scope: []string{backend, shop}},
	}
	d.created("ada", access)
	var rules []rule
	for _, p := range d.s.policies {
		if p.ID != "pol-company" {
			rules = p.rules
		}
	}
	want := []rule{
		{Sets: tidy(append(setsAt("read"), "FunctionsFullAccess")), Projects: []string{shop}},
		{Sets: tidy(append(slices.Clone(everyLevel), "AuditTrailFullAccess")), Organization: org},
		{Sets: []string{bucketsWrite}, Projects: []string{shop, backend}},
		{Sets: []string{"KubernetesFullAccess"}, Projects: []string{backend}},
	}
	if len(rules) != len(want) || !same(rules, want) {
		t.Errorf("its policy is\n%+v\nwant\n%+v", rules, want)
	}
	if a := d.has("ada"); a.Level != "read" || !slices.Equal(a.Scope, access.Scope) || len(a.Grants) != 4 {
		t.Errorf("it is read back as %+v", a.Access)
	}
	// The same without the record of it: what is there whole, and the rest as grants.
	last := d.Agents["ada"].Applied
	d.Agents["ada"].Applied = nil
	var grants []string
	a := d.has("ada")
	for _, g := range a.Grants {
		grants = append(grants, strings.TrimSpace(g.Permission+" "+strings.Join(g.Scope, " ")))
	}
	if slices.Sort(grants); a.Level != "read" || !slices.Equal(grants, []string{"AuditTrailFullAccess", "FunctionsFullAccess", "KubernetesFullAccess " + backend, bucketsWrite + " " + shop + " " + backend}) {
		t.Errorf("read afresh it is %s with %q", a.Level, grants)
	}
	// A LEVEL IS THERE WHOLE OR NOT AT ALL, and each gives something in the Organization too.
	if a := newCatalogue(d.s.sets).access(org, want[:1], nil); a.Level != "" || !slices.Equal(a.Scope, []string{shop}) {
		t.Errorf("without what it gives in the Organization it is %+v", a)
	}

	// WITH ALL OF A HIGHER LEVEL AS GRANTS it is still at the one that was chosen.
	d.Agents["ada"].Applied = last
	access.Grants = nil
	for _, s := range setsAt("operate") {
		if !slices.Contains(setsAt("read"), s) {
			access.Grants = append(access.Grants, module.Grant{Permission: s})
		}
	}
	d.wants("ada", true, access)
	d.does("ada", "grants")
	if a := d.has("ada"); a.Level != "read" || len(a.Grants) != len(access.Grants) {
		t.Errorf("with all that Operate has it is %s with %d grants", a.Level, len(a.Grants))
	}
}
