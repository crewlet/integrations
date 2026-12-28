package moduletest_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

const (
	stores = "testdata/stores.yaml"

	bucket = "https://examplebucket.s3.amazonaws.com"
	queue  = "https://example.amazonaws.com"
	things = "https://api.stores.example.com"
)

// had is what a vendor got of a request.
type had struct {
	method, url, body string
	header            http.Header
}

// keeps is the engine for the storehouse, with all that has to be given, and what the
// vendor gets of each request. A nil vendor says yes.
func keeps(t testing.TB, file string, p moduletest.Program, vendor http.HandlerFunc) (*moduletest.Engine, *[]had) {
	t.Helper()
	var all []had
	engine := moduletest.New(t, file, p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		all = append(all, had{r.Method, r.URL.String(), string(body), r.Header.Clone()})
		if vendor != nil {
			vendor(w, r)
		}
	}))
	engine.Given = module.Values{"bucket": "examplebucket", "region": "us-east-1", "key_id": "AKIDEXAMPLE", "key": "a-secret-key"}
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
	return engine, &all
}

// A REQUEST THAT IS SIGNED WHOLE HAS THE SIGNATURE ITS VENDOR MAKES: the examples in S3's
// guide, and of AWS's test suite, which is for every other service, those that differ in
// what a request holds. The last two have the characters that net/http leaves as they are,
// and their signature is what AWS's own signer for Go makes.
//
//   - https://docs.aws.amazon.com/AmazonS3/latest/developerguide/sig-v4-header-based-auth.html
//   - https://github.com/boto/botocore/tree/develop/tests/unit/auth/aws4_testsuite
func TestAWholeRequestIsSigned(t *testing.T) {
	guide := module.Values{"key_id": "AKIAIOSFODNN7EXAMPLE", "key": "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}
	suite := module.Values{"key_id": "AKIDEXAMPLE", "key": "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"}
	of2013, of2015 := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC), time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		at             time.Time
		with           module.Values
		session        string
		as, send       string
		url            string
		signed, signer string
	}{
		"S3's GET Object": {of2013, guide, "", "files", `"method":"GET","url":"` + bucket + `/test.txt","headers":{"range":"bytes=0-9"}`,
			bucket + "/test.txt", "host;range;x-amz-content-sha256;x-amz-date", "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		"S3's PUT Object": {of2013, guide, "", "files", `"method":"PUT","url":"` + bucket + `/test$file.text","body":["Welcome to ","Amazon S3."],` +
			`"headers":{"date":"Fri, 24 May 2013 00:00:00 GMT","x-amz-storage-class":"REDUCED_REDUNDANCY"}`,
			bucket + "/test%24file.text", "date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class", "98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"},
		"S3's GET Bucket Lifecycle": {of2013, guide, "", "files", `"method":"GET","url":"` + bucket + `?lifecycle"`,
			bucket + "/?lifecycle=", "host;x-amz-content-sha256;x-amz-date", "fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543"},
		"S3's Get Bucket (List Objects)": {of2013, guide, "", "files", `"method":"GET","url":"` + bucket + `/?prefix=J&max-keys=2"`,
			bucket + "/?max-keys=2&prefix=J", "host;x-amz-content-sha256;x-amz-date", "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
		"get-vanilla": {of2015, suite, "", "queue", `"method":"GET","url":"` + queue + `"`,
			queue + "/", "host;x-amz-date", "5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"},
		"get-vanilla-query-order-key-case": {of2015, suite, "", "queue", `"method":"GET","url":"` + queue + `/?Param2=value2&Param1=value1"`,
			queue + "/?Param1=value1&Param2=value2", "host;x-amz-date", "b97d918cfa904a5beff61c982a1b6f458b799221646efd99d3219ec94cdf2500"},
		"get-slashes": {of2015, suite, "", "queue", `"method":"GET","url":"` + queue + `//example//"`,
			queue + "//example//", "host;x-amz-date", "9a624bd73a37c9a373b5312afbebe7a714a789de108f0bdfe846570885f57e84"},
		"get-vanilla-with-session-token": {of2015, suite, "6e86291e8372ff2a2260956d9b8aae1d763fbf315fa00fa31553b73ebf194267", "queue", `"method":"GET","url":"` + queue + `/"`,
			queue + "/", "host;x-amz-date;x-amz-security-token", "07ec1639c89043aa0e3e2de82b96708f198cceab042d4a97044c66dd9f74e7f8"},
		"post-x-www-form-urlencoded": {of2015, suite, "", "queue", `"method":"POST","url":"` + queue + `/","body":["Param1=value1"],"headers":{"content-type":"application/x-www-form-urlencoded"}`,
			queue + "/", "content-type;host;x-amz-date", "ff11897932ad3f4e8b18135d722051e5ac45fc38421b1da7b9d196a0fe09473a"},
		"an object with an odd name": {of2015, suite, "a-session-token", "files",
			`"method":"PUT","url":"` + bucket + `:443/files/2026%2FQ4%20a+b!$&'(%C3%BC).txt?x=1%2B2&x=1+2&acl&k-=2&k%2F=1&by=ada+%26+co","body":["ü"],` +
				`"headers":{"content-type":"text/plain; charset=utf-8","x-amz-meta-note":" two  spaces, a\ttab "}`,
			bucket + "/files/2026/Q4%20a%2Bb%21%24%26%27%28%C3%BC%29.txt?acl=&by=ada%20%26%20co&k%2F=1&k-=2&x=1%202&x=1%2B2",
			"content-type;host;x-amz-content-sha256;x-amz-date;x-amz-meta-note;x-amz-security-token", "fb0418f6971dac6306a977d531647d82c9afb2a34b5215098906b91fb7d9aad2"},
		"a message to one": {of2015, suite, "", "queue",
			`"method":"POST","url":"` + queue + `/2026%2FQ4%20a+b!$&'(%C3%BC).txt/messages?x=1%2B2&x=1+2&acl&k-=2&k%2F=1","body":["{\"text\":\"ü\"}"],` +
				`"headers":{"content-type":"application/json","x-amzn-trace-id":"Root=1"}`,
			queue + "/2026%2FQ4%20a%2Bb%21%24%26%27%28%C3%BC%29.txt/messages?acl=&k%2F=1&k-=2&x=1%202&x=1%2B2",
			"content-type;host;x-amz-date", "0fe3cc40a65a74872ce94b866e006a70d20fc74d4e6b7c57ff9155b89216e24a"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(time.Until(c.at))
				var got []string
				engine, all := keeps(t, stores, asks(&got, `"send":{`+c.send+`,"as":"`+c.as+`"}`), nil)
				engine.Given["key_id"], engine.Given["key"] = c.with["key_id"], c.with["key"]
				if engine.Given["session"] = "left there before"; c.session != "" {
					engine.Given["sign_in"], engine.Given["session"] = "session", c.session
				}
				if _, err := engine.Tool("ada", "change", map[string]any{"name": "x"}); err != nil || len(*all) != 1 {
					t.Fatalf("the vendor has %d requests, and the program %v, %v", len(*all), got, err)
				}
				is, service := (*all)[0], map[string]string{"files": "s3", "queue": "service"}[c.as]
				want := fmt.Sprint("AWS4-HMAC-SHA256 Credential=", c.with["key_id"], "/", c.at.Format("20060102"), "/us-east-1/", service,
					"/aws4_request, SignedHeaders=", c.signed, ", Signature=", c.signer)
				if is.url != c.url || is.header.Get("Authorization") != want {
					t.Errorf("the vendor has\n%s\n%s\nwant\n%s\n%s", is.url, is.header.Get("Authorization"), c.url, want)
				}
				if is.header.Get("X-Amz-Security-Token") != c.session || (is.header.Get("X-Amz-Content-Sha256") != "") != (service == "s3") {
					t.Errorf("the vendor has the headers %v", is.header)
				}
			})
		})
	}
}

