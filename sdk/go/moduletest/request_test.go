package moduletest_test

import (
	"bufio"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// asks is a program that writes one line for each of these and reads its result into got,
// in turn.
func asks(got *[]string, calls ...string) program {
	return func(_ context.Context, in io.Reader, out io.Writer) error {
		*got = nil
		from := bufio.NewReader(in)
		if _, err := from.ReadString('\n'); err != nil {
			return err
		}
		for i, call := range calls {
			if _, err := fmt.Fprintf(out, `{"call":%d,%s}`+"\n", i+1, call); err != nil {
				return err
			}
			result, err := from.ReadString('\n')
			if err != nil {
				return err
			}
			*got = append(*got, strings.TrimSuffix(result, "\n"))
		}
		_, err := io.WriteString(out, `{"answer":{}}`+"\n")
		return err
	}
}

// echo is a vendor that answers with the request as it has it, but for who asks, which is
// always the engine.
func echo(w http.ResponseWriter, r *http.Request) {
	if r.UserAgent() != "crewlet-engine" {
		http.Error(w, backwards("asked by "+r.UserAgent()), http.StatusTeapot)
		return
	}
	r.Header.Del("User-Agent")
	body, _ := io.ReadAll(r.Body)
	var headers []string
	for name, all := range r.Header {
		headers = append(headers, name+": "+strings.Join(all, " and "))
	}
	slices.Sort(headers)
	w.Header().Set("Content-Type", "text/plain")
	// Written backwards, so nothing in it is a secret that the engine takes out.
	fmt.Fprint(w, backwards(strings.TrimSpace(strings.Join(append([]string{r.Method, r.URL.String()}, headers...), " ")+" "+string(body))))
}

func backwards(s string) string {
	all := []rune(s)
	slices.Reverse(all)
	return string(all)
}

// sends has a program send this request for a question, and is what the vendor had of it,
// or why the engine did not send it.
func sends(t *testing.T, engine *moduletest.Engine, got *[]string, tool string) string {
	t.Helper()
	var err error
	if tool == "" {
		_, err = engine.Company(false)
	} else {
		_, err = engine.Tool("ada", tool, map[string]any{"name": "x"})
	}
	if err != nil {
		return err.Error()
	}
	var result struct{ Body, Refused, Failed string }
	if err := json.Unmarshal([]byte((*got)[0]), &result); err != nil {
		t.Fatal(err)
	}
	return backwards(result.Body) + result.Refused + result.Failed
}

// A REQUEST GOES OUT ONLY WHERE AND AS THE DEFINITION SAYS. Each of these is one the
// engine sends or refuses, and the vendor has nothing of one that is refused.
func TestWhereARequestMayGo(t *testing.T) {
	const people = "https://api.tracker.example.com/v1/people"
	for name, c := range map[string]struct {
		send string
		want string
	}{
		"a listed host": {`"method":"GET","url":"` + people + `?a=1","as":"nobody"`, "GET " + people + "?a=1"},
		"one by what the company answered": {`"method":"GET","url":"https://ACME.tracker.example.com:443/v1","as":"nobody"`,
			"GET https://ACME.tracker.example.com:443/v1"},
		"one by what a choice stands for": {`"method":"GET","url":"https://fra.tracker.example.com/","as":"nobody"`, "GET https://fra.tracker.example.com/"},
		"another choice's":                {`"method":"GET","url":"https://iad.tracker.example.com/","as":"nobody"`, "the definition's hosts have no https://iad.tracker.example.com"},
		"an address a person gave":        {`"method":"GET","url":"http://tracker.example.org:8080/x","as":"nobody"`, "GET http://tracker.example.org:8080/x"},
		"no path":                         {`"method":"GET","url":"https://api.tracker.example.com?&a=1&","as":"nobody"`, "GET https://api.tracker.example.com/?&a=1&"},
		"its other port":                  {`"method":"GET","url":"http://tracker.example.org/x","as":"nobody"`, "the definition's hosts have no http://tracker.example.org"},
		"one in small letters": {`"method":"GET","url":"https://evil-example.partners.example.com/","as":"nobody"`,
			"GET https://evil-example.partners.example.com/"},
		"no TLS":             {`"method":"GET","url":"http://api.tracker.example.com/","as":"nobody"`, "the definition's hosts have no http://api.tracker.example.com"},
		"another host":       {`"method":"GET","url":"https://api.tracker.example.com.evil.example/","as":"nobody"`, "the definition's hosts have no https://api.tracker.example.com.evil.example"},
		"a user in it":       {`"method":"GET","url":"https://me@api.tracker.example.com/","as":"nobody"`, `"https://me@api.tracker.example.com/" must be a host, a path and a query, and nothing else`},
		"a fragment":         {`"method":"GET","url":"https://api.tracker.example.com/#a","as":"nobody"`, `"https://api.tracker.example.com/#a" must be a host, a path and a query, and nothing else`},
		"no host":            {`"method":"GET","url":"/v1/people","as":"nobody"`, `"/v1/people" must be a host, a path and a query, and nothing else`},
		"no address":         {`"method":"GET","url":"https://api tracker/","as":"nobody"`, `"https://api tracker/" is no address: parse "https://api tracker/": invalid character " " in host name`},
		"no url":             {`"method":"GET","as":"nobody"`, "a request needs a url"},
		"no method":          {`"url":"` + people + `","as":"nobody"`, "a request's method is one of GET, HEAD, POST, PUT, PATCH, DELETE"},
		"a GET with a body":  {`"method":"GET","url":"` + people + `","as":"nobody","body":["x"]`, "a GET has no body"},
		"a body of pieces":   {`"method":"POST","url":"` + people + `","as":"nobody","body":["a ",{"bytes":"Yg=="}]`, "POST " + people + " a b"},
		"a file":             {`"method":"POST","url":"` + people + `","as":"nobody","body":[{"file":"args.a"}]`, "a file is sent by the writes of a plan alone, and never by the program"},
		"a secret in a body": {`"method":"POST","url":"` + people + `","as":"nobody","body":[{"secret":"company.key","in":"json"}]`, `the question "tool" has no secret to write into a body` + makes},
		"as nobody it names": {`"method":"GET","url":"` + people + `"`,
			`a request goes out as one of the definition's auths (agent, app, basic, company, form, grant, json, query, session, ticket) or as "nobody", and this one as ""`},
		"as another agent": {`"method":"GET","url":"` + people + `","as":"agent","agent":"bob"`, `the question is not about an agent "bob"`},
		"a header":         {`"method":"GET","url":"` + people + `","as":"nobody","headers":{"accept":"text/plain"}`, "GET " + people + " Accept: text/plain"},
		"a header of the engine's": {`"method":"GET","url":"` + people + `","as":"nobody","headers":{"user-agent":"x"}`,
			"the engine writes the header User-Agent itself"},
		"a header twice":       {`"method":"GET","url":"` + people + `","as":"nobody","headers":{"accept":"a","Accept":"b"}`, "the header Accept is there twice"},
		"a header of two":      {`"method":"GET","url":"` + people + `","as":"nobody","headers":{"accept":"a\r\nx: b"}`, "the header Accept holds a line break or another control character"},
		"no name for a header": {`"method":"GET","url":"` + people + `","as":"nobody","headers":{"a b":"c"}`, `"a b" is no name of a header`},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			engine := plays(t, asks(&got, `"send":{`+c.send+`}`), echo)
			engine.Given["own"], engine.Given["partner"] = "http://tracker.example.org:8080/api/", "Evil-Example"
			if got := sends(t, engine, &got, "change"); got != c.want {
				t.Errorf("it is\n  %s\nwant\n  %s", got, c.want)
			}
		})
	}
}

