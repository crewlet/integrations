package main

import (
	"cmp"
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// pageTools are Confluence's. A text is Markdown for the agent, and storage format at
// Confluence.
var pageTools = map[string]module.Tool{
	"search": search, "read_page": readPage, "create_page": createPage, "update_page": updatePage, "add_to_page": addToPage,
	"move_page": movePage, "trash_page": trashPage, "label_page": labelPage,
	"read_comments": readComments, "comment": comment, "find_user": findUser,
	"list_files": listFiles, "read_file": readPageFile,
}

// kept is a text as Confluence keeps it.
type kept struct {
	Storage struct {
		Value string `json:"value"`
	} `json:"storage"`
}

// page is one, or a blog post.
type page struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Space   string `json:"spaceId"`
	Parent  string `json:"parentId"`
	Status  string `json:"status"`
	Version struct {
		Number int    `json:"number"`
		Author string `json:"authorId"`
		At     string `json:"createdAt"`
	} `json:"version"`
	Body  kept `json:"body"`
	Links struct {
		Web string `json:"webui"`
	} `json:"_links"`

	kind string // pages or blogposts
}

// at is the page's address at the site.
func (p page) at(q module.ToolQuestion) string { return addressOf(q.Base) + "/wiki" + p.Links.Web }

// pageOf reads a page, or the blog post with that id: an event brings either, and an agent
// can't know which it is.
func pageOf(ctx context.Context, a api, id string) (page, error) {
	for _, kind := range []string{"pages", "blogposts"} {
		p := page{kind: kind}
		err := a.get(ctx, confluenceAPI+"/"+kind+"/"+url.PathEscape(id)+"?body-format=storage", &p)
		if err == nil || !gone(err) {
			return p, err
		}
	}
	return page{}, &module.Refused{Said: "Confluence shows you no page with the id " + id + "."}
}

func search(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct {
		CQL    string `json:"cql"`
		Cursor string `json:"cursor"`
	}](q)
	if err != nil {
		return nil, err
	}
	path := confluenceV1 + "/search?limit=25&cql=" + url.QueryEscape(args.CQL)
	if args.Cursor != "" {
		path += "&cursor=" + url.QueryEscape(args.Cursor)
	}
	var found struct {
		Results []struct {
			Content struct {
				ID    string `json:"id"`
				Type  string `json:"type"`
				Title string `json:"title"`
			} `json:"content"`
			Title    string `json:"title"`
			Excerpt  string `json:"excerpt"`
			URL      string `json:"url"`
			Modified string `json:"lastModified"`
		} `json:"results"`
		Links struct {
			Next string `json:"next"`
		} `json:"_links"`
	}
	if err := asAgent(run, q).get(ctx, path, &found); err != nil {
		return nil, err
	}
	type row struct {
		ID       string `json:"id,omitempty"`
		Type     string `json:"type,omitempty"`
		Title    string `json:"title"`
		Excerpt  string `json:"excerpt,omitempty"`
		URL      string `json:"url,omitempty"`
		Modified string `json:"modified,omitempty"`
	}
	all := []row{}
	for _, r := range found.Results {
		at := ""
		if r.URL != "" {
			at = addressOf(q.Base) + "/wiki" + r.URL
		}
		all = append(all, row{r.Content.ID, r.Content.Type, unmarked(cmp.Or(r.Content.Title, r.Title)), unmarked(r.Excerpt), at, r.Modified})
	}
	out := map[string]any{"results": all}
	if next, err := cursorIn(found.Links.Next); err == nil && next != "" {
		out["next_cursor"] = next
	}
	return out, nil
}

// unmarked is a found text without the marks that Confluence puts around the words.
func unmarked(s string) string {
	return strings.TrimSpace(html.UnescapeString(strings.NewReplacer("@@@hl@@@", "", "@@@endhl@@@", "").Replace(s)))
}

