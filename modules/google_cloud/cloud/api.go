package cloud

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	iamAPI       = "https://iam.googleapis.com/v1/"
	projectsAPI  = "https://cloudresourcemanager.googleapis.com/v1/projects/"
	searchAPI    = "https://cloudresourcemanager.googleapis.com/v3/projects:search"
	servicesAPI  = "https://serviceusage.googleapis.com/v1/projects/"
	resourcesAPI = "https://cloudasset.googleapis.com/v1/projects/"
)

// google is the company's Google Cloud, asked as the provisioner.
type google struct {
	run      *module.Run
	identity string // the project where every service account is
}

func googleOf(run *module.Run, q module.Question) google {
	return google{run: run, identity: q.Company.Text("identity_project")}
}

func (g google) email(account string) string {
	return account + "@" + g.identity + ".iam.gserviceaccount.com"
}

func (g google) provisioner() string { return g.email("crewlet-provisioner") }

// member is a service account as a policy names it.
func member(email string) string { return "serviceAccount:" + email }

// The pages of the console that a person is sent to.
const console = "https://console.cloud.google.com/iam-admin/"

func page(name, project string) string {
	return console + name + "?project=" + url.QueryEscape(project)
}

// Google's own reasons for a no, as google/api/error_reason.proto of its APIs lists them.
const (
	apiOff     = "SERVICE_DISABLED"
	noProject  = "CONSUMER_INVALID"      // it can't be found, or was deleted
	accountOff = "ACCOUNT_STATE_INVALID" // it is turned off or deleted
)

// fault is an answer of Google's that is not the one asked for.
type fault struct {
	outcome module.Outcome
	status  int
	code    string // Google's word for it, such as PERMISSION_DENIED
	said    string
	reasons []string
	off     string // the API that is off in the project, where that is the reason

	// exchange says that Google did not take what the engine signs, so nothing was asked at
	// all. That answer alone has its error as a word.
	exchange bool
}

func (f *fault) Error() string {
	return fmt.Sprintf("Google answered with the status %d (%s): %s", f.status, cmp.Or(f.code, string(f.outcome)), f.told())
}

// told is what Google said, as a sentence of a person's.
func (f *fault) told() string {
	return strings.TrimRight(cmp.Or(f.said, f.code, "it gave no reason"), ". ") + "."
}

func faultOf(resp *http.Response) *fault {
	f := &fault{outcome: module.OutcomeOf(resp), status: resp.StatusCode}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10)) // one that says nothing is still a no
	var why struct {
		Error json.RawMessage `json:"error"`
		About string          `json:"error_description"`
	}
	if json.Unmarshal(body, &why) != nil {
		return f
	}
	if json.Unmarshal(why.Error, &f.code) == nil {
		f.exchange, f.said = true, why.About
		return f
	}
	var is struct {
		Message string `json:"message"`
		Status  string `json:"status"`
		Details []struct {
			Reason string `json:"reason"`
			About  struct {
				Service string `json:"service"`
			} `json:"metadata"`
		} `json:"details"`
	}
	_ = json.Unmarshal(why.Error, &is)
	f.code, f.said = is.Status, is.Message
	for _, d := range is.Details {
		if d.Reason != "" {
			f.reasons = append(f.reasons, d.Reason)
		}
		if d.Reason == apiOff {
			f.off = d.About.Service
		}
	}
	return f
}

func asFault(err error) (*fault, bool) { return errors.AsType[*fault](err) }

func answered(err error, outcomes ...module.Outcome) bool {
	f, ok := asFault(err)
	return ok && slices.Contains(outcomes, f.outcome)
}

// isGone is whether Google has no such thing.
func isGone(err error) bool { return answered(err, module.OutcomeGone) }

// noSignIn is whether an account could not be signed in as, which is what is wrong with every
// request as it alike.
func noSignIn(err error) bool { return answered(err, module.OutcomeRefused) }

// unsettled is whether err says nothing for good: it may be otherwise when asked again.
func unsettled(err error) bool {
	_, ok := asFault(err)
	return !ok || answered(err, module.OutcomeBusy, module.OutcomeDown)
}

// unknownYet is whether Google refused a policy because it does not know the account in it. A new
// one takes up to some minutes to be known everywhere.
func unknownYet(err error, email string) bool {
	f, ok := asFault(err)
	return ok && f.status == http.StatusBadRequest && strings.Contains(f.said, email) && strings.Contains(f.said, "does not exist")
}

// ask makes one request as one of the definition's auths, and reads the answer into out where
// there is one to read.
func (g google) ask(ctx context.Context, as, method, address string, body, out any) error {
	var sent io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		sent = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, sent)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.run.HTTP(as).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if module.OutcomeOf(resp) != module.OutcomeYes {
		return faultOf(resp)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil && !errors.Is(err, io.EOF) { // nothing at all is an empty list
		return fmt.Errorf("reading Google's answer to %s %s: %w", method, req.URL.Path, err)
	}
	return nil
}