// What stands beside the signature is signed with the rest, and an agent's own key signs. A
// header of what an optional choice stands for is left out while nobody has chosen.
func TestAWholeRequestWithMoreFromItsAuth(t *testing.T) {
	for plan, headers := range map[string]string{"": "x-region", "paid": "x-region;x-tier"} {
		var got []string
		engine, all := keeps(t, stores, asks(&got, `"send":{"method":"GET","url":"`+bucket+`/a?z=1","as":"own"}`), nil)
		if plan != "" {
			engine.Given["plan"] = plan
		}
		if _, err := engine.Tool("ada", "look", nil); err != nil || len(*all) != 1 {
			t.Fatalf("with the plan %q the vendor has %d requests, and the program %v, %v", plan, len(*all), got, err)
		}
		is := (*all)[0]
		signed := is.header.Get("Authorization")
		if is.url != bucket+"/a?for=us-east-1%20%26%20co&z=1" || is.header.Get("X-Region") != "us-east-1" || is.header.Values("X-Amz-Security-Token") != nil ||
			!strings.Contains(signed, "Credential=AKIDEXAMPLE@ada/") || !strings.Contains(signed, "SignedHeaders=host;x-amz-content-sha256;x-amz-date;"+headers+",") {
			t.Errorf("with the plan %q the vendor has %+v", plan, is)
		}
	}
}

