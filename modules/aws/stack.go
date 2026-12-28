package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// A company's account is set up by one CloudFormation stack. It is written for the company,
// with the certificate, the Regions and the names in it, so it has no parameters, and a person
// runs one script for it.

const (
	// stackVersion is written on the stack's roles, so that the test can say that an account has
	// an older one. RAISE IT with any change to what the stack makes.
	stackVersion = "1"
	versionTag   = "crewlet:stack-version"

	// The output that the script prints: what the sign-in needs, joined by commas.
	stackOutput = "CrewletConnection"

	// The most bytes of a template that CloudFormation takes without a bucket.
	aTemplate = 51200

	// signedIn is how long, in seconds, a sign-in with a certificate lasts.
	signedIn = 3600
)

// draw writes the script that makes the stack, or brings it up to date.
func draw(_ context.Context, _ *module.Run, q module.DrawQuestion) (module.DrawAnswer, error) {
	c := q.Company
	if !c.Has("slug") || !c.Has("home_region") {
		return module.DrawAnswer{}, &module.Refused{Said: "The script has the short name and the home Region in it.", Remedy: "Type the one and choose the other"}
	}
	issuer, err := issuerOf(c.Text("authority.certificate"))
	if err != nil {
		return module.DrawAnswer{}, err
	}
	s := stack{slug: c.Text("slug"), certificate: c.Text("authority.certificate"), issuer: issuer, regions: regionsOf(c), atlas: c.On("atlas_read")}
	if n := size(each(boundary(s.regions), func(text string) any { return s.longest(text) })); n > aPolicy {
		return module.DrawAnswer{}, &module.Refused{Said: "These are more Regions than one policy of AWS's holds.", Remedy: "List fewer of them"}
	}
	template, err := s.template()
	if err != nil {
		return module.DrawAnswer{}, err
	}
	return module.DrawAnswer{Text: s.script(c.Text("home_region"), template)}, nil
}

// regionsOf is where the agents of the company may work.
func regionsOf(c module.Values) []string {
	if all := c.List("regions"); len(all) > 0 {
		return tidy(all)
	}
	return tidy([]string{c.Text("home_region"), c.Text("home_region.global")})
}

// issuerOf is the name of the company's certificate authority, which every certificate that it
// vouches for has as its issuer's.
func issuerOf(certificate string) (string, error) {
	block, _ := pem.Decode([]byte(certificate))
	if block == nil {
		return "", errors.New("the certificate of the company's authority is not in PEM")
	}
	is, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("reading the certificate of the company's authority: %w", err)
	}
	return is.Subject.CommonName, nil
}

// stack is what a company's stack is written from.
type stack struct {
	slug, certificate, issuer string
	regions                   []string
	atlas                     bool
}

func (s stack) name(text string) string { return strings.ReplaceAll(text, "{company}", s.slug) }

// longest is a text of a policy at its longest in any account, as IAM counts it.
func (s stack) longest(text string) string {
	return strings.NewReplacer("{company}", s.slug, "{partition}", "aws-us-gov", "{account}", "000000000000").Replace(text)
}

// value is a text of a policy for the template, in which CloudFormation fills in the account's
// own values. No policy has a variable of IAM's, which would need escaping here.
func (s stack) value(text string) any {
	text = s.name(text)
	filled := strings.NewReplacer("{partition}", "${AWS::Partition}", "{account}", "${AWS::AccountId}", "{anchor}", "${TrustAnchor.TrustAnchorArn}").Replace(text)
	if filled == text {
		return text
	}
	return obj{"Fn::Sub": filled}
}

func attribute(of, name string) obj { return obj{"Fn::GetAtt": []string{of, name}} }