// A VALUE IN A HOST'S NAME LEADS NOWHERE ELSE, whoever typed it.
func TestAValueInAHost(t *testing.T) {
	for partner, host := range map[string]string{"evil.example/x": "evil.example", "evil.example#": "evil.example", "a@evil.example:": "evil.example", "": "partners.example.com"} {
		var got []string
		engine := plays(t, asks(&got, `"send":{"method":"GET","url":"https://`+host+`/","as":"nobody"}`), nobody)
		engine.Given["partner"] = partner
		if got, want := sends(t, engine, &got, "look"), "the definition's hosts have no https://"+host; got != want {
			t.Errorf("with %q a request to %s: %s", partner, host, got)
		}
	}
}

// How each auth signs, and what a request may not write itself then.
func TestARequestIsSigned(t *testing.T) {
	const people = "https://api.tracker.example.com/v1/people"
	for name, c := range map[string]struct {
		send string
		tool string
		want string
	}{
		"with the company's key": {`"method":"GET","url":"` + people + `","as":"company"`, "look", "GET " + people + " Authorization: Bearer company-key"},
		"with the agent's own":   {`"method":"GET","url":"` + people + `","as":"agent"`, "look", "GET " + people + " Authorization: Bearer adas-token"},
		"with that, by its name": {`"method":"GET","url":"` + people + `","as":"agent","agent":"ada"`, "look", "GET " + people + " Authorization: Bearer adas-token"},
		"with both of two":       {`"method":"GET","url":"` + people + `","as":"grant"`, "look", "GET " + people + " X-Grant-Id: grant-1 X-Grant-Key: key-of-the-grant"},
		"with nobody's own":      {`"method":"GET","url":"` + people + `","as":"agent"`, "", `"agent" signs with an agent's own, and the request names no agent`},
		"with a name and a password": {`"method":"GET","url":"` + people + `","as":"basic"`, "look",
			"GET " + people + " Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("ada:adas-token"))},
		"with what is not there yet":                           {`"method":"GET","url":"` + people + `","as":"session"`, "look", `{company.session} has no value yet, and "session" can't sign without it`},
		"with what a test gives for a request of the engine's": {`"method":"GET","url":"` + people + `","as":"ticket"`, "look", "GET " + people + " X-Ticket: a-ticket"},
		"in the query":            {`"method":"GET","url":"` + people + `?b=2&a=1","as":"query"`, "look", "GET " + people + "?b=2&a=1&api_key=company-key"},
		"after a loose query":     {`"method":"GET","url":"` + people + `?&a=1&","as":"query"`, "look", "GET " + people + "?&a=1&&api_key=company-key"},
		"in a form":               {`"method":"POST","url":"` + people + `","as":"form","body":["b=2"]`, "change", "POST " + people + " api_key=company-key&b=2"},
		"in a body that is empty": {`"method":"POST","url":"` + people + `","as":"json"`, "change", "POST " + people + ` {"apiKey":"company-key"}`},
		"in a JSON object":        {`"method":"POST","url":"` + people + `","as":"json","body":["{\"a\":12345678901234567890}"]`, "change", "POST " + people + ` {"a":12345678901234567890,"apiKey":"company-key"}`},
		"in no JSON object":       {`"method":"POST","url":"` + people + `","as":"json","body":["[]"]`, "change", `"json" adds to a JSON object, and the request's body is none`},
		"in no body":              {`"method":"GET","url":"` + people + `","as":"form"`, "look", `"form" adds to a body, and a GET has none`},
		"a header of its own":     {`"method":"GET","url":"` + people + `","as":"company","headers":{"authorization":"x"}`, "look", `the request writes "Authorization" itself, which "company" adds`},
		"a user of its own":       {`"method":"GET","url":"` + people + `","as":"basic","headers":{"authorization":"x"}`, "look", `the request writes the header Authorization itself, which "basic" adds`},
		"a query of its own":      {`"method":"GET","url":"` + people + `?api_key=x","as":"query"`, "look", `the request writes "api_key" itself, which "query" adds`},
		"a field of its own":      {`"method":"POST","url":"` + people + `","as":"form","body":["api_key=x"]`, "change", `the request writes "api_key" itself, which "form" adds`},
		"a member of its own":     {`"method":"POST","url":"` + people + `","as":"json","body":["{\"apiKey\":1}"]`, "change", `the request writes "apiKey" itself, which "json" adds`},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			engine := plays(t, asks(&got, `"send":{`+c.send+`}`), echo)
			engine.Given["ticket"], engine.Given["grant.id"], engine.Given["grant.key"] = "a-ticket", "grant-1", "key-of-the-grant"
			if got := sends(t, engine, &got, c.tool); got != c.want {
				t.Errorf("it is\n  %s\nwant\n  %s", got, c.want)
			}
		})
	}
}

