package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/crewlet/integrations/sdk/go/module"
)

// confluence is the company's, as its administrator. A SITE GIVES ACCESS TO A SPACE IN ONE OF
// TWO WAYS: by roles, or by 14 permissions one by one. A level is a role in the first, and
// one of three fixed sets of permissions in the other.
type confluence struct {
	api

	once  sync.Once
	roles bool
	err   error
}

const (
	confluenceAPI = "/wiki/api/v2"
	confluenceV1  = "/wiki/rest/api"
)

// byRoles is whether the site has space roles. One that doesn't know the question has none.
func (c *confluence) byRoles(ctx context.Context) (bool, error) {
	c.once.Do(func() {
		var is struct {
			Mode string `json:"mode"`
		}
		err := c.get(ctx, confluenceAPI+"/space-role-mode", &is)
		if gone(err) {
			err = nil
		}
		c.roles, c.err = is.Mode == "ROLES" || is.Mode == "ROLES_TRANSITION", err
	})
	return c.roles, c.err
}

// rows reads a listing of version 2 to its end. THE CURSOR IS TAKEN OUT OF THE LINK, which is
// relative to the site at one address and to something else at another.
func rows[T any](ctx context.Context, a api, path, query string) ([]T, error) {
	return pages(func(cursor string) ([]T, string, error) { return rowsAt[T](ctx, a, path, query, cursor) })
}

// rowsAt reads the part of a listing at a cursor, and says where the next one is.
func rowsAt[T any](ctx context.Context, a api, path, query, cursor string) (some []T, next string, err error) {
	at := path + "?limit=250" + query
	if cursor != "" {
		at += "&cursor=" + url.QueryEscape(cursor)
	}
	var page struct {
		Results []T `json:"results"`
		Links   struct {
			Next string `json:"next"`
		} `json:"_links"`
	}
	if err := a.get(ctx, at, &page); err != nil {
		return nil, "", err
	}
	next, err = cursorIn(page.Links.Next)
	return page.Results, next, err
}

// permission is what somebody may do in a space.
type permission struct {
	Key    string `json:"key"`
	Target string `json:"target"`
}

var reads = permission{"read", "space"}

// sets are the levels of a site without roles, least first.
var sets = []struct {
	value, label, note string
	may                []permission
}{
	{"view", "View", "Reads the space.", []permission{reads}},
	{"write", "Write", "Reads, and adds pages, blog posts, comments and attachments. Deletes its own.", []permission{
		reads, {"delete", "space"}, {"create", "page"}, {"create", "blogpost"}, {"create", "comment"}, {"create", "attachment"},
	}},
	{"administer", "Administer", "All that can be given in a space.", []permission{
		reads, {"delete", "space"}, {"create", "page"}, {"create", "blogpost"}, {"create", "comment"}, {"create", "attachment"},
		{"archive", "page"}, {"delete", "page"}, {"delete", "blogpost"}, {"delete", "comment"}, {"delete", "attachment"},
		{"restrict_content", "space"}, {"export", "space"}, {"administer", "space"},
	}},
}

// anotherSet is the level of an account whose permissions are none of the sets. Nobody can
// choose it, so the sync puts it right.
const anotherSet = "another"

func setOf(level string) []permission {
	for _, s := range sets {
		if s.value == level {
			return s.may
		}
	}
	return nil
}

// levelOf is the set that these permissions are.
func levelOf(may []permission) string {
	for _, s := range sets {
		if len(s.may) == len(may) && !slices.ContainsFunc(s.may, func(p permission) bool { return !slices.Contains(may, p) }) {
			return s.value
		}
	}
	return anotherSet
}

func (c *confluence) levels(ctx context.Context) ([]module.LevelOffer, error) {
	byRoles, err := c.byRoles(ctx)
	if err != nil {
		return nil, err
	}
	var out []module.LevelOffer
	if !byRoles {
		for _, s := range sets {
			out = append(out, module.LevelOffer{Value: s.value, Label: s.label, Note: s.note, Administers: s.value == "administer"})
		}
		return out, nil
	}
	all, err := rows[struct {
		ID    string   `json:"id"`
		Name  string   `json:"name"`
		About string   `json:"description"`
		May   []string `json:"spacePermissions"`
	}](ctx, c.api, confluenceAPI+"/space-roles", "")
	for _, r := range all {
		out = append(out, module.LevelOffer{Value: aRole + r.ID, Label: r.Name, Note: r.About, Administers: slices.Contains(r.May, "administer/space")})
	}
	leastFirst(out)
	return out, err
}

