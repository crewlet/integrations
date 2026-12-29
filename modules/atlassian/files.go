package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// A file goes to Atlassian out of the agent's own hands: the program plans the request, and the
// engine puts the content in it.
var (
	issuePlans = map[string]module.Plan{"attach": attachToIssue}
	pagePlans  = map[string]module.Plan{"attach": attachToPage}
)

func attachToIssue(ctx context.Context, _ *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var args struct {
		Issue string
		File  module.File
	}
	if err := json.Unmarshal(q.Args, &args); err != nil {
		return module.PlanAnswer{}, err
	}
	return attaching(ctx, q, args.File, http.MethodPost, issueAt(args.Issue)+"/attachments", args.Issue, nil)
}

// attachToPage puts a file on a page. ONE OF THE SAME NAME BECOMES THE OLDER VERSION of it, and
// Confluence keeps that.
func attachToPage(ctx context.Context, _ *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
	var args struct {
		Page string
		File module.File
	}
	if err := json.Unmarshal(q.Args, &args); err != nil {
		return module.PlanAnswer{}, err
	}
	return attaching(ctx, q, args.File, http.MethodPut, confluenceV1+"/content/"+url.PathEscape(args.Page)+"/child/attachment", "page "+args.Page, map[string]string{"attachment": "results[].id"})
}

func attaching(ctx context.Context, q module.PlanQuestion, file module.File, method, path, to string, answer map[string]string) (module.PlanAnswer, error) {
	var form module.Multipart
	form.AddFile("file", "args.file", file)
	req, err := form.Request(ctx, method, gatewayOf(q.Question)+path)
	if err != nil {
		return module.PlanAnswer{}, err
	}
	req.Header.Set("X-Atlassian-Token", "no-check") // Atlassian takes no form without it
	return module.PlanAnswer{
		Class: module.ClassOperate, To: "attach " + file.Name + " to " + to,
		Writes: []module.PlanWrite{{As: "agent", Request: req, Answer: answer}},
	}, nil
}

// attachment is a file at Atlassian.
type attachment struct {
	name, kind string
	size       int64
	at         string // where its content is, under the product's address
	opens      string // where a person opens it
	product    string
}

func readIssueFile(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct {
		Attachment string
		From       int
	}](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	var is struct {
		Name string `json:"filename"`
		Type string `json:"mimeType"`
		Size int64  `json:"size"`
	}
	id := url.PathEscape(args.Attachment)
	if err := a.get(ctx, jiraPlain+"/attachment/"+id, &is); err != nil {
		return nil, err
	}
	at := jiraPlain + "/attachment/content/" + id
	return attachment{is.Name, is.Type, is.Size, at, addressOf(q.Base) + at, "JIRA"}.read(ctx, a, args.From)
}

// pageFile is a file of Confluence's.
type pageFile struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Type    string `json:"mediaType"`
	Size    int64  `json:"fileSize"`
	At      string `json:"createdAt"`
	Comment string `json:"comment"`
	Page    string `json:"pageId"`
	Post    string `json:"blogPostId"`
	Other   string `json:"customContentId"`
	Opens   string `json:"webuiLink"`
}

func listFiles(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct{ Page string }](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	p, err := pageOf(ctx, a, args.Page)
	if err != nil {
		return nil, err
	}
	all, err := rows[pageFile](ctx, a, confluenceAPI+"/"+p.kind+"/"+url.PathEscape(p.ID)+"/attachments", "")
	if err != nil {
		return nil, err
	}
	type row struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Type    string `json:"type"`
		Size    int64  `json:"size"`
		At      string `json:"at"`
		Comment string `json:"comment,omitempty"`
	}
	out := make([]row, len(all))
	for i, f := range all {
		out[i] = row{f.ID, f.Title, f.Type, f.Size, f.At, f.Comment}
	}
	return map[string]any{"attachments": out}, nil
}

func readPageFile(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	args, err := argsOf[struct {
		Attachment string
		From       int
	}](q)
	if err != nil {
		return nil, err
	}
	a := asAgent(run, q)
	var is pageFile
	if err := a.get(ctx, confluenceAPI+"/attachments/"+url.PathEscape(args.Attachment), &is); err != nil {
		return nil, err
	}
	at := confluenceV1 + "/content/" + url.PathEscape(cmp.Or(is.Page, is.Post, is.Other)) + "/child/attachment/" + url.PathEscape(args.Attachment) + "/download"
	return attachment{is.Title, is.Type, is.Size, at, addressOf(q.Base) + "/wiki" + is.Opens, "CONFLUENCE"}.read(ctx, a, args.From)
}

const (
	mostRead  = 8 << 20 // the engine takes no longer answer of a vendor's
	mostShown = 20_000  // characters, of the 24,000 that an agent reads of a tool's answer
)

// read is a file's text from a character on. ANYTHING ELSE CAN'T BE SHOWN, since a tool answers
// with text alone, so the agent reads how to fetch it and where a person opens it.
func (f attachment) read(ctx context.Context, a api, from int) (any, error) {
	about := fmt.Sprintf("%s (%s, %d bytes)", f.name, f.kind, f.size)
	otherwise := func(why string) string {
		return fmt.Sprintf("%[1]s can't be shown here: %[2]s. With a shell of your own, fetch it:\n\n"+
			"curl -fsSL -u \"$%[3]s_USERNAME:$%[3]s_API_TOKEN\" -o attachment \"$%[3]s_URL%[4]s\"\n\nA person can open it at %[5]s", about, why, f.product, strings.TrimPrefix(f.at, "/wiki"), f.opens)
	}
	switch {
	case !mayBeText(f.kind):
		return otherwise("it is no text"), nil
	case f.size > mostRead:
		return otherwise("it is larger than 8 MiB"), nil
	}
	resp, err := a.send(ctx, http.MethodGet, f.at, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	content, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", asked(http.MethodGet, f.at), err)
	}
	if slices.Contains(content, 0) {
		return otherwise("it is no text"), nil
	}
	text := []rune(strings.ToValidUTF8(string(content), "\uFFFD"))
	from = min(max(from, 0), len(text))
	to := min(from+mostShown, len(text))
	if from > 0 || to < len(text) {
		about += fmt.Sprintf(", characters %d to %d of %d", from+1, to, len(text))
	}
	if to < len(text) {
		about += fmt.Sprintf(". Say from: %d for the next", to)
	}
	return about + "\n\n---\n\n" + string(text[from:to]), nil
}

// mayBeText is whether a file of this type can be one. Atlassian names some that are, such as
// a log, only a stream of bytes.
func mayBeText(kind string) bool {
	kind, _, _ = strings.Cut(strings.ToLower(kind), ";")
	kind = strings.TrimSpace(kind)
	if strings.HasPrefix(kind, "text/") || strings.HasSuffix(kind, "+json") || strings.HasSuffix(kind, "+xml") {
		return true
	}
	sub, is := strings.CutPrefix(kind, "application/")
	return kind == "" || is && slices.Contains([]string{
		"octet-stream", "json", "x-ndjson", "xml", "yaml", "x-yaml", "toml", "javascript", "x-javascript", "x-sh", "sql",
	}, sub)
}
