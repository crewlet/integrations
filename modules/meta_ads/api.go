package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/crewlet/integrations/modules/meta_ads/meta"
	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	origin = "https://graph.facebook.com"
	home   = "https://business.facebook.com/settings/system-users"
	apps   = "https://developers.facebook.com/apps/"
)

// api is Meta's API, as the company's system user or as an agent's own.
type api struct {
	run *module.Run
	now time.Time
	has module.Values // what the company gave

	// agent is whose own system user it works as, or changes, and else empty.
	agent string

	// about is the ad account that the calls are about, once it is known.
	about string

	tokens once[string, token]
	tasks  once[string, map[string][]string] // of the users of each ad account
}

func apiOf(run *module.Run, q module.Question) *api {
	return &api{run: run, now: q.Now, has: q.Company}
}

// of is the key of something that is remembered of one agent's own system user.
func (a *api) of(key string) string {
	if a.agent == "" {
		return key
	}
	return key + "/" + a.agent
}

// fault is an answer of Meta's that is not the one asked for.
type fault struct {
	own           bool // to an agent's own system user
	op            string
	status        int
	code, subcode int
	said          string
	outcome       module.Outcome
	transient     bool
}

func (f *fault) Error() string {
	return fmt.Sprintf("Meta did not answer %s (%d, code %d/%d): %s", f.op, f.status, f.code, f.subcode, cmp.Or(f.said, "it gave no reason"))
}

// The codes of Meta's that are told apart.
const (
	codeWrong   = 100     // also what it says of a field that a thing does not have
	codeRights  = 10      // and 200 to 299
	codeRetired = 2635    // the version of the API is gone
	codeOften   = 613     // a limit, and with the next one that of an ad set's budget
	oftenBudget = 1487632 // four changes in an hour
	tooMuchData = 1487534 // of a read that has to be a report
)

// down reports whether Meta may well answer later.
func (f *fault) down() bool {
	return f.outcome == module.OutcomeBusy || f.outcome == module.OutcomeDown || f.transient
}

// person is what somebody has to do about it, and nil where Meta is only down.
func (f *fault) person() *module.Refused {
	switch {
	case f.down():
		return nil
	case f.outcome == module.OutcomeRefused && f.own:
		return &module.Refused{Said: "Meta does not take your own token any more" + colon(f.said),
			Remedy: "Crewlet makes a new one by itself. Try again in a few minutes"}
	case f.outcome == module.OutcomeRefused:
		return &module.Refused{Said: "Meta does not take the token any more" + colon(f.said),
			Remedy: "Generate a new one for the system user, and paste it in the connection's settings", URL: home}
	case f.code == codeRetired:
		return &module.Refused{Said: "Meta has turned off the version " + meta.Version + " of its API.",
			Remedy: "Install the newest version of this module"}
	case f.code == codeOften && f.subcode == oftenBudget:
		return refuse("Meta changes an ad set's budget four times in an hour at the most. Try again in an hour.")
	case f.code == codeRights, f.code >= 200 && f.code < 300, f.outcome == module.OutcomeForbidden:
		who := "The company's system user"
		if f.own {
			who = "Your own system user"
		}
		return &module.Refused{Said: who + " may not do this at Meta" + colon(f.said),
			Remedy: "Assign it what it works on, with a task that allows this, in Business Settings, under System users", URL: home}
	}
	return refuse("Meta refused this: %s", cmp.Or(f.said, strconv.Itoa(f.status)))
}

// colon is what else was said behind a colon, or a full stop where that is nothing.
func colon(said string) string {
	if said == "" {
		return "."
	}
	return ": " + said
}

// told is err as an agent reads it: what Meta said, or that Meta did not answer.
func told(err error) error {
	f, ok := errors.AsType[*fault](err)
	if !ok {
		return err
	}
	if r := f.person(); r != nil {
		return r
	}
	if f.outcome == module.OutcomeBusy {
		return refuse("Meta asks for fewer calls: %s Try again in a few minutes.", cmp.Or(f.said, "the company's app made too many."))
	}
	return refuse("Meta did not answer (%d). Try again in a few minutes.", f.status)
}

// refuse is a call that is not made, or an answer that is not shown.
func refuse(format string, args ...any) *module.Refused {
	return &module.Refused{Said: fmt.Sprintf(format, args...)}
}

// params are what a request takes, by Meta's names.
type params map[string]any

// brought is an id that an earlier request of the same plan brings, by that one's name.
type brought string

func (b brought) MarshalJSON() ([]byte, error) { return json.Marshal(module.Brought(string(b))) }

// unsent are the parameters that no request has. TWO ARE THE CREDENTIAL, which the engine adds. A
// METHOD WOULD TURN A READ INTO A DELETE, and a batch or ids would reach what nobody looked at.
var unsent = []string{"access_token", "appsecret_proof", "appsecret_time", "method", "batch", "callback", "include_headers", "suppress_http_code", "ids"}

