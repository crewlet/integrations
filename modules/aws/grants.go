package main

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// A single permission beside an agent's level is one of the policies that AWS writes itself.
// The boundary holds whatever it allows to what any agent may ever do.

// neverGiven are the policies that no agent is given, by how their names begin, and why.
var neverGiven = []struct{ begins, why string }{
	{"AdministratorAccess", "gives every service at once"},
	{"PowerUserAccess", "gives every service at once"},
	{"IAM", "manages identities and credentials"},
	{"AWSSSO", "manages identities and credentials"},
	{"AWSIdentity", "manages identities and credentials"},
	{"AWSOrganizations", "manages the organization"},
	{"AWSControlTower", "manages the organization"},
	{"AWSAccount", "manages the account"},
	{"AWSBilling", "reaches the bills"},
	{"AWSBudgets", "reaches the bills"},
	{"AWSCostAndUsage", "reaches the bills"},
	{"Billing", "reaches the bills"},
	{"SecretsManager", "reads secrets"},
	{"AWSKeyManagementService", "manages encryption keys"},
	{"AWSCloudTrail", "reaches the audit trail"},
	{"AWSDenyAll", "is what turns an agent off"},
}

// never is why no agent is given a policy, and empty where one may have it.
func (a account) never(arn string) string {
	path, ours := strings.CutPrefix(arn, a.name(awsPoliciesARN))
	if !ours || path == "" {
		return "is none of the policies that AWS writes"
	}
	if strings.HasPrefix(path, "service-role/") || strings.HasPrefix(path, "aws-service-role/") {
		return "is for a service of AWS's to act as itself"
	}
	for _, n := range neverGiven {
		if strings.HasPrefix(policyName(arn), n.begins) {
			return n.why
		}
	}
	return ""
}

// policyName is the last part of a policy's ARN, which is what a person knows it by.
func policyName(arn string) string { return arn[strings.LastIndexByte(arn, '/')+1:] }

// options is what can be given beside a level: every policy that AWS writes, but for those.
// The levels are in the definition, and there is no scope but the account's Regions.
func options(ctx context.Context, run *module.Run, q module.OptionsQuestion) (module.OptionsAnswer, error) {
	a := accountOf(run, q.Question)
	out := module.OptionsAnswer{VendorAccount: a.id}
	err := pages("AWS's policies", func(place string) (string, error) {
		var got struct {
			ARNs []string `xml:"ListPoliciesResult>Policies>member>Arn"`
			Next string   `xml:"ListPoliciesResult>Marker"`
		}
		err := a.iam(ctx, "ListPolicies", from(url.Values{"Scope": {"AWS"}, "PolicyUsageFilter": {"PermissionsPolicy"}, "MaxItems": {"1000"}}, "Marker", place), &got)
		for _, arn := range got.ARNs {
			if a.never(arn) != "" {
				continue
			}
			g := module.GrantOffer{Value: arn, Label: policyName(arn), Account: true}
			// ONE THAT DOESN'T SAY SO MAY CHANGE SOMETHING.
			g.Reads = strings.Contains(g.Label, "ReadOnly") || strings.Contains(g.Label, "ViewOnly")
			if strings.HasPrefix(arn, a.name(awsPoliciesARN)+"job-function/") {
				g.Group = "Job functions"
			}
			out.Grants = append(out.Grants, g)
		}
		return got.Next, err
	})
	if err != nil {
		return module.OptionsAnswer{}, signingIn(err)
	}
	slices.SortFunc(out.Grants, func(x, y module.GrantOffer) int {
		return cmp.Or(cmp.Compare(y.Group, x.Group), cmp.Compare(x.Label, y.Label), cmp.Compare(x.Value, y.Value))
	})
	return out, nil
}
