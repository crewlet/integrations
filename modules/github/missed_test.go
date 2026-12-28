package main

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

const appLog = appHook + "/deliveries"

// began is when these tests did. EVERY ROW IS TIMED FROM IT: a log is the newest first, and
// rows timed as each page is asked for are not once a second passes between two pages.
var began = time.Now()

// tried is a row of a log: the try, the event it was of, and what came of it so long ago.
func tried(id int, guid string, ago time.Duration, status int, more obj) any {
	return with(obj{
		"id": id, "guid": guid, "delivered_at": began.Add(-ago).UTC().Truncate(time.Second).Format(time.RFC3339),
		"redelivery": false, "duration": 0.2, "status": "whatever", "status_code": status, "event": "issues", "action": "opened",
	}, more)
}

// short is a try without its time.
func short(tries []module.Try) (all []string) {
	for _, t := range tries {
		all = append(all, fmt.Sprintf("%s %s %s %d %t", t.Delivery, t.ID, t.Hook, t.Status, t.Again))
	}
	return all
}

// TestWhatAnAppMissed holds that every event is told that no try brought to Crewlet, with all
// its tries, back to the time that was asked for and no further.
func TestWhatAnAppMissed(t *testing.T) {
	gh, engine := hooked(t)
	gh.answers[appLog] = perApp{"app 101": logged{next: "p2", all: []any{
		tried(9, "sent-again", time.Minute, 200, obj{"redelivery": true}),
		tried(8, "down", 2*time.Minute, 0, nil),
		tried(7, "refused", 3*time.Minute, 503, obj{"redelivery": true}),
		tried(6, "taken", 4*time.Minute, 202, nil),
		tried(5, "hello", 5*time.Minute, 401, obj{"event": "ping"}),
	}}}
	gh.answers[appLog+"?cursor=p2"] = perApp{"app 101": logged{next: "p3", all: []any{
		tried(4, "sent-again", 6*time.Minute, 502, nil),
		tried(3, "refused", 7*time.Minute, 503, obj{"event": "workflow_run"}),
		tried(2, "odd", 8*time.Minute, 700, nil),
		tried(1, "too-old", 73*time.Hour, 503, nil),
	}}}
	gh.were()
	tries, err := engine.Missed("ada", time.Now().Add(-72*time.Hour))
	want := []string{"down 8  0 false", "refused 7  503 true", "refused 3  503 false", "odd 2  0 false"}
	if err != nil || !reflect.DeepEqual(short(tries), want) {
		t.Errorf("missed is %q (%v)\nwant      %q", short(tries), err, want)
	}
	if asked := gh.were(); !slices.Equal(asked, []string{"app 101 " + appsSetting, "app 101 " + appLog, "app 101 " + appLog + "?cursor=p2"}) {
		t.Errorf("GitHub is asked %q", asked)
	}

	for what, to := range map[string]any{
		"one that leads elsewhere": obj{"url": elsewhere}, "none": no{status: http.StatusNotFound, said: "Not Found"},
	} {
		gh.leads(to)
		if tries, err := engine.Missed("ada", time.Now().Add(-time.Hour)); err != nil || len(tries) > 0 {
			t.Errorf("of %s missed is %q (%v)", what, short(tries), err)
		}
	}
	gh.leads(no{status: http.StatusBadGateway, said: "Bad Gateway"})
	_, err = engine.Missed("ada", time.Now().Add(-time.Hour))
	failed(t, err, "the status 502")
}

// TestALogThatIsTooLong holds that the newest are told, and that the reading of one without an
// end stops.
func TestALogThatIsTooLong(t *testing.T) {
	gh, engine := hooked(t)
	id := 100_000
	gh.answers[appLog] = perApp{"app 101": func() any {
		return logged{next: "more", all: many(100, func(int) any { id--; return tried(id, fmt.Sprint("e", id), time.Minute, 503, nil) })}
	}}
	gh.answers[appLog+"?cursor=more"] = gh.answers[appLog]
	gh.were()
	tries, err := engine.Missed("ada", time.Now().Add(-time.Hour))
	if err != nil || len(tries) != 1000 || tries[0].ID != "99999" || tries[999].ID != "99000" {
		t.Errorf("missed are %d (%v)", len(tries), err)
	}
	if asked := gh.were(); len(asked) != 31 {
		t.Errorf("GitHub is asked %d times", len(asked))
	}
	gh.answers[appLog] = perApp{"app 101": no{status: http.StatusBadGateway, said: "Bad Gateway"}}
	_, err = engine.Missed("ada", time.Now().Add(-time.Hour))
	failed(t, err, "the status 502")
}

