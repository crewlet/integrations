package moduletest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	maxAnswer = 8 << 20 // an answer of the vendor's
	maxHops   = 5       // how often one request is sent on

	// userAgent is what a vendor reads of who asks.
	userAgent = "crewlet-engine"
)

// request is one that a program asks for.
type request struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	As      string            `json:"as"`
	Where   map[string]string `json:"where"`
	Agent   string            `json:"agent"`
	Headers map[string]string `json:"headers"`
	Body    []piece           `json:"body"`
	Keeps   map[string]string `json:"keeps"`
}

// piece is a part of a request's body.
type piece struct {
	text   []byte
	from   string // or what brings an id, in a write of a plan
	file   string // or the place of a file
	secret string // or that of a secret
	in     string // how that is written, "json" or "form"
}

func (p *piece) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	if d.PeekKind() == '"' {
		var text string
		err := jsonv2.UnmarshalDecode(d, &text)
		p.text = []byte(text)
		return err
	}
	var o struct {
		Bytes  *[]byte `json:"bytes"`
		File   *string `json:"file"`
		From   *string `json:"from"`
		Secret *string `json:"secret"`
		In     string  `json:"in"`
	}
	if err := jsonv2.UnmarshalDecode(d, &o); err != nil {
		return err
	}
	kinds := 0
	for _, is := range []bool{o.Bytes != nil, o.File != nil, o.From != nil, o.Secret != nil} {
		if is {
			kinds++
		}
	}
	switch {
	case o.Secret == nil && o.In != "":
		return errors.New("a piece of a body says what it is written in where it is a secret, and nowhere else")
	case kinds != 1:
		return errOfKind
	case o.Bytes != nil:
		p.text = *o.Bytes
	case o.File != nil && *o.File != "":
		p.file = *o.File
	case o.From != nil && *o.From != "":
		p.from = *o.From
	case o.Secret != nil:
		if p.secret, p.in = *o.Secret, o.In; p.in != "json" && p.in != "form" {
			return fmt.Errorf("a secret is written into a body as json or as a form, and not as %q", o.In)
		}
	default:
		return errOfKind
	}
	return nil
}

var errOfKind = errors.New("a piece of a body is a text, bytes, a file, a secret or from")

// refusal is why the engine does not do what it is asked, in the words a program reads.
type refusal string

func (r refusal) Error() string { return string(r) }

func refuse(format string, args ...any) error { return refusal(fmt.Sprintf(format, args...)) }

// send does with a request of the program's what the engine does. holds is whether there
// is room for an answer of this many bytes.
func (r *run) send(ctx context.Context, q request, holds func(bytes int) bool) result {
	out, writes, err := r.answered(ctx, q, holds)
	no, isRefusal := errors.AsType[refusal](err)
	switch {
	case isRefusal:
		r.t.Logf("the engine refuses %s %s: %s", q.Method, q.URL, no)
		return result{Refused: string(no)}
	case ctx.Err() != nil:
		return result{Failed: "it was given up before it was done", Unsure: writes}
	case err != nil:
		r.t.Logf("%s %s has no answer: %v", q.Method, q.URL, err)
		return result{Failed: err.Error(), Unsure: writes}
	}
	return out
}

// answered is what the vendor says to a request. writes is whether something may have
// changed there by then.
func (r *run) answered(ctx context.Context, q request, holds func(bytes int) bool) (out result, writes bool, err error) {
	if err = r.counts(); err != nil {
		return out, false, err
	}
	agent, err := r.whose(q.Agent)
	if err != nil {
		return out, false, err
	}
	t := &turn{run: r, agent: agent}
	var o *outgoing
	var headers http.Header
	var body []byte
	var answer message
	for more := false; ; more = true {
		o, err = t.ready(ctx, func() (*outgoing, error) { return t.allows(q) })
		if no, is := errors.AsType[*unissued](err); is && no.reads != nil && (!no.early || !r.records) {
			r.t.Logf("%s %s is not sent: %s", q.Method, q.URL, no)
			return *no.reads, false, nil
		}
		if err != nil {
			return out, false, err
		}
		if o.writes {
			r.wrote.Store(true)
		}
		if out.Status, headers, body, err = r.goes(ctx, o); err != nil {
			return out, o.writes, err
		}
		answer = read(headers, body)
		if out.Outcome = r.def.Answers.outcome(out.Status, answer); out.Outcome != module.OutcomeRefused || more || !t.again() {
			break
		}
	}
	if !holds(len(body)) {
		return out, o.writes, fmt.Errorf("the answers that this run has not read to their end come to more than %d MiB: read each, or close it", maxHeld>>20)
	}
	if out.Outcome == module.OutcomeYes && len(q.Keeps) > 0 {
		out.Unkept = t.keep(q, answer)
	}
	shows := r.shows(o)
	out.body, out.Headers = []byte(shows(string(body))), map[string]string{}
	for name, all := range headers {
		if name != "Set-Cookie" {
			out.Headers[strings.ToLower(name)] = strings.ToValidUTF8(shows(strings.Join(all, ", ")), "\uFFFD")
		}
	}
	return out, o.writes, nil
}

