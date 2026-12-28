package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	calls   = "https://slack.com/api/"
	ourApps = "https://api.slack.com/apps" // the page that lists whatever apps a person looks after
)

// api is Slack, with its requests signed as one of the definition's auths.
type api struct{ http *http.Client }

func apiOf(run *module.Run, as string) api { return api{run.HTTP(as)} }

// fault is an answer of Slack's that is not the one asked for.
type fault struct {
	outcome module.Outcome
	call    string
	code    string // Slack's own for it, such as "not_in_channel"
	about   string // what it says beside that
}

func (f *fault) Error() string {
	said := "Slack answered " + f.call + " with " + cmp.Or(f.code, "no reason") + " (" + string(f.outcome) + ")"
	if f.about != "" {
		said += ": " + f.about
	}
	return said
}

// came is whether err is an answer of Slack's that came to one of these.
func came(err error, outcomes ...module.Outcome) bool {
	f, ok := errors.AsType[*fault](err)
	return ok && slices.Contains(outcomes, f.outcome)
}

// get makes a call that only reads.
//
// WHAT IT ASKS FOR STANDS IN THE ADDRESS. Most of these take no JSON: Slack passes over what
// stands there, and answers as if nothing had been asked.
func (a api) get(ctx context.Context, call string, query url.Values, out any) error {
	address := calls + call
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	_, err = a.do(req, call, out)
	return err
}

// post makes any other call, with a form, which each of them takes. It has the header of the
// answer too.
func (a api) post(ctx context.Context, call string, form url.Values, out any) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, calls+call, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return a.do(req, call, out)
}

func (a api) do(req *http.Request, call string, out any) (http.Header, error) {
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		return nil, refusal(resp, outcome, call)
	}
	if out == nil {
		return resp.Header, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return nil, fmt.Errorf("reading Slack's answer to %s: %w", call, err)
	}
	return resp.Header, nil
}

// refusal is Slack's no, in its own words. What it finds wrong with an app's manifest stands in
// a list, each with where that is.
func refusal(resp *http.Response, outcome module.Outcome, call string) *fault {
	var no struct {
		Error  string `json:"error"`
		Needed string `json:"needed"`
		Errors []struct {
			Message string `json:"message"`
			Pointer string `json:"pointer"`
		} `json:"errors"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&no) // One without JSON has no words worth telling.
	f := &fault{outcome: outcome, call: call, code: no.Error}
	var about []string
	if no.Needed != "" {
		about = append(about, "it needs "+no.Needed)
	}
	for _, e := range no.Errors {
		about = append(about, strings.TrimSpace(e.Message+" "+e.Pointer))
	}
	f.about = strings.Join(about, ", ")
	if f.code == "" && resp.StatusCode != http.StatusOK {
		f.code = resp.Status
	}
	return f
}

// inWords is a code of Slack's as a person or an agent is to hear it.
var inWords = map[string]string{
	"not_in_channel":       "you are not in this channel. Somebody in it has to invite you",
	"channel_not_found":    "there is no such channel, or it is a private one that you are not in",
	"thread_not_found":     "there is no such thread in this channel",
	"file_not_found":       "there is no such file, or it is in no channel that you are in",
	"file_deleted":         "somebody deleted the file",
	"invalid_ts_latest":    "that is no message's ID",
	"invalid_arguments":    "one of the IDs is not as Slack writes them",
	"missing_scope":        "the app was not approved for this yet",
	"invalid_code":         "the approval is too old by now",
	"code_already_used":    "the approval was used already",
	"app_management_limit": "the workspace has as many apps as it may have",
}

// no is err as a person or an agent is to hear it, where it is Slack that does not do this.
func no(err error, what string) error {
	f, ok := errors.AsType[*fault](err)
	if !ok || f.outcome == module.OutcomeBusy || f.outcome == module.OutcomeDown {
		return err
	}
	why := cmp.Or(inWords[f.code], f.code, "it gives no reason")
	if f.about != "" {
		why += " (" + f.about + ")"
	}
	return &module.Refused{Said: "Slack does not " + what + ": " + why + "."}
}

// page is one page of a listing: how the next one is asked for, and "" after the last.
type page struct {
	Meta struct {
		Next string `json:"next_cursor"`
	} `json:"response_metadata"`
}

func (p page) next() string { return p.Meta.Next }

// pages reads a listing page by page until it ends or enough says so, and is whether it was cut
// off after most of them.
func pages[P interface{ next() string }](ctx context.Context, a api, call string, query url.Values, most int, each func(P)) (short bool, err error) {
	for range most {
		var got P
		if err := a.get(ctx, call, query, &got); err != nil {
			return false, err
		}
		each(got)
		if got.next() == "" {
			return false, nil
		}
		query.Set("cursor", got.next())
	}
	return true, nil
}

// together does these side by side, and is what went wrong with any of them.
func together(all ...func() error) error {
	errs := make([]error, len(all))
	var running sync.WaitGroup
	for i, do := range all {
		running.Go(func() { errs[i] = do() })
	}
	running.Wait()
	return errors.Join(errs...)
}

// and lists words as a sentence does.
func and(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	last := len(words) - 1
	return strings.Join(words[:last], ", ") + " and " + words[last]
}
