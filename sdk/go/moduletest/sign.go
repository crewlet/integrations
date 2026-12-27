package moduletest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	jsonv2 "encoding/json/v2"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
)

// auth is one way a request is signed.
type auth struct {
	Headers map[string]template
	Query   map[string]template
	Form    map[string]template
	JSON    map[string]template
	Basic   *struct{ User, Password template }
	JWT     *jwt
}

// ofAgent is whether it signs with an agent's own.
func (a *auth) ofAgent() bool {
	var all []template
	for _, fields := range []map[string]template{a.Headers, a.Query, a.Form, a.JSON} {
		all = slices.AppendSeq(all, maps.Values(fields))
	}
	if a.Basic != nil {
		all = append(all, a.Basic.User, a.Basic.Password)
	}
	if j := a.JWT; j != nil {
		all = slices.AppendSeq(append(all, j.Key, j.KeyID, j.Issuer, j.Subject, j.Audience), maps.Values(j.Claims))
	}
	return slices.ContainsFunc(slices.Concat(all...), func(p part) bool { return strings.HasPrefix(p.place, "agent.") })
}

// signs adds to a request what a says, whose name is as. What the request has written
// itself it may not write again.
func (t *turn) signs(o *outgoing, a *auth, as string) error {
	token := ""
	var from values
	from = func(place string) (v any, err error) {
		if place == "jwt" && a.JWT != nil {
			if token == "" {
				token, err = a.JWT.sign(from, time.Now())
				o.signed(token)
			}
			return token, err
		}
		v, err = t.place(place)
		if s, isText := v.(string); isText && t.def.secret(place) {
			o.signed(s)
		}
		return v, err
	}
	fill := func(with template) (string, bool, error) {
		s, there, err := with.text(from)
		if err == nil && !there && !t.mayLack(with.alone()) {
			err = missing(with.alone())
		}
		if _, is := errors.AsType[missing](err); is {
			err = refuse("%v yet, and %q can't sign without it", err, as)
		}
		return s, there, err
	}
	add := func(fields map[string]template, has func(name string) bool, set func(name, value string)) error {
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			if has(name) {
				return refuse("the request writes %q itself, which %q adds", name, as)
			}
			value, there, err := fill(fields[name])
			if err != nil {
				return err
			}
			if there {
				set(name, value)
			}
		}
		return nil
	}

	inHeader := func(name string) bool { return len(o.header.Values(name)) > 0 }
	if a.Basic != nil {
		if inHeader("Authorization") {
			return refuse("the request writes the header Authorization itself, which %q adds", as)
		}
		user, _, err := fill(a.Basic.User)
		if err != nil {
			return err
		}
		password := ""
		if a.Basic.Password != nil {
			if password, _, err = fill(a.Basic.Password); err != nil {
				return err
			}
		}
		both := base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
		o.signed(both)
		o.header.Set("Authorization", "Basic "+both)
	}
	if err := add(a.Headers, inHeader, o.header.Set); err != nil {
		return err
	}

	query := url.Values{}
	if err := add(a.Query, o.url.Query().Has, query.Set); err != nil {
		return err
	}
	o.url.RawQuery = strings.Trim(o.url.RawQuery+"&"+query.Encode(), "&")

	if len(a.Form) > 0 {
		form, err := url.ParseQuery(string(o.body))
		if err != nil {
			return refuse("%q adds to a form, and the request's body is none", as)
		}
		if err := add(a.Form, form.Has, form.Set); err != nil {
			return err
		}
		o.body = []byte(form.Encode())
	}
	if len(a.JSON) > 0 {
		object, isObject := decoded(o.body).(map[string]any)
		switch {
		case len(o.body) == 0:
			object = map[string]any{}
		case !isObject:
			return refuse("%q adds to a JSON object, and the request's body is none", as)
		}
		err := add(a.JSON, func(name string) bool { _, there := object[name]; return there },
			func(name, value string) { object[name] = value })
		if err != nil {
			return err
		}
		if o.body, err = jsonv2.Marshal(object, jsonv2.Deterministic(true)); err != nil {
			return err
		}
	}
	return nil
}

// mayLack is whether a request goes out without what stands in a place: somebody left
// it out who may, or was never asked for it.
func (t *turn) mayLack(place string) bool {
	of, name := t.def.half(place)
	if of == nil {
		return false
	}
	s, is := of.Settings[name]
	return is && (s.Optional || !of.asked(name, t.given(of)))
}

// jwt is a token that is made for one request.
type jwt struct {
	Algorithm string
	Key       template
	KeyID     template `yaml:"key_id"`
	Issuer    template
	Subject   template
	Audience  template
	Claims    map[string]template
	Lasts     string
}

// sign is the token, by the clock's now.
func (j *jwt) sign(from values, now time.Time) (string, error) {
	lasts, err := time.ParseDuration(j.Lasts)
	if err != nil {
		return "", err
	}
	// It begins a little in the past, for a vendor whose clock is behind.
	now = now.Add(-min(time.Minute, lasts/4))
	header := map[string]any{"alg": j.Algorithm, "typ": "JWT"}
	claims := map[string]any{"iat": now.Unix(), "exp": now.Add(lasts).Unix()}
	put := func(in map[string]any, name string, t template) error {
		s, there, no := t.text(from)
		if there && t != nil {
			in[name] = s
		}
		return no
	}
	all := []error{put(header, "kid", j.KeyID), put(claims, "iss", j.Issuer), put(claims, "sub", j.Subject), put(claims, "aud", j.Audience)}
	for name, t := range j.Claims {
		all = append(all, put(claims, name, t))
	}
	key, there, err := j.Key.text(from)
	if err == nil && !there {
		err = missing(j.Key.alone())
	}
	if err = errors.Join(append(all, err)...); err != nil {
		return "", err
	}
	head, err := jsonv2.Marshal(header)
	if err != nil {
		return "", err
	}
	body, err := jsonv2.Marshal(claims)
	if err != nil {
		return "", err
	}
	encoding := base64.RawURLEncoding
	token := encoding.EncodeToString(head) + "." + encoding.EncodeToString(body)
	signature, err := signature(j.Algorithm, key, token)
	return token + "." + encoding.EncodeToString(signature), err
}

func signature(algorithm, key, of string) ([]byte, error) {
	if algorithm == "HS256" {
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(of))
		return mac.Sum(nil), nil
	}
	private, err := privateKey(key)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(of))
	switch private := private.(type) {
	case *rsa.PrivateKey:
		if algorithm == "RS256" {
			return rsa.SignPKCS1v15(rand.Reader, private, crypto.SHA256, sum[:])
		}
	case *ecdsa.PrivateKey:
		if algorithm == "ES256" && private.Curve.Params().BitSize == 256 {
			r, s, err := ecdsa.Sign(rand.Reader, private, sum[:])
			if err != nil {
				return nil, err
			}
			return append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...), nil
		}
	}
	return nil, fmt.Errorf("the key is a %T, which %s does not sign with", private, algorithm)
}

// privateKey is a key as a vendor's file has it.
func privateKey(text string) (any, error) {
	block, _ := pem.Decode([]byte(strings.ReplaceAll(text, `\n`, "\n")))
	if block == nil {
		return nil, errors.New("the key is no PEM file")
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		return x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		return x509.ParseECPrivateKey(block.Bytes)
	}
	return x509.ParsePKCS8PrivateKey(block.Bytes)
}