// request is one of the API's. EVERY REQUEST OF THIS PROGRAM IS MADE HERE, those that it sends
// and those that it plans, so nothing gets round what is refused: a name that is unsent, also
// where it stands inside a JSON text.
//
// What a write takes stands in its body, and all else in the address.
func request(ctx context.Context, method, path string, with params) (*http.Request, error) {
	form := url.Values{}
	for _, name := range slices.Sorted(maps.Keys(with)) {
		if err := sendable(name, with[name], true); err != nil {
			return nil, err
		}
		value, err := written(with[name])
		if err != nil {
			return nil, err
		}
		form.Set(name, value)
	}
	at, body := origin+path, ""
	if method == http.MethodPost || method == http.MethodPut {
		body = form.Encode()
	} else if len(form) > 0 {
		at += "?" + form.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, at, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return req, nil
}

// sendable is an error for a name that no request has. Inside of a value only the credential's are
// refused: Meta has a method of its own in some of its objects.
func sendable(name string, v any, top bool) error {
	plain := strings.ToLower(strings.TrimSpace(name))
	if top && !paramShape().MatchString(name) {
		return refuse("%q is no name of a parameter at Meta.", inLine(name, 60))
	}
	if i := slices.Index(unsent, plain); i >= 0 && (top || i < 3) {
		return refuse("No call takes the parameter %s.", plain)
	}
	switch v := opened(v).(type) {
	case map[string]any:
		for k, one := range v {
			if err := sendable(k, one, false); err != nil {
				return err
			}
		}
	case []any:
		for _, one := range v {
			if err := sendable("", one, false); err != nil {
				return err
			}
		}
	}
	return nil
}

// written is a parameter as Meta takes it in a form: a text as it is, and all else as JSON.
func written(v any) (string, error) {
	switch v := v.(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	case brought:
		return module.Brought(string(v)), nil
	}
	from, err := plainly(v)
	return string(from), err
}

// opened is a value with its JSON text read, where it is one. Meta reads a text that holds a list
// or an object as that.
func opened(v any) any {
	text, ok := v.(string)
	if !ok {
		return v
	}
	if text = strings.TrimSpace(text); text == "" || text[0] != '{' && text[0] != '[' {
		return v
	}
	var in any
	if decode(strings.NewReader(text), &in) != nil {
		return v
	}
	return in
}

// decode reads JSON with its numbers as Meta wrote them: a float would round an ID past 2^53.
func decode(from io.Reader, to any) error {
	d := json.NewDecoder(from)
	d.UseNumber()
	if err := d.Decode(to); err != nil {
		return err
	}
	if d.More() {
		return errors.New("there is more behind it")
	}
	return nil
}

// plainly writes v as JSON with < and & as they are. No browser reads it.
func plainly(v any) ([]byte, error) {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	err := e.Encode(v)
	return bytes.TrimSpace(out.Bytes()), err
}

// open makes a request, signed as that, and is its answer. The caller closes it.
func (a *api) open(ctx context.Context, as, method, path string, with params) (*http.Response, error) {
	req, err := request(ctx, method, path, with)
	if err != nil {
		return nil, err
	}
	resp, err := a.run.HTTP(as).Do(req)
	if err != nil {
		return nil, err
	}
	a.counts(ctx, resp.Header)
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		defer resp.Body.Close()
		f := faultOf(resp, method+" "+path, outcome)
		f.own = as == agentToken
		return nil, f
	}
	return resp, nil
}

