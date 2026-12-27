package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// level is one of the definition's, and the sets it gives in the agent's projects beside
// those of the levels before it.
type level struct {
	value, label string
	adds         []string
}

// levels are least first. NONE BUT THE LAST HOLDS WHAT MAKES OR SHOWS A LOGIN that would
// outlive the agent's key, and none holds what reads an object: those hold backups and the
// state of whatever makes the servers.
var levels = []level{
	{"read", "Read", []string{
		"InstancesReadOnly", "BlockStorageReadOnly", "ObjectStorageBucketsRead", "LoadBalancersReadOnly",
		"PrivateNetworksReadOnly", "VPCReadOnly", "VPCGatewayReadOnly", "IPAMReadOnly", "DomainsDNSReadOnly",
		"RelationalDatabasesReadOnly", "RedisReadOnly", "ContainerRegistryReadOnly", "ObservabilityReadOnly",
	}},
	{"operate", "Operate", []string{
		"InstancesServerStart", "InstancesServerStop",
		"InstancesSecurityGroupCreate", "InstancesSecurityGroupWrite", "InstancesSecurityGroupDelete",
		"InstancesIpCreate", "InstancesIpWrite", "InstancesIpDelete",
		"InstancesPrivateNicCreate", "InstancesPrivateNicWrite", "InstancesPrivateNicDelete",
		"InstancesPrivateNetworkInterfaceCreate", "InstancesPrivateNetworkInterfaceWrite", "InstancesPrivateNetworkInterfaceDelete",
		"InstancesPlacementGroupCreate", "InstancesPlacementGroupWrite", "InstancesPlacementGroupDelete",
		"LoadBalancersFullAccess", "PrivateNetworksFullAccess", "VPCFullAccess", "VPCGatewayFullAccess",
		"IPAMFullAccess", "ObservabilityGrafanaEditor",
	}},
	{"administer", "Administer", []string{
		"InstancesFullAccess", "BlockStorageFullAccess", "RelationalDatabasesFullAccess", "RedisFullAccess",
		"KubernetesFullAccess", "ContainerRegistryFullAccess",
	}},
}

// everyLevel is what each level gives in the Organization: which projects there are, its
// quotas and its audit trail.
var everyLevel = []string{"AuditTrailReadOnly", "OrganizationReadOnly", "ProjectReadOnly"}

// never is what no agent is given beside its level: it would outlive the agent's key, let the
// agent give itself more, or open what the levels keep closed.
var never = []string{
	"IAMManager", "IAMApplicationManager", "IAMPolicyManager", "IAMUserManager", "IAMGroupManager", "IAMReadOnly",
	"OrganizationManager", "ProjectManager", "BillingManager", "BillingReadOnly",
	"SecretManagerFullAccess", "SecretManagerSecretAccess", "SecretManagerSecretCreate", "SecretManagerSecretWrite",
	"SecretManagerSecretDelete", "KeyManagerFullAccess", "KeyManagerKeyDecrypt", "KeyManagerKeyCreate",
	"SSHKeysFullAccess", "ObservabilityFullAccess",
	"ObjectStorageFullAccess", "ObjectStorageReadOnly", "ObjectStorageObjectsRead", "ObjectStorageObjectsWrite",
	"ObjectStorageBucketPolicyFullAccess", "DomainsDNSFullAccess", "KubernetesSystemMastersGroupAccess",
	"AllProductsFullAccess", "AllProductsReadOnly",
}

// bucketsWrite is the least that changes who may list a bucket, and it is much more than
// that. So it is given for one change, and never for long.
const (
	bucketsWrite     = "ObjectStorageBucketsWrite"
	bucketsWriteNote = "It changes who may list or fill any bucket of its projects, and creates buckets and sets rules that delete objects. It reads no object."
	bucketsWriteLong = 4 // hours
)

// The two places a set can hold in, as Scaleway has them in a set's scope_type.
const (
	inProjects     = "projects"
	inOrganization = "organization"
)

// setsAt is what a level gives in the agent's projects, and nothing for one that is no level.
func setsAt(value string) []string {
	var all []string
	for _, l := range levels {
		if all = append(all, l.adds...); l.value == value {
			return all
		}
	}
	return nil
}

// firstWith is the least level that has the set already.
func firstWith(name string) string {
	if slices.Contains(everyLevel, name) {
		return levels[0].value
	}
	for _, l := range levels {
		if slices.Contains(l.adds, name) {
			return l.value
		}
	}
	return ""
}

// onlyReads is whether a set changes nothing, by Scaleway's own way of naming them. One that
// is named otherwise counts as one that does.
func onlyReads(name string) bool {
	return strings.HasSuffix(name, "ReadOnly") || strings.HasSuffix(name, "Read")
}

// catalogue is where each set that Scaleway offers the Organization holds.
type catalogue map[string]string

func newCatalogue(sets []set) catalogue {
	has := catalogue{}
	for _, s := range sets {
		has[s.Name] = s.Scope
	}
	return has
}

// lacking is what a level gives and Scaleway does not offer where it gives it.
func (c catalogue) lacking(value string) []string {
	var out []string
	for _, name := range setsAt(value) {
		if c[name] != inProjects {
			out = append(out, name)
		}
	}
	for _, name := range everyLevel {
		if c[name] != inOrganization {
			out = append(out, name)
		}
	}
	return out
}

