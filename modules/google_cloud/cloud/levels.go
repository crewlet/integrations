package cloud

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"
)

// level is one that an agent can have, with the roles that it adds to those before it. EACH
// LEVEL'S ROLES ARE ONE CONDITION of the provisioner's, ten at the most by Google's limit, and a
// policy is written for one of them at a time, so that exactly one condition allows it.
type level struct {
	value, label string
	roles        []string
}

const (
	viewer     = "viewer"
	operator   = "operator"
	administer = "administer"

	operatorRole = "crewletOperator" // each project's own
)

// levels is all of them, least first. Not the basic role Viewer, which reads every API key, and
// not Cloud SQL Editor, which makes certificates.
var levels = []level{
	{viewer, "Viewer", []string{
		"roles/browser", "roles/cloudsql.viewer", "roles/compute.viewer", "roles/container.viewer", "roles/dns.reader",
		"roles/logging.viewer", "roles/mcp.toolUser", "roles/monitoring.viewer", "roles/run.viewer", "roles/storage.bucketViewer",
	}},
	{operator, "Operator", []string{"roles/monitoring.editor", "roles/run.jobsExecutor", "roles/storage.objectUser"}},
	{administer, "Administer", []string{
		"roles/cloudsql.admin", "roles/compute.instanceAdmin.v1", "roles/compute.networkAdmin", "roles/compute.securityAdmin",
		"roles/container.clusterAdmin", "roles/dns.admin", "roles/storage.admin",
	}},
}

// operatorMay is all that a project's crewletOperator allows, in order: restart and scale, and
// nothing that reads a secret, changes what runs or opens a shell.
var operatorMay = []string{
	"cloudsql.instances.restart", "compute.instanceGroupManagers.update", "compute.instances.reset", "compute.instances.resume",
	"compute.instances.start", "compute.instances.stop", "compute.instances.suspend", "container.deployments.updateScale",
	"container.pods.delete", "container.pods.evict", "container.replicaSets.updateScale", "container.statefulSets.updateScale",
}

func operatorOn(project string) string { return "projects/" + project + "/roles/" + operatorRole }

// on is the roles that a level adds on a project, in the order that its condition has them.
func (l level) on(project string) []string {
	if l.value == operator {
		return append(slices.Clone(l.roles), operatorOn(project))
	}
	return slices.Clone(l.roles)
}

// levelAt is a level's place, and -1 for none.
func levelAt(value string) int {
	return slices.IndexFunc(levels, func(l level) bool { return l.value == value })
}

// rolesAt are all the roles of a level on a project, those of the levels before it included.
func rolesAt(value, project string) []string {
	var all []string
	for _, l := range levels[:levelAt(value)+1] {
		all = append(all, l.on(project)...)
	}
	return tidy(all)
}

// ofALevel is whether a role is one of any level's.
func ofALevel(role, project string) bool {
	return slices.Contains(rolesAt(administer, project), role)
}

// never is what no level and no grant may allow: to act as somebody else or make a credential of
// theirs, to give access on a project, to read a secret, to run code as a workload, or to touch
// billing. credentials is what only Administer may: access that outlives the agent's token.
var (
	never = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(` + strings.Join([]string{
			`iam\.serviceAccounts\.(actAs|getAccessToken|getOpenIdToken|signBlob|signJwt|implicitDelegation|setIamPolicy)`,
			`iam\.serviceAccountKeys\.create`, `iam\.roles\.(create|update)`,
			`resourcemanager\.(projects|folders|organizations)\.setIamPolicy`,
			`secretmanager\.versions\.access`, `cloudkms\.cryptoKeyVersions\.useToDecrypt`, `apikeys\.keys\.getKeyString`,
			`storage\.hmacKeys\.create`, `run\.jobs\.runWithOverrides`,
			`container\.(secrets\.(get|list)|serviceAccounts\.createToken|pods\.(create|exec|attach|portForward))`,
			`container\.(deployments|statefulSets|daemonSets|replicaSets|jobs|cronJobs|replicationControllers|podTemplates)\.(create|update)`,
			`billing\..*`,
		}, "|") + `)$`)
	})
	credentials = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(` + strings.Join([]string{
			`.*\.setIamPolicy`, `compute\.instances\.(setMetadata|setServiceAccount)`, `compute\.projects\.setCommonInstanceMetadata`,
			`container\.clusters\.getCredentials`, `cloudsql\.(users\.(create|update)|sslCerts\.create)`,
		}, "|") + `)$`)
	})
)

// barred are those of a role's permissions that a level may not have.
func barred(value string, permissions []string) []string {
	return tidy(slices.DeleteFunc(slices.Clone(permissions), func(p string) bool {
		return !never().MatchString(p) && (value == administer || !credentials().MatchString(p))
	}))
}

// closed is why each level can't be given now, by the level. GOOGLE CHANGES ITS ROLES: Cloud SQL
// Editor once gained the right to make certificates. So what each of them allows is read, and a
// level is given only while its roles allow no more than it may.
func (g google) closed(ctx context.Context) (map[string]*module.Closed, error) {
	type read struct {
		name  string
		first int // the level that has it first
		role  role
		there bool
	}
	var all []read
	for i, l := range levels {
		for _, name := range l.roles {
			all = append(all, read{name: name, first: i})
		}
	}
	all, err := each(all, func(r read) (read, error) {
		var err error
		r.role, r.there, err = g.role(ctx, r.name)
		return r, err
	})
	if err != nil {
		return nil, err
	}
	out := map[string]*module.Closed{}
	for i, l := range levels {
		var why []string
		for _, r := range all {
			if r.first > i {
				continue
			}
			if !r.there {
				why = append(why, "Google has no role "+r.name)
			} else if may := barred(l.value, r.role.Permissions); len(may) > 0 {
				why = append(why, r.name+" allows "+some(may)+" now")
			}
		}
		if len(why) > 0 {
			out[l.value] = &module.Closed{Why: "Google changed the roles of " + l.label + ": " + some(why) + ".",
				Fix: "Choose another level until a version of this module names other roles for it", URL: console + "roles"}
		}
	}
	return out, nil
}