// A test may compare the whole of a body that the engine has signed.
func TestASignedBodyHasOneOrder(t *testing.T) {
	var got, all []string
	engine := plays(t, asks(&got, `"send":{"method":"POST","url":"https://api.tracker.example.com/","as":"json","body":["{\"b\":1,\"a\":2,\"d\":3,\"c\":4}"]}`), echo)
	for range 20 {
		all = append(all, sends(t, engine, &got, "change"))
	}
	if all = slices.Compact(all); len(all) != 1 {
		t.Errorf("the vendor has it as\n%s", strings.Join(all, "\n"))
	}
}

// WHAT NOBODY WAS ASKED FOR IS NO REASON TO STOP: a header that is one such value alone is
// left out. Inside words it is another matter.
func TestWhatNobodyGave(t *testing.T) {
	const people = "https://api.tracker.example.com/v1/people"
	for name, c := range map[string]struct {
		as    string
		given module.Values
		want  string
	}{
		"what may be left out is there": {"company", module.Values{"partner": "p-1"}, "GET " + people + " Authorization: Bearer company-key X-Partner: p-1"},
		"what is not asked is left out": {"company", module.Values{"app_id": "17"}, "GET " + people + " Authorization: Bearer company-key"},
		"an address's host alone": {"company", module.Values{"own": "https://Tracker.Example.com:8443/api/"},
			"GET " + people + " Authorization: Bearer company-key X-Server: tracker.example.com:8443"},
		"what is not asked is needed": {"app", module.Values{"app_id": "17", "app_key": "a"}, `{company.app_key} has no value yet, and "app" can't sign without it`},
	} {
		var got []string
		engine := plays(t, asks(&got, `"send":{"method":"GET","url":"`+people+`","as":"`+c.as+`"}`), echo)
		maps.Copy(engine.Given, c.given)
		if got := sends(t, engine, &got, "look"); got != c.want {
			t.Errorf("%s: it is\n  %s\nwant\n  %s", name, got, c.want)
		}
	}
}