// closed says of each level that can't be given why. WHAT THE COMPANY'S KEY HOLDS ITSELF IS
// NO REASON: whoever may write policies may write any set into one.
func (c catalogue) closed() map[string]*module.Closed {
	out := map[string]*module.Closed{}
	for _, l := range levels {
		if lacking := c.lacking(l.value); len(lacking) > 0 {
			out[l.value] = &module.Closed{Why: "Scaleway offers this Organization no permission set " + some(lacking) + ".",
				Fix: "Look whether the Organization can use the products they belong to", URL: policiesPage}
		}
	}
	return out
}

// tidy is a list of projects or sets as two are compared.
func tidy(names []string) []string {
	out := slices.Sorted(slices.Values(names))
	return slices.Compact(out)
}

// rules are the policy of an access, or why it can't be one.
func (c catalogue) rules(org string, want module.Access) ([]rule, error) {
	sets, projects := setsAt(want.Level), tidy(want.Scope)
	switch {
	case sets == nil:
		return nil, fmt.Errorf("%q is no level", want.Level)
	case len(projects) == 0:
		return nil, fmt.Errorf("it names no project")
	}
	whole := []rule{{Sets: slices.Clone(sets), Projects: projects}, {Sets: slices.Clone(everyLevel), Organization: org}}
	elsewhere := map[string]*rule{}
	for _, g := range want.Grants {
		where, on := c[g.Permission], tidy(g.Scope)
		switch {
		case slices.Contains(never, g.Permission):
			return nil, fmt.Errorf("%s is given to no agent", g.Permission)
		case where == inOrganization:
			whole[1].Sets = append(whole[1].Sets, g.Permission)
		case where != inProjects:
			return nil, fmt.Errorf("there is no permission set %s in this Organization", g.Permission)
		case len(on) == 0 || slices.Equal(on, projects):
			whole[0].Sets = append(whole[0].Sets, g.Permission)
		default:
			key := strings.Join(on, ",")
			if elsewhere[key] == nil {
				elsewhere[key] = &rule{Projects: on}
			}
			elsewhere[key].Sets = append(elsewhere[key].Sets, g.Permission)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(elsewhere)) {
		whole = append(whole, *elsewhere[key])
	}
	for i := range whole {
		whole[i].Sets = tidy(whole[i].Sets)
	}
	return whole, nil
}

// where is where a rule holds, as two are compared: the Organization, or these projects.
func (r rule) where() string {
	if r.Organization != "" {
		return inOrganization
	}
	return strings.Join(tidy(r.Projects), ",")
}

// same is whether two policies give the same.
func same(a, b []rule) bool {
	said := func(of []rule) []string {
		var out []string
		for _, r := range of {
			out = append(out, r.where()+" "+strings.Join(tidy(r.Sets), ",")+" "+r.Condition)
		}
		return tidy(out)
	}
	return slices.Equal(said(a), said(b))
}

// access is what a policy's rules are, in the words an agent's access is chosen in.
//
// WHAT WAS LAST GIVEN COMES FIRST: grants beside a level can add up to a higher one, and read
// as that they would be taken off and given again for ever. Otherwise it is the highest level
// that is there whole, and all else as a grant, which the engine then puts right.
func (c catalogue) access(org string, held []rule, applied *module.Access) module.Access {
	if applied != nil {
		if given, err := c.rules(org, *applied); err == nil && same(held, given) {
			return *applied
		}
	}
	have := map[string][]string{} // the sets, by where they hold
	for _, r := range held {
		if r.Condition == "" { // with one it gives less than it says
			have[r.where()] = append(have[r.where()], r.Sets...)
		}
	}
	holds := func(where string, sets []string) bool {
		return !slices.ContainsFunc(sets, func(s string) bool { return !slices.Contains(have[where], s) })
	}
	places := slices.DeleteFunc(slices.Sorted(maps.Keys(have)), func(w string) bool { return w == inOrganization })
	var out module.Access
	home := ""
	for _, l := range slices.Backward(levels) {
		sets := setsAt(l.value)
		i := slices.IndexFunc(places, func(w string) bool { return holds(w, sets) })
		if i < 0 || !holds(inOrganization, everyLevel) {
			continue
		}
		out.Level, home = l.value, places[i]
		out.Scope = strings.Split(home, ",")
		break
	}
	if home == "" {
		var all []string
		for _, w := range places {
			all = append(all, strings.Split(w, ",")...)
		}
		out.Scope = tidy(all)
	}
	for _, where := range slices.Sorted(maps.Keys(have)) {
		of := setsAt(out.Level)
		if where == inOrganization {
			of = everyLevel
		} else if where != home {
			of = nil
		}
		for _, s := range tidy(have[where]) {
			if slices.Contains(of, s) {
				continue
			}
			g := module.Grant{Permission: s}
			if where != home && where != inOrganization {
				g.Scope = strings.Split(where, ",")
			}
			out.Grants = append(out.Grants, g)
		}
	}
	return out
}

// and is a list as a sentence has it.
func and(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// some is the first three of many names.
func some(names []string) string {
	if len(names) <= 3 {
		return and(names)
	}
	return and(append(slices.Clone(names[:3]), fmt.Sprintf("%d more", len(names)-3)))
}

// them is how a sentence speaks of so many again.
func them(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}