func readPage(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct {
		Page string `json:"page"`
	}](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	p, err := pageOf(ctx, a, args.Page)
	if err != nil {
		return nil, err
	}
	said, lost, err := toMarkdown(p.Body.Storage.Value)
	if err != nil {
		return nil, err
	}
	labels, err := p.labels(ctx, a)
	if err != nil {
		return nil, err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "# %s\n\nid: %s, version: %d, changed: %s by %s%s%s\n%s\n", p.Title, p.ID, p.Version.Number, p.Version.At, mentionOpens, p.Version.Author, mentionCloses, p.at(q))
	if len(labels) > 0 {
		fmt.Fprintf(&out, "labels: %s\n", strings.Join(labels, ", "))
	}
	if len(lost) > 0 {
		fmt.Fprintf(&out, "\nThis text leaves out what Markdown can't hold: %s. update_page would delete that, so use add_to_page where it does.\n", strings.Join(lost, ", "))
	}
	return out.String() + "\n---\n\n" + said, nil
}

// written is a text on its way to Confluence.
func written(markdown string) (map[string]string, error) {
	value, err := toStorage(markdown)
	return map[string]string{"representation": "storage", "value": value}, err
}

func createPage(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct {
		Space, Title, Text, Parent string
	}](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	s, err := (&confluence{api: a}).space(ctx, args.Space)
	if err != nil {
		return nil, err
	}
	body, err := written(args.Text)
	if err != nil {
		return nil, err
	}
	sent := map[string]any{"spaceId": s.ID, "status": "current", "title": args.Title, "body": body}
	if args.Parent != "" {
		sent["parentId"] = args.Parent
	}
	var made page
	if err := a.call(ctx, http.MethodPost, confluenceAPI+"/pages", sent, &made); err != nil {
		return nil, err
	}
	return map[string]any{"page": made.ID, "version": made.Version.Number, "url": made.at(q)}, nil
}

// rewrite writes a page anew, over the version that was read.
func (p page) rewrite(ctx context.Context, a api, q module.ToolQuestion, title, storage, why string) (any, error) {
	version := map[string]any{"number": p.Version.Number + 1}
	if why != "" {
		version["message"] = why
	}
	err := a.call(ctx, http.MethodPut, confluenceAPI+"/"+p.kind+"/"+url.PathEscape(p.ID), map[string]any{
		"id": p.ID, "status": "current", "title": cmp.Or(title, p.Title), "version": version,
		"body": map[string]string{"representation": "storage", "value": storage},
	}, nil)
	if err != nil {
		return nil, err
	}
	return map[string]any{"page": p.ID, "version": p.Version.Number + 1, "url": p.at(q)}, nil
}

// updatePage puts a text in place of all that a page has.
//
// NEVER OVER WHAT THE AGENT DID NOT SEE: neither a version that somebody saved since, nor a
// macro or a picture that Markdown has no way to show.
func updatePage(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct {
		Page, Title, Text, Why string
		Version                int
		Drop                   bool
	}](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	p, err := pageOf(ctx, a, args.Page)
	if err != nil {
		return nil, err
	}
	if p.Version.Number != args.Version {
		return nil, &module.Refused{Said: fmt.Sprintf("The page is at version %d by now. Read it again, and make your change to that.", p.Version.Number)}
	}
	_, lost, err := toMarkdown(p.Body.Storage.Value)
	if err != nil && !args.Drop {
		return nil, err
	}
	if len(lost) > 0 && !args.Drop {
		return nil, &module.Refused{Said: "The page has what Markdown can't hold, and this would delete it: " + strings.Join(lost, ", ") + ". Use add_to_page, or say drop if it may go."}
	}
	body, err := toStorage(args.Text)
	if err != nil {
		return nil, err
	}
	return p.rewrite(ctx, a, q, args.Title, body, args.Why)
}

