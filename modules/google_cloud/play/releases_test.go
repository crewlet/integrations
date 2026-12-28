package play

import (
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// shopping is Ada with a shop whose version 42 rolls out to one in ten, beside the 41 of everyone.
func shopping(t *testing.T) (*moduletest.Engine, *play) {
	t.Helper()
	e, g := working(t, "operate", shop)
	g.apps[shop]["tracks/production"] = track("production", built("completed", "41"),
		obj{"versionCodes": []any{"42"}, "status": "inProgress", "userFraction": 0.1, "name": "Winter", "releaseNotes": []any{obj{"language": "en-US", "text": "Snow"}, obj{"language": "de-DE", "text": "Schnee"}}})
	return e, g
}

// A HALT IS MADE AT ONCE, and takes nothing else off the track.
func TestARolloutIsHalted(t *testing.T) {
	e, g := shopping(t)
	args := map[string]any{"app": shop, "track": "production"}
	plan, err := e.Plan("ada", "halt_release", args)
	if err != nil || plan.Class != module.ClassOperate || plan.To != "halt 42 on production for "+shop {
		t.Fatalf("a halt is planned as %+v, %v", plan, err)
	}
	if f := plan.Changes[0].Fields; len(f) != 2 || f[0].Before != "inProgress" || f[0].After != "halted" || f[1].Before != "10% of users" {
		t.Errorf("an administrator would read %+v", f)
	}
	if did, err := e.Allow("ada", "halt_release", args); err != nil || outcomes(did) != "made made made" {
		t.Fatalf("a halt comes to %+v, %v", did, err)
	}
	all := releasesOf(g.apps[shop]["tracks/production"])
	if len(all) != 2 || inWords(all[0]) != "41 completed" || inWords(all[1]) != "42 halted for 10% of users" || all[1]["name"] != "Winter" || len(notesOf(all[1])) != 2 {
		t.Errorf("the track has %+v", all)
	}
	_, err = e.Plan("ada", "halt_release", args)
	growthtest.Refused(t, err, "No such release is rolling out")

	g.apps[shop]["tracks/production"] = track("production", built("inProgress", "42"), built("inProgress", "43"))
	_, err = e.Plan("ada", "halt_release", args)
	growthtest.Refused(t, err, "Say which one")
	if plan, err = e.Plan("ada", "halt_release", with(args, "version_codes", []any{"43"})); err != nil || plan.To != "halt 43 on production for "+shop {
		t.Errorf("one of two is planned as %+v, %v", plan, err)
	}
	_, err = e.Plan("ada", "halt_release", map[string]any{"app": shop, "track": "beta"})
	growthtest.Refused(t, err, "There is no track beta")
	_, err = e.Plan("ada", "halt_release", map[string]any{"app": theirs, "track": "production"})
	growthtest.Refused(t, err, "is not one of your apps")
}

// A RELEASE KEEPS WHAT THE CALL DOES NOT SAY, and an administrator reads what changes and what is
// on the track beside it.
func TestAReleaseGoesOut(t *testing.T) {
	e, g := shopping(t)
	args := map[string]any{"app": shop, "track": "production", "version_codes": []any{"42"}, "status": "inProgress", "user_fraction": 0.5, "release_notes": []any{"en-US=Snow and ice"}}
	plan, err := e.Plan("ada", "release", args)
	if err != nil || plan.Class != module.ClassPublic || plan.To != "release 42 on production to 50% of users for "+shop {
		t.Fatalf("it is planned as %+v, %v", plan, err)
	}
	if len(plan.Notes) != 1 || plan.Notes[0] != "On production now: 41 completed; 42 inProgress for 10% of users" {
		t.Errorf("beside it stands %q", plan.Notes)
	}
	var said []string
	for _, f := range plan.Changes[0].Fields {
		said = append(said, f.Name+": "+f.Before+" > "+f.After)
	}
	if got, want := strings.Join(said, "; "), "user_fraction: 10% of users > 50% of users; notes_1: Schnee > ; notes_2: Snow > Snow and ice"; got != want {
		t.Errorf("an administrator reads %s, want %s", got, want)
	}
	if did, err := e.Allow("ada", "release", args); err != nil || outcomes(did) != "made made made" {
		t.Fatalf("it comes to %+v, %v", did, err)
	}
	sent := releasesOf(g.apps[shop]["tracks/production"])
	if len(sent) != 1 || sent[0]["name"] != "Winter" || sent[0]["userFraction"] != 0.5 {
		t.Errorf("Google has %+v", sent)
	}

	// For everyone, which takes the share and the countries away.
	sent[0]["countryTargeting"] = obj{"countries": []any{"DE"}}
	g.apps[shop]["tracks/production"] = track("production", sent[0])
	all := map[string]any{"app": shop, "track": "production", "version_codes": []any{"42"}, "status": "completed"}
	if plan, err = e.Plan("ada", "release", all); err != nil || plan.To != "release 42 on production to everyone for "+shop {
		t.Errorf("for everyone it is planned as %+v, %v", plan, err)
	}
	if _, err = e.Allow("ada", "release", all); err != nil {
		t.Fatal(err)
	}
	if one := releasesOf(g.apps[shop]["tracks/production"])[0]; one["userFraction"] != nil || one["countryTargeting"] != nil || one["status"] != "completed" {
		t.Errorf("Google has %+v", one)
	}
	_, err = e.Plan("ada", "release", all)
	growthtest.Refused(t, err, "It is so already")
}

// AN ADMINISTRATOR IS TOLD WHAT A RELEASE LEAVES OUT, since Google does not say that it stays.
func TestAReleaseSaysWhatItLeavesOut(t *testing.T) {
	e, g := shopping(t)
	g.apps[shop]["tracks/production"] = track("production", built("completed", "41"), built("halted", "42"), built("draft", "43"), obj{"status": "draft"})
	for code, want := range map[string]string{
		"44": "This leaves out 42 halted; 43 draft; no version draft. ",
		"43": "This leaves out 42 halted; no version draft. ",
	} {
		plan, err := e.Plan("ada", "release", map[string]any{"app": shop, "track": "production", "version_codes": []any{code}, "status": "completed"})
		if err != nil || len(plan.Notes) != 2 || !strings.HasPrefix(plan.Notes[1], want) || !strings.Contains(plan.Notes[1], "allow this only if it may go") {
			t.Errorf("%s is planned with %q, %v, want %q", code, plan.Notes, err, want)
		}
	}
	// A halt sends every one of them, and leaves none out.
	g.apps[shop]["tracks/production"] = track("production", built("inProgress", "42"), built("draft", "43"))
	if plan, err := e.Plan("ada", "halt_release", map[string]any{"app": shop, "track": "production"}); err != nil || len(plan.Notes) != 1 {
		t.Errorf("a halt is planned with %q, %v", plan.Notes, err)
	}
}

// What Google would refuse is refused before anything is read.
func TestAReleaseIsWhole(t *testing.T) {
	e, g := shopping(t)
	args := map[string]any{"app": shop, "track": "production", "version_codes": []any{"43"}, "status": "inProgress", "user_fraction": 0.5}
	for name, one := range map[string]struct {
		as   string
		v    any
		says string
	}{
		"no number":            {"version_codes", []any{"1.2"}, "numbers of the builds"},
		"no version":           {"version_codes", []any{}, "version_codes"},
		"all with inProgress":  {"user_fraction", 1.0, "above 0 and below 1"},
		"none":                 {"user_fraction", 0.0, "above 0 and below 1"},
		"a share of completed": {"status", "completed", "user_fraction goes with inProgress"},
		"a note of no tongue":  {"release_notes", []any{"New things"}, "each language once"},
		"a language twice":     {"release_notes", []any{"en-US=a", "en-US=b"}, "each language once"},
		"a long note":          {"release_notes", []any{"en-US=" + strings.Repeat("ä", 501)}, "501 characters, and Google takes 500"},
		"a priority too high":  {"in_app_update_priority", 6, "0 to 5"},
	} {
		_, err := e.Plan("ada", "release", with(args, one.as, one.v))
		if err == nil || !strings.Contains(err.Error(), one.says) {
			t.Errorf("%s: %v, want %q", name, err, one.says)
		}
	}
	if g.made != 0 {
		t.Errorf("Google opened %d edits for that", g.made)
	}
	delete(args, "user_fraction")
	_, err := e.Plan("ada", "release", args)
	growthtest.Refused(t, err, "Say in user_fraction")
	if _, err = e.Plan("ada", "release", with(args, "user_fraction", 0.5)); err != nil {
		t.Errorf("a new release is not planned: %v", err)
	}
}
