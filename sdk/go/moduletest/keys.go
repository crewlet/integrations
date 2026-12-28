package moduletest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The keys that the engine makes for a company, whose public half a vendor is told to trust.
const (
	makeES256     = "es256"     // signs a jwt
	makeAuthority = "authority" // vouches for the certificate that a request is signed with
)

// publics are the names of what such a key shows of itself, none for another secret.
func publics(form string) []string {
	switch form {
	case makeES256:
		return []string{"jwks", "id"}
	case makeAuthority:
		return []string{"certificate"}
	}
	return nil
}

// public is what a key that was made in this form shows under a name.
func public(form, key, name string) (string, error) {
	if form == makeAuthority {
		_, certificate, err := authority(key)
		if err != nil {
			return "", err
		}
		return pemOf("CERTIFICATE", certificate.Raw), nil
	}
	private, err := privateKey(key)
	if err != nil {
		return "", err
	}
	ec, is := private.(*ecdsa.PrivateKey)
	if !is || ec.Curve != elliptic.P256() {
		return "", errors.New("the key is none that ES256 signs with")
	}
	point, err := ec.PublicKey.Bytes() // 4, and then x and y
	if err != nil {
		return "", err
	}
	half := func(of []byte) string { return base64.RawURLEncoding.EncodeToString(of) }
	x, y := half(point[1:33]), half(point[33:])
	sum := sha256.Sum256(fmt.Appendf(nil, `{"crv":"P-256","kty":"EC","x":%q,"y":%q}`, x, y)) // RFC 7638
	id := half(sum[:])
	if name == "id" {
		return id, nil
	}
	return fmt.Sprintf(`{"keys":[{"kty":"EC","crv":"P-256","x":%q,"y":%q,"use":"sig","alg":"ES256","kid":%q}]}`, x, y, id), nil
}

func pemOf(kind string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
}

// madeKey is a new key of one of the two forms.
func madeKey(form string) (string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", err
	}
	text := pemOf("EC PRIVATE KEY", der)
	if form == makeES256 {
		return text, nil
	}
	now := time.Now()
	of := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: "crewlet-ca-test", Organization: []string{"Crewlet"}},
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(5, 0, 0),
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, BasicConstraintsValid: true, IsCA: true, MaxPathLenZero: true,
	}
	certificate, err := x509.CreateCertificate(rand.Reader, of, of, &key.PublicKey, key)
	return text + pemOf("CERTIFICATE", certificate), err
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127)) // which never fails
	return n
}

// authority reads a certificate authority that [madeKey] made.
func authority(text string) (*ecdsa.PrivateKey, *x509.Certificate, error) {
	private, err := privateKey(text)
	if err != nil {
		return nil, nil, err
	}
	key, is := private.(*ecdsa.PrivateKey)
	_, rest := pem.Decode([]byte(text))
	block, _ := pem.Decode(rest)
	if !is || block == nil || block.Type != "CERTIFICATE" {
		return nil, nil, errors.New("a certificate authority is its key and then its certificate, both in PEM")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	return key, certificate, err
}

// certificate is one that the engine makes for each request, of the company's authority.
type certificate struct {
	By    template
	Name  template
	Lasts string
}

// leaf is a certificate that says who signs in, and the key it is for.
func (c *certificate) leaf(by, name string, now time.Time) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	lasts, err := time.ParseDuration(c.Lasts)
	if err != nil {
		return nil, nil, err
	}
	if len(name) > 64 || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r > '~' }) {
		return nil, nil, refuse("a certificate is for a name of 1 to 64 plain characters, and %q is none", name)
	}
	signs, of, err := authority(by)
	if err != nil {
		return nil, nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: name}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.Add(lasts),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, BasicConstraintsValid: true,
	}, of, &key.PublicKey, signs)
	if err != nil {
		return nil, nil, err
	}
	made, err := x509.ParseCertificate(der)
	return made, key, err
}

// noSlug is what a short name has a dash for.
var noSlug = regexp.MustCompile("[^a-z0-9]+")

// short is an agent's handle for a vendor that allows few characters: its front, and the
// start of its hash, which keeps apart two that begin alike.
func short(handle string) string {
	head := strings.Trim(noSlug.ReplaceAllString(strings.ToLower(handle), "-"), "-")
	if len(head) > 20 {
		head = strings.TrimRight(head[:20], "-")
	}
	if head == "" {
		head = "agent"
	}
	sum := sha256.Sum256([]byte(handle))
	return head + "-" + hex.EncodeToString(sum[:3])
}

// parts are the named groups of a shape's pattern, each a value of its own.
func (s *shape) parts() (names []string) {
	if s == nil {
		return nil
	}
	re, err := regexp.Compile("^(?:" + s.Pattern + ")$")
	if err != nil {
		return nil // which [shape.takes] says
	}
	return slices.DeleteFunc(slices.Clone(re.SubexpNames()), func(name string) bool { return name == "" })
}

// part is what the group of that name has of a value, nil for nothing.
func (s *shape) part(value, name string) any {
	if !slices.Contains(s.parts(), name) {
		return nil
	}
	re := regexp.MustCompile("^(?:" + s.Pattern + ")$")
	if found := re.FindStringSubmatch(value); found != nil && found[re.SubexpIndex(name)] != "" {
		return found[re.SubexpIndex(name)]
	}
	return nil
}