// addToPage writes at the end of a page, and leaves the rest of it as it is.
func addToPage(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct{ Page, Text, Why string }](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	p, err := pageOf(ctx, a, args.Page)
	if err != nil {
		return nil, err
	}
	more, err := toStorage(args.Text)
	if err != nil {
		return nil, err
	}
	body := p.Body.Storage.Value
	if at := strings.LastIndex(body, "</ac:layout-cell>"); at >= 0 { // a text beside a layout can't stand
		body = body[:at] + more + body[at:]
	} else {
		body += more
	}
	return p.rewrite(ctx, a, q, "", body, args.Why)
}

// labels are those on the page, by their names. The page can bring them itself, and Atlassian
// does not say what a token needs for that.
func (p page) labels(ctx context.Context, a api) ([]string, error) {
	all, err := rows[struct {
		Name string `json:"name"`
	}](ctx, a, confluenceAPI+"/"+p.kind+"/"+url.PathEscape(p.ID)+"/labels", "")
	var names []string
	for _, l := range all {
		names = append(names, l.Name)
	}
	return names, err
}

// labelPage puts labels on a page and takes others off, and says which it then has.
func labelPage(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct {
		Page        string
		Add, Remove []string
	}](q)
	if err != nil {
		return nil, err
	}
	if len(args.Add)+len(args.Remove) == 0 {
		return nil, &module.Refused{Said: "Nothing was given to add or to remove."}
	}
	a := asAgent(run, q)
	p, err := pageOf(ctx, a, args.Page)
	if err != nil {
		return nil, err
	}
	at := confluenceV1 + "/content/" + url.PathEscape(p.ID) + "/label"
	if len(args.Add) > 0 {
		if err := a.call(ctx, http.MethodPost, at, globals(args.Add), nil); err != nil {
			return nil, err
		}
	}
	for _, l := range args.Remove {
		if err := a.call(ctx, http.MethodDelete, at+"?name="+url.QueryEscape(l), nil, nil); err != nil && !gone(err) {
			return nil, err
		}
	}
	labels, err := p.labels(ctx, a)
	return map[string]any{"page": p.ID, "labels": append([]string{}, labels...)}, err
}

// globals are labels as Confluence takes them, those that everybody sees.
func globals(labels []string) (all []map[string]string) {
	for _, l := range labels {
		all = append(all, map[string]string{"prefix": "global", "name": l})
	}
	return all
}

// movePage puts a page under another. BESIDE ONE IS NOT OFFERED: beside a space's topmost page
// is where Confluence itself no longer shows it.
func movePage(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct{ Page, Under string }](q)
	if err != nil {
		return nil, err
	}
	if err := asAgent(run, q).call(ctx, http.MethodPut, confluenceV1+"/content/"+url.PathEscape(args.Page)+"/move/append/"+url.PathEscape(args.Under), nil, nil); err != nil {
		return nil, err
	}
	return "The page is moved.", nil
}

// trashPage puts a page in the trash, from where a person can bring it back. NOTHING HERE
// DELETES ONE FOR GOOD: that takes a second call, with purge.
func trashPage(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct{ Page string }](q)
	if err != nil {
		return nil, err
	}
	if err := asAgent(run, q).call(ctx, http.MethodDelete, confluenceAPI+"/pages/"+url.PathEscape(args.Page), nil, nil); err != nil {
		return nil, err
	}
	return "The page is in the trash of its space.", nil
}

// remark is a comment, of either kind.
type remark struct {
	ID      string `json:"id"`
	Status  string `json:"resolutionStatus"`
	Version struct {
		Author string `json:"authorId"`
		At     string `json:"createdAt"`
	} `json:"version"`
	Body  kept `json:"body"`
	About struct {
		On string `json:"inlineOriginalSelection"`
	} `json:"properties"`
}

// said is a comment as an agent reads one.
type said struct {
	ID      string `json:"id"`
	By      string `json:"by"`
	At      string `json:"at"`
	Text    string `json:"text"`
	On      string `json:"on,omitempty"`     // the words of the page it is about
	Status  string `json:"status,omitempty"` // of one on words of the page, such as resolved
	Replies []said `json:"replies,omitempty"`
}

