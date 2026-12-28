package play

import (
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

func outcomes(all []moduletest.Told) string {
	var out []string
	for _, one := range all {
		out = append(out, string(one.Outcome))
	}
	return strings.Join(out, " ")
}

// A CHANGE IS ONE EDIT: opened, changed and committed, in that order. While Google reviews other
// changes of the app it is not sent, unless the call says that those are taken back.
func TestAChangeIsOneEdit(t *testing.T) {
	e, g := working(t, "operate", shop)
	g.apps[shop]["testers/beta"] = obj{"googleGroups": []any{"old@example.com"}}
	args := with(of("edits.testers.patch", "packageName="+shop, "track=beta"), "body", `{"googleGroups": ["new@example.com"]}`)
	plan, err := e.Plan("ada", "change", args)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Staged || plan.Undo == nil || plan.Class != module.ClassOperate || plan.To != "change who tests on beta for "+shop || plan.Account.ID != shop || len(plan.Writes) != 3 {
		t.Fatalf("it is planned as %+v", plan)
	}
	if f := plan.Changes[0].Fields; len(f) != 1 || f[0].Before != `["old@example.com"]` || f[0].After != `["new@example.com"]` {
		t.Errorf("an administrator would read %+v", f)
	}
	if n := g.open(); n != 0 {
		t.Errorf("a plan leaves %d edits open", n)
	}

	g.Forget()
	did, err := e.Allow("ada", "change", args)
	if err != nil || outcomes(did) != "made made made" {
		t.Fatalf("it comes to %+v, %v", did, err)
	}
	if got := g.apps[shop]["testers/beta"]["googleGroups"].([]any)[0]; got != "new@example.com" {
		t.Errorf("the app has %v", got)
	}
	last := g.Writes[len(g.Writes)-3:]
	if !strings.HasSuffix(last[0], "/edits") || !strings.HasSuffix(last[1], "/testers/beta") || !strings.HasSuffix(last[2], ":commit") {
		t.Errorf("Google is asked for %q", last)
	}
	if q := g.commits[0]; q.Get("changesInReviewBehavior") != "ERROR_IF_IN_REVIEW" || q.Has("changesNotSentForReview") {
		t.Errorf("it is committed with %v", q)
	}

	// Google reviews something, and the edit goes.
	g.reviewing = true
	args = with(args, "body", `{"googleGroups": ["third@example.com"]}`)
	did, err = e.Allow("ada", "change", args)
	if err != nil || outcomes(did) != "made made refused made" || !strings.Contains(did[2].Why, "already in review") || did[3].To != "throw the edit away" || g.open() != 0 {
		t.Errorf("while Google reviews it comes to %+v, %v, with %d edits open", did, err, g.open())
	}
	if got := g.apps[shop]["testers/beta"]["googleGroups"].([]any)[0]; got != "new@example.com" {
		t.Errorf("the app has %v", got)
	}

	// WHOEVER SENT THOSE FOR REVIEW IS NOT ASKED, so an administrator is.
	args = with(with(args, "cancel_review", true), "not_sent_for_review", true)
	if plan, err = e.Plan("ada", "change", args); err != nil || plan.Class != module.ClassPublic || len(plan.Notes) != 2 {
		t.Errorf("taking a review back is planned as %+v, %v", plan, err)
	}
	if did, err = e.Allow("ada", "change", args); err != nil || outcomes(did) != "made made made" {
		t.Errorf("it comes to %+v, %v", did, err)
	}
	if q := g.commits[len(g.commits)-1]; q.Get("changesInReviewBehavior") != "CANCEL_IN_REVIEW_AND_SUBMIT" || q.Get("changesNotSentForReview") != "true" {
		t.Errorf("it is committed with %v", q)
	}

	_, err = e.Plan("ada", "change", args)
	growthtest.Refused(t, err, "It is so already")
}

// AN EDIT CAN END IN THE MIDDLE OF A READ, by somebody's commit. The read begins again, and not for
// ever. What Google refuses for another reason is not asked for twice.
func TestAnEditThatIsGoneIsOpenedAgain(t *testing.T) {
	e, g := working(t, "read", shop)
	g.apps[shop]["tracks/production"] = track("production", built("completed", "41"))
	g.meddles = func() { g.commit(shop, things{"tracks/production": track("production", built("completed", "42"))}) }
	said, err := e.Tool("ada", "tracks", map[string]any{"app": shop})
	if err != nil || !strings.Contains(said, "42 completed") || g.open() != 0 {
		t.Errorf("an agent reads %q, %v", said, err)
	}

	var again func()
	times := 0
	again = func() { times++; g.commit(shop, g.apps[shop]); g.meddles = again }
	g.meddles = again
	if _, err = e.Tool("ada", "tracks", map[string]any{"app": shop}); err == nil || times != opens {
		t.Errorf("a read is made %d times: %v", times, err)
	}

	g.meddles = nil
	g.Forget()
	_, err = e.Tool("ada", "read", of("edits.tracks.get", "packageName="+shop, "track=none"))
	growthtest.Refused(t, err, "Not found")
	if n := len(g.Writes); n != 2 {
		t.Errorf("one that is not there is looked for in %d requests: %q", n, g.Writes)
	}
}

// SEVERAL CHANGES GO IN ONE EDIT, and a person reads all of them. What is so already is not sent.
func TestStepsAreMadeTogether(t *testing.T) {
	e, g := working(t, "operate", shop, games)
	g.apps[shop]["listings/en-US"] = obj{"language": "en-US", "title": "Old"}
	g.apps[shop]["details"] = obj{"contactEmail": "help@example.com", "defaultLanguage": "en-US"}
	step := func(id, path, body string) string {
		return `{"operation": "androidpublisher.` + id + `", "path": {"packageName": "` + shop + `"` + path + `}, "body": ` + body + `}`
	}
	title := step("edits.listings.patch", `, "language": "en-US"`, `{"title": "New"}`)
	mail := step("edits.details.patch", "", `{"contactEmail": "help@example.com"}`)
	groups := step("edits.testers.update", `, "track": "beta"`, `{"googleGroups": ["a@example.com"]}`)
	args := map[string]any{"steps": "[" + title + "," + mail + "," + groups + "]"}
	plan, err := e.Plan("ada", "change", args)
	if err != nil || plan.Class != module.ClassPublic || plan.To != "make 3 changes in one edit for "+shop || len(plan.Changes) != 2 || len(plan.Writes) != 4 {
		t.Fatalf("they are planned as %+v, %v", plan, err)
	}
	if did, err := e.Allow("ada", "change", args); err != nil || outcomes(did) != "made made made made" || g.apps[shop]["listings/en-US"]["title"] != "New" || g.apps[shop]["testers/beta"] == nil {
		t.Errorf("they come to %+v, %v", did, err)
	}

	for name, one := range map[string]struct{ steps, says string }{
		"no list":             {`{}`, "a JSON list of 1 to 10"},
		"none":                {`[]`, "a JSON list of 1 to 10"},
		"too many":            {"[" + strings.Repeat(title+",", 10) + title + "]", "a JSON list of 1 to 10"},
		"another field":       {`[{"operation": "x", "method": "POST"}]`, "a JSON list of 1 to 10"},
		"two apps":            {"[" + title + "," + strings.ReplaceAll(mail, shop, games) + "]", "All steps are for one app"},
		"an app of nobody's":  {"[" + title + "," + strings.ReplaceAll(mail, shop, theirs) + "]", "Step 2: " + theirs + " is not one of your apps"},
		"one without an edit": {"[" + step("inappproducts.patch", `, "sku": "gold"`, `{}`) + "]", "is not made in an edit"},
		"one that only reads": {"[" + title + "," + step("edits.details.get", "", "null") + "]", "Step 2: "},
	} {
		_, err := e.Plan("ada", "change", map[string]any{"steps": one.steps})
		if err == nil || !strings.Contains(err.Error(), one.says) {
			t.Errorf("%s: %v, want %q", name, err, one.says)
		}
	}
	_, err = e.Plan("ada", "change", with(args, "operation", inPublisher+"edits.details.patch"))
	growthtest.Refused(t, err, "not both")
	_, err = e.Plan("ada", "change", with(of("apprecovery.create", "packageName="+shop), "cancel_review", true))
	growthtest.Refused(t, err, "no review")
}

// A BUILD GOES INTO THE EDIT AS A FILE, and the agent hears its version code. Each upload takes one
// file, in their order.
func TestABuildIsUploaded(t *testing.T) {
	e, g := working(t, "operate", shop)
	bundle := moduletest.File{Name: "shop.aab", Type: "application/zip", Bytes: []byte("a bundle")}
	args := with(of("edits.bundles.upload", "packageName="+shop), "files", []moduletest.File{bundle})
	plan, err := e.Plan("ada", "change", args)
	if err != nil || plan.Class != module.ClassPublic {
		t.Fatalf("a build is planned as %+v, %v", plan, err)
	}
	if f := plan.Changes[0].Fields; len(f) != 1 || !strings.HasPrefix(f[0].After, "shop.aab, 8 bytes, SHA-256 ") {
		t.Errorf("an administrator reads %+v", f)
	}
	req := plan.Writes[1].Request
	if req.Header.Get("Content-Type") != "application/octet-stream" || req.URL.Query().Get("uploadType") != "media" || !strings.HasPrefix(req.URL.Path, "/upload/androidpublisher/") {
		t.Errorf("it is sent to %s as %s", req.URL, req.Header.Get("Content-Type"))
	}
	did, err := e.Allow("ada", "change", args)
	if err != nil || outcomes(did) != "made made made" || did[1].Answer["version_code"] == "" {
		t.Fatalf("it comes to %+v, %v", did, err)
	}
	sent := false
	for at, file := range g.Files {
		sent = sent || strings.HasSuffix(at, "/bundles") && string(file) == "a bundle"
	}
	if !sent {
		t.Errorf("Google has %q", g.Files)
	}

	_, err = e.Plan("ada", "change", of("edits.bundles.upload", "packageName="+shop))
	growthtest.Refused(t, err, "sends 1 files, and you gave 0")
	_, err = e.Plan("ada", "change", with(args, "files", []moduletest.File{bundle, {Name: "other.aab", Bytes: []byte("another")}}))
	growthtest.Refused(t, err, "sends 1 files, and you gave 2")
	_, err = e.Plan("ada", "change", with(args, "body", `{"a": 1}`))
	growthtest.Refused(t, err, "takes a file, and no body")
	args = with(of("edits.images.upload", "packageName="+shop, "language=en-US", "imageType=icon"), "files", []moduletest.File{bundle})
	_, err = e.Plan("ada", "change", args)
	growthtest.Refused(t, err, "is no picture")
}

// A CHANGE THAT IS TRIED IS NOT MADE: Google looks at it in an edit that is thrown away.
func TestWhatIsTriedIsNotMade(t *testing.T) {
	e, g := working(t, "operate", shop)
	g.apps[shop]["details"] = obj{"contactEmail": "help@example.com"}
	args := with(of("edits.details.patch", "packageName="+shop), "body", `{"contactEmail": "new@example.com"}`)
	said, err := e.Tool("ada", "try_changes", args)
	if err != nil || !strings.Contains(said, "Google would take this") {
		t.Errorf("an agent reads %q, %v", said, err)
	}
	if !slices.ContainsFunc(g.Writes, func(at string) bool { return strings.HasSuffix(at, ":validate") }) {
		t.Errorf("Google is not asked whether it takes it: %q", g.Writes)
	}
	g.no = "The app has no privacy policy."
	if said, err = e.Tool("ada", "try_changes", args); err != nil || !strings.Contains(said, "does not take these changes together: The app has no privacy policy.") {
		t.Errorf("an agent reads %q, %v", said, err)
	}
	if said, err = e.Tool("ada", "try_changes", with(of("edits.listings.patch", "packageName="+shop, "language=de-DE"), "body", `{"title": "Neu"}`)); err != nil ||
		!strings.Contains(said, "does not take change 1, androidpublisher.edits.listings.patch: There is none to patch.") {
		t.Errorf("an agent reads %q, %v", said, err)
	}
	if g.apps[shop]["details"]["contactEmail"] != "help@example.com" || len(g.commits) != 0 || g.open() != 0 {
		t.Errorf("the app has %v, after %d commits, with %d edits open", g.apps[shop], len(g.commits), g.open())
	}
	_, err = e.Tool("ada", "try_changes", with(of("inappproducts.patch", "packageName="+shop, "sku=gold"), "body", `{}`))
	growthtest.Refused(t, err, "Google can't try it")

	e, _ = working(t, "read", shop)
	if _, err = e.Tool("ada", "try_changes", args); err == nil {
		t.Error("an agent that only reads tries changes")
	}
}

// AN ADMINISTRATOR ALLOWS WHAT THEY HAVE SEEN. Where what the change is about has moved since, it is
// another plan, and the engine asks again. What a PUT leaves out is taken away, and they see that.
func TestAPlanRestsOnWhatIsThere(t *testing.T) {
	e, g := working(t, "operate", shop)
	g.apps[shop]["details"] = obj{"contactEmail": "help@example.com", "contactPhone": "+1 555 0100"}
	args := with(of("edits.details.update", "packageName="+shop), "body", `{"contactEmail": "new@example.com"}`)
	plan, err := e.Plan("ada", "change", args)
	if err != nil {
		t.Fatal(err)
	}
	f := plan.Changes[0].Fields
	if len(f) != 2 || f[0].Before != "help@example.com" || f[0].After != "new@example.com" || f[1].Name != "contact_phone" || f[1].Before != "+1 555 0100" || f[1].After != "" {
		t.Errorf("an administrator reads %+v", f)
	}
	again, err := e.Plan("ada", "change", args)
	if err != nil || again.Judged != plan.Judged {
		t.Errorf("the same change is judged in two ways: %v", err)
	}
	args = with(of("edits.details.patch", "packageName="+shop), "body", `{"contactEmail": "new@example.com"}`)
	if plan, err = e.Plan("ada", "change", args); err != nil {
		t.Fatal(err)
	}
	g.apps[shop]["details"]["contactPhone"] = "+1 555 0199"
	if again, err = e.Plan("ada", "change", args); err != nil || again.Judged == plan.Judged {
		t.Errorf("nobody sees that somebody has changed the phone number: %v", err)
	}

	// What can't be read first is said to be so.
	plan, err = e.Plan("ada", "change", with(of("inappproducts.batchUpdate", "packageName="+shop), "body", `{"requests": [{"sku": "gold"}]}`))
	if err != nil || len(plan.Notes) != 1 || !strings.Contains(plan.Notes[0], "has not read what is there now") {
		t.Errorf("a batch is planned as %+v, %v", plan, err)
	}
}
