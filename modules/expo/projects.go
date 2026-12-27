package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// The bounds of a listing: ten thousand projects, which no account reaches.
const (
	projectsAPage = 50
	maxPages      = 200
)

// project is one project, with its newest build on each platform.
type project struct {
	ID         string `json:"id"`
	Slug       string `json:"slug"`
	Name       string `json:"name"`
	Repository *struct {
		Metadata struct {
			Owner string `json:"githubRepoOwnerName"`
			Name  string `json:"githubRepoName"`
		} `json:"metadata"`
	} `json:"githubRepository"`
	Android []build `json:"android"`
	IOS     []build `json:"ios"`
}

// projects is what the atlas shows of the account: each project, the repository it is
// built from, and how its newest build on each platform went.
func projects(ctx context.Context, run *module.Run, q module.AtlasQuestion) ([]module.Entry, error) {
	expo, err := atlas(ctx, run, q.Question)
	if err != nil {
		return nil, err
	}
	account := q.Company.Text("account")
	name, all, err := expo.projects(ctx, account)
	if err != nil {
		return nil, err
	}
	// The key that the engine gives the account itself, so that both tell of one entry.
	owner := module.Target{Kind: "vendor_account", Key: "expo/" + strings.ToLower(account)}
	entries := []module.Entry{{At: "account", Kind: owner.Kind, Key: owner.Key, Says: map[string]string{"account_name": name}}}
	for _, p := range all {
		entries = append(entries, p.entries(owner, account)...)
	}
	return entries, nil
}

// projects is the account's name as Expo writes it, and every project of its.
//
// A LISTING THAT DID NOT END FAILS WHOLE: one cut short would take the projects it did
// not reach off the atlas.
func (a api) projects(ctx context.Context, account string) (string, []project, error) {
	const query = `($account: String!, $first: Int!, $after: String) { account { byName(accountName: $account) { name ` +
		`appsPaginated(first: $first, after: $after) { edges { node { id slug name ` +
		`githubRepository { metadata { githubRepoOwnerName githubRepoName } } ` +
		`android: builds(limit: 1, offset: 0, platform: ANDROID) { platform status } ` +
		`ios: builds(limit: 1, offset: 0, platform: IOS) { platform status } } } ` +
		`pageInfo { hasNextPage endCursor } } } } }`
	var all []project
	var after any
	for range maxPages {
		var data struct {
			Account struct {
				ByName struct {
					Name string `json:"name"`
					Apps struct {
						Edges []struct {
							Node project `json:"node"`
						} `json:"edges"`
						PageInfo struct {
							HasNextPage bool   `json:"hasNextPage"`
							EndCursor   string `json:"endCursor"`
						} `json:"pageInfo"`
					} `json:"appsPaginated"`
				} `json:"byName"`
			} `json:"account"`
		}
		if err := a.ask(ctx, "Projects", query, map[string]any{"account": account, "first": projectsAPage, "after": after}, &data); err != nil {
			return "", nil, err
		}
		page := data.Account.ByName
		for _, e := range page.Apps.Edges {
			all = append(all, e.Node)
		}
		if !page.Apps.PageInfo.HasNextPage || page.Apps.PageInfo.EndCursor == "" {
			return page.Name, all, nil
		}
		after = page.Apps.PageInfo.EndCursor
	}
	return "", nil, fmt.Errorf("the projects of %s do not end within %d pages", account, maxPages)
}

// entries are the project as the service its slug names, so that what a monitor says of a
// service of that name is said of this one, and a pipeline for each platform it was ever
// built for.
func (p project) entries(owner module.Target, account string) []module.Entry {
	at := "apps[" + p.ID + "]"
	service := module.Entry{At: at, Kind: "service", Key: p.Slug, Relates: []module.Relation{
		{As: "belongs_to", To: owner}, {As: "depends_on", To: owner},
	}}
	if p.Name != "" {
		service.Says = map[string]string{"name": p.Name}
	}
	var built []module.Relation
	if r := p.Repository; r != nil && r.Metadata.Owner != "" && r.Metadata.Name != "" {
		built = []module.Relation{{As: "built_from", To: module.Target{Kind: "repository", Key: "github.com/" + r.Metadata.Owner + "/" + r.Metadata.Name}}}
		service.Relates = append(service.Relates, built...)
	}
	var pipelines []module.Entry
	for _, b := range append(p.Android, p.IOS...) {
		label, result := platforms[b.Platform], b.result()
		if label == "" || result == "" {
			continue
		}
		// THE PROJECT'S OWN ADDRESS KEYS ITS BUILDS: a project need not be linked to a
		// repository, and two may share one.
		pipeline := module.Target{Kind: "pipeline", Key: "expo.dev/" + account + "/" + p.Slug + "#" + strings.ToLower(b.Platform)}
		says := map[string]string{"last_result": result, "runner": "external"}
		if p.Name != "" {
			says["name"] = p.Name + " " + label + " build"
		}
		pipelines = append(pipelines, module.Entry{At: at + ".builds[" + b.Platform + "]", Kind: pipeline.Kind, Key: pipeline.Key, Says: says,
			Relates: append([]module.Relation{{As: "belongs_to", To: owner}}, built...)})
		service.Relates = append(service.Relates, module.Relation{As: "deployed_by", To: pipeline})
	}
	return append([]module.Entry{service}, pipelines...)
}
