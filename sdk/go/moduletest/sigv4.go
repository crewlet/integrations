package moduletest

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// sigV4 signs the whole of a request by AWS's Signature Version 4, as AWS describes it for
// every service and for S3. The object storage of other vendors goes by the latter.
//
//   - https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_sigv-create-signed-request.html
//   - https://docs.aws.amazon.com/AmazonS3/latest/developerguide/sig-v4-header-based-auth.html
type sigV4 struct {
	Service template
	Region  template
	KeyID   template `yaml:"key_id"`
	Secret  template
	Token   template

	// Certificate signs in place of the three before it, as with IAM Roles Anywhere.
	//
	//   - https://docs.aws.amazon.com/rolesanywhere/latest/userguide/authentication-sign-process.html
	Certificate *certificate
}

// s3 is whether it is for S3, which signs a path as it was sent, has a slash of a key's
// name for one like any other, and is told the hash of the body.
func (s *sigV4) s3() bool { return len(s.Service) == 1 && s.Service[0].words == "s3" }

// heads are the headers it writes.
func (s *sigV4) heads() []string {
	if s.Certificate != nil {
		return []string{"Authorization", "X-Amz-Date", "X-Amz-X509"}
	}
	all := []string{"Authorization", "X-Amz-Date", "X-Amz-Security-Token"}
	if s.s3() {
		all = append(all, "X-Amz-Content-Sha256")
	}
	return all
}

// addresses writes u, whose query this is, by the rules it is signed by: the vendor makes
// the signature again from what it was sent.
func (s *sigV4) addresses(u *url.URL, query url.Values) {
	path := between.ReplaceAllStringFunc(u.EscapedPath(), func(part string) string {
		plain, _ := url.PathUnescape(part) // as u was read already
		return escaped(plain)
	})
	if s.s3() {
		path = strings.ReplaceAll(path, "%2F", "/")
	}
	u.Path, u.RawPath = cmp.Or(u.Path, "/"), cmp.Or(path, "/")
	u.Host = strings.TrimSuffix(u.Host, usualPort(u)) // which may be lost on the way

	// In the order that the names have when they are escaped, and then the values.
	pairs := map[string][]string{}
	for name, all := range query {
		for _, v := range all {
			pairs[escaped(name)] = append(pairs[escaped(name)], escaped(v))
		}
	}
	var sorted []string
	for _, name := range slices.Sorted(maps.Keys(pairs)) {
		slices.Sort(pairs[name])
		for _, v := range pairs[name] {
			sorted = append(sorted, name+"="+v)
		}
	}
	u.RawQuery = strings.Join(sorted, "&")
}

var (
	between = regexp.MustCompile("[^/]+") // the parts of a path
	slashes = regexp.MustCompile("//+")   // one, as every service but S3 signs them
	spaces  = regexp.MustCompile("  +")   // one, in the value of a header that is signed
)

// sign signs all of o, whose address is written by now ([sigV4.addresses]).
func (s *sigV4) sign(o *outgoing, fill func(template) (string, error), now time.Time) error {
	parts := []template{s.Service, s.Region, s.KeyID, s.Secret, s.Token}
	if c := s.Certificate; c != nil {
		parts = []template{s.Service, s.Region, c.By, c.Name}
	}
	with := make([]string, 5)
	for i, t := range parts {
		var err error
		if with[i], err = fill(t); err != nil {
			return err
		}
	}
	service, region, id, secret, token := with[0], with[1], with[2], with[3], with[4]
	var leaf *x509.Certificate
	var own *ecdsa.PrivateKey
	if c := s.Certificate; c != nil {
		var err error
		if leaf, own, err = c.leaf(with[2], with[3], now); err != nil {
			return err
		}
		o.header.Set("X-Amz-X509", base64.StdEncoding.EncodeToString(leaf.Raw))
	}

	at, body := now.UTC().Format("20060102T150405Z"), digest(string(o.body))
	o.header.Set("X-Amz-Date", at)
	if token != "" {
		o.header.Set("X-Amz-Security-Token", token)
	}
	path := o.url.EscapedPath()
	if s.s3() {
		o.header.Set("X-Amz-Content-Sha256", body)
	} else {
		path = strings.ReplaceAll(escaped(slashes.ReplaceAllString(path, "/")), "%2F", "/")
	}

	headers := map[string]string{"host": o.url.Host}
	for name := range o.header {
		if name != "X-Amzn-Trace-Id" { // which is written anew on the way
			headers[strings.ToLower(name)] = spaces.ReplaceAllString(strings.Trim(o.header.Get(name), " \t"), " ")
		}
	}
	names := slices.Sorted(maps.Keys(headers))
	lines := []string{o.method, path, o.url.RawQuery}
	for _, name := range names {
		lines = append(lines, name+":"+headers[name])
	}
	list := strings.Join(names, ";")
	lines = append(lines, "", list, body)

	day := at[:len("20060102")]
	scope, key := day, []byte("AWS4"+secret)
	for i, part := range []string{day, region, service, "aws4_request"} {
		if key = under(sha256.New, key, part); i > 0 {
			scope += "/" + part
		}
	}
	algorithm := "AWS4-HMAC-SHA256"
	if leaf != nil {
		algorithm, id = "AWS4-X509-ECDSA-SHA256", leaf.SerialNumber.String()
	}
	whole := strings.Join([]string{algorithm, at, scope, digest(strings.Join(lines, "\n"))}, "\n")
	sum := under(sha256.New, key, whole)
	if leaf != nil {
		hash := sha256.Sum256([]byte(whole))
		var err error
		if sum, err = ecdsa.SignASN1(rand.Reader, own, hash[:]); err != nil {
			return err
		}
	}
	signature := hex.EncodeToString(sum)
	o.signed(signature)
	o.header.Set("Authorization", algorithm+" Credential="+id+"/"+scope+", SignedHeaders="+list+", Signature="+signature)
	return nil
}

// escaped is a text as it stands in an address that is signed: all but the letters, the
// digits and `-._~` of ASCII in the form %XX.
func escaped(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// digest is the SHA-256 of a text.
func digest(of string) string {
	h := sha256.Sum256([]byte(of))
	return hex.EncodeToString(h[:])
}