// A TOKEN SAYS WHICH REQUEST IT IS FOR, with what its auth adds to the address, and as the
// address reads before it is escaped.
func TestATokenForOneRequest(t *testing.T) {
	for _, c := range []struct{ method, url, want string }{
		{"GET", things, "GET /?region=us-east-1"},
		{"GET", things + "/v1/things?limit=5&cursor=c", "GET /v1/things?region=us-east-1"},
		{"GET", things + "/v1/.../.a%2Fb..", "GET /v1/.../.a/b..?region=us-east-1"},
		{"DELETE", things + "/v1/things/7%2F8%20%C3%BC?z=1&filter%5Btag%5D=b+%26+c&filter[tag]=a&e", "DELETE /v1/things/7/8 ü?e=&filter[tag]=b & c&filter[tag]=a&region=us-east-1&z=1"},
	} {
		var got []string
		engine, all := keeps(t, stores, asks(&got, `"send":{"method":"`+c.method+`","url":"`+c.url+`","as":"scoped"}`), nil)
		if _, err := engine.Tool("ada", "change", map[string]any{"name": "x"}); err != nil || len(*all) != 1 {
			t.Fatalf("the vendor has %d requests, and the program %v, %v", len(*all), got, err)
		}
		parts := strings.Split((*all)[0].header.Get("Authorization"), ".")
		claims, err := base64.RawURLEncoding.DecodeString(parts[1])
		var is struct {
			Scope    []string
			Iat, Exp int64
		}
		if err != nil || json.Unmarshal(claims, &is) != nil || !slices.Equal(is.Scope, []string{c.want}) || is.Exp-is.Iat != 600 {
			t.Errorf("%s %s has a token that says %s, want %q alone", c.method, c.url, claims, c.want)
		}
	}
}

// ONE REQUEST HAS ONE TOKEN in every place of it, where another would have another
// signature: ES256 makes a new one each time.
func TestATokenInTwoPlaces(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	file := definedFrom(t, stores, "    headers: {Authorization: \"Bearer {jwt}\"}\n    jwt: {algorithm: HS256, key: \"{company.key}\", lasts: 10m}\n",
		"    headers: {Authorization: \"Bearer {jwt}\", X-Token: \"{jwt}\"}\n    jwt: {algorithm: ES256, key: \"{company.key}\", lasts: 10m}\n")
	engine, all := keeps(t, file, asks(&got, `"send":{"method":"GET","url":"`+things+`","as":"timed"}`), nil)
	engine.Given["key"] = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if _, err := engine.Tool("ada", "look", nil); err != nil || len(*all) != 1 {
		t.Fatalf("the vendor has %d requests, and the program %v, %v", len(*all), got, err)
	}
	if is := (*all)[0].header; is.Get("X-Token") == "" || is.Get("Authorization") != "Bearer "+is.Get("X-Token") {
		t.Errorf("the vendor has %v", is)
	}
}

