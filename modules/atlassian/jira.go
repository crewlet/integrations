package main

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// jira is the company's, as its administrator. A level is one of the site's project roles.
// What a role may do in a project says that project's permission scheme, which nothing here
// touches.
type jira struct{ api }

const jiraAPI = "/rest/api/3"

// aRole begins the value of a level that is a role, before its id.
const aRole = "role_"

func (j jira) levels(ctx context.Context) ([]module.LevelOffer, error) {
	var all []struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		About string `json:"description"`
		Admin bool   `json:"admin"`

		// Scope is there for a role that belongs to one project alone.
		Scope *struct{} `json:"scope"`
	}
	if err := j.get(ctx, jiraAPI+"/role", &all); err != nil {
		return nil, err
	}
	var out []module.LevelOffer
	for _, r := range all {
		if r.Scope != nil {
			continue
		}
		out = append(out, module.LevelOffer{
			Value: aRole + strconv.FormatInt(r.ID, 10), Label: r.Name, Note: r.About,
			Administers: r.Admin || strings.EqualFold(r.Name, "Administrators"), // Jira's own is called that, and has no mark
		})
	}
	leastFirst(out)
	return out, nil
}

// leastFirst puts the levels that administer last. Of the others nobody knows which can do
// more, so they stay in the order of their names.
func leastFirst(all []module.LevelOffer) {
	slices.SortStableFunc(all, func(a, b module.LevelOffer) int {
		if a.Administers != b.Administers {
			if a.Administers {
				return 1
			}
			return -1
		}
		return strings.Compare(a.Label, b.Label)
	})
}

func (j jira) called(ctx context.Context, project string) (string, error) {
	var p struct {
		Name string `json:"name"`
	}
	err := j.get(ctx, jiraAPI+"/project/"+url.PathEscape(project), &p)
	return p.Name, err
}

func rolePath(project, level string) string {
	return jiraAPI + "/project/" + url.PathEscape(project) + "/role/" + url.PathEscape(strings.TrimPrefix(level, aRole))
}

// holders reads who has the roles THEMSELVES. A role that somebody has through a group is the
// group's.
//
// EVERY ROLE OF THE PROJECT IS READ, and not only those that agents were given from here: one
// that somebody added by hand would never be seen, and never taken away.
func (j jira) holders(ctx context.Context, project string) (map[string][]string, error) {
	var roles map[string]string // each role's address, by its name
	if err := j.get(ctx, jiraAPI+"/project/"+url.PathEscape(project)+"/role", &roles); err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(roles)) {
		level := aRole + roles[name][strings.LastIndex(roles[name], "/")+1:]
		var role struct {
			Actors []struct {
				User struct {
					ID string `json:"accountId"`
				} `json:"actorUser"`
			} `json:"actors"`
		}
		err := j.get(ctx, rolePath(project, level), &role)
		if gone(err) {
			continue // a role that was deleted meanwhile is nobody's
		}
		if err != nil {
			return nil, err
		}
		for _, a := range role.Actors {
			if a.User.ID != "" {
				out[a.User.ID] = append(out[a.User.ID], level)
			}
		}
	}
	return out, nil
}

// give adds before it takes. Jira refuses to add somebody who has the role already.
func (j jira) give(ctx context.Context, project, account string, has []string, level string) error {
	if level != "" && !slices.Contains(has, level) {
		if err := j.call(ctx, http.MethodPost, rolePath(project, level), map[string][]string{"user": {account}}, nil); err != nil {
			return err
		}
	}
	for _, old := range has {
		if old == level {
			continue
		}
		if err := j.call(ctx, http.MethodDelete, rolePath(project, old)+"?user="+url.QueryEscape(account), nil, nil); err != nil && !gone(err) {
			return err
		}
	}
	return nil
}

func (j jira) short(ctx context.Context) (string, error) {
	var may struct {
		Permissions map[string]struct {
			Have bool `json:"havePermission"`
		} `json:"permissions"`
	}
	err := j.get(ctx, jiraAPI+"/mypermissions?permissions=ADMINISTER", &may)
	if err != nil || may.Permissions["ADMINISTER"].Have {
		return "", err
	}
	return "Only an administrator of Jira may give the agents their roles and keep the webhook, and this API token is not one's.", nil
}
