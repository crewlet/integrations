package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/crewlet/integrations/sdk/go/module"
)

// file is one that somebody shared.
type file struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Title    string `json:"title"`
	Kind     string `json:"mimetype"`
	Size     int    `json:"size"`
	Outside  bool   `json:"is_external"` // it is at Google Drive, say, and Slack has a link to it
	Download string `json:"url_private_download"`
	Private  string `json:"url_private"`
}

// called is a file's name with its ID, by which [readFile] finds it.
func (f file) called() string {
	name := cmp.Or(f.Name, f.Title, "a file")
	if f.ID == "" {
		return name
	}
	return name + ", " + f.ID
}

const (
	mostFile  = 4 << 20 // bytes of a file that is read
	mostLines = 22_000  // characters of it in one call
)

// readFile reads a file that is text.
func readFile(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var args struct {
		File string  `json:"file"`
		From float64 `json:"from"`
	}
	if err := json.Unmarshal(q.Args, &args); err != nil {
		return nil, err
	}
	slack := apiOf(run, "agent")
	var got struct {
		File file `json:"file"`
	}
	if err := slack.get(ctx, "files.info", url.Values{"file": {args.File}}, &got); err != nil {
		return nil, no(err, "show the file "+args.File)
	}
	f := got.File
	at := cmp.Or(f.Download, f.Private)
	switch {
	case f.Outside:
		return nil, &module.Refused{Said: f.called() + " is not at Slack, which has only a link to it: " + cmp.Or(f.Private, "it does not say where") + "."}
	case at == "":
		return nil, &module.Refused{Said: "Slack does not say where " + f.called() + " is."}
	case f.Size > mostFile:
		return nil, &module.Refused{Said: fmt.Sprintf("%s has %d MB, and the most that is read here is %d MB.", f.called(), f.Size>>20, mostFile>>20)}
	}
	text, err := slack.download(ctx, at, f)
	if err != nil {
		return nil, err
	}
	return partOf(f, text, int(max(args.From, 1))), nil
}

// download is the text of a file.
func (a api) download(ctx context.Context, at string, f file) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return "", err
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	// WHERE THE TOKEN MAY NOT HAVE THE FILE Slack answers with its page to sign in on, and calls
	// that a success.
	if resp.StatusCode != http.StatusOK || kind == "text/html" && !strings.HasPrefix(f.Kind, "text/") {
		return "", &module.Refused{Said: "Slack does not hand over " + f.called() + " (" + resp.Status + ")."}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, mostFile))
	if err != nil {
		return "", err
	}
	if !utf8.Valid(body) || strings.ContainsRune(string(body), 0) {
		return "", &module.Refused{Said: f.called() + " is no text (" + cmp.Or(f.Kind, "Slack does not say what it is") + "), and only text can be read here."}
	}
	return string(body), nil
}

// partOf is as much of a file from this line on as an agent reads of one call.
func partOf(f file, text string, from int) string {
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if from > len(lines) {
		return fmt.Sprintf("%s has %d lines, and none from %d on.", f.called(), len(lines), from)
	}
	var out strings.Builder
	last, room := from-1, mostLines
	for _, line := range lines[from-1:] {
		n := utf8.RuneCountInString(line)
		if n > room {
			if last >= from {
				break
			}
			line = cut(line, room) // one line that is longer than all there is room for
		}
		room -= n
		last++
		out.WriteString(line)
	}
	about := fmt.Sprintf("%s, lines %d to %d of %d", f.called(), from, last, len(lines))
	if last < len(lines) {
		about += fmt.Sprintf(". For the rest, give from as %d", last+1)
	}
	return about + ":\n\n" + out.String()
}
