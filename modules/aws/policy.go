package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

// EVERY POLICY IS WRITTEN HERE ALONE: the script is made of these documents, and the test of
// the connection holds what the account has to them. {company}, {partition}, {account} and
// {anchor} in them stand for the account's own values ([account.name]).

// What Crewlet has in an account. A role's name is the account's only one, whatever its path,
// so each name has the company's short name as well.
const (
	rolesPath  = "/crewlet/{company}/"
	agentsPath = "/crewlet/{company}/seat/"

	provisionerRole = "crewlet-{company}-provisioner"
	brokerRole      = "crewlet-{company}-broker"
	atlasRole       = "crewlet-{company}-atlas"
	boundaryPolicy  = "crewlet-{company}-seat-boundary"
	readPolicy      = "crewlet-{company}-level-read"
	operatePolicy   = "crewlet-{company}-level-operate"
	adminPolicy     = "crewlet-{company}-level-administer"
	iamReadPolicy   = "crewlet-{company}-level-iam-read"

	// The names in the certificates, as auth in module.yaml has them. The provisioner's and the
	// atlas's are those of their roles. "-seat-" keeps every agent's apart from both.
	agentsName = "crewlet-{company}-seat-"

	policyARN      = "arn:{partition}:iam::{account}:policy" + rolesPath
	roleARN        = "arn:{partition}:iam::{account}:role" + rolesPath
	agentRolesARN  = "arn:{partition}:iam::{account}:role" + agentsPath + "crewlet-{company}-*"
	provisionerARN = roleARN + provisionerRole
	brokerARN      = roleARN + brokerRole
	atlasARN       = roleARN + atlasRole
	denyAllARN     = "arn:{partition}:iam::aws:policy/AWSDenyAll"
	awsPoliciesARN = "arn:{partition}:iam::aws:policy/"
)

// The most characters that IAM takes of a managed policy, blanks aside.
const aPolicy = 6144

// levelPolicies are the levels, the least first, each with the policy that it adds to those
// before it: another level attaches or detaches one policy at a time.
var levelPolicies = []struct{ level, policy string }{
	{"read", readPolicy},
	{"operate", operatePolicy},
	{"administer", adminPolicy},
}

type obj = map[string]any

func document(statements ...obj) obj { return obj{"Version": "2012-10-17", "Statement": statements} }

func statement(sid, effect string, actions []string, resources ...string) obj {
	if len(resources) == 0 {
		resources = []string{"*"}
	}
	return obj{"Sid": sid, "Effect": effect, "Action": actions, "Resource": resources}
}

// when adds a condition to a statement.
func when(s obj, op, key string, values ...string) obj {
	all, _ := s["Condition"].(obj)
	if all == nil {
		all = obj{}
		s["Condition"] = all
	}
	of, _ := all[op].(obj)
	if of == nil {
		of = obj{}
		all[op] = of
	}
	of[key] = values
	return s
}

// The tag by which the owner lets agents with Administer act as a workload: with a shell or a
// command on it, or with new code. No agent can write it.
const (
	gateTag   = "crewlet:agent-access"
	gateValue = "administer"
)

