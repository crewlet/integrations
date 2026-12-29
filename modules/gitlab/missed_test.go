package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// failure is a row of a webhook's log: one try that the engine did not take.
func failure(id int, delivery string, ago time.Duration, status any) row {
	return row{"id": id, "response_status": status, "request_headers": row{"Webhook-Id": delivery}, "created_at": time.Now().Add(-ago).UTC()}
}

// tries are what the module says that GitLab could not deliver in two days.
func tries(t *testing.T, e *moduletest.Engine) []module.Try {
	t.Helper()
	all, err := e.Missed("", time.Now().Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// TestWhatWasMissedIsRead with all that the engine decides by: whether it answered, how
// often an event was asked for, and which webhook it is.
func TestWhatWasMissedIsRead(t *testing.T) {
	g := newGitLab(t)
	e := connected(t, g)
	kept(t, e)
	unsigned := failure(1, "", time.Hour, "500")
	delete(unsigned["request_headers"].(row), "Webhook-Id")
	g.logs["101"] = []row{
		failure(5, "a", time.Hour, "internal error"), unsigned, failure(4, "b", 2*time.Hour, 502),
		failure(3, "a", 3*time.Hour, "503"), failure(2, "old", 50*time.Hour, "503"),
	}
	g.wrote = nil
	got := tries(t, e)
	var text []string
	for _, one := range got {
		text = append(text, fmt.Sprint(one.Delivery, " ", one.ID, " ", one.Hook, " ", one.Status, " ", one.Again))
	}
	same(t, "the tries are", text, `["a 5 groups/1/hooks/101 0 true","b 4 groups/1/hooks/101 502 false","a 3 groups/1/hooks/101 503 false"]`)
	if len(g.wrote) > 0 {
		t.Errorf("the look asks for %q", g.wrote)
	}

	// A webhook that leads elsewhere by now has GitLab send there.
	g.hooks[""][0]["url"] = "https://older.example.com/webhooks/gitlab"
	if got = tries(t, e); len(got) > 0 {
		t.Errorf("of another address it says %+v", got)
	}
}

// TestALongLogIsReadByThePage, and a row that a new failure moved on to the next one is
// said once.
func TestALongLogIsReadByThePage(t *testing.T) {
	g := newGitLab(t)
	e := connected(t, g)
	kept(t, e)
	for i := range 45 {
		g.logs["101"] = append(g.logs["101"], failure(100-i, fmt.Sprint("d", i), time.Duration(i+1)*time.Minute, 503))
	}
	g.logs["101"][20] = g.logs["101"][19]
	if got := tries(t, e); len(got) != 44 {
		t.Errorf("of 44 it says %d", len(got))
	}
	g.asked = nil
	g.logs["101"][5] = failure(7, "old", 72*time.Hour, 503)
	tries(t, e)
	pages := 0
	for _, what := range g.asked {
		if strings.HasSuffix(what, "/events") {
			pages++
		}
	}
	if pages != 1 {
		t.Errorf("it reads %d pages, and the first goes back far enough", pages)
	}
}

// TestEachProjectsWebhookIsLookedAt where the group has none, and what one of them missed
// is sent again through that one.
func TestEachProjectsWebhookIsLookedAt(t *testing.T) {
	g := newGitLab(t)
	g.plan = "free"
	e := connected(t, g)
	kept(t, e)
	g.logs["101"] = []row{failure(1, "a", time.Hour, 503)}
	g.logs["102"] = []row{failure(2, "b", 2*time.Hour, 503)}
	g.deny["GET /groups/1/hooks"] = http.StatusNotFound // as one's own GitLab says it without a licence
	got := tries(t, e)
	if len(got) != 2 || got[0].Hook != "projects/11/hooks/101" || got[1].Hook != "projects/12/hooks/102" {
		t.Fatalf("it says %+v", got)
	}
	answer, err := e.Resend("", got[1])
	if err != nil || answer.Status == nil || *answer.Status != http.StatusOK {
		t.Errorf("sent again it comes to %+v (%v)", answer, err)
	}
	same(t, "GitLab sends", g.resent, `["2"]`)

	g.engine = 0
	if answer, err = e.Resend("", got[0]); err != nil || answer.Status == nil || *answer.Status != 0 {
		t.Errorf("without an answer it comes to %+v (%v)", answer, err)
	}

	// A LOG THAT CAN'T BE READ IS NOT AN EMPTY ONE.
	g.deny["GET /projects/12/hooks/102/events"] = http.StatusBadGateway
	if all, err := e.Missed("", time.Now().Add(-time.Hour)); err == nil {
		t.Errorf("an unreadable log comes to %+v", all)
	}
}

// TestAStoppedWebhookIsWokenFirst, and what is lost with it is told by the next looks for
// as long as GitLab would have kept it.
func TestAStoppedWebhookIsWokenFirst(t *testing.T) {
	g := newGitLab(t)
	e := connected(t, g)
	kept(t, e)
	hook := g.hooks[""][0]
	key, plain := hook["signing_token"], hook["description"].(string)
	hook["alert_status"] = "temporarily_disabled"
	g.logs["101"] = []row{failure(1, "a", time.Hour, 503)}
	last := tries(t, e)[0]
	g.wrote = nil
	if _, err := e.Resend("", last); err != nil {
		t.Fatal(err)
	}
	same(t, "it asks for", g.wrote, `["PUT /groups/1/hooks/101","POST /groups/1/hooks/101/test/push_events","POST /groups/1/hooks/101/events/1/resend"]`)
	if hook["signing_token"] != key || hook["url"] != hooksAddress || !strings.HasPrefix(hook["description"].(string), plain) {
		t.Errorf("the webhook is %v", hook)
	}

	for _, test := range []bool{true, false} {
		g.wrote = nil
		answer, err := e.Webhook("", module.WantKept, hooksAddress, test)
		if err != nil || len(answer.Found) != 1 || answer.Found[0].Kind != module.DeliveriesMissed || len(g.wrote) > 0 {
			t.Errorf("a look (test %v) finds %+v (%v), and asks for %q", test, answer.Found, err, g.wrote)
		}
	}

	// The key changes, and the note stays.
	e.Given["signing_key"] = "whsec_" + strings.Repeat("bmV3", 11)
	if found := kept(t, e).Found; len(found) != 1 || !strings.Contains(hook["description"].(string), noted) {
		t.Errorf("with a new key it finds %+v, and the description is %q", found, hook["description"])
	}

	// A week later nobody has to hear of it, and the note goes.
	description, _, _ := strings.Cut(hook["description"].(string), noted)
	hook["description"] = withNote(description, time.Now().Add(-logged-time.Hour))
	if look, err := e.Webhook("", module.WantKept, hooksAddress, true); err != nil || len(look.Found) > 0 {
		t.Errorf("a week later a look finds %+v (%v)", look.Found, err)
	}
	if found := kept(t, e).Found; len(found) > 0 || hook["description"] != description {
		t.Errorf("a week later it finds %+v, and leaves %q", found, hook["description"])
	}
}

// TestWhatIsNotSentAgain: through a webhook that leads elsewhere, that can't be noted, or
// that does not wake, and by an id that is none of GitLab's.
func TestWhatIsNotSentAgain(t *testing.T) {
	g := newGitLab(t)
	e := connected(t, g)
	kept(t, e)
	g.logs["101"] = []row{failure(1, "a", time.Hour, 503)}
	last := tries(t, e)[0]
	hook := g.hooks[""][0]

	hook["url"] = "https://older.example.com/webhooks/gitlab"
	_, err := e.Resend("", last)
	refusal(t, err)
	hook["url"], hook["alert_status"] = hooksAddress, "disabled"
	for _, no := range []string{"PUT /groups/1/hooks/101", "POST /groups/1/hooks/101/test"} {
		g.deny[no], g.wrote = http.StatusUnprocessableEntity, nil
		_, err = e.Resend("", last)
		refusal(t, err)
		if hook["alert_status"] != "disabled" {
			t.Errorf("%s: it is woken without a note", no)
		}
		delete(g.deny, no)
	}
	if found := kept(t, e).Found; len(found) != 1 || found[0].Kind != module.DeliveriesMissed {
		t.Errorf("the next sync finds %+v", found)
	}

	odd := last
	odd.Hook = "groups/1/hooks/101/../../../../users/1"
	_, err = e.Resend("", odd)
	refusal(t, err)
	odd = last
	odd.ID = "1/../2"
	_, err = e.Resend("", odd)
	refusal(t, err)
	if len(g.resent) > 0 {
		t.Errorf("GitLab sends %q", g.resent)
	}
}