// A TOKEN IS MADE FOR EACH REQUEST, signed as the vendor checks it.
func TestATokenOfTheRequestsOwn(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	file := func(kind string, der []byte, err error) string {
		if err != nil {
			t.Fatal(err)
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(ecKey)
	sec1, err1 := x509.MarshalECPrivateKey(ecKey)
	byRSA := func(sum, signature []byte) bool {
		return rsa.VerifyPKCS1v15(&rsaKey.PublicKey, crypto.SHA256, sum, signature) == nil
	}
	byEC := func(sum, signature []byte) bool {
		return len(signature) == 64 && ecdsa.Verify(&ecKey.PublicKey, sum, new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:]))
	}
	if err := errors.Join(err, err1); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		algorithm, key string
		holds          func(signed string, sum, signature []byte) bool
	}{
		"RS256": {"RS256", file("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rsaKey), nil), func(_ string, sum, s []byte) bool { return byRSA(sum, s) }},
		"RS256 from a vendor's JSON": {"RS256", strings.ReplaceAll(file("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rsaKey), nil), "\n", `\n`),
			func(_ string, sum, s []byte) bool { return byRSA(sum, s) }},
		"ES256":      {"ES256", file("PRIVATE KEY", pkcs8, nil), func(_ string, sum, s []byte) bool { return byEC(sum, s) }},
		"ES256 SEC1": {"ES256", file("EC PRIVATE KEY", sec1, nil), func(_ string, sum, s []byte) bool { return byEC(sum, s) }},
		"HS256": {"HS256", "a shared secret", func(signed string, _, s []byte) bool {
			mac := hmac.New(sha256.New, []byte("a shared secret"))
			mac.Write([]byte(signed))
			return hmac.Equal(mac.Sum(nil), s)
		}},
		"no key":          {"ES256", "a word", nil},
		"another's key":   {"RS256", file("PRIVATE KEY", pkcs8, nil), nil},
		"another's key 2": {"ES256", file("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rsaKey), nil), nil},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var token string
				p := does(func(_ context.Context, run *module.Run) (string, error) {
					resp, err := run.HTTP("app").Get("https://api.tracker.example.com/")
					if err != nil {
						return "", err
					}
					return "", resp.Body.Close()
				})
				engine := moduletest.New(t, definedAs(t, "algorithm: RS256", "algorithm: "+c.algorithm), p, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { token = r.Header.Get("Authorization") }))
				engine.Given = module.Values{"workspace": "acme", "key": "company-key", "sign_in": "app", "app_id": "17", "app_key": c.key}
				_, err := engine.Company(true)
				if c.holds == nil {
					if err == nil || token != "" {
						t.Errorf("the vendor has %q, and the program %v", token, err)
					}
					return
				}
				signed, signature, _ := cutLast(strings.TrimPrefix(token, "Bearer "), ".")
				raw, bad := base64.RawURLEncoding.DecodeString(signature)
				if sum := sha256.Sum256([]byte(signed)); err != nil || bad != nil || !c.holds(signed, sum[:], raw) {
					t.Fatalf("the vendor has %q, whose signature is none; %v, %v", token, err, bad)
				}
				head, body, _ := strings.Cut(signed, ".")
				header, _ := base64.RawURLEncoding.DecodeString(head)
				claims, _ := base64.RawURLEncoding.DecodeString(body)
				var is struct {
					Alg, Kid, Typ, Iss, Scope string
					Iat, Exp                  int64
				}
				if err := errors.Join(json.Unmarshal(header, &is), json.Unmarshal(claims, &is)); err != nil {
					t.Fatal(err)
				}
				from := time.Now().Add(-time.Minute).Unix()
				if is.Alg != c.algorithm || is.Kid != "17" || is.Typ != "JWT" || is.Iss != "17" || is.Scope != "issues people" || is.Iat != from || is.Exp != from+600 {
					t.Errorf("the token says %s and %s", header, claims)
				}
			})
		})
	}
}