// TestWhatTheOrganizationsWebhookMissed holds that all that lead here are read, that what one
// of them brought is not missed, and that nothing is asked where the company has none.
func TestWhatTheOrganizationsWebhookMissed(t *testing.T) {
	gh := newHooks(t)
	engine := everyRepository(t, gh)
	engine.Addresses.Webhook = here
	engine.Given["webhook_secret"] = "what-the-organizations-signs-with"
	first, second := gh.has(here).ID, gh.has(here).ID
	log := func(id int64) string { return fmt.Sprintf("/orgs/acme/hooks/%d/deliveries", id) }
	gh.answers[log(first)] = logged{all: []any{tried(2, "by-the-other", time.Minute, 503, nil), tried(1, "lost", 3*time.Minute, 503, nil)}}
	gh.answers[log(second)] = logged{all: []any{tried(4, "by-the-other", time.Minute, 200, nil), tried(3, "lost", 2*time.Minute, 500, nil)}}
	want := []string{fmt.Sprintf("lost 3 %d 500 false", second), fmt.Sprintf("lost 1 %d 503 false", first)}
	tries, err := engine.Missed("", time.Now().Add(-time.Hour))
	if err != nil || !reflect.DeepEqual(short(tries), want) {
		t.Errorf("missed is %q (%v)\nwant      %q", short(tries), err, want)
	}
	gh.were()

	again := fmt.Sprintf("POST /orgs/acme/hooks/%d/deliveries/3/attempts", second)
	gh.answers[again] = raw(`{}`)
	if _, err := engine.Resend("", tries[0]); err != nil || !slices.Contains(gh.were(), "owners-token "+again) {
		t.Errorf("sent again: %v", err)
	}
	gh.hooks = gh.hooks[:2]
	_, err = engine.Resend("", tries[0])
	refused(t, err, "GitHub has no webhook any more that sent this event here.", "")

	gh.no = func(w http.ResponseWriter, _ *http.Request) {
		gh.says(w, no{status: http.StatusNotFound, said: "Not Found"})
	}
	_, err = engine.Missed("", time.Now().Add(-time.Hour))
	if refusal, ok := err.(*module.Refused); !ok || refusal.Remedy == "" { //nolint:errorlint // the kit hands over what the program told
		t.Errorf("a token without the scope: %v", err)
	}

	gh.no = nil
	engine.Given["coverage"] = "apps"
	gh.were()
	if tries, err := engine.Missed("", time.Now().Add(-time.Hour)); err != nil || len(tries)+len(gh.were()) > 0 {
		t.Errorf("without the organization's missed is %q (%v)", short(tries), err)
	}
}

// TestAnEventIsSentAgain holds that it is asked for by its last try, as the app, and only while
// the app's webhook leads here.
func TestAnEventIsSentAgain(t *testing.T) {
	gh, engine := hooked(t)
	last := module.Try{Delivery: "down", ID: "8"}
	const again = "POST " + appLog + "/8/attempts"
	gh.answers[again] = perApp{"app 101": raw(`{}`)}
	gh.were()
	if got, err := engine.Resend("ada", last); err != nil || got.Status != nil || len(got.Keep) > 0 {
		t.Errorf("sent again: %+v, %v", got, err)
	}
	if asked := gh.were(); !slices.Equal(asked, []string{"app 101 " + appsSetting, "app 101 " + again}) {
		t.Errorf("GitHub is asked %q", asked)
	}
	gh.answers[again] = perApp{"app 101": no{status: http.StatusUnprocessableEntity, said: "Delivery is too old"}}
	_, err := engine.Resend("ada", last)
	refused(t, err, "GitHub did not send the event again: Delivery is too old.", "")
	gh.answers[again] = perApp{"app 101": no{status: http.StatusBadGateway, said: "Bad Gateway"}}
	_, err = engine.Resend("ada", last)
	failed(t, err, "the status 502")
	gh.were()
	const nowhere = "GitHub has no webhook any more that sent this event here."
	_, err = engine.Resend("ada", module.Try{Delivery: "down", ID: "8/../9"})
	refused(t, err, nowhere, "")
	gh.leads(obj{"url": elsewhere})
	_, err = engine.Resend("ada", last)
	refused(t, err, nowhere, "")
	if asked := gh.were(); slices.ContainsFunc(asked, func(a string) bool { return a != "app 101 "+appsSetting }) {
		t.Errorf("GitHub is asked %q", asked)
	}
}