// Read: metadata, metrics, logs and the audit trail; no object, item,
// parameter or secret contents, no IAM, no billing. LAMBDA IS NAMED ACTION BY
// ACTION: listing functions or their versions, and reading a function's
// configuration, answer its environment, so none of the three is here.
var readActions = []string{
	"ec2:Describe*", "autoscaling:Describe*", "application-autoscaling:Describe*", "elasticloadbalancing:Describe*",
	"ecs:Describe*", "ecs:List*", "eks:Describe*", "eks:List*",
	"lambda:ListAliases", "lambda:ListEventSourceMappings", "lambda:ListFunctionEventInvokeConfigs",
	"lambda:ListFunctionUrlConfigs", "lambda:ListLayers", "lambda:ListLayerVersions",
	"lambda:ListProvisionedConcurrencyConfigs", "lambda:ListTags", "lambda:GetAccountSettings", "lambda:GetAlias",
	"lambda:GetFunctionConcurrency", "lambda:GetFunctionEventInvokeConfig", "lambda:GetFunctionUrlConfig",
	"lambda:GetRuntimeManagementConfig", "lambda:GetEventSourceMapping", "lambda:GetPolicy",
	"rds:Describe*", "rds:ListTagsForResource",
	"s3:ListAllMyBuckets", "s3:ListBucket", "s3:GetBucket*", "s3:GetLifecycleConfiguration",
	"s3:GetEncryptionConfiguration", "s3:GetReplicationConfiguration", "s3:GetAccountPublicAccessBlock",
	"route53:Get*", "route53:List*", "cloudfront:Get*", "cloudfront:List*",
	"cloudwatch:Describe*", "cloudwatch:Get*", "cloudwatch:List*",
	"logs:Describe*", "logs:FilterLogEvents", "logs:GetLogEvents", "logs:GetLogGroupFields", "logs:GetLogRecord",
	"logs:GetQueryResults", "logs:StartQuery", "logs:StopQuery", "logs:StartLiveTail", "logs:StopLiveTail",
	"logs:ListTagsForResource",
	"ssm:DescribeInstanceInformation", "ssm:DescribeInstancePatchStates", "ssm:DescribeParameters",
	"ssm:DescribeMaintenanceWindows", "ssm:ListAssociations", "ssm:ListTagsForResource", "ssm:GetConnectionStatus",
	"cloudtrail:LookupEvents", "cloudtrail:DescribeTrails", "cloudtrail:GetTrailStatus", "cloudtrail:GetEventSelectors",
	"cloudtrail:ListTrails",
	"ecr:DescribeRepositories", "ecr:DescribeImages", "ecr:DescribeImageScanFindings", "ecr:ListImages",
	"ecr:GetLifecyclePolicy", "ecr:GetRepositoryPolicy",
	"acm:DescribeCertificate", "acm:ListCertificates", "kms:DescribeKey", "kms:ListAliases", "kms:ListKeys",
	"tag:GetResources", "tag:GetTagKeys", "tag:GetTagValues", "health:Describe*",
}

// atlasActions is everything the atlas's role may do: one listing per thing
// the atlas draws, each named whole and none a wildcard. NOTHING HERE ANSWERS
// A SECRET: no Lambda action (every one that lists functions answers their
// environment), no instance attribute (user data), no parameter, no object.
var atlasActions = []string{
	"ec2:DescribeRegions", "ec2:DescribeInstances", "rds:DescribeDBInstances",
	"elasticloadbalancing:DescribeLoadBalancers", "sqs:ListQueues", "s3:ListAllMyBuckets",
	"route53:ListHostedZones", "route53:ListResourceRecordSets", "iam:ListAccountAliases",
}

// Operate: running state, never topology or access. Restart, scale, invalidate,
// alarms and dashboards, object reads and writes, plain parameter reads.
var operateActions = []string{
	"ec2:StartInstances", "ec2:StopInstances", "ec2:RebootInstances",
	"autoscaling:SetDesiredCapacity", "autoscaling:UpdateAutoScalingGroup", "autoscaling:SuspendProcesses",
	"autoscaling:ResumeProcesses", "autoscaling:SetInstanceHealth", "autoscaling:StartInstanceRefresh",
	"autoscaling:CancelInstanceRefresh",
	"ecs:UpdateService", "ecs:StopTask", "eks:UpdateNodegroupConfig",
	"lambda:InvokeFunction", "lambda:PutFunctionConcurrency", "lambda:DeleteFunctionConcurrency", "lambda:GetFunction",
	"rds:RebootDBInstance", "rds:StartDBInstance", "rds:StopDBInstance", "rds:RebootDBCluster", "rds:StartDBCluster",
	"rds:StopDBCluster", "rds:FailoverDBCluster", "rds:CreateDBSnapshot", "rds:CreateDBClusterSnapshot",
	"rds:DownloadDBLogFilePortion",
	"s3:GetObject", "s3:GetObjectVersion", "s3:PutObject", "s3:DeleteObject",
	"elasticloadbalancing:RegisterTargets", "elasticloadbalancing:DeregisterTargets", "cloudfront:CreateInvalidation",
	"cloudwatch:PutMetricAlarm", "cloudwatch:DeleteAlarms", "cloudwatch:SetAlarmState", "cloudwatch:EnableAlarmActions",
	"cloudwatch:DisableAlarmActions", "cloudwatch:PutDashboard", "cloudwatch:DeleteDashboards", "cloudwatch:PutMetricData",
	"ssm:GetParameter", "ssm:GetParameters", "ssm:GetParametersByPath",
}

