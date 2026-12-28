package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/crewlet/integrations/sdk/go/module"
)

// tip is the commit that a branch is at, and "" in a repository without one.
func (a asking) tip(ctx context.Context, branch string) (string, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	err := a.get(ctx, a.path("/git/ref/heads/"+refPath(branch)), nil, &ref)
	if f, no := errors.AsType[*fault](err); no && f.status == http.StatusConflict {
		return "", nil // "Git Repository is empty."
	}
	return ref.Object.SHA, err
}

// commit is where a branch is.
func commit(ctx context.Context, run *module.Run, q module.CodeCommitQuestion) (string, error) {
	gh := askingOf(run, q.CodeQuestion, q.Repository)
	tip, err := gh.tip(ctx, q.Branch)
	return tip, gh.no(err, "the branch "+q.Branch+" of "+q.Repository, readsCode)
}

// files lists those of a commit whose names are asked for.
func files(ctx context.Context, run *module.Run, q module.CodeFilesQuestion) (module.CodeFilesAnswer, error) {
	gh := askingOf(run, q.CodeQuestion, q.Repository)
	resp, err := gh.open(ctx, http.MethodGet, gh.path("/git/trees/"+url.PathEscape(q.Commit)), url.Values{"recursive": {"1"}}, nil, inJSON)
	if err != nil {
		return module.CodeFilesAnswer{}, gh.no(err, "the files of "+q.Repository, readsCode)
	}
	defer resp.Body.Close()
	answer, err := wanted(resp.Body, q.Wants)
	if err != nil {
		return module.CodeFilesAnswer{}, fmt.Errorf("reading GitHub's list of the files of %s: %w", q.Repository, err)
	}
	return answer, nil
}

// maxFiles is how many the engine takes.
const maxFiles = 10_000

// entry is a row of a tree. Size is nil for what has none, such as a directory.
type entry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size *int64 `json:"size"`
}

// isFile is whether there is a file's content at it: a symbolic link's is a path.
func (e entry) isFile() bool { return e.Type == "blob" && e.Mode != "120000" }

// wanted are the files of a tree that are asked for.
//
// IT READS ROW BY ROW. GitHub lists up to 100,000 of them in 7 MB, and all at once they
// would take more memory than a run has.
func wanted(tree io.Reader, wants func(path string) bool) (module.CodeFilesAnswer, error) {
	answer := module.CodeFilesAnswer{Files: []module.CodeFile{}}
	in := json.NewDecoder(tree)
	err := each(in, '{', func() error {
		key, err := in.Token()
		switch {
		case err != nil:
			return err
		case key == "truncated":
			return in.Decode(&answer.Over)
		case key != "tree":
			return in.Decode(new(json.RawMessage))
		}
		return each(in, '[', func() error {
			var e entry
			err := in.Decode(&e)
			if e.isFile() && wants(e.Path) {
				answer.Files = append(answer.Files, module.CodeFile{Path: e.Path, ID: e.SHA, Size: e.Size})
			}
			return err
		})
	})
	if len(answer.Files) > maxFiles || answer.Over {
		return module.CodeFilesAnswer{Files: []module.CodeFile{}, Over: true}, err
	}
	return answer, err
}

// each reads what is between a bracket and the one that closes it, with one call of next
// for each row or member.
func each(in *json.Decoder, opens json.Delim, next func() error) error {
	if got, err := in.Token(); err != nil || got != opens {
		return errors.Join(fmt.Errorf("it has %v where %v was expected", got, opens), err)
	}
	for in.More() {
		if err := next(); err != nil {
			return err
		}
	}
	_, err := in.Token()
	return err
}

// file reads one, as the bytes it has.
func file(ctx context.Context, run *module.Run, q module.CodeFileQuestion) (module.CodeFileAnswer, error) {
	gh := askingOf(run, q.CodeQuestion, q.Repository)
	resp, err := gh.open(ctx, http.MethodGet, gh.path("/git/blobs/"+url.PathEscape(q.ID)), nil, nil, asItIs)
	if err != nil {
		return module.CodeFileAnswer{}, gh.no(err, "the file "+q.ID+" of "+q.Repository, readsCode)
	}
	defer resp.Body.Close()
	content, err := io.ReadAll(io.LimitReader(resp.Body, q.Most+1))
	switch {
	case err != nil:
		return module.CodeFileAnswer{}, fmt.Errorf("reading a file of %s: %w", q.Repository, err)
	case int64(len(content)) > q.Most:
		return module.CodeFileAnswer{Over: true}, nil
	}
	return module.CodeFileAnswer{Bytes: content}, nil
}