func cutLast(s, sep string) (before, after string, found bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

// A QUESTION THAT ONLY LOOKS SENDS NOTHING THAT MAY CHANGE SOMETHING, and what is no GET
// may, but for what the definition lists.
func TestWhatOnlyReads(t *testing.T) {
	const graph, preview = "https://api.tracker.example.com/graphql", "https://api.tracker.example.com/v1/preview"
	for request, reads := range map[string]bool{
		`"method":"GET","url":"` + graph + `"`:                                                                            true,
		`"method":"HEAD","url":"` + graph + `"`:                                                                           true,
		`"method":"DELETE","url":"` + graph + `"`:                                                                         false,
		`"method":"POST","url":"` + graph + `","body":["{\"operationName\":\"People\"}"]`:                                 true,
		`"method":"POST","url":"` + graph + `?a=b","body":["{\"operationName\":\"Issues\"}"]`:                             true,
		`"method":"POST","url":"` + graph + `","body":["{\"operationName\":\"AddPerson\"}"]`:                              false,
		`"method":"POST","url":"` + graph + `","body":["{\"operationName\":\"AddPerson\",\"operationName\":\"People\"}"]`: false,
		`"method":"POST","url":"` + graph + `"`:                                                                           false,
		`"method":"PUT","url":"` + graph + `","body":["{\"operationName\":\"People\"}"]`:                                  false,
		`"method":"POST","url":"` + graph + `/x","body":["{\"operationName\":\"People\"}"]`:                               false,
		`"method":"POST","url":"https://acme.tracker.example.com/graphql","body":["{\"operationName\":\"People\"}"]`:      false,
		`"method":"POST","url":"https://acme.tracker.example.com/v1/issues/search"`:                                       true,
		`"method":"POST","url":"https://acme.tracker.example.com/v1/issues%2Fall/search"`:                                 true,
		`"method":"POST","url":"https://acme.tracker.example.com/v1//search"`:                                             false,
		`"method":"POST","url":"https://acme.tracker.example.com/v1/issues/open/search"`:                                  false,
		`"method":"POST","url":"https://acme.tracker.example.com/v1/boards/7:query"`:                                      true,
		`"method":"POST","url":"https://acme.tracker.example.com/v1/boards/7:delete"`:                                     false,
		`"method":"POST","url":"https://acme.tracker.example.com/v1/boards/7:delete:query"`:                               false,
		`"method":"POST","url":"https://acme.tracker.example.com/v1/boards/:query"`:                                       false,
		`"method":"POST","url":"https://acme.tracker.example.com/v1/boards/7:query/all"`:                                  false,
		`"method":"POST","url":"https://fra.tracker.example.com/v1/issues/search"`:                                        false,
		`"method":"PUT","url":"` + preview + `?dry_run=true","body":["mode=plan"]`:                                        true,
		`"method":"PUT","url":"` + preview + `?dry_run=false","body":["mode=plan"]`:                                       false,
		`"method":"PUT","url":"` + preview + `?dry_run=true&dry_run=false","body":["mode=plan"]`:                          false,
		`"method":"PUT","url":"` + preview + `?dry_run=true","body":["mode=plan&mode=apply"]`:                             false,
		`"method":"PUT","url":"` + preview + `?dry_run=true","body":["mode=apply"]`:                                       false,
		`"method":"DELETE","url":"https://api.tracker.example.com/v1/issues/0","body":["{}"]`:                             true,
		`"method":"DELETE","url":"https://api.tracker.example.com/v1/issues/0","body":["{\"force\":true}"]`:               false,
		`"method":"DELETE","url":"https://api.tracker.example.com/v1/issues/0"`:                                           false,
		`"method":"DELETE","url":"https://api.tracker.example.com/v1/issues/7","body":["{}"]`:                             false,
	} {
		var got []string
		engine := plays(t, asks(&got, `"send":{`+request+`,"as":"nobody"}`), func(http.ResponseWriter, *http.Request) {})
		_, err := engine.Tool("ada", "look", nil)
		refused := `{"result":1,"refused":"the question \"tool\" only looks, and this request may change something at the app. A change belongs in a tool that says writes: true, in the writes of a plan, or in a question that asks for one. Only a request that changes nothing there goes under program.reads in the module's definition"}`
		if err != nil || (got[0] == refused) == reads || reads && got[0] != `{"result":1,"status":200,"outcome":"yes"}` {
			t.Errorf("%s: %v, %v, and it only reads: %v", request, got, err, reads)
		}
		if _, err := engine.Tool("ada", "change", map[string]any{"name": "x"}); err != nil || got[0] != `{"result":1,"status":200,"outcome":"yes"}` {
			t.Errorf("%s: a tool that writes has %v, %v", request, got, err)
		}
		for test, may := range map[bool]bool{true: reads, false: true} {
			if _, err := engine.Company(test); err != nil || strings.Contains(got[0], "refused") == may {
				t.Errorf("%s: a look at the company, only to test: %v, has %v, %v", request, test, got, err)
			}
		}
	}
}

// What the definition makes of an answer comes before what HTTP says.
func TestWhatAnAnswerMeans(t *testing.T) {
	for _, c := range []struct {
		status int
		header string
		body   string
		want   module.Outcome
	}{
		{200, "", ``, module.OutcomeYes},
		{204, "", ``, module.OutcomeYes},
		{200, "", `{"ok":true}`, module.OutcomeYes},
		{200, "", `{"ok":false}`, module.OutcomeWrong},
		{200, "", `{"ok":false} is no JSON with words after it`, module.OutcomeYes},
		{200, "", `{"errors":[{"message":"No."}]}`, module.OutcomeWrong},
		{200, "", `{"errors":["No."]}`, module.OutcomeWrong},
		{200, "", `{"errors":{"name":"No."}}`, module.OutcomeWrong},
		{200, "", `{"errors":"No."}`, module.OutcomeWrong},
		{200, "", `{"errors":[]}`, module.OutcomeYes},
		{200, "", `{"errors":{}}`, module.OutcomeYes},
		{200, "", `{"errors":null}`, module.OutcomeYes},
		{200, "", `{"ok":false,"error":"no_such_issue"}`, module.OutcomeGone},
		{200, "", `{"ok":false,"error":"bad_token"}`, module.OutcomeRefused},
		{400, "token", ``, module.OutcomeRefused},
		{400, "", ``, module.OutcomeWrong},
		{403, "", `{"message":"You are over the RATE limit."}`, module.OutcomeBusy},
		{403, "", `{"message":"No."}`, module.OutcomeForbidden},
		{401, "", ``, module.OutcomeRefused},
		{404, "", ``, module.OutcomeGone},
		{410, "", ``, module.OutcomeGone},
		{429, "", ``, module.OutcomeBusy},
		{503, "", ``, module.OutcomeDown},
		{302, "", ``, module.OutcomeWrong},
	} {
		var got module.Outcome
		p := does(func(_ context.Context, run *module.Run) (string, error) {
			resp, err := run.HTTP("agent").Get("https://api.tracker.example.com/")
			if err != nil {
				return "", err
			}
			got = module.OutcomeOf(resp)
			return "", resp.Body.Close()
		})
		engine := plays(t, p, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Reason", c.header)
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		})
		if _, err := engine.Tool("ada", "look", nil); err != nil || got != c.want {
			t.Errorf("%d %q %s is %q, %v; want %q", c.status, c.header, c.body, got, err, c.want)
		}
	}
}