// Administer: whole services, so it can create persistent access (key pairs,
// user data, database users, bucket policies). The boundary still refuses the
// never list and gates acting as a workload's identity behind gateTag.
var administerServices = []string{
	"ec2:*", "autoscaling:*", "application-autoscaling:*", "elasticloadbalancing:*", "ecs:*", "eks:*", "lambda:*",
	"rds:*", "s3:*", "route53:*", "cloudfront:*", "cloudwatch:*", "logs:*", "ssm:*", "ssmmessages:*",
	"ec2-instance-connect:*", "ecr:*", "acm:*",
}

// KMS use only on behalf of the services an agent with Administer runs: encrypted
// volumes, snapshots, objects, functions, images and SecureString writes.
// Never directly, and the boundary denies every decrypt through SSM.
var administerKMSVia = []string{
	"ec2.*.amazonaws.com", "rds.*.amazonaws.com", "s3.*.amazonaws.com", "lambda.*.amazonaws.com",
	"ecr.*.amazonaws.com", "eks.*.amazonaws.com", "ssm.*.amazonaws.com",
}

var kmsUse = []string{"kms:Decrypt", "kms:Encrypt", "kms:GenerateDataKey*", "kms:ReEncrypt*", "kms:CreateGrant", "kms:DescribeKey"}

// never is refused to every agent at every level, by the boundary.
var never = []string{
	// IAM writes and passing roles.
	"iam:Add*", "iam:Attach*", "iam:Change*", "iam:Create*", "iam:Deactivate*", "iam:Delete*", "iam:Detach*",
	"iam:Enable*", "iam:Pass*", "iam:Put*", "iam:Remove*", "iam:Reset*", "iam:Resync*", "iam:Set*", "iam:Tag*",
	"iam:Untag*", "iam:Update*", "iam:Upload*",
	// Anything that mints or chains to another credential.
	"sts:AssumeRole", "sts:AssumeRoleWithSAML", "sts:AssumeRoleWithWebIdentity", "sts:AssumeRoot",
	"sts:GetFederationToken", "sts:GetSessionToken", "sts:GetServiceBearerToken", "sts:SetSourceIdentity",
	"sts:TagSession", "ecr:GetAuthorizationToken", "ecr-public:GetAuthorizationToken", "rds-db:connect",
	"ec2:GetPasswordData", "acm:ExportCertificate",
	// Secret values and key management.
	"secretsmanager:GetSecretValue", "secretsmanager:BatchGetSecretValue",
	"kms:CreateAlias", "kms:CreateCustomKeyStore", "kms:CreateKey", "kms:Delete*", "kms:Disable*", "kms:Enable*",
	"kms:Import*", "kms:Put*", "kms:ReplicateKey", "kms:RetireGrant", "kms:RevokeGrant", "kms:ScheduleKeyDeletion",
	"kms:CancelKeyDeletion", "kms:Update*", "kms:RotateKeyOnDemand",
	// Billing, cost, the organization and the account.
	"aws-portal:*", "billing:*", "ce:*", "cur:*", "budgets:*", "bcm-data-exports:*", "payments:*", "tax:*",
	"invoicing:*", "savingsplans:*", "organizations:*", "account:*",
	// In-cluster admin, which reaches every pod's identity.
	"eks:CreateAccessEntry", "eks:UpdateAccessEntry", "eks:AssociateAccessPolicy", "eks:CreatePodIdentityAssociation",
	"eks:UpdatePodIdentityAssociation",
	// The audit trail.
	"cloudtrail:Create*", "cloudtrail:Delete*", "cloudtrail:Put*", "cloudtrail:Stop*", "cloudtrail:Update*",
}

// gated acts as a workload's own identity: a shell or command on an instance,
// new code in a function, a command in a task. Allowed only on resources the
// owner tagged so.
var gated = []string{
	"ssm:StartSession", "ssm:SendCommand", "ec2-instance-connect:SendSSHPublicKey",
	"ec2-instance-connect:SendSerialConsoleSSHPublicKey", "ecs:ExecuteCommand", "ecs:RunTask", "ecs:StartTask",
	"lambda:UpdateFunctionCode", "lambda:UpdateFunctionConfiguration",
}