// A HASH SHOWS A SECRET THAT IS NOT SENT: the example that every list of HMACs has, in each
// hash and each way to write one.
func TestAHashOfASecret(t *testing.T) {
	const fox = "The quick brown fox jumps over the lazy dog"
	for _, c := range []struct{ hash, value, want string }{
		{"sha1", "{hex}", "de7c9b85b8b78aa6bc8a7a36f70a90701c9db4d9"},
		{"sha256", "v2={base64}", "v2=97yD9DBThCSxMpjmqm+xQ+9NWaFJRhdZl0edvC0aPNg="},
		{"sha512", "{hex}", "b42af09057bac1e2d41708e48a902e09b5ff7f12ab428a4fe86653c73dd248fb82f948a549f7b791a5b41915ee4d1ec3935357e4e2317250d0372afa2ebeeb3a"},
	} {
		var got []string
		file := definedFrom(t, stores, `{hash: sha1, signs: "{agent.token}", secret: "{company.key}", value: "sha1={base64}"}`,
			`{hash: `+c.hash+`, signs: "{agent.token}", secret: "{company.key}", value: "`+c.value+`"}`)
		engine, all := keeps(t, file, asks(&got, `"send":{"method":"POST","url":"`+things+`/v1/seal","as":"sealed","body":["{\"all\":true}"]}`), nil)
		engine.Given["key"], engine.Agents["ada"].Given["token"] = "key", fox
		if _, err := engine.Tool("ada", "change", map[string]any{"name": "x"}); err != nil || len(*all) != 1 {
			t.Fatalf("the vendor has %d requests, and the program %v, %v", len(*all), got, err)
		}
		if is := (*all)[0]; is.header.Get("X-Proof") != "v1 "+c.want || is.body != `{"all":true,"proof":"`+c.want+`"}` {
			t.Errorf("in %s the vendor has %+v, want %s", c.hash, is, c.want)
		}
	}
}

