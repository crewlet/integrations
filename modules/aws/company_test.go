package main

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// WHAT THE SCRIPT MAKES PASSES THE TEST, with nothing changed: one source writes both.
func TestTheStackThatTheScriptMakesPassesTheTest(t *testing.T) {
	for name, with := range map[string]module.Values{
		"as it comes":    {},
		"with the atlas": {"atlas_read": true},
		"with much":      {"atlas_read": true, "iam_read": true, "regions": []string{"eu-west-1", "eu-central-1", "us-east-1"}},
	} {
		a := newAmazon(t)
		got, err := connected(t, a, with).Company(true)
		if err != nil || len(got.Found) > 0 {
			t.Fatalf("%s: %+v, %v", name, got.Found, err)
		}
		if want := []module.Fact{{Label: "Account", Value: accountID}, {Label: "Signs in as", Value: "crewlet-acme-provisioner"}, {Label: "IAM roles", Value: map[bool]string{false: "2 of 1000", true: "3 of 1000"}[with.On("atlas_read")]}}; !slices.Equal(got.Facts, want) {
			t.Errorf("%s: it says %+v, want %+v", name, got.Facts, want)
		}
		// Each certificate was tried on what it must not open.
		wants := []string{"seat-test-split crewlet-acme-provisioner", "provisioner crewlet-acme-broker"}
		if with.On("atlas_read") {
			wants = append(wants, "atlas crewlet-acme-provisioner", "atlas crewlet-acme-broker", "provisioner crewlet-acme-atlas", "seat-test-split crewlet-acme-atlas")
		}
		for _, want := range wants {
			if !slices.Contains(a.asked, want) {
				t.Errorf("%s: %q was not tried: %q", name, want, a.asked)
			}
		}
		if changed := slices.DeleteFunc(a.did(0), func(s string) bool { return strings.Contains(s, " crewlet-") }); len(changed) > 0 {
			t.Errorf("%s: the test did %q", name, changed)
		}
	}
}

// ANY CHANGE BY HAND IS SEEN, and what it is about is said.
func TestAStackThatWasChangedIsRefused(t *testing.T) {
	policy := func(name string) string {
		return "arn:aws:iam::" + accountID + ":policy/crewlet/acme/crewlet-acme-" + name
	}
	edit := func(of map[string]string, key, old, new string) {
		if !strings.Contains(of[key], old) {
			t.Fatalf("%s has no %s", key, old)
		}
		of[key] = strings.Replace(of[key], old, new, 1)
	}
	trust := func(a *amazon, role, old, new string) {
		r := a.roles["crewlet-acme-"+role]
		if !strings.Contains(r.trust, old) {
			t.Fatalf("%s has no %s", role, old)
		}
		r.trust = strings.Replace(r.trust, old, new, 1)
	}
	for want, change := range map[string]func(*amazon){
		"crewlet-acme-seat-boundary: its statement Never is missing or was changed": func(a *amazon) { edit(a.policies, policy("seat-boundary"), `"iam:Pass*",`, "") },
		"crewlet-acme-level-read: it has a statement more": func(a *amazon) {
			edit(a.policies, policy("level-read"), `"Statement":[`, `"Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"},`)
		},
		"crewlet-acme-level-operate: it is missing":                                     func(a *amazon) { delete(a.policies, policy("level-operate")) },
		"crewlet-acme-level-iam-read: it is no JSON":                                    func(a *amazon) { a.policies[policy("level-iam-read")] = "none" },
		"crewlet-acme-broker: it is missing":                                            func(a *amazon) { delete(a.roles, "crewlet-acme-broker") },
		"crewlet-acme-broker: in who may use it, its statement about who may use it is": func(a *amazon) { trust(a, "broker", "crewlet-acme-seat-*", "crewlet-acme-*") },
		"crewlet-acme-provisioner: in what it may do, its statement NeverWidenOrEscape ": func(a *amazon) {
			edit(a.roles["crewlet-acme-provisioner"].inline, "crewlet-acme-provisioner", `"iam:PassRole",`, "")
		},
		"crewlet-acme-provisioner: it has other policies than its own one": func(a *amazon) { a.roles["crewlet-acme-provisioner"].inline["more"] = `{"Statement":[]}` },
		"crewlet-acme-broker: it has other policies than its own one": func(a *amazon) {
			a.roles["crewlet-acme-broker"].attached = []string{"arn:aws:iam::aws:policy/AdministratorAccess"}
		},
	} {
		a := newAmazon(t)
		engine := connected(t, a, nil)
		change(a)
		_, err := engine.Company(true)
		if r := refusal(err); r == nil || !strings.Contains(r.Said, want) || !strings.HasPrefix(r.Remedy, scriptAgain[:len("Run the setup script again")]) {
			t.Errorf("it says %v, want %q", err, want)
		}
	}
	for version, want := range map[string]string{"0": "it has 0, and 1 is needed", "": "The stack says no version"} {
		a := newAmazon(t)
		engine := connected(t, a, nil)
		if a.roles["crewlet-acme-provisioner"].tags[versionTag] = version; version == "" {
			delete(a.roles["crewlet-acme-provisioner"].tags, versionTag)
		}
		if _, err := engine.Company(true); refusal(err) == nil || !strings.Contains(refusal(err).Said, want) {
			t.Errorf("the version %q: %v", version, err)
		}
	}
}

