package main

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// user is an account at GitLab, a person's or a service's.
type user struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`

	// State is `active` for an account that works, and one of several words for one that
	// does not. Some listings leave it out.
	State string `json:"state"`

	// Bot is an account nobody signs in to. Only the read of one user has it.
	Bot bool `json:"bot"`

	// Admin is there only in what an administrator reads of themselves.
	Admin bool `json:"is_admin"`
}

// off is whether GitLab lets the account do nothing. ANY WORD BUT ACTIVE IS OFF: GitLab
// has added to them before.
func (u user) off() bool { return u.State != "" && u.State != "active" }

// group is the company's.
type group struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Path string `json:"full_path"`

	// Plan is what the group pays for, which GitLab.com alone says, and not always.
	Plan string `json:"plan"`
}

// date is a day as GitLab writes one, and zero for none.
type date struct{ time.Time }

func (d *date) UnmarshalJSON(raw []byte) error {
	var text *string
	if err := json.Unmarshal(raw, &text); err != nil || text == nil {
		return err
	}
	var err error
	d.Time, err = time.Parse(time.DateOnly, *text)
	return err
}

// owner is what the company's token opens: the group, and who the token is of.
type owner struct {
	api
	me    user
	group group

	// instance says that the agents' accounts belong to the whole instance, and not to
	// the group.
	instance bool
}

// opened reads whose token the company gave and the group it is for.
func opened(ctx context.Context, run *module.Run, q module.Question) (*owner, error) {
	o := &owner{api: asCompany(run, q), instance: q.Company.Text("accounts") == "instance"}
	err := o.get(ctx, "/user", &o.me)
	if no := faultOf(err, module.OutcomeRefused, module.OutcomeForbidden); no != nil {
		return nil, &module.Refused{
			Said:   "GitLab refused the access token" + no.reason(),
			Remedy: "Create a legacy personal access token with the scope api, and paste it here",
			URL:    o.link("/-/user_settings/personal_access_tokens"),
		}
	}
	if no := faultOf(err, module.OutcomeGone); no != nil {
		return nil, &module.Refused{Said: "There is no GitLab at " + o.web + no.reason(), Remedy: "Correct the GitLab address"}
	}
	if err != nil {
		return nil, err
	}
	path := strings.Trim(q.Company.Text("group"), "/")
	err = o.get(ctx, "/groups/"+url.PathEscape(path)+"?with_projects=false", &o.group)
	if no := faultOf(err, module.OutcomeGone, module.OutcomeForbidden); no != nil {
		return nil, &module.Refused{
			Said:   "GitLab shows @" + o.me.Username + " no group " + path + no.reason(),
			Remedy: "Correct the group's path, or use the token of one of its owners",
			URL:    o.link("/dashboard/groups"),
		}
	}
	if err != nil {
		return nil, err
	}
	return o, nil
}

// link is a page of the company's GitLab, and empty where a browser would not show it as
// a link here: one's own GitLab may do without https.
func (gl api) link(path string) string {
	if !strings.HasPrefix(gl.web, "https://") {
		return ""
	}
	return gl.web + path
}

// members is the page on which a person changes who is in the group.
func (o *owner) members() string {
	return o.link("/groups/" + o.group.Path + "/-/group_members")
}

// listed are the projects that the company names, each once and by its whole path.
func listed(q module.Question) []string {
	return paths(q.Company.List("projects"))
}

// paths are these projects in one order, each once.
func paths(all ...[]string) []string {
	var out []string
	for _, some := range all {
		for _, p := range some {
			p = strings.Trim(strings.TrimSpace(p), "/")
			if p != "" && !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, p) }) {
				out = append(out, p)
			}
		}
	}
	slices.Sort(out)
	return out
}

// company looks at the token and the group: whose token it is, whether that may look
// after the agents' accounts, and when it ends.
func company(ctx context.Context, run *module.Run, q module.CompanyQuestion) (module.CompanyAnswer, error) {
	o, err := opened(ctx, run, q.Question)
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	answer := module.CompanyAnswer{Facts: []module.Fact{{Label: "Token of", Value: "@" + o.me.Username}, {Label: "Group", Value: o.group.Path}}}

	// An older GitLab, or a credential of another kind, says nothing of itself.
	var token struct {
		Scopes []string `json:"scopes"`
		Ends   date     `json:"expires_at"`
	}
	switch err = o.get(ctx, "/personal_access_tokens/self", &token); {
	case err == nil:
		answer.Ends = token.Ends.Time
		if !slices.Contains(token.Scopes, "api") {
			return module.CompanyAnswer{}, &module.Refused{
				Said:   "GitLab took the access token of @" + o.me.Username + ", but it does not have the scope api.",
				Remedy: "Create a legacy personal access token with the scope api, and paste it here",
				URL:    o.link("/-/user_settings/personal_access_tokens"),
			}
		}
	case faultOf(err, module.OutcomeRefused, module.OutcomeForbidden, module.OutcomeGone, module.OutcomeWrong) == nil:
		return module.CompanyAnswer{}, err
	}

	short, err := o.short(ctx)
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	if short != nil {
		answer.Found = append(answer.Found, *short)
	}
	missing, err := o.missing(ctx, listed(q.Question))
	if err != nil {
		return module.CompanyAnswer{}, err
	}
	if len(missing) > 0 {
		answer.Found = append(answer.Found, module.Found{
			Kind: module.CoveragePartial, Title: "Projects not found",
			Said:   "GitLab shows @" + o.me.Username + " no project at " + few(missing) + ".",
			Remedy: "Correct the path, take the project off the list, or make @" + o.me.Username + " a member of it",
			About:  "projects",
		})
	}
	return answer, nil
}

// short is what whoever made the token lacks to look after the agents' accounts, and nil
// for nothing.
func (o *owner) short(ctx context.Context) (*module.Found, error) {
	if o.me.Admin {
		return nil, nil
	}
	if o.instance {
		return &module.Found{
			Kind: module.GrantShort, Title: "Not an administrator's token", About: "token",
			Said:   "The accounts are to belong to the whole instance, which only an administrator may do. @" + o.me.Username + " is none.",
			Remedy: "Use an administrator's token, or let the group own the accounts",
		}, nil
	}
	var in member
	err := o.get(ctx, groupPath(o.group.ID)+"/members/all/"+number(o.me.ID), &in)
	if err != nil && !gone(err) {
		return nil, err
	}
	if in.Level >= owns {
		return nil, nil
	}
	return &module.Found{
		Kind: module.GrantShort, Title: "Not an owner of the group", About: "token", URL: o.members(),
		Said:   "Only an owner of " + o.group.Path + " may make the agents' accounts, and @" + o.me.Username + " is none.",
		Remedy: "Make @" + o.me.Username + " an owner of the group, or use an owner's token",
	}, nil
}

// missing are those of these projects that GitLab does not show.
func (o *owner) missing(ctx context.Context, projects []string) ([]string, error) {
	not := make([]bool, len(projects))
	err := each(projects, func(i int, path string) error {
		err := o.get(ctx, projectPath(path), nil)
		if faultOf(err, module.OutcomeGone, module.OutcomeForbidden) != nil {
			not[i] = true
			return nil //nolint:nilerr // that it is missing is the answer
		}
		return err
	})
	var out []string
	for i, path := range projects {
		if not[i] {
			out = append(out, path)
		}
	}
	return out, err
}

// few are the first of these names, and how many more there are.
func few(names []string) string {
	const most = 5
	if len(names) <= most {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:most], ", ") + " and " + number(int64(len(names)-most)) + " more"
}