// NOTHING THAT SIGNED A REQUEST COMES BACK, nor what was made with a secret.
func TestWhatSignedIsWithheld(t *testing.T) {
	for as, c := range map[string]struct {
		url     string
		secrets func(r *http.Request) []string
	}{
		"files": {bucket, func(r *http.Request) []string {
			_, signature, _ := strings.Cut(r.Header.Get("Authorization"), "Signature=")
			return []string{signature, r.Header.Get("X-Amz-Security-Token")}
		}},
		"scoped": {things, func(r *http.Request) []string {
			return []string{strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")}
		}},
		"proven": {things, func(r *http.Request) []string { return []string{r.URL.Query().Get("proof")} }},
		"sealed": {things, func(r *http.Request) []string {
			proof := strings.TrimPrefix(r.Header.Get("X-Proof"), "v1 ")
			return []string{proof, strings.TrimPrefix(proof, "sha1=")}
		}},
	} {
		var got []string
		engine, _ := keeps(t, stores, asks(&got, `"send":{"method":"POST","url":"`+c.url+`","as":"`+as+`"}`), func(w http.ResponseWriter, r *http.Request) {
			for _, secret := range c.secrets(r) {
				if len(secret) < 6 {
					t.Errorf("signed as %s, the vendor has no secret but %q", as, secret)
				}
				fmt.Fprint(w, secret, " and ")
			}
			fmt.Fprint(w, "a word")
		})
		engine.Given["sign_in"], engine.Given["session"] = "session", "a-session-token"
		if _, err := engine.Tool("ada", "change", map[string]any{"name": "x"}); err != nil {
			t.Fatal(err)
		}
		var is struct{ Body string }
		if err := json.Unmarshal([]byte(got[0]), &is); err != nil || strings.ReplaceAll(is.Body, "[withheld] and ", "") != "a word" {
			t.Errorf("signed as %s, the program reads %s", as, got[0])
		}
	}
}

// WHAT CAN'T BE SIGNED IS NOT SENT, nor what the vendor may read as another request than
// the one that was judged.
func TestWhatIsNotSigned(t *testing.T) {
	const whole = "the request writes the header "
	for name, c := range map[string]struct{ tool, send, want string }{
		"a time of its own":       {"look", `"url":"` + queue + `","as":"queue","headers":{"x-amz-date":"20150830T123600Z"}`, whole + `X-Amz-Date itself, which "queue" adds`},
		"a signature of its own":  {"look", `"url":"` + queue + `","as":"queue","headers":{"authorization":"x"}`, whole + `Authorization itself, which "queue" adds`},
		"a session of its own":    {"look", `"url":"` + queue + `","as":"queue","headers":{"x-amz-security-token":"x"}`, whole + `X-Amz-Security-Token itself, which "queue" adds`},
		"a body's hash of S3's":   {"look", `"url":"` + bucket + `","as":"files","headers":{"x-amz-content-sha256":"UNSIGNED-PAYLOAD"}`, whole + `X-Amz-Content-Sha256 itself, which "files" adds`},
		"a query of its auth's":   {"look", `"url":"` + bucket + `?for=me","as":"own"`, `the request writes "for" itself, which "own" adds`},
		"a query of two readings": {"look", `"url":"` + bucket + `/?a;b=1","as":"files"`, `"files" can't sign an address with this query: invalid semicolon separator in query`},
		"one for a token":         {"look", `"url":"` + things + `/?a;b=1","as":"scoped"`, `"scoped" can't sign an address with this query: invalid semicolon separator in query`},
		"a step up":               {"look", `"url":"` + things + `/v1/../admin","as":"nobody"`, `"` + things + `/v1/../admin" has a part of its path that is only dots`},
		"one that is escaped":     {"look", `"url":"` + things + `/v1/%2E%2e/admin","as":"nobody"`, `"` + things + `/v1/%2E%2e/admin" has a part of its path that is only dots`},
		"a step to where it is":   {"look", `"url":"` + things + `/v1/./admin","as":"nobody"`, `"` + things + `/v1/./admin" has a part of its path that is only dots`},
		"one among S3's slashes":  {"look", `"url":"` + bucket + `/a%2F..%2Fb","as":"files"`, `"` + bucket + `/a%2F..%2Fb" has a part of its path that is only dots`},
		"one among anybody's":     {"look", `"url":"` + things + `/v1/..%2Fadmin","as":"nobody"`, `"` + things + `/v1/..%2Fadmin" has a part of its path that is only dots`},
		"with nobody's own key":   {"", `"url":"` + bucket + `/a","as":"own"`, `"own" signs with an agent's own, and the request names no agent`},
		"with nobody's own hash":  {"", `"url":"` + things + `/a","as":"sealed"`, `"sealed" signs with an agent's own, and the request names no agent`},
	} {
		var got []string
		engine, all := keeps(t, stores, asks(&got, `"send":{"method":"GET",`+c.send+`}`), nil)
		if got := sends(t, engine, &got, c.tool); got != c.want || len(*all) != 0 {
			t.Errorf("%s: after %d requests it is\n  %s\nwant\n  %s", name, len(*all), got, c.want)
		}
	}
}

// NOTHING GOES OUT HALF SIGNED: each part of an agent's session that is not there yet is
// missed, its token too, which another definition may do without.
func TestWhatIsNotThereToSignWith(t *testing.T) {
	for _, c := range []struct {
		as, url string
		given   []string
		without string
	}{
		{"lent", bucket, []string{"key", "token"}, "id"},
		{"lent", bucket, []string{"id", "token"}, "key"},
		{"lent", bucket, []string{"id", "key"}, "token"},
		{"lent", bucket, []string{"id", "key", "token"}, ""},
		{"shown", things, []string{"key"}, "id"},
		{"shown", things, []string{"id"}, "key"},
		{"shown", things, []string{"id", "key"}, ""},
	} {
		var got []string
		engine, all := keeps(t, stores, asks(&got, `"send":{"method":"GET","url":"`+c.url+`","as":"`+c.as+`"}`), nil)
		for _, name := range c.given {
			engine.Agents["ada"].Given["session."+name] = "what-was-lent"
		}
		want, sent := "", 1
		if c.without != "" {
			want, sent = `{agent.session.`+c.without+`} has no value yet, and "`+c.as+`" can't sign without it`, 0
		}
		if got := sends(t, engine, &got, "look"); got != want || len(*all) != sent {
			t.Errorf("%s with %v: after %d requests it is\n  %s\nwant\n  %s", c.as, c.given, len(*all), got, want)
		}
	}
}

// THE FIRST OF WHAT AN AGENT WAS GIVEN STANDS WHERE ONE VALUE GOES, and only where every agent
// has to have one.
func TestTheFirstOfAScope(t *testing.T) {
	const agent = "agent:\n  settings:\n"
	scoped := func(scope string) string {
		file := definedFrom(t, stores, agent, "agent:\n  access:\n    levels: [{value: read, label: Read, note: Reads.}]\n    scope: "+scope+"\n  settings:\n")
		return definedFrom(t, file, "X-Region: \"{company.region}\"", "X-Region: \"{agent.scope.first}\"")
	}
	for name, c := range map[string]struct {
		scope string
		has   []string
		want  string // what is said of the request, where the vendor got none
	}{
		"it has two":      {"{label: Projects, one: project, required: true}", []string{"shop", "lab"}, ""},
		"it has none yet": {"{label: Projects, one: project, required: true}", nil, `{agent.scope.first} has no value yet, and "own" can't sign without it`},
		"it may have none": {"{label: Projects, one: project, empty: every project}", []string{"shop"},
			"{agent.scope.first} takes an agent.access.scope with required: true"},
	} {
		var got []string
		engine, all := keeps(t, scoped(c.scope), asks(&got, `"send":{"method":"GET","url":"`+bucket+`","as":"own"}`), nil)
		engine.Agents["ada"].Scope = c.has
		said := sends(t, engine, &got, "look")
		if c.want == "" {
			if len(*all) != 1 || (*all)[0].header.Get("X-Region") != "shop" {
				t.Errorf("%s: %s, and the vendor got %+v", name, said, *all)
			}
			continue
		}
		if len(*all) > 0 || !strings.Contains(said, c.want) {
			t.Errorf("%s: it is\n  %s\nwant\n  %s", name, said, c.want)
		}
	}
}

// WHAT SIGNS A REQUEST FOR ITS ADDRESS SIGNS NO OTHER, on the same host either: there the
// program reads where it was sent on to. Another host has it without its signature, as any.
func TestASignedRequestThatIsSentOn(t *testing.T) {
	for as, url := range map[string]string{"files": bucket, "scoped": things, "timed": things, "shown": things} {
		for _, to := range []string{url + "/b", "https://files.example.net/b"} {
			var got []string
			engine, all := keeps(t, stores, asks(&got, `"send":{"method":"GET","url":"`+url+`/a","as":"`+as+`"}`), func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/a" {
					http.Redirect(w, r, to, http.StatusFound)
				}
			})
			ada := engine.Agents["ada"].Given
			ada["session.id"], ada["session.key"] = "a-lent-id", "a-lent-key"
			if _, err := engine.Tool("ada", "look", nil); err != nil {
				t.Fatal(err)
			}
			here := strings.HasPrefix(to, url)
			if here && (as == "files" || as == "scoped") {
				if !strings.Contains(got[0], `"status":302`) || !strings.Contains(got[0], to) || len(*all) != 1 {
					t.Errorf("%s, sent on to %s: after %d requests the program reads %s", as, to, len(*all), got[0])
				}
				continue
			}
			if len(*all) != 2 {
				t.Fatalf("%s, sent on to %s: the vendor has %+v", as, to, *all)
			}
			second := (*all)[1]
			if signed := second.header.Get("Authorization") + second.header.Get("X-Amz-Date") + second.header.Get("X-Proof"); (signed != "") != here {
				t.Errorf("%s, sent on to %s: that has %v", as, to, second.header)
			}
		}
	}
}

// A REQUEST IS JUDGED AS IT GOES OUT: what reads below one part of a path is under two of
// them to S3, where the part has a slash.
func TestWhatOnlyReadsAsItIsSigned(t *testing.T) {
	for address, c := range map[string]struct {
		as    string
		reads bool
	}{
		bucket + "/a/search":     {"files", true},
		bucket + "/a%2Fb/search": {"files", false},
		queue + "/a%2Fb/search":  {"queue", true},
		queue + "/a/b/search":    {"queue", false},
	} {
		var got []string
		engine, all := keeps(t, stores, asks(&got, `"send":{"method":"POST","url":"`+address+`","as":"`+c.as+`"}`), nil)
		if _, err := engine.Tool("ada", "look", nil); err != nil || (len(*all) == 1) != c.reads {
			t.Errorf("%s only reads: %v, and the vendor has %d requests, %v, %v", address, c.reads, len(*all), got, err)
		}
	}
}