// THE ORDER IN WHICH AWS KEEPS A DOCUMENT, and one value written as a list of one, are no
// change.
func TestAPolicyIsComparedByWhatItSays(t *testing.T) {
	want := document(statement("A", "Allow", []string{"s3:Get*", "s3:List*"}), when(statement("B", "Deny", []string{"s3:Put*"}, "x"), "Bool", "k", "true"))
	for stored, differ := range map[string]string{
		`{"Statement":[{"Sid":"B","Effect":"Deny","Resource":"x","Action":"s3:Put*","Condition":{"Bool":{"k":true}}},{"Effect":"Allow","Sid":"A","Action":["s3:List*","s3:Get*"],"Resource":["*"]}]}`: "",
		`%7B%22Statement%22%3A%5B%5D%7D`: "its statement A is missing or was changed",
		`{"Statement":[{"Sid":"A","Effect":"Deny","Action":["s3:List*","s3:Get*"],"Resource":["*"]},{"Sid":"B","Effect":"Deny","Resource":"x","Action":"s3:Put*","Condition":{"Bool":{"k":"true"}}}]}`:        "its statement A is missing or was changed",
		`{"Statement":[{"Sid":"A","Effect":"Allow","Action":["s3:List*","s3:Get*"],"Resource":"*"},{"Sid":"B","Effect":"Deny","Resource":"x","Action":"s3:Put*","Condition":{"StringEquals":{"k":"true"}}}]}`: "its statement B is missing or was changed",
		`{"Statement":[{"Sid":"A","Effect":"Allow","NotAction":["s3:List*","s3:Get*"],"Resource":"*"},{"Sid":"B","Effect":"Deny","Resource":"x","Action":"s3:Put*","Condition":{"Bool":{"k":"true"}}}]}`:      "its statement A is missing or was changed",
		`[1]`: "it is no JSON",
	} {
		if got := differs(stored, want); got != differ {
			t.Errorf("%s: %q, want %q", stored, got, differ)
		}
	}
}

// A TRUST THAT IS TOO WIDE IS FOUND BY TRYING IT, whatever its words say.
func TestACertificateThatOpensAnothersRoleIsRefused(t *testing.T) {
	for want, open := range map[string]struct{ role, name string }{
		"an agent's certificate opens the provisioner":    {"provisioner", "*"},
		"the provisioner's certificate opens the broker":  {"broker", "*"},
		"the atlas's certificate opens the broker":        {"broker", "crewlet-acme-[as]*"},
		"the atlas's certificate opens the provisioner":   {"provisioner", "crewlet-acme-[ap]*"},
		"the provisioner's certificate opens the atlas's": {"atlas", "crewlet-acme-[ap]*"},
		"an agent's certificate opens the atlas's role":   {"atlas", "crewlet-acme-[as]*"},
	} {
		a := newAmazon(t)
		engine := connected(t, a, module.Values{"atlas_read": true})
		a.opens = map[string]string{"crewlet-acme-" + open.role: open.name}
		if _, err := engine.Company(true); refusal(err) == nil || !strings.Contains(refusal(err).Said, want) {
			t.Errorf("%v, want %s", err, want)
		}
	}
}

// WHAT KEEPS THE ATLAS FROM READING REFUSES NO AGENT.
func TestTheAtlassRoleIsNoReasonToRefuse(t *testing.T) {
	for want, change := range map[string]func(*amazon, module.Values){
		"The stack's output has no role for the atlas.": func(_ *amazon, v module.Values) {
			v["stack"] = v.Text("stack")[:strings.LastIndexByte(v.Text("stack"), ',')]
		},
		"The role crewlet-acme-atlas is missing.":         func(a *amazon, _ module.Values) { delete(a.roles, "crewlet-acme-atlas") },
		"The atlas's role is not the one that the script": func(a *amazon, _ module.Values) { a.roles["crewlet-acme-atlas"].inline["more"] = "{}" },
	} {
		a := newAmazon(t)
		engine := connected(t, a, module.Values{"atlas_read": true})
		change(a, engine.Given)
		got, err := engine.Company(true)
		if err != nil || len(got.Found) != 1 || got.Found[0].Kind != module.CoveragePartial || !strings.HasPrefix(got.Found[0].Said, want) {
			t.Errorf("%+v, %v; want %q", got.Found, err, want)
		}
	}
	a := newAmazon(t)
	a.quota = 21
	if got, err := connected(t, a, nil).Company(true); err != nil || len(got.Found) != 1 || !strings.Contains(got.Found[0].Said, "2 of the 21 IAM roles") {
		t.Errorf("with few roles left: %+v, %v", got.Found, err)
	}
	a = newAmazon(t)
	engine := connected(t, a, nil)
	a.answers["GetAccountSummary"] = answer{status: http.StatusForbidden, code: "AccessDenied", said: "No."}
	if got, err := engine.Company(true); err != nil || len(got.Found) > 0 || len(got.Facts) != 2 {
		t.Errorf("where the count is refused: %+v, %v", got, err)
	}
}