var gatedResources = []string{
	"arn:{partition}:ec2:*:*:instance/*", "arn:{partition}:ecs:*:*:cluster/*",
	"arn:{partition}:ecs:*:*:task-definition/*", "arn:{partition}:lambda:*:*:function:*",
}

var tagWrites = []string{
	"ec2:CreateTags", "ec2:DeleteTags", "ssm:AddTagsToResource", "ssm:RemoveTagsFromResource",
	"ecs:TagResource", "ecs:UntagResource", "lambda:TagResource", "lambda:UntagResource",
}

// globalActions are answered from us-east-1 whatever region an agent works in.
var globalActions = []string{
	"iam:*", "sts:*", "cloudfront:*", "route53:*", "health:*", "s3:ListAllMyBuckets", "s3:GetAccountPublicAccessBlock",
	"s3:GetBucketLocation",
}

// stackPolicies are the managed policies of the stack: what each may do, and the most that any
// agent may.
func stackPolicies(regions []string) map[string]obj {
	return map[string]obj{
		boundaryPolicy: boundary(regions),
		readPolicy:     document(statement("CrewletRead", "Allow", readActions)),
		operatePolicy: document(
			statement("CrewletOperate", "Allow", operateActions),
			when(statement("CrewletOperateObjectKeys", "Allow", []string{"kms:Decrypt", "kms:GenerateDataKey"}), "StringLike", "kms:ViaService", "s3.*.amazonaws.com")),
		adminPolicy: document(
			statement("CrewletAdminister", "Allow", administerServices),
			when(statement("CrewletAdministerServiceKeys", "Allow", kmsUse), "StringLike", "kms:ViaService", administerKMSVia...)),
		iamReadPolicy: document(statement("CrewletIAMRead", "Allow", []string{"iam:Get*", "iam:List*"})),
	}
}

// boundary is the most that any agent can ever do: the services that the levels name, less
// what is never given, what only a tag of the owner's opens, and every other Region.
func boundary(regions []string) obj {
	services := append(slices.Clone(administerServices), "cloudtrail:LookupEvents", "cloudtrail:Describe*", "cloudtrail:Get*", "cloudtrail:List*",
		"tag:Get*", "health:Describe*", "kms:Describe*", "kms:List*", "iam:Get*", "iam:List*")
	// Systems Manager has a key of its own for a tag. Both have to be without the owner's value
	// for the refusal, so either one lifts it.
	byTag := func(s obj) obj { return when(s, "StringNotEquals", "aws:ResourceTag/"+gateTag, gateValue) }
	return document(
		statement("CrewletServices", "Allow", services),
		when(statement("ServiceKeys", "Allow", kmsUse), "StringLike", "kms:ViaService", administerKMSVia...),
		statement("Never", "Deny", never),
		when(statement("NeverDirectKeyUse", "Deny", []string{"kms:Decrypt", "kms:ReEncrypt*", "kms:CreateGrant", "kms:Sign", "kms:GenerateMac"}), "Null", "kms:ViaService", "true"),
		when(statement("NeverSecretsThroughKeys", "Deny", []string{"kms:Decrypt"}), "StringLike", "kms:ViaService", "ssm.*.amazonaws.com", "secretsmanager.*.amazonaws.com"),
		when(statement("ProtectCrewletTags", "Deny", tagWrites), "ForAnyValue:StringLike", "aws:TagKeys", "crewlet:*"),
		when(byTag(statement("GateActingAsAWorkload", "Deny", gated, gatedResources...)), "StringNotEquals", "ssm:resourceTag/"+gateTag, gateValue),
		byTag(when(statement("GateUserDataOnRoleInstances", "Deny", []string{"ec2:ModifyInstanceAttribute"}, "arn:{partition}:ec2:*:*:instance/*"), "Null", "ec2:InstanceProfile", "false")),
		when(obj{"Sid": "OnlyAllowedRegions", "Effect": "Deny", "NotAction": globalActions, "Resource": []string{"*"}}, "StringNotEquals", "aws:RequestedRegion", regions...),
	)
}

