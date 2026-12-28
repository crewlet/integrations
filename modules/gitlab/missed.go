package main

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// logged is how long GitLab has the log of a webhook, and sends again what is in it.
const logged = 7 * 24 * time.Hour

// The bounds of a webhook's log: 20 rows a page, which is the most GitLab gives of it, and
// the newest 1,000 of a webhook's failures. The engine takes no more than that in all.
const (
	eventsAPage = 20
	eventPages  = 50
	mostTries   = 1_000
)

// event is one try of GitLab's to deliver, in the log of a webhook.
type event struct {
	ID     int64             `json:"id"`
	Status answered          `json:"response_status"`
	Sent   map[string]string `json:"request_headers"`
	At     time.Time         `json:"created_at"`
}

// answered is what the engine answered to GitLab, and 0 where it did not. GitLab has a
// number, the same as text, or `internal error`.
type answered int

// UnmarshalJSON takes all three.
//
//nolint:unparam // the interface has the error, and what is no number is no answer
func (a *answered) UnmarshalJSON(raw []byte) error {
	n, err := strconv.Atoi(strings.Trim(string(raw), `"`))
	if err != nil || n < 100 || n > 599 {
		n = 0
	}
	*a = answered(n)
	return nil
}

// delivery is the id that the engine knows the event by, and that GitLab signs. It is the
// same when the event is sent again.
func (e event) delivery() string {
	for name, value := range e.Sent {
		if strings.EqualFold(name, "webhook-id") {
			return value
		}
	}
	return ""
}

// hookPath is a webhook in GitLab's API, by the numbers of its place and its own. That is
// what the engine is told as its id.
var hookPath = regexp.MustCompile(`^(groups|projects)/[0-9]+/hooks/[0-9]+$`)

func (w *hooking) pathOf(place string, h hook) string {
	at := "groups/" + number(w.group.ID)
	if place != "" {
		at = "projects/" + number(h.Project)
	}
	return at + "/hooks/" + number(h.ID)
}

// missed is what GitLab could not deliver. ONLY THE FAILURES ARE READ: of a busy group the
// log has many thousands that were taken, and the engine knows those itself.
func missed(ctx context.Context, run *module.Run, q module.MissedQuestion) ([]module.Try, error) {
	o, err := opened(ctx, run, q.Question)
	if err != nil {
		return nil, err
	}
	w := &hooking{owner: o, q: module.WebhookQuestion{Question: q.Question, Address: q.Address}, mark: q.Company.Text("mark")}
	hooks, err := w.leading(ctx)
	if err != nil {
		return nil, err
	}
	all, err := ofEach(hooks, func(path string) ([]module.Try, error) { return o.failures(ctx, path, q.Since) })
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(all, func(a, b module.Try) int { return b.At.Compare(a.At) })
	return all[:min(len(all), mostTries)], nil
}

// leading are the webhooks of ours that lead to the engine's address. They are on the
// group, or else on its projects.
func (w *hooking) leading(ctx context.Context) ([]string, error) {
	here := func(place string) (paths []string, err error) {
		held, err := w.hooks(ctx, place)
		if notServed(err) {
			return nil, nil
		}
		for _, h := range held {
			if h.URL == w.q.Address {
				paths = append(paths, w.pathOf(place, h))
			}
		}
		return paths, err
	}
	if all, err := here(""); err != nil || len(all) > 0 {
		return all, err
	}
	projects, err := w.hooked(ctx)
	if err != nil {
		return nil, err
	}
	return ofEach(projects, here)
}

// ofEach is what all of these have, side by side as [each] has it.
func ofEach[T, R any](all []T, of func(T) ([]R, error)) ([]R, error) {
	got := make([][]R, len(all))
	err := each(all, func(i int, one T) (err error) {
		got[i], err = of(one)
		return err
	})
	return slices.Concat(got...), err
}