func (s stack) template() (string, error) {
	tags := []obj{{"Key": "crewlet:managed-by", "Value": "crewlet"}, {"Key": "crewlet:company", "Value": s.slug}, {"Key": versionTag, "Value": stackVersion}}
	resources := obj{"TrustAnchor": obj{"Type": "AWS::RolesAnywhere::TrustAnchor", "Properties": obj{
		"Name": s.name("crewlet-{company}"), "Enabled": true, "Tags": tags,
		"Source": obj{"SourceType": "CERTIFICATE_BUNDLE", "SourceData": obj{"X509CertificateData": s.certificate}},
	}}}
	policies := stackPolicies(s.regions)
	for as, of := range map[string]struct{ name, about string }{
		"SeatBoundary":    {boundaryPolicy, "The most any Crewlet agent can do, at any level."},
		"LevelRead":       {readPolicy, "Crewlet Read: settings, metrics, logs and the audit trail."},
		"LevelOperate":    {operatePolicy, "Crewlet Operate: restart, scale and run what exists."},
		"LevelAdminister": {adminPolicy, "Crewlet Administer: can leave access behind that outlives the agent's session."},
		"LevelIamRead":    {iamReadPolicy, "Crewlet IAM read: the account's users, roles and policies."},
	} {
		resources[as] = obj{"Type": "AWS::IAM::ManagedPolicy", "Properties": obj{
			"ManagedPolicyName": s.name(of.name), "Path": s.name(rolesPath), "Description": of.about, "PolicyDocument": each(policies[of.name], s.value)}}
	}
	output := []any{attribute("TrustAnchor", "TrustAnchorArn")}
	roles := stackRoles()
	// ONE PROFILE FOR EACH ROLE: a profile lists the roles that a sign-in may ask for.
	add := func(as, name, profile, about string) {
		role := roles[name]
		resources[as+"Role"] = obj{"Type": "AWS::IAM::Role", "Properties": obj{
			"RoleName": s.name(name), "Path": s.name(rolesPath), "MaxSessionDuration": signedIn, "Description": about, "Tags": tags,
			"AssumeRolePolicyDocument": each(role.trust(s.issuer), s.value),
			"Policies":                 []obj{{"PolicyName": s.name(name), "PolicyDocument": each(role.may, s.value)}},
		}}
		resources[as+"Profile"] = obj{"Type": "AWS::RolesAnywhere::Profile", "Properties": obj{
			"Name": s.name(profile), "Enabled": true, "DurationSeconds": signedIn, "RoleArns": []any{attribute(as+"Role", "Arn")}, "Tags": tags}}
		output = append(output, attribute(as+"Profile", "ProfileArn"))
	}
	add("Provisioner", provisionerRole, provisionerRole, "Crewlet: makes and changes its agents' roles, only inside the boundary.")
	add("Broker", brokerRole, "crewlet-{company}-seats", "Crewlet: becomes one agent's role at a time, and can do nothing else.")
	if s.atlas {
		// Without it the next run of the script deletes both, and nothing else.
		add("Atlas", atlasRole, atlasRole, "Crewlet's atlas: lists what the account runs, and can do nothing else.")
	}
	var b bytes.Buffer
	to := json.NewEncoder(&b)
	to.SetEscapeHTML(false)
	to.SetIndent("", " ") // short lines, since a terminal can break one of 15 KB as it is pasted
	if err := to.Encode(obj{
		"AWSTemplateFormatVersion": "2010-09-09",
		"Description":              "Crewlet: whom the account trusts, the roles Crewlet signs in as, the agents' boundary and the policies of their levels.",
		"Resources":                resources,
		"Outputs":                  obj{stackOutput: obj{"Value": obj{"Fn::Join": []any{",", output}}}},
	}); err != nil {
		return "", err
	}
	if b.Len() > aTemplate {
		return "", fmt.Errorf("the template has %d bytes, and CloudFormation takes %d", b.Len(), aTemplate)
	}
	return b.String(), nil
}

// script writes the template to a file, makes or changes the stack of it, and prints the
// stack's output as its last line. The shape of each setting in it keeps it a plain word.
func (s stack) script(region, template string) string {
	const ends = "CREWLET_TEMPLATE_EOF"
	name := s.name("crewlet-{company}")
	var b strings.Builder
	fmt.Fprintf(&b, "# Agents may work in %s.\n", strings.Join(s.regions, ", "))
	if s.atlas {
		b.WriteString("# The stack has the role that lists what the account runs, for the atlas.\n")
	}
	fmt.Fprintf(&b, "cat > %s.json <<'%s'\n%s%s\n", name, ends, template, ends)
	fmt.Fprintf(&b, "aws cloudformation deploy --region %s --stack-name %s --template-file %s.json --capabilities CAPABILITY_NAMED_IAM --no-fail-on-empty-changeset\n", region, name, name)
	fmt.Fprintf(&b, "aws cloudformation describe-stacks --region %s --stack-name %s --query \"Stacks[0].Outputs[?OutputKey=='%s'].OutputValue\" --output text\n", region, name, stackOutput)
	return b.String()
}
