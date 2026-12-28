package main

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// codeCommit is the commit that a branch is at.
func codeCommit(ctx context.Context, run *module.Run, q module.CodeCommitQuestion) (string, error) {
	tip, err := asAgent(run, q.CodeQuestion).tip(ctx, q.Repository, q.Branch)
	if err != nil {
		return "", unseen(err, q.CodeQuestion, q.Repository)
	}
	return tip, nil
}

// mostTree is how many pages of a commit's tree are read, ten thousand of its files and
// folders. Each page waits for the one before it, and the run has a minute.
const mostTree = 100

// symlink is git's mode of a symbolic link, whose content is a path.
const symlink = "120000"

// codeFiles are the files of a commit that the engine wants.
func codeFiles(ctx context.Context, run *module.Run, q module.CodeFilesQuestion) (module.CodeFilesAnswer, error) {
	gl, a := asAgent(run, q.CodeQuestion), module.CodeFilesAnswer{Files: []module.CodeFile{}}
	query := url.Values{"ref": {q.Commit}, "recursive": {"true"}, "pagination": {"keyset"}, "per_page": {number(rowsAPage)}}
	for range mostTree {
		var rows []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
			Path string `json:"path"`
			Mode string `json:"mode"`
		}
		above, err := gl.told(ctx, http.MethodGet, projectPath(q.Repository)+"/repository/tree?"+query.Encode(), nil, &rows)
		if err != nil {
			return module.CodeFilesAnswer{}, unseen(err, q.CodeQuestion, q.Repository)
		}
		for _, f := range rows {
			if f.Type == "blob" && f.Mode != symlink && q.Wants(f.Path) {
				a.Files = append(a.Files, module.CodeFile{Path: f.Path, ID: f.ID})
			}
		}
		next := after(above)
		if next == "" {
			return a, nil
		}
		query.Set("page_token", next)
	}
	return module.CodeFilesAnswer{Over: true}, nil
}

// after is the token of the page after this one, and empty behind the last.
func after(above http.Header) string {
	for _, one := range strings.Split(above.Get("Link"), ",") {
		address, says, _ := strings.Cut(one, ";")
		if !strings.Contains(says, `rel="next"`) {
			continue
		}
		if next, err := url.Parse(strings.Trim(strings.TrimSpace(address), "<>")); err == nil {
			return next.Query().Get("page_token")
		}
	}
	return ""
}

// codeFile is what is in a file.
func codeFile(ctx context.Context, run *module.Run, q module.CodeFileQuestion) (module.CodeFileAnswer, error) {
	gl := asAgent(run, q.CodeQuestion)
	resp, err := gl.send(ctx, http.MethodGet, projectPath(q.Repository)+"/repository/blobs/"+q.ID+"/raw", nil)
	if err != nil {
		return module.CodeFileAnswer{}, unseen(err, q.CodeQuestion, q.Repository)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, q.Most+1))
	if err != nil {
		return module.CodeFileAnswer{}, err
	}
	if int64(len(raw)) > q.Most {
		return module.CodeFileAnswer{Over: true}, nil
	}
	return module.CodeFileAnswer{Bytes: raw}, nil
}
