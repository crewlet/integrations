package moduletest_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// trust is the engine for a cloud that keeps no key, whose program looks where a call says and
// writes its text with draw.
func trust(t *testing.T, draw func(context.Context, *module.Run, module.DrawQuestion) (module.DrawAnswer, error), vendor http.HandlerFunc) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, "testdata/trust.yaml", module.Program{Draw: draw, Tools: map[string]module.Tool{
		"look": func(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
			var args struct{ At, As, Where string }
			if err := json.Unmarshal(q.Args, &args); err != nil {
				return nil, err
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, args.At, http.NoBody)
			if err != nil {
				return nil, err
			}
			var where map[string]string
			for word := range strings.SplitSeq(args.Where, ",") {
				if name, is, there := strings.Cut(word, "="); there {
					if where == nil {
						where = map[string]string{}
					}
					where[name] = is
				}
			}
			resp, err := run.HTTPFor(args.As, where).Do(req)
			if err != nil {
				return nil, err
			}
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			return fmt.Sprintf("%s %s %s", q.Agent.Short, module.OutcomeOf(resp), body), err
		},
	}}, vendor)
	engine.Given = module.Values{"slug": "acme", "team": "blue", "anchor": "trust:42:ab1"}
	engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"session.id": "an-id", "session.key": "a-key"}}
	return engine
}

// A TEXT THAT SOMEBODY RUNS IS WRITTEN FROM WHAT THE DEFINITION NAMES, before the rest is
// answered, and holds the key's public half.
func TestATextThatSomebodyRuns(t *testing.T) {
	var told module.Values
	var none error
	engine := trust(t, func(ctx context.Context, run *module.Run, q module.DrawQuestion) (module.DrawAnswer, error) {
		if told = q.Company; !told.Has("slug") {
			return module.DrawAnswer{}, &module.Refused{Said: "It is named by the short name.", Remedy: "Type one."}
		}
		_, none = run.HTTP(module.Nobody).Get("https://signin.trust.example/")
		return module.DrawAnswer{Text: "trust " + q.Setting + " " + told.Text("slug") + "\n" + told.Text("authority.certificate")}, nil
	}, nobody)
	engine.Given = module.Values{"slug": "acme"}
	got, err := engine.Draw("anchor")
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode([]byte(told.Text("authority.certificate")))
	if block == nil || got.Text != "trust anchor acme\n"+told.Text("authority.certificate") {
		t.Fatalf("the text is %q", got.Text)
	}
	if ca, err := x509.ParseCertificate(block.Bytes); err != nil || !ca.IsCA {
		t.Errorf("the certificate is no authority's: %v", err)
	}
	if len(told) != 3 || told["authority"] != true {
		t.Errorf("the program is told %v", told)
	}
	if none == nil || !strings.Contains(none.Error(), "answered without a request") {
		t.Errorf("a request meanwhile says %v", none)
	}
	engine.Given = module.Values{}
	if _, err := engine.Draw("anchor"); err == nil || !strings.Contains(err.Error(), "named by the short name") {
		t.Errorf("without a short name it says %v", err)
	}
	if _, err := engine.Draw("slug"); err == nil || !strings.Contains(err.Error(), "no run in company.settings.slug") {
		t.Errorf("a setting without a text says %v", err)
	}
	for want, text := range map[string]string{
		"one of a text and refused": "", "64 KiB is the most": strings.Repeat("a", 64<<10+1), "nobody can see": "a\u202eb",
		"holds a private key": "-----BEGIN EC PRIVATE KEY-----\n",
	} {
		engine := trust(t, func(context.Context, *module.Run, module.DrawQuestion) (module.DrawAnswer, error) {
			return module.DrawAnswer{Text: text}, nil
		}, nobody)
		if _, err := engine.Draw("anchor"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.20q says %v, want %q", text, err, want)
		}
	}
}

func draws(context.Context, *module.Run, module.DrawQuestion) (module.DrawAnswer, error) {
	return module.DrawAnswer{}, errors.New("nobody asked")
}

