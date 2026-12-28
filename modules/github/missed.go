package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// GitHub delivers an event once. It keeps a log of that for three days, and sends again what
// it is asked to.

const (
	// logPages is how much of a webhook's log is read, the newest first: 3,000 tries. Of a
	// busier one the oldest stay unread, rather than spend the hour's requests on them.
	logPages = 30

	// mostTries is what the engine takes in one answer.
	mostTries = 1_000
)

// attempt is one try of GitHub's to deliver, in the log of a webhook.
type attempt struct {
	ID     int64     `json:"id"`
	GUID   string    `json:"guid"` // of the event, and the same in every try and at every webhook
	At     time.Time `json:"delivered_at"`
	Again  bool      `json:"redelivery"`
	Status int       `json:"status_code"`
	Event  string    `json:"event"`
}

func (a attempt) taken() bool { return a.Status >= 200 && a.Status <= 299 }

// status is what the engine answered, and 0 where it did not.
func (a attempt) status() int {
	if a.Status < 100 || a.Status > 599 {
		return 0
	}
	return a.Status
}

// sender is a webhook that leads to the address asked about.
type sender struct {
	api
	path string
	id   string // which tells it from others there, and is empty for the one of an app
}

// senders are the webhooks that lead to the address. ONE THAT LEADS ELSEWHERE IS NONE OF THEM:
// GitHub would send an event again to there.
func senders(ctx context.Context, run *module.Run, q module.DeliveriesQuestion) ([]sender, error) {
	if q.Agent != nil {
		gh := apiOf(run, q.Question, "app")
		var there leads
		err := gh.get(ctx, appsSetting, nil, &there)
		if came(err, module.OutcomeGone) || err == nil && there.URL != q.Address {
			return nil, nil
		}
		return []sender{{api: gh, path: appHook}}, err
	}
	if q.Company.Text("coverage") != everywhere {
		return nil, nil
	}
	o := ownerOf(run, q.Question)
	all, err := list(ctx, o.api, o.hooks(), nil, 10, itself[hook])
	if err != nil {
		return nil, o.no(err)
	}
	var here []sender
	for _, h := range all {
		if h.Config.URL == q.Address {
			here = append(here, sender{api: o.api, path: o.hook(h.ID), id: strconv.FormatInt(h.ID, 10)})
		}
	}
	return here, nil
}

// missed is each try to deliver what the engine took at none of them.
func missed(ctx context.Context, run *module.Run, q module.MissedQuestion) ([]module.Try, error) {
	from, err := senders(ctx, run, q.DeliveriesQuestion)
	if err != nil {
		return nil, err
	}
	taken, tries := map[string]bool{}, []module.Try{}
	for _, s := range from {
		all, err := s.log(ctx, q.Since)
		if err != nil {
			return nil, err
		}
		for _, a := range all {
			if a.taken() {
				taken[a.GUID] = true
			}
			tries = append(tries, module.Try{
				Delivery: a.GUID, ID: strconv.FormatInt(a.ID, 10), Hook: s.id, At: a.At, Status: a.status(), Again: a.Again,
			})
		}
	}
	tries = slices.DeleteFunc(tries, func(t module.Try) bool { return taken[t.Delivery] })
	slices.SortStableFunc(tries, func(a, b module.Try) int { return b.At.Compare(a.At) })
	return tries[:min(len(tries), mostTries)], nil
}

// log is what the webhook tried since then, of the events that the definition reads. An app is
// sent others that nobody asked for, and its first ping is signed with a secret of GitHub's.
//
// IT IS READ WHOLE. GitHub can leave out what was taken, but then it also leaves out what got
// no answer at all, and that is what happens while Crewlet is down.
func (s sender) log(ctx context.Context, since time.Time) (all []attempt, err error) {
	asks := url.Values{"per_page": {strconv.Itoa(aPage)}}
	for range logPages {
		var rows []attempt
		next, err := s.next(ctx, asks, &rows)
		if err != nil {
			return nil, err
		}
		older := false
		for _, a := range rows {
			if a.At.Before(since) {
				older = true
			} else if slices.Contains(hookEvents, a.Event) {
				all = append(all, a)
			}
		}
		if older || next == "" {
			break
		}
		asks.Set("cursor", next)
	}
	return all, nil
}

// nextPage is the address in a Link header that the next page is at.
var nextPage = regexp.MustCompile(`<([^>]*)>\s*;\s*rel="next"`)

// next reads one page of the log, and is where the one after it begins: "" after the last.
func (s sender) next(ctx context.Context, asks url.Values, rows *[]attempt) (string, error) {
	link, err := s.doing(ctx, http.MethodGet, s.path+"/deliveries", asks, nil, rows)
	if err != nil {
		return "", err
	}
	at := nextPage.FindStringSubmatch(link.Get("Link"))
	if at == nil {
		return "", nil
	}
	to, err := url.Parse(at[1])
	if err != nil {
		return "", err
	}
	return to.Query().Get("cursor"), nil
}

// resend has GitHub send an event again, which it does a moment later. The webhook is looked
// at once more, since it may lead elsewhere by now.
func resend(ctx context.Context, run *module.Run, q module.ResendQuestion) (module.ResendAnswer, error) {
	from, err := senders(ctx, run, q.DeliveriesQuestion)
	if err != nil {
		return module.ResendAnswer{}, err
	}
	i := slices.IndexFunc(from, func(s sender) bool { return s.id == q.Hook })
	if _, bad := strconv.ParseInt(q.ID, 10, 64); i < 0 || bad != nil {
		return module.ResendAnswer{}, &module.Refused{Said: "GitHub has no webhook any more that sent this event here."}
	}
	err = from[i].do(ctx, http.MethodPost, from[i].path+"/deliveries/"+q.ID+"/attempts", nil, nil, nil)
	f, no := errors.AsType[*fault](err)
	if no && f.outcome != module.OutcomeBusy && f.outcome != module.OutcomeDown {
		return module.ResendAnswer{}, &module.Refused{Said: said("GitHub did not send the event again", f)}
	}
	return module.ResendAnswer{}, err
}
