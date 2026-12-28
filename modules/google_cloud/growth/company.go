package growth

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	usage   = "https://serviceusage.googleapis.com/v1/projects/"
	library = "https://console.cloud.google.com/apis/library/"

	// readerMark is what the company's reader says of itself at Google.
	readerMark = "Made by Crewlet to read for the company."

	// ReaderID is the kept value with the ID of the company's reader. A product's definition
	// has it `by: program`, and asks for the reader's tokens by it.
	ReaderID = "reader_id"
)

// Reader is the address of the account that a product's lists are read as. A person gives it
// the least that shows them.
func Reader(q module.Question) string { return own(q, "crewlet-reader") }

// Setup is what a product needs before any agent can use it.
type Setup struct {
	// At is what the product is called.
	At string

	// APIs are the services that the identity project has to have on, such as
	// searchconsole.googleapis.com.
	APIs []string

	// NoReader says that nothing is read as an account of the company's, because a person signs
	// in to the product. There is no reader made then, and [ReaderID] is not kept.
	NoReader bool
}

// Check turns the product's APIs on and makes the company's reader, where they are not there
// yet and it needs one. A person's own test only looks.
func (s Setup) Check(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	c := run.HTTP(provisioner)
	var out module.CompanyAnswer
	off, err := s.off(ctx, c, q.Question)
	if err != nil {
		return out, refused(q.Question, err)
	}
	if len(off) > 0 {
		if !q.Test {
			at := usage + url.PathEscape(q.Base.Text("identity_project")) + "/services:batchEnable"
			if err = Do(ctx, c, http.MethodPost, at, map[string]any{"serviceIds": off}, nil); err != nil {
				return out, refused(q.Question, err)
			}
		}
		found := module.Found{
			Kind: module.CoveragePartial, Title: "APIs that are off",
			Said:   strings.Join(off, ", ") + " is off in the identity project, so agents can't use all of " + s.At + ".",
			Remedy: "Save the form, and Crewlet turns it on", URL: library + off[0] + "?project=" + url.QueryEscape(q.Base.Text("identity_project")),
		}
		if !q.Test {
			found.Title, found.Remedy = "APIs that were just turned on", "Wait a few minutes until Google has them on everywhere"
			found.Said = "Crewlet turned on " + strings.Join(off, ", ") + "."
		}
		out.Found = append(out.Found, found)
	}
	if s.NoReader {
		return out, nil
	}
	id, err := s.reader(ctx, c, q)
	if err != nil {
		return out, refused(q.Question, err)
	}
	if id != "" && id != q.Company.Text(ReaderID) && !q.Test {
		out.Keep = map[string]string{ReaderID: id}
	}
	return out, nil
}

// off are those of the product's APIs that the identity project does not have on.
func (s Setup) off(ctx context.Context, c *http.Client, q module.Question) ([]string, error) {
	project := "projects/" + url.PathEscape(q.Base.Text("identity_project"))
	names := url.Values{}
	for _, api := range s.APIs {
		names.Add("names", project+"/services/"+api)
	}
	var got struct {
		Services []struct {
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"services"`
	}
	at := strings.TrimSuffix(usage, "projects/") + project + "/services:batchGet?" + names.Encode()
	if err := Do(ctx, c, http.MethodGet, at, nil, &got); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(s.APIs), func(api string) bool {
		for _, one := range got.Services {
			if one.State == "ENABLED" && strings.HasSuffix(one.Name, "/services/"+api) {
				return true
			}
		}
		return false
	}), nil
}

// reader is the ID of the company's reader, which it makes where there is none. It is empty
// where a test finds none.
func (s Setup) reader(ctx context.Context, c *http.Client, q module.CompanyQuestion) (string, error) {
	email := Reader(q.Question)
	a, there, err := find(ctx, c, q.Question, cmp.Or(q.Company.Text(ReaderID), email))
	if err == nil && !there && q.Company.Has(ReaderID) {
		a, there, err = find(ctx, c, q.Question, email) // another product may have made it anew
	}
	switch {
	case err != nil:
		return "", err
	case there && a.Description != readerMark:
		return "", Refuse("The identity project has an account %s that Crewlet did not make. Delete it if nobody uses it, then press Test.", email)
	case q.Test:
		return a.ID, nil
	case !there:
		err = Do(ctx, c, http.MethodPost, accounts(q.Question), map[string]any{
			"accountId":      strings.Split(email, "@")[0],
			"serviceAccount": map[string]any{"displayName": "Crewlet's reader", "description": readerMark},
		}, &a)
		if err != nil {
			return "", err
		}
	}
	// Google knows a new account only after a moment. The next check gives it the rest.
	if _, err = issues(ctx, c, q.Question, accounts(q.Question)+"/"+url.PathEscape(a.ID)); err != nil && !Came(err, module.OutcomeGone) {
		return "", err
	}
	return a.ID, nil
}