// space is one of the site's. Version 2 knows it by its id, and version 1 by its key.
type space struct {
	ID   string `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

// space is the one with that key. One that Confluence doesn't show is gone, as Jira says of a
// project: here a listing just has no rows.
func (c *confluence) space(ctx context.Context, key string) (space, error) {
	path := confluenceAPI + "/spaces"
	all, err := rows[space](ctx, c.api, path, "&keys="+url.QueryEscape(key))
	if err != nil {
		return space{}, err
	}
	for _, s := range all {
		if strings.EqualFold(s.Key, key) {
			return s, nil
		}
	}
	return space{}, &fault{name: c.name, what: "GET " + path, status: http.StatusNotFound, outcome: module.OutcomeGone, said: "there is no space " + key}
}

func (c *confluence) called(ctx context.Context, key string) (string, error) {
	s, err := c.space(ctx, key)
	return s.Name, err
}

// held is a permission of an account's in a space, with the id by which it goes.
type held struct {
	ID        string `json:"id"`
	Principal struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	} `json:"principal"`
	Operation struct {
		Key    string `json:"key"`
		Target string `json:"targetType"`
	} `json:"operation"`
}

func (h held) is() permission { return permission{h.Operation.Key, h.Operation.Target} }

// permissions are those that accounts have THEMSELVES, by their ids. A group's are the
// group's.
func (c *confluence) permissions(ctx context.Context, space string) (map[string][]held, error) {
	all, err := rows[held](ctx, c.api, confluenceAPI+"/spaces/"+url.PathEscape(space)+"/permissions", "")
	out := map[string][]held{}
	for _, h := range all {
		if h.Principal.Type == "user" {
			out[h.Principal.ID] = append(out[h.Principal.ID], h)
		}
	}
	return out, err
}

func (c *confluence) holders(ctx context.Context, key string, _ []string) (map[string][]string, error) {
	byRoles, err := c.byRoles(ctx)
	if err != nil {
		return nil, err
	}
	s, err := c.space(ctx, key)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	if !byRoles {
		all, no := c.permissions(ctx, s.ID)
		for account, has := range all {
			var may []permission
			for _, h := range has {
				may = append(may, h.is())
			}
			out[account] = []string{levelOf(may)}
		}
		return out, no
	}
	all, err := rows[assignment](ctx, c.api, confluenceAPI+"/spaces/"+url.PathEscape(s.ID)+"/role-assignments", "&principal-type=USER")
	for _, a := range all {
		if a.Principal.Type == "USER" {
			out[a.Principal.ID] = append(out[a.Principal.ID], aRole+a.Role)
		}
	}
	return out, err
}

// assignment is a role that somebody has in a space. One without a role takes it away.
type assignment struct {
	Principal principal `json:"principal"`
	Role      string    `json:"roleId,omitempty"`
}

type principal struct {
	Type string `json:"principalType"`
	ID   string `json:"principalId"`
}

func (c *confluence) give(ctx context.Context, key, account string, _ []string, level string) error {
	byRoles, err := c.byRoles(ctx)
	if err != nil {
		return err
	}
	s, err := c.space(ctx, key)
	if err != nil {
		return err
	}
	if byRoles {
		body := []assignment{{principal{"USER", account}, strings.TrimPrefix(level, aRole)}}
		return c.call(ctx, http.MethodPost, confluenceAPI+"/spaces/"+url.PathEscape(s.ID)+"/role-assignments", body, nil)
	}
	all, err := c.permissions(ctx, s.ID)
	if err != nil {
		return err
	}
	path := confluenceV1 + "/space/" + url.PathEscape(s.Key) + "/permission"
	has, wants := all[account], setOf(level)
	// READING IS GIVEN FIRST AND TAKEN LAST: Confluence gives nothing to whom can't read, and
	// takes everything with it.
	for _, p := range wants {
		if slices.ContainsFunc(has, func(h held) bool { return h.is() == p }) {
			continue
		}
		body := map[string]any{"subject": map[string]string{"type": "user", "identifier": account}, "operation": p}
		if err := c.call(ctx, http.MethodPost, path, body, nil); err != nil {
			return err
		}
	}
	slices.SortStableFunc(has, func(a, b held) int { return compareReads(a.is(), b.is()) })
	for _, h := range has {
		if slices.Contains(wants, h.is()) {
			continue
		}
		if err := c.call(ctx, http.MethodDelete, path+"/"+url.PathEscape(h.ID), nil, nil); err != nil && !gone(err) {
			return err
		}
	}
	return nil
}

func compareReads(a, b permission) int {
	switch {
	case a == b || a != reads && b != reads:
		return 0
	case a == reads:
		return 1
	}
	return -1
}

func (c *confluence) short(ctx context.Context) (string, error) {
	var me struct {
		Operations json.RawMessage `json:"operations"`
	}
	if err := c.get(ctx, confluenceV1+"/user/current?expand=operations", &me); err != nil {
		return "", err
	}
	var all []struct {
		Operation string `json:"operation"`
		Target    string `json:"targetType"`
	}
	// A Confluence that says nothing of this says nothing against it.
	_ = json.Unmarshal(me.Operations, &all)
	if len(all) == 0 {
		return "", nil
	}
	for _, may := range all {
		if may.Operation == "administer" && may.Target == "application" {
			return "", nil
		}
	}
	return "Only an administrator of Confluence may give the agents their access and keep the webhooks, and this API token is not one's.", nil
}