// A VENDOR THAT KEEPS NO KEY CAN TELL WHO SIGNS IN: by a certificate that the company's
// authority vouches for, or by a token that its key signed.
func TestSigningInWithTheCompanysKey(t *testing.T) {
	var got *http.Request
	engine := trust(t, draws, func(_ http.ResponseWriter, r *http.Request) { got = r })
	look := func(as string) {
		t.Helper()
		said, err := engine.Tool("ada", "look", map[string]any{"at": "https://signin.trust.example/sessions", "as": as})
		if err != nil || !strings.HasPrefix(said, "ada-fdee43 yes") {
			t.Fatalf("as %s it says %q, %v", as, said, err)
		}
	}
	look("certified")
	raw, err := base64.StdEncoding.DecodeString(got.Header.Get("X-Amz-X509"))
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(raw)
	if err != nil {
		t.Fatal(err)
	}
	_, rest := pem.Decode([]byte(engine.Given.Text("authority")))
	block, _ := pem.Decode(rest)
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := leaf.CheckSignatureFrom(ca); err != nil || leaf.Subject.CommonName != "crewlet-acme-seat-ada-fdee43" || time.Until(leaf.NotAfter) > 15*time.Minute {
		t.Errorf("it came with a certificate of %s until %s: %v", leaf.Subject, leaf.NotAfter, err)
	}
	at := got.Header.Get("X-Amz-Date")
	scope := at[:8] + "/eu-1/signin/aws4_request"
	head := "AWS4-X509-ECDSA-SHA256 Credential=" + leaf.SerialNumber.String() + "/" + scope + ", SignedHeaders=host;x-account;x-amz-date;x-amz-x509, Signature="
	signature, whole := strings.CutPrefix(got.Header.Get("Authorization"), head)
	if !whole || got.Header.Get("X-Account") != "42" {
		t.Fatalf("it is signed as %s for the account %q", got.Header.Get("Authorization"), got.Header.Get("X-Account"))
	}
	sum := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	canonical := strings.Join([]string{"GET", "/sessions", "", "host:signin.trust.example", "x-account:42", "x-amz-date:" + at,
		"x-amz-x509:" + got.Header.Get("X-Amz-X509"), "", "host;x-account;x-amz-date;x-amz-x509", sum("")}, "\n")
	hash := sha256.Sum256([]byte("AWS4-X509-ECDSA-SHA256\n" + at + "\n" + scope + "\n" + sum(canonical)))
	if sig, err := hex.DecodeString(signature); err != nil || !ecdsa.VerifyASN1(leaf.PublicKey.(*ecdsa.PublicKey), hash[:], sig) {
		t.Errorf("the certificate's key did not sign what was sent: %v", err)
	}

	look("assertion")
	token := strings.Split(strings.TrimPrefix(got.Header.Get("Authorization"), "Bearer "), ".")
	var says struct{ Kid, Sub string }
	for _, part := range token[:2] {
		text, err := base64.RawURLEncoding.DecodeString(part)
		if err == nil {
			err = json.Unmarshal(text, &says)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	key := trusted(t, engine)
	sig, err := base64.RawURLEncoding.DecodeString(token[2])
	hash = sha256.Sum256([]byte(token[0] + "." + token[1]))
	if err != nil || says.Kid != key.kid || says.Sub != "ada-fdee43" ||
		!ecdsa.Verify(&key.PublicKey, hash[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Errorf("the token of %+v is not signed by the key that the program was shown, %s: %v", says, key.kid, err)
	}
}

type shown struct {
	ecdsa.PublicKey
	kid string
}

// trusted is the key as a program is shown it.
func trusted(t *testing.T, engine *moduletest.Engine) shown {
	t.Helper()
	var set string
	other := moduletest.New(t, "testdata/trust.yaml", module.Program{Draw: draws, Tools: map[string]module.Tool{
		"look": func(_ context.Context, _ *module.Run, q module.ToolQuestion) (any, error) {
			set = q.Company.Text("key.jwks")
			if id := q.Company.Text("key.id"); !strings.Contains(set, id) || q.Company["key"] != true || q.Company.Text("anchor.id") != "ab1" || q.Company.Has("anchor.profile") {
				return nil, fmt.Errorf("the program is told %v", q.Company)
			}
			return "", nil
		},
	}}, http.HandlerFunc(nobody))
	other.Given, other.Agents = engine.Given, engine.Agents
	if _, err := other.Tool("ada", "look", map[string]any{"at": "", "as": ""}); err != nil {
		t.Fatal(err)
	}
	var keys struct {
		Keys []struct{ X, Y, Kid, Alg string }
	}
	if err := json.Unmarshal([]byte(set), &keys); err != nil || len(keys.Keys) != 1 || keys.Keys[0].Alg != "ES256" {
		t.Fatalf("the key set is %s, %v", set, err)
	}
	k := keys.Keys[0]
	point := []byte{4}
	for _, half := range []string{k.X, k.Y} {
		b, err := base64.RawURLEncoding.DecodeString(half)
		if err != nil {
			t.Fatal(err)
		}
		point = append(point, b...)
	}
	public, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
	if err != nil {
		t.Fatal(err)
	}
	return shown{PublicKey: *public, kid: k.Kid}
}

// A PROGRAM CHOOSES A PART OF A HOST'S NAME as the definition allows, and what signs the
// request is for that part.
func TestAHostThatAProgramChoosesAPartOf(t *testing.T) {
	var got []string
	engine := trust(t, draws, func(_ http.ResponseWriter, r *http.Request) {
		_, scope, _ := strings.Cut(r.Header.Get("Authorization"), "Credential=an-id/")
		got = append(got, r.URL.Host+" "+strings.Join(strings.Split(strings.Split(scope, ",")[0], "/")[1:], "/"))
	})
	for at, want := range map[string]string{
		"https://compute.ap-3.trust.example/a": "", "https://queues.eu-1.trust.example/a": "",
		"https://files.eu-1.trust.example/": "hosts have no", "https://compute.europe.trust.example/": "hosts have no",
		"https://compute.eu-1.evil.trust.example/": "hosts have no", "http://compute.eu-1.trust.example/": "hosts have no",
		"https://compute.eu-1.trust.example.evil.test/": "hosts have no", "https://signin.trust.example/": "signs for the service in a host's name",
	} {
		_, err := engine.Tool("ada", "look", map[string]any{"at": at, "as": "anywhere"})
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s says %v, want %q", at, err, want)
		}
	}
	slices.Sort(got)
	if want := []string{"compute.ap-3.trust.example ap-3/compute/aws4_request", "queues.eu-1.trust.example eu-1/queues/aws4_request"}; !slices.Equal(got, want) {
		t.Errorf("the vendor got %q, want %q", got, want)
	}
}

// A PROGRAM SAYS WHAT A REQUEST IS SIGNED FOR as the definition allows, and a request with a
// word too few, too many or another than that is not sent.
func TestWhatARequestIsSignedFor(t *testing.T) {
	var got []string
	engine := trust(t, draws, func(_ http.ResponseWriter, r *http.Request) {
		_, signed, _ := strings.Cut(r.Header.Get("Authorization"), "Credential=")
		signed, _, _ = strings.Cut(signed, "/")
		got = append(got, signed+" "+r.Header.Get("X-Mode"))
	})
	for _, c := range []struct{ as, where, want string }{
		{"files", "project=abc-0001,mode=plain", ""},
		{"files", "project=abc-0002,mode=as team", ""},
		{"files", "mode=plain", `"files" signs for a project, and the request says none under where`},
		{"files", "", `"files" signs for a mode`},
		{"files", "project=abc-0001,mode=team", `"team" is no mode that "files" signs for`},
		{"files", "project=abc-0001/x,mode=plain", `"abc-0001/x" is no project that "files" signs for`},
		{"files", "project=abc-0001\n,mode=plain", `is no project that "files" signs for`},
		{"files", "project=,mode=plain", `"" is no project that "files" signs for`},
		{"files", "project=abc-0001,mode=plain,zone=a", `"files" signs for no zone, and the request has one under where`},
		{"assertion", "project=abc-0001", `"assertion" signs for no project`},
		{module.Nobody, "project=abc-0001", "is signed for nothing"},
	} {
		args := map[string]any{"at": "https://signin.trust.example/", "as": c.as}
		if c.where != "" {
			args["where"] = c.where
		}
		if _, err := engine.Tool("ada", "look", args); (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s for %q says %v, want %q", c.as, c.where, err, c.want)
		}
	}
	if want := []string{"an-id@abc-0001 plain", "an-id@abc-0002 as team"}; !slices.Equal(got, want) {
		t.Errorf("the vendor got %q, want %q", got, want)
	}
}

// AN ANSWER IN XML IS READ BY ITS PATHS, a list of one thing too, and the program has it as
// the vendor wrote it.
func TestAnAnswerInXML(t *testing.T) {
	for answer, want := range map[string]module.Outcome{
		`<Error xmlns="urn:trust"><Codes><Code>NoSuchThing</Code></Codes></Error>`: module.OutcomeGone,
		`<Error><Codes><Code>Other</Code><Code>NoSuchThing</Code></Codes></Error>`: module.OutcomeGone,
		`<Error><Codes><Code>Other</Code></Codes></Error>`:                         module.OutcomeWrong,
		`<Error><Codes><Code>NoSuchThing</Code></Codes>`:                           module.OutcomeWrong,
		`{"Error":{"Codes":{"Code":"NoSuchThing"}}}`:                               module.OutcomeWrong,
		strings.Repeat("<a>", 70) + strings.Repeat("</a>", 70):                     module.OutcomeWrong,
	} {
		engine := trust(t, draws, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, answer)
		})
		said, err := engine.Tool("ada", "look", map[string]any{"at": "https://signin.trust.example/", "as": module.Nobody})
		if want := "ada-fdee43 " + string(want) + " " + answer; err != nil || said != want {
			t.Errorf("it says %q, %v, want %q", said, err, want)
		}
	}
}
