package moduletest_test

import (
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// THE KIT TAKES NO CHECK AND NO PART OF THE ATLAS THAT THE ENGINE WOULD NOT. A module whose
// tests are green is not to be refused when it is packed.
func TestAKeyThatTheEngineNeeds(t *testing.T) {
	for name, c := range map[string]struct{ old, now, want string }{
		"who may read a part":     {"      needs: Its key may read servers\n", "", "atlas.parts.servers needs needs"},
		"a part's name":           {"      label: Host names\n", "", "atlas.parts.names needs label"},
		"who reads a part":        {"      by: program\n      does: dns\n", "", "atlas.parts.names needs by"},
		"what a part holds":       {"      holds: {kind: hostname}\n", "", "atlas.parts.names needs holds"},
		"a part that is empty":    {"  parts:\n", "  parts:\n    disks:\n", "atlas.parts.disks needs by"},
		"what a check is about":   {"    about: The state of an image as it is built for a server.\n", "", "checks.build needs about"},
		"who may make a check":    {"    needs: Its key may read builds\n", "", "checks.build needs needs"},
		"what a check reads":      {"    fields: [state, digest]\n", "", "checks.build needs fields"},
		"a check that is empty":   {"checks:\n", "checks:\n  attic:\n", "checks.attic needs about"},
		"a check without a thing": {"      server: {from: {atlas: host}}\n      image: {shape: {pattern: \"[a-z]+\", says: the image's name}, optional: true}\n", "", "checks.build needs args"},
		"what the company named": {"      server: {from: {atlas: host}}\n", "",
			"checks.build asks about nothing the company named: one argument that is not optional needs from"},
		"what the company named, left out": {"{from: {atlas: host}}", "{from: {atlas: host}, optional: true}",
			"checks.build asks about nothing the company named: one argument that is not optional needs from"},
		"an argument of anything": {"{from: {atlas: host}}", "{}",
			"checks.build has an argument server, which needs one of from, where the company named what it may be, and shape"},
		"an argument of two kinds": {"{from: {atlas: host}}", "{from: {setting: site}, shape: {pattern: a, says: a}}",
			"checks.build has an argument server, which needs one of from, where the company named what it may be, and shape"},
		"who says that it may": {"    holds: {by: program}\n", "",
			"checks.build needs holds, which says whether the credential may make it: there is no company.check that would"},
		"a request says that it may": {"    holds: {by: program}\n", "    holds: {get: https://api.rack.example.com/v1/builds}\n",
			`the program has Checks["build"].Holds, and checks.build.holds is not by: program`},
		"an argument from a setting": {"{from: {atlas: host}}", "{from: {setting: site}}", ""},
		"nothing is wrong":           {"", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			at := definedFrom(t, rack, c.old, c.now)
			failed := make(chan string, 1)
			go func() {
				defer close(failed)
				moduletest.New(&fatal{TB: t, said: failed}, at, idle(), nil)
			}()
			if said := strings.TrimPrefix(<-failed, at+": "); said != c.want {
				t.Errorf("it says\n%s\nwant\n%s", said, c.want)
			}
		})
	}
}

// A check that says nothing of who may make it is made where the company's own check is good.
func TestTheCompanysCheckSpeaksForItsChecks(t *testing.T) {
	at := definedFrom(t, rack, "    holds: {by: program}\n", "")
	at = definedFrom(t, at, "\ncompany:\n", "\ncompany:\n  check: {get: https://api.rack.example.com/v1/me}\n")
	p := idle()
	p.Checks["build"] = module.Check{Read: p.Checks["build"].Read}
	moduletest.New(t, at, p, nil)
}