// NO SECRET THAT THE ENGINE HAS COMES BACK, whether it signed with that or not, and no
// cookie. Everything else of the answer does, a long body in pieces.
func TestAnAnswerAsAProgramReadsIt(t *testing.T) {
	long := strings.Repeat("é", 100<<10) + "\xff" + strings.Repeat("a", 64<<10)
	var signer string
	var header http.Header
	var body []byte
	p := does(func(ctx context.Context, run *module.Run) (string, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", "https://api.tracker.example.com/", nil)
		if err != nil {
			return "", err
		}
		resp, err := run.HTTP(signer).Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		header = resp.Header
		body, err = io.ReadAll(resp.Body)
		return "", err
	})
	engine := plays(t, p, func(w http.ResponseWriter, r *http.Request) {
		w.Header()["X-Several"] = []string{"a", "b"}
		w.Header().Set("Set-Cookie", "session=1")
		w.Header().Set("X-Echo", r.Header.Get("Authorization"))
		fmt.Fprint(w, "you sent adas-token as "+r.Header.Get("Authorization")+" "+long)
		fmt.Fprint(w, `, others have company-key, key-of-the-grant and "line one\n\"two\"\/three", "line one\n\"two\"/three", and short is no secret`)
	})
	engine.Given["app_key"], engine.Given["session"], engine.Given["grant.key"] = "line one\n\"two\"/three", "short", "key-of-the-grant"
	for as, sent := range map[string]string{"basic": "Basic [withheld]", module.Nobody: ""} {
		signer = as
		if _, err := engine.Tool("ada", "look", nil); err != nil {
			t.Fatal(err)
		}
		want := "you sent [withheld] as " + sent + " " + long + `, others have [withheld], [withheld] and "[withheld]", "[withheld]", and short is no secret`
		if string(body) != want {
			t.Errorf("signed by %s, the program reads %d bytes, %.60q and at the end %q, want %d", as, len(body), body, body[max(0, len(body)-120):], len(want))
		}
		if header.Get("X-Several") != "a, b" || header.Get("X-Echo") != sent || header.Values("Set-Cookie") != nil {
			t.Errorf("signed by %s, the program reads the headers %v", as, header)
		}
	}
}