// failures are the tries of one webhook since then that the engine did not take, the
// newest first. GitLab does not say which of them somebody asked for, and it tries nothing
// twice by itself, so that is each but the oldest one of an event.
func (gl api) failures(ctx context.Context, path string, since time.Time) ([]module.Try, error) {
	var all []module.Try
	seen := map[int64]bool{}
	for page := 1; page <= eventPages; page++ {
		var rows []event
		err := gl.get(ctx, "/"+path+"/events?status=server_failure&per_page="+number(eventsAPage)+"&page="+number(int64(page)), &rows)
		if gone(err) { // the webhook, since it was listed
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		older := false
		for _, e := range rows {
			if older = older || e.At.Before(since); e.At.Before(since) || seen[e.ID] || e.delivery() == "" {
				continue // one without its id was never signed, and the engine takes none of those
			}
			seen[e.ID] = true // a new failure moves the rows on to the next page
			all = append(all, module.Try{Delivery: e.delivery(), ID: number(e.ID), Hook: path, At: e.At, Status: int(e.Status)})
		}
		if older || len(rows) < eventsAPage {
			break
		}
	}
	first := map[string]bool{}
	for i := range slices.Backward(all) {
		all[i].Again = first[all[i].Delivery]
		first[all[i].Delivery] = true
	}
	return all, nil
}

// resend has GitLab send an event again, which it does before it answers.
//
// GITLAB SENDS NOTHING THROUGH A WEBHOOK THAT IT STOPPED, and it stops one after four
// failures in a row, so after most of what is missed. That one is woken first.
func resend(ctx context.Context, run *module.Run, q module.ResendQuestion) (module.ResendAnswer, error) {
	id, err := strconv.ParseInt(q.ID, 10, 64)
	if err != nil || !hookPath.MatchString(q.Hook) {
		return module.ResendAnswer{}, &module.Refused{Said: "GitLab has no event " + q.ID + " of a webhook " + q.Hook + "."}
	}
	gl, path := asCompany(run, q.Question), "/"+q.Hook
	var h hook
	if err := gl.get(ctx, path, &h); err != nil {
		return module.ResendAnswer{}, notAgain(err)
	}
	if h.URL != q.Address {
		return module.ResendAnswer{}, &module.Refused{Said: "The webhook leads to another address by now, and GitLab would send the event there."}
	}
	if h.stopped() {
		if err := gl.wake(ctx, path, h); err != nil {
			return module.ResendAnswer{}, notAgain(err)
		}
	}
	var sent struct {
		Status *answered `json:"response_status"`
	}
	if err := gl.call(ctx, http.MethodPost, path+"/events/"+number(id)+"/resend", nil, &sent); err != nil {
		return module.ResendAnswer{}, notAgain(err)
	}
	if sent.Status == nil {
		return module.ResendAnswer{}, nil
	}
	return module.ResendAnswer{Status: new(int(*sent.Status))}, nil
}

// notAgain is GitLab's no as what a person reads, and any other error as it is.
func notAgain(err error) error {
	no := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden, module.OutcomeGone, module.OutcomeWrong)
	if no == nil {
		return err
	}
	return &module.Refused{Said: "GitLab did not send the event again" + no.reason()}
}

// noted stands behind the mark and the key in the description of a webhook that GitLab had
// stopped, before the time at which that was seen.
//
// IT IS KEPT AT GITLAB, because the answer that has an event sent again wakes the webhook,
// and has nothing to keep with the engine. The next look at the webhook finds it working,
// and would say nothing of what is lost.
const noted = ", stopped, seen at: "

// note takes the description apart: what it says for good, and when GitLab was seen to
// have stopped the webhook. That is zero for one it did not stop, or so long ago that
// nobody has to hear of it any more.
func (h hook) note() (description string, stopped time.Time) {
	description, when, _ := strings.Cut(h.Description, noted)
	if at, err := time.Parse(time.RFC3339, when); err == nil && time.Since(at) < logged {
		stopped = at
	}
	return description, stopped
}

func withNote(description string, stopped time.Time) string {
	if stopped.IsZero() {
		return description
	}
	return description + noted + stopped.UTC().Format(time.RFC3339)
}

// wake has GitLab send to a webhook again that it stopped: a test does that where the
// engine answers it. THE NOTE COMES FIRST. If the test then fails, the webhook is still
// stopped, which counts for more. The other way about, a note that fails is a loss that
// nobody hears of.
func (gl api) wake(ctx context.Context, path string, h hook) error {
	description, _ := h.note()
	body := map[string]any{"url": h.URL, "description": withNote(description, time.Now())}
	if err := gl.call(ctx, http.MethodPut, path, body, nil); err != nil {
		return err
	}
	return gl.call(ctx, http.MethodPost, path+"/test/push_events", nil, nil)
}

// tellsMissed says what is lost with a webhook that GitLab had stopped: it neither sent
// nor logged what happened until the webhook was woken.
func (w *hooking) tellsMissed(place string, stopped time.Time) {
	w.finds(module.Found{
		Kind: module.DeliveriesMissed, Title: "GitLab had stopped its webhook",
		Said:   "After failures GitLab sent nothing to the webhook on " + w.at(place) + " until " + until(stopped) + ", and it does not keep what happened in the meantime.",
		Remedy: "Look through the issues, merge requests, comments and pipelines that changed before then",
		URL:    w.link(w.settingsOf(place)),
	})
}