func TestAnOutputOfSomethingElseIsRefused(t *testing.T) {
	for want, change := range map[string]func(string) string{
		"This is the output of a stack in eu-west-1, and the home Region is eu-central-1.": func(s string) string { return strings.ReplaceAll(s, home, "eu-west-1") },
		"not all of Roles Anywhere in one account and Region":                              func(s string) string { return strings.Replace(s, "profile/provisioner", "x/provisioner", 1) },
		"not all of Roles Anywhere in one account and Region.": func(s string) string {
			return strings.Replace(s, accountID+":profile/broker", "210987654321:profile/broker", 1)
		},
	} {
		a := newAmazon(t)
		engine := connected(t, a, nil)
		engine.Given["stack"] = change(engine.Given.Text("stack"))
		before := len(a.asked)
		if _, err := engine.Company(true); refusal(err) == nil || !strings.Contains(refusal(err).Said, want) || len(a.asked) > before {
			t.Errorf("%v after %q, want %s", err, a.asked[before:], want)
		}
	}
	a := newAmazon(t)
	engine := connected(t, a, nil)
	a.answers["GetPolicy"] = answer{status: http.StatusForbidden, code: "InvalidClientTokenId", said: "The security token is invalid."}
	if _, err := engine.Company(true); refusal(err) == nil || !strings.HasPrefix(refusal(err).Said, "AWS did not let Crewlet sign in: The security token is invalid.") {
		t.Errorf("a session that ended: %v", err)
	}
	a.answers["GetPolicy"] = answer{status: http.StatusInternalServerError, code: "ServiceFailure", said: "Later."}
	if _, err := engine.Company(true); err == nil || refusal(err) != nil {
		t.Errorf("an answer that says nothing of the stack: %v", err)
	}
}

// THE SCRIPT IS ONE A PERSON READS, with nothing of the key in it.
func TestTheScript(t *testing.T) {
	a := newAmazon(t)
	engine := connected(t, a, module.Values{"regions": []string{"us-east-1", "eu-west-1", "us-east-1"}})
	plain, err := engine.Draw("stack")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# Agents may work in eu-west-1, us-east-1.\n", "cat > crewlet-acme.json <<'CREWLET_TEMPLATE_EOF'\n{\n", "-----BEGIN CERTIFICATE-----",
		"aws cloudformation deploy --region eu-central-1 --stack-name crewlet-acme --template-file crewlet-acme.json --capabilities CAPABILITY_NAMED_IAM --no-fail-on-empty-changeset\n",
		`--query "Stacks[0].Outputs[?OutputKey=='CrewletConnection'].OutputValue" --output text` + "\n"} {
		if !strings.Contains(plain.Text, want) {
			t.Errorf("the script has no %q:\n%s", want, plain.Text)
		}
	}
	// The provisioner's policy names the role, which it may never change, whether it is there or not.
	if strings.Contains(plain.Text, `"AtlasRole"`) || strings.Contains(plain.Text, "for the atlas") || strings.Contains(plain.Text, "PRIVATE") {
		t.Error("the script has the atlas's role, or the key")
	}
	for _, line := range strings.Split(plain.Text, "\n") {
		if len(line) > 1024 {
			t.Errorf("a line of %d characters, which a terminal breaks: %.80s", len(line), line)
		}
	}
	delete(engine.Given, "stack")
	for _, missing := range []string{"slug", "home_region"} {
		had := engine.Given[missing]
		delete(engine.Given, missing)
		if _, err := engine.Draw("stack"); refusal(err) == nil {
			t.Errorf("without %s it writes one: %v", missing, err)
		}
		engine.Given[missing] = had
	}
	var many []string
	for i := range 90 {
		many = append(many, "xx-somewhere"+strings.Repeat("r", i)+"-1")
	}
	engine.Given["regions"] = many
	if _, err := engine.Draw("stack"); refusal(err) == nil || !strings.Contains(refusal(err).Said, "more Regions than one policy") {
		t.Errorf("with ninety Regions: %v", err)
	}
	delete(engine.Given, "regions")
	engine.Given["home_region"] = "us-gov-east-1"
	gov, err := engine.Draw("stack")
	if err != nil || !strings.Contains(gov.Text, "# Agents may work in us-gov-east-1, us-gov-west-1.") {
		t.Errorf("in GovCloud: %.200s, %v", gov.Text, err)
	}
}