// provisionerMay is what makes and changes the agents' roles: only inside the boundary, and
// with nothing but the levels' policies and AWS's own, which the boundary holds as well. IT
// CAN BECOME NO AGENT: only the broker can.
func provisionerMay() obj {
	var levels []string
	for _, l := range levelPolicies {
		levels = append(levels, policyARN+l.policy)
	}
	levels = append(levels, policyARN+iamReadPolicy, denyAllARN)
	attach := []string{"iam:AttachRolePolicy", "iam:DetachRolePolicy"}
	inside := func(s obj) obj { return when(s, "ArnEquals", "iam:PermissionsBoundary", policyARN+boundaryPolicy) }
	return document(
		inside(statement("CreateSeatRolesWithTheBoundary", "Allow", []string{"iam:CreateRole"}, agentRolesARN)),
		when(inside(statement("AttachOnlyLevels", "Allow", attach, agentRolesARN)), "ArnEquals", "iam:PolicyARN", levels...),
		when(inside(statement("AttachAWSManagedGrants", "Allow", attach, agentRolesARN)), "ArnLike", "iam:PolicyARN", awsPoliciesARN+"*"),
		statement("ListAWSManagedPolicies", "Allow", []string{"iam:ListPolicies"}),
		statement("TagAndDeleteSeatRoles", "Allow", []string{"iam:TagRole", "iam:DeleteRole"}, agentRolesARN),
		statement("ReadCrewletRoles", "Allow", []string{"iam:GetRole", "iam:GetRolePolicy", "iam:ListAttachedRolePolicies", "iam:ListRolePolicies"}, roleARN+"*"),
		statement("ReadCrewletPolicies", "Allow", []string{"iam:GetPolicy", "iam:GetPolicyVersion"}, policyARN+"*"),
		statement("ListAndCount", "Allow", []string{"iam:ListRoles", "iam:GetAccountSummary"}),
		statement("NeverWidenOrEscape", "Deny", []string{
			"iam:CreatePolicy", "iam:CreatePolicyVersion", "iam:DeletePolicy", "iam:DeletePolicyVersion", "iam:SetDefaultPolicyVersion",
			"iam:PutRolePermissionsBoundary", "iam:DeleteRolePermissionsBoundary", "iam:PutRolePolicy", "iam:DeleteRolePolicy", "iam:UpdateAssumeRolePolicy",
			"iam:PassRole", "iam:CreateUser", "iam:CreateAccessKey", "iam:CreateLoginProfile", "iam:UpdateLoginProfile", "iam:CreateServiceSpecificCredential",
			"iam:UploadSSHPublicKey", "iam:UploadSigningCertificate", "iam:CreateOpenIDConnectProvider", "iam:CreateSAMLProvider", "sts:GetFederationToken"}),
		statement("NeverTouchItselfOrTheBroker", "Deny", append(attach, "iam:DeleteRole", "iam:TagRole", "iam:UntagRole", "iam:UpdateRole", "iam:UpdateRoleDescription"),
			provisionerARN, brokerARN, atlasARN),
	)
}

// brokerMay is to become an agent's role, and nothing else.
func brokerMay() obj {
	become := []string{"sts:AssumeRole", "sts:SetSourceIdentity", "sts:TagSession"}
	return document(
		statement("BecomeSeats", "Allow", become, agentRolesARN),
		obj{"Sid": "NothingElse", "Effect": "Deny", "NotAction": become, "Resource": []string{"*"}},
		obj{"Sid": "OnlySeats", "Effect": "Deny", "Action": become, "NotResource": []string{agentRolesARN}},
	)
}

// atlasMay is its listings. ALL ELSE IS REFUSED, so that a policy somebody attaches to the
// role by hand adds nothing.
func atlasMay() obj {
	return document(
		statement("CrewletAtlasRead", "Allow", atlasActions),
		obj{"Sid": "NothingElse", "Effect": "Deny", "NotAction": atlasActions, "Resource": []string{"*"}},
	)
}

// trusts lets a session in that Roles Anywhere made for a certificate of the company's
// authority, through its trust anchor, whose name is one of these. A profile holds no name
// to anything, so this is where it is looked at.
func trusts(issuer, op, name string) obj {
	s := obj{"Effect": "Allow", "Principal": obj{"Service": "rolesanywhere.amazonaws.com"}, "Action": []string{"sts:AssumeRole", "sts:TagSession", "sts:SetSourceIdentity"}}
	when(s, "ArnEquals", "aws:SourceArn", "{anchor}")
	when(s, "StringEquals", "aws:PrincipalTag/x509Issuer/CN", issuer)
	when(s, op, "aws:PrincipalTag/x509Subject/CN", name)
	return document(s)
}