func (r remark) said() (said, error) {
	words, _, err := toMarkdown(r.Body.Storage.Value)
	return said{ID: r.ID, By: mentionOpens + r.Version.Author + mentionCloses, At: r.Version.At, Text: words, On: r.About.On, Status: r.Status}, err
}

// commentKinds are at the end of a page, and on words of it.
var commentKinds = []string{"footer-comments", "inline-comments"}

func readComments(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct{ Page string }](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	p, err := pageOf(ctx, a, args.Page)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, kind := range commentKinds {
		const most = 25 // the newest, each with its replies, which is a request more
		var listing struct {
			Results []remark `json:"results"`
			Links   struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		path := confluenceAPI + "/" + p.kind + "/" + url.PathEscape(p.ID) + "/" + kind
		if err := a.get(ctx, fmt.Sprintf("%s?body-format=storage&sort=-created-date&limit=%d", path, most), &listing); err != nil {
			return nil, err
		}
		all := make([]said, len(listing.Results))
		err := each(listing.Results, func(i int, r remark) error {
			one, err := r.said()
			if err != nil {
				return err
			}
			replies, err := rows[remark](ctx, a, confluenceAPI+"/"+kind+"/"+url.PathEscape(r.ID)+"/children", "&body-format=storage")
			if err != nil {
				return err
			}
			for _, reply := range replies {
				under, err := reply.said()
				if err != nil {
					return err
				}
				one.Replies = append(one.Replies, under)
			}
			all[i] = one
			return nil
		})
		if err != nil {
			return nil, err
		}
		out[strings.ReplaceAll(kind, "-", "_")] = all
		if listing.Links.Next != "" {
			out["older"] = fmt.Sprintf("There are older ones than these %d.", most)
		}
	}
	return out, nil
}

// comment writes one at the end of a page, or a reply to one.
func comment(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct {
		Page    string
		Text    string
		ReplyTo string `json:"reply_to"`
	}](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	body, err := written(args.Text)
	if err != nil {
		return nil, err
	}
	kind, sent := commentKinds[0], map[string]any{"body": body}
	if args.ReplyTo != "" {
		sent["parentCommentId"] = args.ReplyTo
		// The two kinds are two things at Confluence, and nobody can tell one's id from the
		// other's.
		if err := a.get(ctx, confluenceAPI+"/"+kind+"/"+url.PathEscape(args.ReplyTo), nil); gone(err) {
			kind = commentKinds[1]
		} else if err != nil {
			return nil, err
		}
	} else {
		p, err := pageOf(ctx, a, args.Page)
		if err != nil {
			return nil, err
		}
		sent[map[string]string{"pages": "pageId", "blogposts": "blogPostId"}[p.kind]] = p.ID
	}
	var made remark
	if err := a.call(ctx, http.MethodPost, confluenceAPI+"/"+kind, sent, &made); err != nil {
		return nil, err
	}
	return map[string]string{"comment": made.ID}, nil
}

func findUser(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct{ Name string }](q)
	if err != nil {
		return nil, err
	}
	cql := `user.fullname~"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(args.Name) + `"`
	var found struct {
		Results []struct {
			User struct {
				ID   string `json:"accountId"`
				Name string `json:"displayName"`
			} `json:"user"`
		} `json:"results"`
	}
	if err := asAgent(run, q).get(ctx, confluenceV1+"/search/user?limit=10&cql="+url.QueryEscape(cql), &found); err != nil {
		return nil, err
	}
	out := []map[string]string{}
	for _, r := range found.Results {
		out = append(out, map[string]string{"account_id": r.User.ID, "name": r.User.Name, "mention": mentionOpens + r.User.ID + mentionCloses})
	}
	return out, nil
}