// AN ANSWER THAT SENDS A REQUEST ON IS FOLLOWED as the engine does: with its credential to
// the same host, without it to another, and nothing that writes to another host at all.
func TestARequestThatIsSentOn(t *testing.T) {
	const here, there = "https://api.tracker.example.com", "https://files.example.net"
	for name, c := range map[string]struct {
		method string
		status int
		to     string
		want   string
	}{
		"on the same host":              {"GET", 302, "/v2/people", "GET " + here + "/v2/people Accept: text/csv Authorization: Bearer adas-token X-Mine: 1"},
		"to another":                    {"GET", 302, there + "/a?signature=b", "GET " + there + "/a?signature=b Accept: text/csv"},
		"to another without TLS":        {"GET", 302, "http://files.example.net/a", "the vendor sent it on to http://files.example.net, where there is no TLS"},
		"five times":                    {"GET", 302, "/hop/4", "GET " + here + "/hop/0 Accept: text/csv Authorization: Bearer adas-token X-Mine: 1"},
		"six times":                     {"GET", 302, "/hop/5", "the vendor sent it on more than 5 times"},
		"nowhere":                       {"GET", 302, "", "302"},
		"a write, as it is":             {"POST", 307, "/v2/people", "POST " + here + "/v2/people Accept: text/csv Authorization: Bearer adas-token X-Mine: 1 a body"},
		"a write, to be read elsewhere": {"POST", 303, "/v2/people", "303"},
		"a write, to another host":      {"POST", 307, there + "/a", "307"},
	} {
		t.Run(name, func(t *testing.T) {
			var got string
			p := does(func(ctx context.Context, run *module.Run) (string, error) {
				var body io.Reader
				if c.method == "POST" {
					body = strings.NewReader("a body")
				}
				req, err := http.NewRequestWithContext(ctx, c.method, here+"/v1/people", body)
				if err != nil {
					return "", err
				}
				req.Header = http.Header{"Accept": {"text/csv"}, "X-Mine": {"1"}}
				resp, err := run.HTTP("agent").Do(req)
				if err != nil {
					failed, _ := errors.AsType[*module.CallError](err)
					got = failed.Said
					return "", nil
				}
				defer resp.Body.Close()
				if resp.StatusCode != 200 {
					got = fmt.Sprint(resp.StatusCode)
					return "", nil
				}
				said, err := io.ReadAll(resp.Body)
				got = backwards(string(said))
				return "", err
			})
			engine := plays(t, p, func(w http.ResponseWriter, r *http.Request) {
				if n := 0; r.URL.Path != "/v1/people" {
					if _, _ = fmt.Sscanf(r.URL.Path, "/hop/%d", &n); n > 0 {
						http.Redirect(w, r, fmt.Sprintf("/hop/%d", n-1), http.StatusFound)
						return
					}
					echo(w, r)
					return
				}
				if c.to != "" {
					w.Header().Set("Location", c.to)
				}
				w.WriteHeader(c.status)
			})
			if _, err := engine.Tool("ada", "change", map[string]any{"name": "x"}); err != nil || got != c.want {
				t.Errorf("it is\n  %s\nwant\n  %s\n%v", got, c.want, err)
			}
		})
	}
}

