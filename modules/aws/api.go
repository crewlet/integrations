package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// account is the company's account at AWS, with the names that everything of Crewlet's has
// there.
type account struct {
	run                   *module.Run
	slug                  string
	partition, id, anchor string
	region                string // the home Region
	global                string // the one that global services are signed for
	console               string
	iamRead               bool
}

func accountOf(run *module.Run, q module.Question) account {
	c := q.Company
	return account{run: run, slug: c.Text("slug"), partition: c.Text("stack.partition"), id: c.Text("stack.account"), anchor: c.Text("stack.anchor"),
		region: c.Text("home_region"), global: c.Text("home_region.global"), console: "https://" + c.Text("home_region.console"), iamRead: c.On("iam_read")}
}

// name writes the account's values into a name, a path or an ARN of policy.go.
func (a account) name(s string) string { return a.names().Replace(s) }

func (a account) names() *strings.Replacer {
	return strings.NewReplacer("{company}", a.slug, "{partition}", a.partition, "{account}", a.id, "{anchor}", a.anchor)
}

// The pages of the console that a person is sent to.
func (a account) rolesPage() string  { return a.console + "/iam/home#/roles" }
func (a account) quotasPage() string { return a.console + "/servicequotas/home/services/iam/quotas" }
func (a account) rolePage(name string) string {
	return a.console + "/iam/home#/roles/details/" + url.PathEscape(name)
}

// fault is an answer of AWS's that is not the one asked for.
type fault struct {
	action  string
	outcome module.Outcome
	status  int
	code    string // AWS's word for it, such as NoSuchEntity
	said    string
}

func (f *fault) Error() string {
	return fmt.Sprintf("AWS answered %s with the status %d (%s): %s", f.action, f.status, cmp.Or(f.code, string(f.outcome)), cmp.Or(f.said, "it gave no reason"))
}

// told is what AWS said, as a sentence of a person's.
func (f *fault) told() string { return strings.TrimRight(cmp.Or(f.said, f.code), ". ") + "." }

// coded is whether err is an answer of AWS's with one of these codes.
func coded(err error, codes ...string) bool {
	f, ok := errors.AsType[*fault](err)
	return ok && slices.Contains(codes, f.code)
}

// denied is whether AWS says that who asks may not do this, as opposed to not knowing them. BY
// ITS CODE, and never by a 403 alone, which AWS answers for a bad signature as well.
func denied(err error) bool {
	f, ok := errors.AsType[*fault](err)
	return ok && f.outcome != module.OutcomeRefused && (strings.Contains(f.code, "AccessDenied") || f.code == "UnauthorizedOperation")
}

// faultOf reads why AWS said no, in whichever of its forms the service has: an Error in its
// ErrorResponse, EC2's list of them, S3's alone, or the JSON of the sign-in.
func faultOf(resp *http.Response, action string) *fault {
	f := &fault{action: action, outcome: module.OutcomeOf(resp), status: resp.StatusCode}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10)) // one that says nothing is still a no
	var why struct {
		Code    string `xml:"Error>Code"`
		Said    string `xml:"Error>Message"`
		EC2     string `xml:"Errors>Error>Code"`
		EC2Said string `xml:"Errors>Error>Message"`
		S3      string `xml:"Code"`
		S3Said  string `xml:"Message"`
	}
	if xml.Unmarshal(body, &why) == nil {
		f.code, f.said = cmp.Or(why.Code, why.EC2, why.S3), cmp.Or(why.Said, why.EC2Said, why.S3Said)
		return f
	}
	var signIn struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &signIn)
	f.said = signIn.Message
	return f
}

// send has one request made as one of the definition's auths, and reads the XML of its answer
// into out, where there is one to read.
func (a account) send(req *http.Request, as, action string, out any) error {
	resp, err := a.run.HTTP(as).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if module.OutcomeOf(resp) != module.OutcomeYes {
		return faultOf(resp, action)
	}
	if out == nil {
		return nil
	}
	if err := xml.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("reading AWS's answer to %s: %w", action, err)
	}
	return nil
}

// get asks a service that takes an action's name. IT READS, and so goes out as a GET, which AWS
// takes for each of its actions: what is sent as a POST is a change.
func (a account) get(ctx context.Context, as, host, version, action string, params url.Values, out any) error {
	q := url.Values{"Action": {action}, "Version": {version}}
	for name, values := range params {
		q[name] = values
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	return a.send(req, as, action, out)
}

const iamVersion = "2010-05-08"

func (a account) iamHost() string {
	if a.partition == "aws-us-gov" {
		return "iam.us-gov.amazonaws.com"
	}
	return "iam.amazonaws.com"
}

// iam reads something of IAM's as the provisioner.
func (a account) iam(ctx context.Context, action string, params url.Values, out any) error {
	return a.get(ctx, "provisioner", a.iamHost(), iamVersion, action, params, out)
}

// write changes something in IAM as the provisioner.
func (a account) write(ctx context.Context, action string, params url.Values, out any) error {
	form := url.Values{"Action": {action}, "Version": {iamVersion}}
	for name, values := range params {
		form[name] = values
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+a.iamHost()+"/", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return a.send(req, "provisioner", action, out)
}

// opens is whether a certificate opens a role it should not: only a session that is given
// says so, and one that could not be asked for proves nothing. WHAT IT IS GIVEN IS NOT READ.
func (a account) opens(ctx context.Context, certificate, profile, role string) (bool, error) {
	body, err := json.Marshal(map[string]any{"durationSeconds": 900, "trustAnchorArn": a.anchor, "profileArn": profile, "roleArn": a.name(role)})
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://rolesanywhere."+a.region+".amazonaws.com/sessions", bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.run.HTTP(certificate).Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	return module.OutcomeOf(resp) == module.OutcomeYes, nil
}

// maxPages is the most pages of one listing that are read.
const maxPages = 200

// pages reads a listing page by page. next gets the place that the page before it ended at.
//
// ONE THAT DOES NOT END FAILS WHOLE: a listing cut short would take what it did not reach off
// the atlas.
func pages(what string, next func(from string) (to string, err error)) error {
	from := ""
	for range maxPages {
		to, err := next(from)
		if err != nil || to == "" || to == from {
			return err
		}
		from = to
	}
	return fmt.Errorf("%s have more than %d pages", what, maxPages)
}

// from is params with the place that a page starts at, under the name that the service has for
// that.
func from(params url.Values, name, place string) url.Values {
	if place != "" {
		params.Set(name, place)
	}
	return params
}
