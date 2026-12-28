package module

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// Nobody is what a request is signed as that carries no credential.
const Nobody = "nobody"

// HTTP is a client whose requests the engine sends, signed as this one of the
// definition's auths, or as [Nobody]. A vendor's package takes it as it takes any other:
// it leaves the credential out, which the engine adds. Requests of several goroutines go
// out side by side.
//
// The engine sends a request to the definition's hosts alone. It follows a redirect where
// it may, waits where the vendor asks it to, and tries a request again that only reads.
// What it did not send is a [*CallError], which errors.As finds.
func (r *Run) HTTP(as string) *http.Client {
	return &http.Client{
		Transport: &transport{run: r, as: as},
		// One that comes back is the vendor's answer.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// HTTPFor is [Run.HTTP] for an auth that has `where` in the definition: where is what these
// requests are signed for, by the names there, such as {"project": "abc-0001"}. The vendor
// reads it in what signs a request and in no other part.
//
// IT NEEDS EVERY WORD, AND EACH AS THE DEFINITION ALLOWS IT. The engine sends no request with
// one missing, one too many, or one that is something else.
func (r *Run) HTTPFor(as string, where map[string]string) *http.Client {
	c := r.HTTP(as)
	c.Transport = &transport{run: r, as: as, where: maps.Clone(where)}
	return c
}

// Outcome is what the definition makes of a vendor's answer.
type Outcome string

// The outcomes, each with the statuses it stands for where the definition's `answers`
// say nothing else.
const (
	OutcomeYes       Outcome = "yes"       // 2xx
	OutcomeRefused   Outcome = "refused"   // 401: the credential is not good
	OutcomeForbidden Outcome = "forbidden" // 403: it may not do this
	OutcomeGone      Outcome = "gone"      // 404 and 410: there is no such thing
	OutcomeBusy      Outcome = "busy"      // 429, after the engine has waited and tried again
	OutcomeDown      Outcome = "down"      // 5xx
	OutcomeWrong     Outcome = "wrong"     // anything else
)

// OutcomeOf is what the definition makes of an answer to a request of [Run.HTTP]'s. So a
// program need not know a second time how its vendor says no.
func OutcomeOf(resp *http.Response) Outcome {
	if resp == nil || resp.Request == nil {
		return ""
	}
	outcome, _ := resp.Request.Context().Value(outcomeKey{}).(Outcome)
	return outcome
}

type outcomeKey struct{}

// Keep is a context for a request whose answer brings a value the engine is to keep, a
// secret most of all: place is what the definition calls it, such as "agent.token", with
// `by: program` there, and path is where the answer holds it, such as "result.value". The
// engine takes it out before this program reads the answer, which has "[withheld]" in a
// secret's place.
//
// A CREDENTIAL THAT IS NOT KEPT IS LOST, and it exists at the vendor all the same. So ask
// [Kept.Err] once the request is answered, and undo it there where it says no.
func Keep(ctx context.Context, place, path string) (context.Context, *Kept) {
	k := &Kept{place: place, path: path}
	k.beside, _ = ctx.Value(keptKey{}).(*Kept)
	return context.WithValue(ctx, keptKey{}, k), k
}

type keptKey struct{}

// Kept is what came of keeping one value.
type Kept struct {
	place, path string
	beside      *Kept // what the context it was made from keeps

	mu   sync.Mutex
	done bool
	why  error
}

// Err is nil once the engine has kept the value, and why it has not before that.
func (k *Kept) Err() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	switch {
	case k.done:
		return nil
	case k.why != nil:
		return fmt.Errorf("%s is not kept: %w", k.place, k.why)
	}
	return fmt.Errorf("%s is not kept: no request was made with its context", k.place)
}

// heard takes in what came of a request that was to bring it.
func (k *Kept) heard(why error) {
	for ; k != nil; k = k.beside {
		k.mu.Lock()
		k.done, k.why = k.done || why == nil, why
		k.mu.Unlock()
	}
}

// places are what a request is to keep, and where its answer has each.
func (k *Kept) places() map[string]string {
	if k == nil {
		return nil
	}
	places := k.beside.places()
	if places == nil {
		places = map[string]string{}
	}
	places[k.place] = k.path
	return places
}

// request is one as the engine reads it.
type request struct {
	Method  string            `json:"method"`
	URL     any               `json:"url"` // a text, or pieces where an id goes into it ([Brought])
	As      string            `json:"as"`
	Where   map[string]string `json:"where,omitempty"`
	Agent   string            `json:"agent,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    []any             `json:"body,omitempty"`
	Keeps   map[string]string `json:"keeps,omitempty"`
}

// transport sends requests through the engine.
type transport struct {
	run   *Run
	as    string
	where map[string]string
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	kept, _ := ctx.Value(keptKey{}).(*Kept)
	r, err := t.send(req, kept)
	if err != nil {
		kept.heard(err)
		return nil, err
	}
	switch {
	case r.Unkept != "":
		kept.heard(errors.New(r.Unkept))
	case r.Outcome != OutcomeYes:
		kept.heard(fmt.Errorf("the vendor's answer is %d, which is %q", r.Status, r.Outcome))
	default:
		kept.heard(nil)
	}
	resp := &http.Response{
		Status:     strings.TrimSpace(strconv.Itoa(r.Status) + " " + http.StatusText(r.Status)),
		StatusCode: r.Status,
		Proto:      "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header:        make(http.Header, len(r.Headers)),
		ContentLength: -1,
		Body:          http.NoBody,
		Request:       req.WithContext(context.WithValue(ctx, outcomeKey{}, r.Outcome)),
	}
	for name, value := range r.Headers {
		resp.Header.Set(name, value)
	}
	switch piece := r.piece(); {
	case r.rest != nil:
		r.rest.wait = func(came <-chan struct{}) error { return t.run.wait(ctx, came) }
		resp.Body = r.rest
	case req.Method == http.MethodHead:
		if n, err := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64); err == nil {
			resp.ContentLength = n
		}
	default:
		resp.Body, resp.ContentLength = io.NopCloser(strings.NewReader(string(piece))), int64(len(piece))
	}
	return resp, nil
}

// send has the engine send req, and is its answer.
func (t *transport) send(req *http.Request, kept *Kept) (*result, error) {
	r, err := requestOf(req, t.as, t.where)
	if err != nil {
		return nil, err
	}
	if _, needs := r.URL.([]any); needs || slices.ContainsFunc(r.Body, func(part any) bool { _, is := part.(brought); return is }) {
		return nil, errors.New("a Brought stands in the writes of a plan alone: the program reads the answers to its own requests")
	}
	r.Agent, r.Keeps = t.run.agent, kept.places()
	return t.run.talk.ask(req.Context(), t.run.over, "send", r, true)
}

// requestOf is req as the engine reads it, signed as this one of the definition's auths, for
// where. It reads the body to its end. Of the marks, only one of [Brought] may be in the address.
func requestOf(req *http.Request, as string, where map[string]string) (request, error) {
	var body []byte
	if req.Body != nil {
		defer req.Body.Close()
		var err error
		// One byte more than fits says that it does not.
		if body, err = io.ReadAll(io.LimitReader(req.Body, maxLine+1)); err != nil {
			return request{}, err
		}
	}
	if req.Host != "" && req.Host != req.URL.Host {
		return request{}, fmt.Errorf("a request goes to the host of its address, and can't name another one (%s)", req.Host)
	}
	to := *req.URL
	to.Fragment, to.RawFragment = "", ""
	in := "json"
	if of, _, err := mime.ParseMediaType(req.Header.Get("Content-Type")); err == nil && of == "application/x-www-form-urlencoded" {
		in = "form"
	}
	url := to.String()
	r := request{Method: cmp.Or(req.Method, http.MethodGet), URL: url, As: as, Where: where, Headers: headers(req.Header), Body: pieces(body, in)}
	for i, said := range slices.Insert(slices.Collect(maps.Values(r.Headers)), 0, url) {
		for _, found := range marks().FindAllStringSubmatch(said, -1) {
			if found[1] == isBrought && i == 0 {
				continue
			}
			place := "body of a request alone, and this one has it in its address or in a header"
			if found[1] == isBrought {
				place = "address and the body of a request alone, and this one has it in a header"
			}
			return request{}, fmt.Errorf("a %s stands in the %s", found[1], place)
		}
	}
	if marks().MatchString(url) {
		r.URL = pieces([]byte(url), in)
	}
	return r, nil
}

// Which function a mark is from.
const (
	isSecret  = "Secret"
	isFile    = "FileBytes"
	isBrought = "Brought"
)

// marked stands in a request for what only the engine has: the secret or the file at a place,
// or an id that an earlier request brings. It has letters, digits and hyphens alone, so it is
// the same in an address, in JSON and in a form.
func marked(is, place string) string {
	return is + "-" + mark() + "-" + hex.EncodeToString([]byte(place)) + "-"
}

// mark is in each of this run's marks. Nobody knows it before, so no text of a vendor's or an
// agent's has one in it that a program would send on.
var mark = sync.OnceValue(rand.Text)

var marks = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile("(" + isSecret + "|" + isFile + "|" + isBrought + ")-" + mark() + "-([0-9a-f]*)-")
})

// pieces are a body, or an address, as the engine reads it: its text and its bytes, and what
// stands for a secret, a file or an id between them.
func pieces(body []byte, in string) (all []any) {
	from := 0
	for _, at := range marks().FindAllSubmatchIndex(body, -1) {
		place, err := hex.DecodeString(string(body[at[4]:at[5]]))
		if err != nil {
			continue
		}
		all = append(all, piece(body[from:at[0]])...)
		switch string(body[at[2]:at[3]]) {
		case isFile:
			all = append(all, sent{File: string(place)})
		case isBrought:
			all = append(all, brought{From: string(place)})
		default:
			all = append(all, told{Secret: string(place), In: in})
		}
		from = at[1]
	}
	return append(all, piece(body[from:])...)
}

// piece is a part of a body, as a text wherever it is one. There is none for no bytes.
func piece(part []byte) []any {
	switch {
	case len(part) == 0:
		return nil
	case utf8.Valid(part):
		return []any{string(part)}
	}
	return []any{map[string][]byte{"bytes": part}}
}

// headers are a request's, each as one text. Go's own transport writes those left out
// here by itself, or does not send them, and the engine writes them for a program.
func headers(of http.Header) map[string]string {
	out := make(map[string]string, len(of))
	for name, values := range of {
		switch http.CanonicalHeaderKey(name) {
		case "Host", "Content-Length", "Transfer-Encoding", "Trailer", "Connection", "User-Agent", "Accept-Encoding":
		case "Cookie":
			out[name] = strings.Join(values, "; ")
		default:
			out[name] = strings.Join(values, ", ")
		}
	}
	return out
}
