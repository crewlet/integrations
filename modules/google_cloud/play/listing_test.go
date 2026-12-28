package play

import (
	"fmt"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

func selling(t *testing.T) (*moduletest.Engine, *play) {
	t.Helper()
	e, g := working(t, "operate", shop)
	g.apps[shop] = things{
		"details":             {"contactEmail": "help@example.com", "defaultLanguage": "en-US"},
		"listings/en-US":      {"language": "en-US", "title": "Shop", "shortDescription": "Buy", "fullDescription": "Buy things."},
		"listings/en-US/icon": {"images": []any{obj{"id": "one", "sha256": "aa"}, obj{"id": "two", "sha256": "bb"}}},
	}
	return e, g
}

// AN ADMINISTRATOR READS A DESCRIPTION WHOLE, however long. A language that the store does not have
// yet is added, which Google's patch does not do.
func TestAListingIsChanged(t *testing.T) {
	e, g := selling(t)
	long := strings.Repeat("Buy more things. ", 200)
	args := map[string]any{"app": shop, "language": "en-US", "full_description": long, "title": "Shop", "contact_email": "new@example.com"}
	plan, err := e.Plan("ada", "update_listing", args)
	if err != nil || plan.Class != module.ClassPublic || plan.To != "change the store listing in en-US and the contact details for "+shop || len(plan.Changes) != 2 {
		t.Fatalf("it is planned as %+v, %v", plan, err)
	}
	one := plan.Changes[0]
	if one.Text != long || one.AtMost != mostFull || len(one.Fields) != 1 || one.Fields[0].Before != "Buy things." || one.Fields[0].After != "" {
		t.Errorf("an administrator reads %+v", one)
	}
	if did, err := e.Allow("ada", "update_listing", args); err != nil || outcomes(did) != "made made made made" || g.apps[shop]["listings/en-US"]["fullDescription"] != long || g.apps[shop]["listings/en-US"]["shortDescription"] != "Buy" {
		t.Errorf("it comes to %+v, %v", did, err)
	}

	args = map[string]any{"app": shop, "language": "de-DE", "title": "Laden"}
	if plan, err = e.Plan("ada", "update_listing", args); err != nil || plan.To != "add a store listing in de-DE for "+shop {
		t.Errorf("another language is planned as %+v, %v", plan, err)
	}
	if did, err := e.Allow("ada", "update_listing", args); err != nil || outcomes(did) != "made made made" || g.apps[shop]["listings/de-DE"]["title"] != "Laden" || g.apps[shop]["listings/de-DE"]["language"] != "de-DE" {
		t.Errorf("it comes to %+v, %v, and the app has %v", did, err, g.apps[shop]["listings/de-DE"])
	}

	for name, one := range map[string]struct {
		args map[string]any
		says string
	}{
		"nothing":             {map[string]any{"app": shop, "language": "en-US"}, "Say what to change"},
		"no language":         {map[string]any{"app": shop, "title": "Shop"}, "Say in language"},
		"a long title":        {map[string]any{"app": shop, "language": "en-US", "title": strings.Repeat("ü", 31)}, "title has 31 characters, and Google takes 30"},
		"a long short one":    {map[string]any{"app": shop, "language": "en-US", "short_description": strings.Repeat("a", 81)}, "Google takes 80"},
		"a title that it has": {map[string]any{"app": shop, "language": "en-US", "title": "Shop"}, "It is so already"},
		"another app":         {map[string]any{"app": theirs, "language": "en-US", "title": "Shop"}, "is not one of your apps"},
	} {
		if _, err := e.Plan("ada", "update_listing", one.args); err == nil || !strings.Contains(err.Error(), one.says) {
			t.Errorf("%s: %v, want %q", name, err, one.says)
		}
	}
}

// PICTURES ARE KNOWN BY WHAT IS IN THEM: Google's address of one is another each time it is asked
// for, and the plan is the same.
func TestPicturesAreChanged(t *testing.T) {
	e, g := selling(t)
	icon := moduletest.File{Name: "icon.png", Type: "image/png", Bytes: []byte("a picture")}
	args := map[string]any{"app": shop, "language": "en-US", "image_type": "icon", "upload": []moduletest.File{icon}, "remove": []any{"one"}}
	plan, err := e.Plan("ada", "update_images", args)
	if err != nil || plan.Class != module.ClassPublic || plan.To != "change icon in en-US for "+shop || len(plan.Changes) != 1 || len(plan.Writes) != 4 {
		t.Fatalf("it is planned as %+v, %v", plan, err)
	}
	f := plan.Changes[0].Fields
	if len(f) != 3 || f[0].Before != "2" || f[0].After != "2" || f[1].Before != "one, SHA-256 aa" || !strings.HasPrefix(f[2].After, "icon.png, 9 bytes, SHA-256 ") {
		t.Errorf("an administrator reads %+v", f)
	}
	if did, err := e.Allow("ada", "update_images", args); err != nil || outcomes(did) != "made made made made" {
		t.Fatalf("it comes to %+v, %v", did, err)
	}
	has := imagesOf(g.apps[shop]["listings/en-US/icon"])
	if len(has) != 2 || has[0].ID != "two" || !strings.HasSuffix(f[2].After, has[1].SHA256) {
		t.Errorf("the store has %+v", has)
	}

	all := map[string]any{"app": shop, "language": "en-US", "image_type": "icon", "remove_all": true}
	if plan, err = e.Plan("ada", "update_images", all); err != nil || len(plan.Writes) != 3 || len(plan.Changes[0].Fields) != 3 || plan.Changes[0].Fields[0].After != "0" {
		t.Errorf("removing all is planned as %+v, %v", plan, err)
	}
	if _, err = e.Allow("ada", "update_images", all); err != nil || len(imagesOf(g.apps[shop]["listings/en-US/icon"])) != 0 {
		t.Errorf("the store has %+v, %v", g.apps[shop]["listings/en-US/icon"], err)
	}
	_, err = e.Plan("ada", "update_images", all)
	growthtest.Refused(t, err, "nothing to change")

	for name, one := range map[string]struct{ as, says string }{
		"one that is not there": {"remove", "There is no picture one"}, "all and some": {"remove_all", "not both"},
	} {
		args := map[string]any{"app": shop, "language": "en-US", "image_type": "icon", "remove": []any{"one"}}
		if one.as == "remove_all" {
			args["remove_all"] = true
		}
		if _, err := e.Plan("ada", "update_images", args); err == nil || !strings.Contains(err.Error(), one.says) {
			t.Errorf("%s: %v, want %q", name, err, one.says)
		}
	}
	pdf := moduletest.File{Name: "icon.pdf", Type: "application/pdf", Bytes: []byte("no picture")}
	_, err = e.Plan("ada", "update_images", map[string]any{"app": shop, "language": "en-US", "image_type": "icon", "upload": []moduletest.File{pdf}})
	growthtest.Refused(t, err, "icon.pdf is no picture")
}

func TestAListingIsRead(t *testing.T) {
	e, _ := selling(t)
	said, err := e.Tool("ada", "listing", map[string]any{"app": shop})
	if err != nil || !strings.Contains(said, "Contact: help@example.com") || !strings.Contains(said, "en-US | Shop | Buy") || strings.Contains(said, "Buy things.") {
		t.Errorf("an agent reads %q, %v", said, err)
	}
	// However the agent writes the language, the pictures are asked for as Google writes it.
	said, err = e.Tool("ada", "listing", map[string]any{"app": shop, "language": "en-us", "image_type": "icon"})
	if err != nil || !strings.Contains(said, "Buy things.") || !strings.Contains(said, "2 of icon") || !strings.Contains(said, "two | https://play-lh.") {
		t.Errorf("an agent reads %q, %v", said, err)
	}
	_, err = e.Tool("ada", "listing", map[string]any{"app": shop, "language": "fr-FR"})
	growthtest.Refused(t, err, "no listing in fr-FR")
	_, err = e.Tool("ada", "listing", map[string]any{"app": shop, "image_type": "icon"})
	growthtest.Refused(t, err, "Say in language")
}

func wrote(id, author, text, answered string) obj {
	comments := []any{obj{"userComment": obj{"text": text, "starRating": 2, "reviewerLanguage": "en", "appVersionName": "1.2", "lastModified": obj{"seconds": "1798500000"}}}}
	if answered != "" {
		comments = append(comments, obj{"developerComment": obj{"text": answered, "lastModified": obj{"seconds": "1798510000"}}})
	}
	return obj{"reviewId": id, "authorName": author, "comments": comments}
}

// EVERY REPLY IS READ BESIDE ITS REVIEW, with the reply that it takes the place of. Each is sent
// by itself, so one that Google refuses keeps no other back.
func TestReviewsAreAnswered(t *testing.T) {
	e, g := selling(t)
	g.apps[shop]["reviews/r1"], g.apps[shop]["reviews/r2"] = wrote("r1", "Jane", "It crashes.", ""), wrote("r2", "Joe", "Too slow.", "We know.")
	said, err := e.Tool("ada", "reviews", map[string]any{"app": shop})
	if err != nil || !strings.Contains(said, "Review r1 by Jane\n2 of 5 stars, 2026-12-28 ") || !strings.Contains(said, "It crashes.") || !strings.Contains(said, "Your reply, 2026-12-29 ") {
		t.Errorf("an agent reads %q, %v", said, err)
	}

	args := map[string]any{"app": shop, "replies": []any{"r1=Fixed in 1.3.", "r2=Faster = better, in 1.3."}}
	plan, err := e.Plan("ada", "reply_to_reviews", args)
	if err != nil || plan.Class != module.ClassPublic || !plan.Each || plan.To != "reply to 2 reviews for "+shop || len(plan.Changes) != 2 || len(plan.Writes) != 2 {
		t.Fatalf("it is planned as %+v, %v", plan, err)
	}
	two := plan.Changes[1]
	if two.Answers != (module.PlanQuote{Excerpt: "Too slow.", Rating: 2, Author: "Joe"}) || two.Text != "Faster = better, in 1.3." || two.Fields[0].Before != "We know." {
		t.Errorf("an administrator reads %+v", two)
	}
	g.Refuse["POST "+applications+shop+"/reviews/r1:reply"] = "400 The review is gone."
	did, err := e.Allow("ada", "reply_to_reviews", args)
	if err != nil || outcomes(did) != "refused made" {
		t.Errorf("they come to %+v, %v", did, err)
	}
	if got := fmt.Sprint(g.apps[shop]["reviews/r2"]); !strings.Contains(got, "Faster = better") {
		t.Errorf("Google has %s", got)
	}

	for name, one := range map[string]struct {
		replies []any
		says    string
	}{
		"none":             {[]any{}, "1 to 10"},
		"a text alone":     {[]any{"Thank you"}, "each review once"},
		"an empty one":     {[]any{"r1= "}, "each review once"},
		"one twice":        {[]any{"r1=a", "r1=b"}, "each review once"},
		"a long one":       {[]any{"r1=" + strings.Repeat("ß", 351)}, "351 characters, and Google takes 350"},
		"what it has":      {[]any{"r2=Faster = better, in 1.3."}, "has this reply already"},
		"one of nobody":    {[]any{"r9=Thank you"}, "has no review r9"},
		"a way out of it":  {[]any{"../r1=Thank you"}, "each review once"},
		"more than a call": {[]any{"1=a", "2=a", "3=a", "4=a", "5=a", "6=a", "7=a", "8=a", "9=a", "10=a", "11=a"}, "1 to 10"},
	} {
		if _, err := e.Plan("ada", "reply_to_reviews", map[string]any{"app": shop, "replies": one.replies}); err == nil || !strings.Contains(err.Error(), one.says) {
			t.Errorf("%s: %v, want %q", name, err, one.says)
		}
	}
}