func (g google) get(ctx context.Context, address string, out any) error {
	return g.ask(ctx, "provisioner", http.MethodGet, address, nil, out)
}

func (g google) post(ctx context.Context, address string, body, out any) error {
	return g.ask(ctx, "provisioner", http.MethodPost, address, body, out)
}

// maxPages is the most pages of one listing that are read.
const maxPages = 100

// pages reads a listing whole. take gets a page's address, and answers with the token of the next.
//
// ONE THAT DOES NOT END FAILS WHOLE: a listing cut short would read as things that are not there.
func pages(address string, params url.Values, size int, take func(address string) (next string, err error)) error {
	q := url.Values{"pageSize": {strconv.Itoa(size)}}
	for name, values := range params {
		q[name] = values
	}
	for range maxPages {
		next, err := take(address + "?" + q.Encode())
		if err != nil || next == "" {
			return err
		}
		q.Set("pageToken", next)
	}
	return fmt.Errorf("%s has more than %d pages", address, maxPages)
}

const pageSize = 100

// sideBySide is how many requests about different projects or roles are out at once.
const sideBySide = 8

// each does something for all of them, some side by side, and has the first error in their order.
func each[T, R any](all []T, does func(T) (R, error)) ([]R, error) {
	out, errs := make([]R, len(all)), make([]error, len(all))
	gate := make(chan struct{}, sideBySide)
	var wait sync.WaitGroup
	for i, one := range all {
		wait.Go(func() {
			gate <- struct{}{}
			defer func() { <-gate }()
			out[i], errs[i] = does(one)
		})
	}
	wait.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// serviceAccount is one as Google has it.
type serviceAccount struct {
	ID       string `json:"uniqueId"`
	Email    string `json:"email"`
	About    string `json:"description"`
	Disabled bool   `json:"disabled"`
}

func (g google) accountsURL() string { return iamAPI + "projects/" + g.identity + "/serviceAccounts" }

// accountURL is the address of an account by its unique ID or its email.
func (g google) accountURL(account string) string {
	return g.accountsURL() + "/" + url.PathEscape(account)
}

// account reads one, and says whether there is one.
func (g google) account(ctx context.Context, account string) (serviceAccount, bool, error) {
	var is serviceAccount
	err := g.get(ctx, g.accountURL(account), &is)
	if isGone(err) {
		return serviceAccount{}, false, nil
	}
	return is, err == nil, err
}

func (g google) allAccounts(ctx context.Context) ([]serviceAccount, error) {
	var all []serviceAccount
	err := pages(g.accountsURL(), nil, pageSize, func(address string) (string, error) {
		var got struct {
			Accounts []serviceAccount `json:"accounts"`
			Next     string           `json:"nextPageToken"`
		}
		err := g.get(ctx, address, &got)
		all = append(all, got.Accounts...)
		return got.Next, err
	})
	return all, err
}

// project is one that the provisioner can read.
type project struct {
	ID    string `json:"projectId"`
	Name  string `json:"displayName"`
	State string `json:"state"`
}

// activeProjects are those that nobody deleted, in the order of their IDs.
func (g google) activeProjects(ctx context.Context) ([]project, error) {
	var all []project
	err := pages(searchAPI, nil, pageSize, func(address string) (string, error) {
		var got struct {
			Projects []project `json:"projects"`
			Next     string    `json:"nextPageToken"`
		}
		err := g.get(ctx, address, &got)
		all = append(all, got.Projects...)
		return got.Next, err
	})
	all = slices.DeleteFunc(all, func(p project) bool { return p.State != "ACTIVE" })
	slices.SortFunc(all, func(x, y project) int { return cmp.Compare(x.ID, y.ID) })
	return all, err
}

// role is one of Google's roles, or a project's own.
type role struct {
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Permissions []string `json:"includedPermissions"`
	Deleted     bool     `json:"deleted"`
}

// role reads one, and says whether Google has it.
func (g google) role(ctx context.Context, name string) (role, bool, error) {
	var is role
	err := g.get(ctx, iamAPI+name, &is)
	if isGone(err) {
		return role{}, false, nil
	}
	return is, err == nil && !is.Deleted, err
}

// services are the APIs that are on in a project, by their names.
func (g google) services(ctx context.Context, project string) ([]string, error) {
	var all []string
	err := pages(servicesAPI+project+"/services", url.Values{"filter": {"state:ENABLED"}}, pageSize, func(address string) (string, error) {
		var got struct {
			Services []struct {
				Config struct {
					Name string `json:"name"`
				} `json:"config"`
			} `json:"services"`
			Next string `json:"nextPageToken"`
		}
		err := g.get(ctx, address, &got)
		for _, s := range got.Services {
			all = append(all, s.Config.Name)
		}
		return got.Next, err
	})
	return all, err
}