// stackRole is a role of the stack: whom it lets in, by the certificate's name, and what it
// may do.
type stackRole struct {
	op, name string
	may      obj
}

func (r stackRole) trust(issuer string) obj { return trusts(issuer, r.op, r.name) }

func stackRoles() map[string]stackRole {
	return map[string]stackRole{
		provisionerRole: {"StringEquals", provisionerRole, provisionerMay()},
		brokerRole:      {"StringLike", agentsName + "*", brokerMay()},
		atlasRole:       {"StringEquals", atlasRole, atlasMay()},
	}
}

// agentTrust lets only the broker become an agent, and only in a session that says whose it
// is: Roles Anywhere writes the certificate's name there, and nobody can write another.
func agentTrust(short string) obj {
	s := obj{"Sid": "CrewletBroker", "Effect": "Allow", "Principal": obj{"AWS": brokerARN}, "Action": []string{"sts:AssumeRole", "sts:SetSourceIdentity", "sts:TagSession"}}
	return document(when(s, "StringEquals", "aws:SourceIdentity", "CN="+agentsName+short))
}

// each is v with f done to every text in it.
func each(v any, f func(string) any) any {
	switch v := v.(type) {
	case string:
		return f(v)
	case []string:
		return over(v, func(s string) any { return f(s) })
	case []obj:
		return over(v, func(o obj) any { return each(o, f) })
	case []any:
		return over(v, func(one any) any { return each(one, f) })
	case obj:
		out := obj{}
		for key, one := range v {
			out[key] = each(one, f)
		}
		return out
	}
	return v
}

func over[T any](all []T, f func(T) any) []any {
	out := make([]any, len(all))
	for i, one := range all {
		out[i] = f(one)
	}
	return out
}

// of is a document with the account's values in it.
func (a account) of(policy obj) any {
	names := a.names()
	return each(policy, func(s string) any { return names.Replace(s) })
}

func compact(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // which no document written here does
	}
	return string(b)
}

// size is a document's as IAM counts it.
func size(v any) int {
	return len(strings.ReplaceAll(compact(v), " ", ""))
}

// comparable is a document as two are compared: every value a sorted list, and the statements
// in an order.
func comparable(text string) ([]string, error) {
	var d struct{ Statement any }
	if err := json.Unmarshal([]byte(text), &d); err != nil {
		return nil, err
	}
	all, isList := d.Statement.([]any)
	if !isList {
		all = []any{d.Statement}
	}
	out := make([]string, len(all))
	for i, s := range all {
		out[i] = compact(listed(s))
	}
	slices.Sort(out)
	return out, nil
}

// listed is v with each text in it a list of one, and each list sorted.
func listed(v any) any {
	switch v := v.(type) {
	case obj:
		out := obj{}
		for key, one := range v {
			if out[key] = listed(one); key == "Sid" || key == "Effect" {
				out[key] = one
			}
		}
		return out
	case []any:
		out := make([]string, len(v))
		for i, one := range v {
			out[i] = fmt.Sprint(one)
		}
		slices.Sort(out)
		return out
	}
	return []string{fmt.Sprint(v)}
}

// differs is how a document that the account has is not the one written here, and empty where
// it is. IAM answers one with its characters escaped as in an address.
func differs(stored string, want any) string {
	if plain, err := url.PathUnescape(stored); err == nil && strings.HasPrefix(strings.TrimLeftFunc(plain, unicode.IsSpace), "{") {
		stored = plain
	}
	has, err := comparable(stored)
	if err != nil {
		return "it is no JSON"
	}
	wants, err := comparable(compact(want))
	if err != nil {
		return "it can't be compared" // which no document written here comes to
	}
	for _, s := range wants {
		if !slices.Contains(has, s) {
			var is struct{ Sid string }
			_ = json.Unmarshal([]byte(s), &is)
			return "its statement " + cmp.Or(is.Sid, "about who may use it") + " is missing or was changed"
		}
	}
	if len(has) != len(wants) {
		return "it has a statement more"
	}
	return ""
}