// read is an answer as the definition reads it.
func read(headers http.Header, body []byte) message {
	return message{body: answered(body), header: func(name string) (string, bool) {
		all := headers.Values(name)
		return strings.Join(all, ", "), len(all) > 0
	}}
}

// shows is what a program reads of an answer: "[withheld]" stands for what signed the
// request, and for each secret that was given to the company or to an agent whose
// question it is, or that this run has brought.
func (r *run) shows(o *outgoing) func(string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var all []string
	hidden := slices.Concat(o.secrets, r.brought, r.def.Company.secrets(r.Given))
	if r.base != nil {
		hidden = append(hidden, r.base.def.Company.secrets(r.base.Given)...)
	}
	for _, agent := range r.about {
		hidden = append(hidden, r.def.Agent.secrets(r.Agents[agent].Given)...)
	}
	for _, s := range hidden {
		all = append(all, spellings(s)...)
	}
	slices.SortFunc(all, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	var pairs []string
	for _, s := range all {
		pairs = append(pairs, s, "[withheld]")
	}
	return strings.NewReplacer(pairs...).Replace
}

// spellings are how an answer may hold a secret: as it is, and as JSON has it, where one
// encoder writes more of its characters as escapes than another.
func spellings(secret string) []string {
	all := []string{secret}
	for _, marshal := range []func(string) ([]byte, error){
		func(s string) ([]byte, error) { return json.Marshal(s) },
		func(s string) ([]byte, error) { return jsonv2.Marshal(s) },
	} {
		if quoted, err := marshal(secret); err == nil {
			inside := string(quoted[1 : len(quoted)-1])
			all = append(all, inside, strings.ReplaceAll(inside, "/", `\/`))
		}
	}
	return all
}

// outgoing is a request as it goes to the vendor.
type outgoing struct {
	method string
	url    *url.URL
	header http.Header
	body   []byte
	where  map[string]string // what it is signed for, by name

	writes  bool     // whether it may change something there
	bound   bool     // whether what signs it is good for its one address
	secrets []string // what signs it, as an answer may show it
}

// signed is o with a secret in it. One of a few characters is no secret of any vendor's,
// and stands inside plain words.
func (o *outgoing) signed(with string) {
	if len(with) >= 6 {
		o.secrets = append(o.secrets, with, url.QueryEscape(with))
	}
}

// turn is one request of a run's, and the agent whose own it may sign with and keep, if
// it is anybody's.
type turn struct {
	*run
	agent string

	brings map[string]bool // the places of the values that were fetched for it
	signed map[string]int  // those of the fetched values that sign it, and which one each is

	// Where the engine makes the request itself, to fetch such a value.
	fetch  *fetch
	asking []string // the places of the values that wait for one another, it last
}

// whose is the agent that a request is for: the one it names, or the one that the
// question is about.
func (r *run) whose(named string) (string, error) {
	switch {
	case named == "" && len(r.about) == 1:
		return r.about[0], nil
	case named != "" && !slices.Contains(r.about, named):
		return "", refuse("the question is not about an agent %q", named)
	}
	return named, nil
}

// place is what stands in a place of the definition's, for the request.
func (t *turn) place(name string) (any, error) {
	if t.fetch != nil && name == t.fetch.uses {
		return t.fetch.with, nil
	}
	if v, is, err := t.fetched(name); is {
		return v, err
	}
	v, err := t.stands(name)
	if t.fetch != nil {
		t.fetch.asked[name] = fmt.Sprint(v)
	}
	return v, err
}

// stands is what stands in a place without a fetch: what was given, or what the engine knows.
func (t *turn) stands(name string) (any, error) {
	switch name {
	case "agent.handle":
		return t.agent, nil
	case "agent.name":
		return called(t.agent), nil
	case "agent.short":
		return short(t.agent), nil
	}
	of, inHalf := t.def.half(name)
	if of == nil {
		return nil, fmt.Errorf("{%s} is no place of the definition's", name)
	}
	if of == &t.def.Agent {
		if v, is, err := of.Access.given(inHalf, t.Agents[t.agent]); is {
			return v, err
		}
	}
	return of.value(inHalf, t.given(of))
}

// given is what was given for the company, or for the agent whose request it is.
func (t *turn) given(of *party) module.Values {
	if of != &t.def.Agent {
		return t.companys(of)
	}
	if a := t.Agents[t.agent]; a != nil {
		return a.Given
	}
	return nil
}

// tells writes the secret that a body has a place for.
func (t *turn) tells(p *piece) (string, error) {
	switch {
	case t.told == "":
		return "", refuse("the question %q has no secret to write into a body: the engine writes one that it made itself (make: under keeps), "+
			"for a webhook that is to be kept, and in no test. One that the vendor makes is kept from its answer, with Keep", t.do)
	case p.secret != t.told:
		return "", refuse("%q is written into no body: only %s is, which the engine made for the vendor", p.secret, t.told)
	}
	v, err := t.place(p.secret)
	if err != nil {
		return "", err
	}
	secret, _ := v.(string)
	if p.in == "form" {
		return url.QueryEscape(secret), nil
	}
	quoted, err := json.Marshal(secret)
	if err != nil {
		return "", err
	}
	return string(quoted[1 : len(quoted)-1]), nil
}

// allows holds a request to the definition and to the question, and signs it.
func (t *turn) allows(q request) (*outgoing, error) {
	bodiless := q.Method == http.MethodGet || q.Method == http.MethodHead
	switch {
	case !slices.Contains(methods, q.Method):
		return nil, refuse("a request's method is one of %s", strings.Join(methods, ", "))
	case q.URL == "":
		return nil, refuse("a request needs a url")
	case bodiless && len(q.Body) > 0:
		return nil, refuse("a %s has no body", q.Method)
	}
	if t.from != nil {
		return nil, refuse("%q is answered without a request: it is asked while somebody types", t.do)
	}
	o := &outgoing{method: q.Method, header: http.Header{}}
	if err := o.heads(q.Headers); err != nil {
		return nil, err
	}
	if err := t.keeps(q); err != nil {
		return nil, err
	}

	a := t.def.Auth[q.As]
	switch {
	case a == nil && q.As != module.Nobody:
		return nil, refuse("a request goes out as one of the definition's auths (%s) or as %q, and this one as %q",
			strings.Join(slices.Sorted(maps.Keys(t.def.Auth)), ", "), module.Nobody, q.As)
	case a != nil && a.ofAgent() && t.agent == "":
		return nil, refuse("%q signs with an agent's own, and the request names no agent", q.As)
	case a == nil && len(q.Where) > 0:
		return nil, refuse("a request that goes out as %q is signed for nothing, and this one has words under where", q.As)
	case a != nil && bodiless && len(a.Form)+len(a.JSON) > 0:
		return nil, refuse("%q adds to a body, and a %s has none", q.As, q.Method)
	case a != nil && len(a.Form)+len(a.JSON) > 0 && slices.ContainsFunc(q.Body, func(p piece) bool { return p.file != "" }):
		return nil, refuse("%q adds to a body, and to none with a file in it", q.As)
	}
	if a != nil {
		if err := a.takes(q.Where, q.As); err != nil {
			return nil, err
		}
		o.where = q.Where
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	files := 0
	for _, p := range q.Body {
		switch {
		case p.from != "":
			return nil, refuse("what an earlier request brings stands in what a plan writes alone: the program has the answers of its own")
		case p.file != "":
			f, err := t.file(p.file)
			if err != nil {
				return nil, err
			}
			if files += len(f.Bytes); files > maxSent {
				return nil, refuse("the files in one request come to %d MiB at the most, and these to more", maxSent>>20)
			}
			p.text = f.Bytes
		case p.in != "":
			told, err := t.tells(&p)
			if err != nil {
				return nil, err
			}
			p.text = []byte(told)
		}
		o.body = append(o.body, p.text...)
	}
	u, err := url.Parse(q.URL)
	switch {
	case err != nil:
		return nil, refuse("%q is no address: %v", q.URL, err)
	case u.Host == "", u.User != nil, u.Fragment != "":
		return nil, refuse("%q must be a host, a path and a query, and nothing else", q.URL)
	case steps.MatchString(u.Path):
		return nil, refuse("%q has a part of its path that is only dots", q.URL)
	case !t.def.reaches(u, t.place):
		return nil, refuse("the definition's hosts have no %s", origin(u))
	}
	if a != nil { // what is judged below is what the vendor gets
		if err := a.addresses(u, q.As); err != nil {
			return nil, err
		}
	}
	o.url, o.writes = u, t.def.writes(q.Method, u, o.body, t.place)
	if o.writes && !t.writes {
		return nil, refuse("the question %q only looks, and this request may change something at the app. A change belongs in a tool that says writes: true, in the writes of a plan, or in a question that asks for one. Only a request that changes nothing there goes under program.reads in the module's definition", t.do)
	}
	if o.writes && t.own && (a == nil || !a.ofAgent()) {
		return nil, refuse("the question %q changes things in the name of its agent alone, and %q signs with nothing of an agent's", t.do, q.As)
	}
	if t.alone && a != nil && !a.ofAgent() {
		return nil, refuse("the question %q is about what this agent may see, and %q signs with nothing of the agent's", t.do, q.As)
	}
	if a != nil {
		if err := t.signs(o, a, q.As); err != nil {
			return nil, err
		}
	}
	o.header.Set("User-Agent", userAgent)
	return o, nil
}

// steps are the parts of a path that a server may take for a step along it, and so read
// another address than the one that was judged. The path has nothing escaped any more, as
// some servers have it before they look for its parts.
var steps = regexp.MustCompile(`(^|/)\.{1,2}(/|$)`)

// heads gives o the request's own headers.
func (o *outgoing) heads(of map[string]string) error {
	for name, value := range of {
		canonical := http.CanonicalHeaderKey(name)
		switch canonical {
		case "Host", "Content-Length", "Transfer-Encoding", "Connection", "Keep-Alive", "Te", "Trailer", "Upgrade",
			"Proxy-Authorization", "User-Agent", "Accept-Encoding":
			return refuse("the engine writes the header %s itself", canonical)
		}
		switch {
		case name == "" || strings.ContainsFunc(name, func(r rune) bool { return r <= ' ' || r > '~' || r == ':' }):
			return refuse("%q is no name of a header", name)
		case strings.ContainsFunc(value, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f }):
			return refuse("the header %s holds a line break or another control character", canonical)
		case o.header[canonical] != nil:
			return refuse("the header %s is there twice", canonical)
		}
		o.header[canonical] = []string{value}
	}
	return nil
}

// goes has the vendor answer a request, and follows it where the engine does.
func (r *run) goes(ctx context.Context, o *outgoing) (status int, header http.Header, body []byte, err error) {
	req := o.to(ctx, o.url, o.header)
	for range maxHops + 1 {
		w := httptest.NewRecorder()
		if aborts(r.vendor, w, req) {
			return 0, nil, nil, errors.New("the vendor broke off before its answer")
		}
		resp := w.Result()
		if err = resp.Body.Close(); err != nil {
			return 0, nil, nil, err
		}
		var next *http.Request
		if next, err = follow(ctx, o, req, resp); err != nil {
			return 0, nil, nil, err
		}
		if next != nil {
			req = next
			continue
		}
		body = w.Body.Bytes()
		switch {
		case req.Method == http.MethodHead, resp.StatusCode == http.StatusNoContent, resp.StatusCode == http.StatusNotModified:
			body = nil // what a handler writes there reaches nobody
		case len(body) > maxAnswer:
			return 0, nil, nil, fmt.Errorf("the vendor's answer is longer than the %d MiB the engine reads", maxAnswer>>20)
		}
		return resp.StatusCode, resp.Header, body, nil
	}
	return 0, nil, nil, fmt.Errorf("the vendor sent it on more than %d times", maxHops)
}

// to is the request on its way to an address, which a server gets with a path in any case.
func (o *outgoing) to(ctx context.Context, u *url.URL, header http.Header) *http.Request {
	at := *u
	at.Path = cmp.Or(u.Path, "/")
	req := httptest.NewRequestWithContext(ctx, o.method, at.String(), bytes.NewReader(o.body))
	req.Header = header
	return req
}

// aborts is whether the vendor gives no answer, as a handler of net/http says that.
func aborts(vendor http.Handler, w http.ResponseWriter, req *http.Request) (aborted bool) {
	defer func() {
		p := recover()
		why, _ := p.(error)
		if aborted = errors.Is(why, http.ErrAbortHandler); p != nil && !aborted {
			panic(p)
		}
	}()
	vendor.ServeHTTP(w, req)
	return false
}

// follow is the request that an answer sends on, nil where the answer stands. Another
// host is sent neither what signs the request nor anything that writes.
func follow(ctx context.Context, o *outgoing, req *http.Request, resp *http.Response) (*http.Request, error) {
	reads := req.Method == http.MethodGet || req.Method == http.MethodHead
	switch resp.StatusCode {
	case http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther:
		if !reads {
			return nil, nil
		}
	default:
		return nil, nil
	}
	to := onward(req.URL, resp.Header.Get("Location"))
	same := to != nil && origin(to) == origin(req.URL)
	switch {
	case to == nil, !same && !reads, same && o.bound:
		return nil, nil
	case !same && to.Scheme != "https":
		return nil, fmt.Errorf("the vendor sent it on to %s, where there is no TLS", origin(to))
	}
	header := req.Header
	if !same {
		header = http.Header{"User-Agent": {userAgent}}
		if accept := req.Header.Values("Accept"); accept != nil {
			header["Accept"] = accept
		}
	}
	return o.to(ctx, to, header), nil
}

// onward is where a location leads, nil where that is nowhere.
func onward(from *url.URL, location string) *url.URL {
	if to, err := from.Parse(location); err == nil && location != "" {
		return to
	}
	return nil
}

// keeps refuses what a request may not have kept, before it is sent.
func (t *turn) keeps(q request) error {
	if len(q.Keeps) > 0 && !t.keeping {
		return refuse("the question %q keeps nothing", t.do)
	}
	for place, from := range q.Keeps {
		of, name := t.def.half(place)
		switch {
		case t.base != nil && of == &t.base.def.Company:
			return refuse("%q is kept at the connection to %s, and a question about a product keeps nothing there", place, t.base.def.Name)
		case of == nil || of.Keeps[name].By != byProgram:
			return refuse("%q is nothing the program brings: write by: program where the definition keeps it", place)
		}
		if of == &t.def.Agent && t.agent == "" {
			return refuse("%q is an agent's own, and the request names no agent", place)
		}
		if _, err := parsePath(from); err != nil {
			return refuse("%v", err)
		}
	}
	return nil
}

// keep keeps what an answer brings, and says why where that is not all of it.
func (t *turn) keep(q request, answer message) (unkept string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, place := range slices.Sorted(maps.Keys(q.Keeps)) {
		from, _ := parsePath(q.Keeps[place])
		got := from.values(answer)
		if len(got) == 0 || got[0] == "" {
			unkept = cmp.Or(unkept, fmt.Sprintf("the answer has nothing at %s, where %s should be", q.Keeps[place], place))
			continue
		}
		if t.def.secret(place) {
			t.brought = append(t.brought, got[0])
		}
		if unkept == "" {
			of, name := t.def.half(place)
			t.gives(of, name, got[0])
		}
	}
	return unkept
}

// gives keeps a value for the company, or for the agent whose request it is.
func (t *turn) gives(of *party, name, value string) {
	if of != &t.def.Agent {
		t.Given[name] = value
		return
	}
	a := t.Agents[t.agent]
	if a.Given == nil {
		a.Given = module.Values{}
	}
	a.Given[name], t.kept = value, append(t.kept, name)
}
