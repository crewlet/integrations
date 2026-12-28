package moduletest

import (
	"cmp"
	"crypto"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // what some vendors still ask for, and an HMAC loses nothing by it
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"encoding/pem"
	"errors"
	"fmt"
	"hash"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
)

// auth is one way a request is signed.
type auth struct {
	Headers map[string]template
	Query   map[string]template
	Form    map[string]template
	JSON    map[string]template
	Basic   *struct{ User, Password template }
	JWT     *jwt
	HMAC    *keyed
	SigV4   *sigV4

	// Where is what a program says of each request that this has to name, in {request.…}.
	Where map[string]hostPart
}

// maxWord is how long one of those may be.
const maxWord = 256

// takes holds the words of a request to the definition: each of them, and no other.
func (a *auth) takes(where map[string]string, as string) error {
	for _, name := range slices.Sorted(maps.Keys(a.Where)) {
		v, there := where[name]
		l := a.Where[name]
		switch {
		case !there:
			return refuse("%q signs for a %s, and the request says none under where", as, name)
		case v == "" || len(v) > maxWord || strings.ContainsFunc(v, unicode.IsControl) || !l.allows(v):
			return refuse("%q is no %s that %q signs for", v, name, as)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(where)) {
		if _, is := a.Where[name]; !is {
			return refuse("%q signs for no %s, and the request has one under where", as, name)
		}
	}
	return nil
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
	if h := a.HMAC; h != nil {
		all = append(all, h.Signs, h.Secret)
	}
	if s := a.SigV4; s != nil {
		all = append(all, s.Region, s.KeyID, s.Secret, s.Token)
		if c := s.Certificate; c != nil {
			all = append(all, c.By, c.Name)
		}
	}
	return slices.ContainsFunc(slices.Concat(all...), func(p part) bool { return strings.HasPrefix(p.place, "agent.") })
}

// bound is whether what signs a request is good for its one address.
func (a *auth) bound() bool { return a.SigV4 != nil || a.JWT != nil && a.JWT.Request != nil }

// heads are the headers that are written for a way to sign, and not under `headers`.
func (a *auth) heads() []string {
	switch {
	case a.SigV4 != nil:
		return a.SigV4.heads()
	case a.Basic != nil:
		return []string{"Authorization"}
	}
	return nil
}

// addresses writes u as it goes out, where the address is signed too, or says why nobody
// can sign it.
func (a *auth) addresses(u *url.URL, as string) error {
	if !a.bound() {
		return nil
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return refuse("%q can't sign an address with this query: %v", as, err)
	}
	if a.SigV4 != nil {
		a.SigV4.addresses(u, query)
	}
	return nil
}

// signs adds to a request what a says, whose name is as. What the request has written
// itself it may not write again.
func (t *turn) signs(o *outgoing, a *auth, as string) error {
	now, made := time.Now(), map[string]string{} // once for all the places that have it
	var from values
	from = func(place string) (any, error) {
		var err error
		switch {
		case made[place] != "":
			return made[place], nil
		case place == "jwt" && a.JWT != nil:
			made[place], err = a.JWT.sign(o, from, now)
		case place == "hmac" && a.HMAC != nil:
			made[place], err = a.HMAC.sign(o, from)
		case strings.HasPrefix(place, "host."):
			name := strings.TrimPrefix(place, "host.")
			chosen, _ := t.def.chosen(o.url, t.place)
			if chosen[name] == "" {
				return nil, refuse("%q signs for the %s in a host's name, and %s has none", as, name, o.url.Host)
			}
			return chosen[name], nil
		case strings.HasPrefix(place, "request."):
			v, there := o.where[strings.TrimPrefix(place, "request.")]
			if !there {
				return nil, refuse("%q names {%s}, and has nothing of that name under where", as, place)
			}
			return v, nil
		default:
			v, no := t.place(place)
			if s, isText := v.(string); isText && t.def.secret(place) {
				o.signed(s)
			}
			return v, no
		}
		o.signed(made[place])
		return made[place], err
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
	if i := slices.IndexFunc(a.heads(), inHeader); i >= 0 {
		return refuse("the request writes the header %s itself, which %q adds", a.heads()[i], as)
	}
	// The address is whole before a token says which request it is for.
	query := url.Values{}
	if err := add(a.Query, o.url.Query().Has, query.Set); err != nil {
		return err
	}
	more := query.Encode()
	if o.url.RawQuery != "" && more != "" {
		more = "&" + more
	}
	o.url.RawQuery += more
	if err := a.addresses(o.url, as); err != nil {
		return err
	}
	o.bound = a.bound()

	if a.Basic != nil {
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
	if a.SigV4 != nil {
		return a.SigV4.sign(o, func(t template) (string, error) { s, _, err := fill(t); return s, err }, now)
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
	name, _, _ = strings.Cut(name, ".") // whose answer may stand for further values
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

	// Request is the claim that says which one request the token is for, and the
	// parameters of its query that the vendor leaves out of that. Nil for any request.
	Request *struct {
		Claim   string
		Without []string
	}
}

// sign is the token for a request, by the clock's now.
func (j *jwt) sign(o *outgoing, from values, now time.Time) (string, error) {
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
	if r := j.Request; r != nil {
		claims[r.Claim] = []string{o.asked(r.Without)}
	}
	key, err := j.Key.filled(from)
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

// asked is the request in one text, none of it escaped, with its parameters in the order
// of their names: `GET /v1/apps?filter[name]=a b&limit=5`.
func (o *outgoing) asked(without []string) string {
	query := o.url.Query()
	maps.DeleteFunc(query, func(name string, _ []string) bool { return slices.Contains(without, name) })
	text, mark := o.method+" "+cmp.Or(o.url.Path, "/"), "?"
	for _, name := range slices.Sorted(maps.Keys(query)) {
		for _, v := range query[name] {
			text, mark = text+mark+name+"="+v, "&"
		}
	}
	return text
}

// keyed is the hash of a text under a secret. It shows a vendor that whoever asks has the
// secret, which is not in the request.
type keyed struct {
	Hash   string
	Signs  template
	Secret template
	Value  template // which has the hash in {hex} or {base64}
}

// sign is the hash as the vendor reads it.
func (k *keyed) sign(o *outgoing, from values) (string, error) {
	of, is := map[string]func() hash.Hash{"sha1": sha1.New, "sha256": sha256.New, "sha512": sha512.New}[k.Hash]
	if !is {
		return "", fmt.Errorf("%q is no hash of an hmac", k.Hash)
	}
	text, err := k.Signs.filled(from)
	if err != nil {
		return "", err
	}
	secret, err := k.Secret.filled(from)
	if err != nil {
		return "", err
	}
	sum := under(of, []byte(secret), text)
	written := map[string]string{"hex": hex.EncodeToString(sum), "base64": base64.StdEncoding.EncodeToString(sum)}
	s, _, err := k.Value.text(func(as string) (any, error) {
		if written[as] == "" {
			return nil, fmt.Errorf("{%s} is no way to write a hash", as)
		}
		o.signed(written[as])
		return written[as], nil
	})
	return s, err
}

// under is the HMAC of a text.
func under(of func() hash.Hash, key []byte, text string) []byte {
	mac := hmac.New(of, key)
	mac.Write([]byte(text))
	return mac.Sum(nil)
}

func signature(algorithm, key, of string) ([]byte, error) {
	if algorithm == "HS256" {
		return under(sha256.New, []byte(key), of), nil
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