func faultOf(resp *http.Response, op string, outcome module.Outcome) *fault {
	f := &fault{op: op, status: resp.StatusCode, outcome: outcome}
	var answer struct {
		Error struct {
			Message   string `json:"message"`
			ForPeople string `json:"error_user_msg"`
			Code      int    `json:"code"`
			Subcode   int    `json:"error_subcode"`
			Transient bool   `json:"is_transient"`
		} `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer) != nil {
		return f // an answer that is no JSON has no words of Meta's
	}
	in := answer.Error
	f.code, f.subcode, f.transient, f.said = in.Code, in.Subcode, in.Transient, inLine(cmp.Or(in.ForPeople, in.Message), 400)
	return f
}

// into makes a request, and reads its answer into out.
func (a *api) into(ctx context.Context, as, method, path string, with params, out any) error {
	resp, err := a.open(ctx, as, method, path, with)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := decode(resp.Body, out); err != nil {
		return fmt.Errorf("reading Meta's answer to %s %s: %w", method, path, err)
	}
	return nil
}

// at is a path below the version, and empty steps are none.
func at(steps ...string) string { return "/" + meta.Version + "/" + strings.Join(steps, "/") }

// paging is where a list goes on. MOST OF WHAT META SAYS HERE IS A LINK WITH THE TOKEN IN IT, so
// the cursor alone is read.
type paging struct {
	Cursors struct {
		After string `json:"after"`
	} `json:"cursors"`
	Next string `json:"next"`
}

func (p paging) after() string {
	if p.Next == "" {
		return ""
	}
	return p.Cursors.After
}

// every reads all that a list has, page after page, until each says no. more is whether it had
// more pages than most.
func every[T any](ctx context.Context, a *api, path string, with params, most int, each func(T) (bool, error)) (more bool, err error) {
	as, err := a.as(ctx, meta.Read, []string{"ads_read"})
	if err != nil {
		return false, err
	}
	return all(ctx, a, as, path, with, most, each)
}

// all is the same, signed as that.
func all[T any](ctx context.Context, a *api, as, path string, with params, most int, each func(T) (bool, error)) (more bool, err error) {
	with = maps.Clone(with)
	for range most {
		var answer struct {
			Data   []T    `json:"data"`
			Paging paging `json:"paging"`
		}
		if err := a.into(ctx, as, http.MethodGet, path, with, &answer); err != nil {
			return false, err
		}
		for _, one := range answer.Data {
			if on, err := each(one); err != nil || !on {
				return false, err
			}
		}
		next := answer.Paging.after()
		if next == "" {
			return false, nil
		}
		with["after"] = next
	}
	return true, nil
}

// usage is how much of what Meta allows in an hour is used up in one ad account.
type usage struct {
	Percent int       `json:"percent"`
	Read    time.Time `json:"read"`

	// Regain is when Meta answers again, where all of it is used up.
	Regain time.Time `json:"regain,omitzero"`
}

const (
	// kept is the part of the calls that agents' reads leave for what is changed: a tenth.
	kept = 10

	// usageFor is how long it is good for. Meta says it with every answer.
	usageFor = 5 * time.Minute
)

// counts remembers what an answer's headers say of the calls that are used up, and how many the
// company's app is allowed.
func (a *api) counts(ctx context.Context, h http.Header) {
	per := map[string]usage{}
	var own struct {
		Percent float64 `json:"acc_id_util_pct"`
		Tier    string  `json:"ads_api_access_tier"`
	}
	if a.about != "" && json.Unmarshal([]byte(h.Get("X-Ad-Account-Usage")), &own) == nil {
		per[strings.TrimPrefix(a.about, "act_")] = usage{Percent: int(own.Percent), Read: a.now}
		a.tier(ctx, own.Tier)
	}
	var said map[string][]struct {
		Calls  float64 `json:"call_count"`
		CPU    float64 `json:"total_cputime"`
		Time   float64 `json:"total_time"`
		Regain float64 `json:"estimated_time_to_regain_access"` // in minutes
		Tier   string  `json:"ads_api_access_tier"`
	}
	if json.Unmarshal([]byte(h.Get("X-Business-Use-Case-Usage")), &said) != nil {
		said = nil // it is not there, or in a form that nobody knows
	}
	for id, all := range said {
		u := usage{Percent: per[id].Percent, Read: a.now}
		for _, one := range all {
			u.Percent = max(u.Percent, int(one.Calls), int(one.CPU), int(one.Time))
			if until := a.now.Add(time.Duration(one.Regain) * time.Minute); one.Regain > 0 && until.After(u.Regain) {
				u.Regain = until
			}
			a.tier(ctx, one.Tier)
		}
		per[id] = u
	}
	for id, u := range per {
		if digits().MatchString(id) {
			a.remember(ctx, "usage/act_"+id, u)
		}
	}
}

// tier remembers how many calls Meta allows the company's app, where it says so.
func (a *api) tier(ctx context.Context, tier string) {
	if tier != "" {
		a.remember(ctx, "tier", tier)
	}
}

// spare refuses a read that would take of the calls kept back, as far as this node knows of them.
func (a *api) spare(ctx context.Context, account string) error {
	var u usage
	there, err := a.run.Recall(ctx, "usage/"+account, &u)
	switch {
	case err != nil || !there:
		return nil //nolint:nilerr // The memory only saves calls. Nothing rests on it.
	case a.now.Before(u.Regain):
		return refuse("Meta answers no call about %s for now. Try again in %s.", account, minutes(u.Regain.Sub(a.now)))
	case a.now.Sub(u.Read) < usageFor && u.Percent >= 100-100/kept:
		return refuse("The company has used up %d%% of the calls that Meta allows in an hour for %s, and the rest is kept for changes. Try again in %s.",
			u.Percent, account, minutes(usageFor-a.now.Sub(u.Read)))
	}
	return nil
}

func minutes(d time.Duration) string {
	if n := int((d + time.Minute - 1) / time.Minute); n > 1 {
		return strconv.Itoa(n) + " minutes"
	}
	return "a minute"
}

// remember keeps value for later runs. What can't be kept is read again.
func (a *api) remember(ctx context.Context, key string, value any) {
	if err := a.run.Remember(ctx, key, value); err != nil {
		a.run.Log().DebugContext(ctx, "not remembered", "key", key, "why", err)
	}
}

// inLine is text in one line of at most n characters.
func inLine(text string, n int) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return text
}