// What a vendor's handler writes where no body goes reaches nobody.
func TestAnAnswerWithoutABody(t *testing.T) {
	for method, status := range map[string]int{"HEAD": 200, "GET": 204} {
		var got []string
		engine := plays(t, asks(&got, `"send":{"method":"`+method+`","url":"https://api.tracker.example.com/","as":"nobody"}`), func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "a/b")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "a body")
		})
		want := fmt.Sprintf(`{"result":1,"status":%d,"headers":{"content-type":"a/b"},"outcome":"yes"}`, status)
		if _, err := engine.Tool("ada", "look", nil); err != nil || got[0] != want {
			t.Errorf("%s: the program reads %v, %v; want %s", method, got, err, want)
		}
	}
}

// A vendor that gives no answer: only of a request that writes does nobody know whether
// it was done.
func TestAVendorThatBreaksOff(t *testing.T) {
	for method, unsure := range map[string]bool{"GET": false, "POST": true} {
		var got []string
		engine := plays(t, asks(&got, `"send":{"method":"`+method+`","url":"https://api.tracker.example.com/","as":"nobody"}`),
			func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
		want := `{"result":1,"failed":"the vendor broke off before its answer"}`
		if unsure {
			want = `{"result":1,"failed":"the vendor broke off before its answer","unsure":true}`
		}
		if _, err := engine.Tool("ada", "change", map[string]any{"name": "x"}); err != nil || got[0] != want {
			t.Errorf("%s: the program reads %v, %v; want %s", method, got, err, want)
		}
	}
	var got []string
	engine := plays(t, asks(&got, `"send":{"method":"GET","url":"https://api.tracker.example.com/","as":"nobody"}`),
		func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, 8<<20+1)) })
	if _, err := engine.Tool("ada", "look", nil); err != nil || got[0] != `{"result":1,"failed":"the vendor's answer is longer than the 8 MiB the engine reads"}` {
		t.Errorf("of an endless answer the program reads %.200v, %v", got, err)
	}
}

// A MISTAKE IN THE VENDOR'S OWN HANDLER stops the test with where it is, and is no answer
// that a program would hear.
func TestAVendorWithAMistake(t *testing.T) {
	const itself = "MODULETEST_WITH_A_MISTAKE"
	if os.Getenv(itself) != "" {
		var got []string
		engine := plays(t, asks(&got, `"send":{"method":"GET","url":"https://api.tracker.example.com/","as":"nobody"}`),
			func(http.ResponseWriter, *http.Request) { panic("a mistake in the handler") })
		_, _ = engine.Tool("ada", "look", nil)
		return
	}
	test := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAVendorWithAMistake$")
	test.Env = append(os.Environ(), itself+"=1")
	said, err := test.CombinedOutput()
	if err == nil || !strings.Contains(string(said), "panic: a mistake in the handler") || !strings.Contains(string(said), "request_test.go") {
		t.Errorf("the test ends with %v and says\n%.2000s", err, said)
	}
}
