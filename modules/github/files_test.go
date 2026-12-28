package main

import (
	"crypto/sha1" //nolint:gosec // git's own id of a file, which is no signature
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

func TestWhereABranchIs(t *testing.T) {
	hub := newGitHub(t)
	engine := company(t, hub)
	hub.at("/git/ref/heads/release/1.0", obj{"object": obj{"sha": newest}})
	if got, err := engine.CodeCommit("ada", module.CodeCommitQuestion{Repository: web, Branch: "release/1.0"}); err != nil || got != newest {
		t.Errorf("it is at %q (%v), want %q", got, err, newest)
	}
	hub.at("/git/ref/heads/main", no{status: 409, said: "Git Repository is empty."})
	if got, err := engine.CodeCommit("ada", module.CodeCommitQuestion{Repository: web, Branch: "main"}); err != nil || got != "" {
		t.Errorf("a repository without a commit has %q (%v)", got, err)
	}
	_, err := engine.CodeCommit("ada", module.CodeCommitQuestion{Repository: web, Branch: "gone"})
	refused(t, err, "GitHub does not show the app of ada the branch gone of acme/web.", "")
}

var wants = module.CodeFilesQuestion{Repository: web, Commit: newest, Names: []string{"go.mod", "*.tf"}}

// inTree is a file of a tree. A size of -1 is what GitHub has for one that has none.
func inTree(path, mode, kind string, size int) any {
	e := obj{"path": path, "mode": mode, "type": kind, "sha": older, "url": base + "/repos/acme/web/git/blobs/" + older}
	if size >= 0 {
		e["size"] = size
	}
	return e
}

// ONLY WHAT IS ASKED FOR, and only files: a link's content is a path, and what stands for another
// repository has none here.
func TestTheFilesOfACommit(t *testing.T) {
	hub := newGitHub(t)
	engine := company(t, hub)
	at := "/git/trees/" + newest + "?recursive=1"
	hub.at(at, obj{"sha": newest, "url": base, "truncated": false, "tree": []any{
		inTree("go.mod", "100644", "blob", 12), inTree("README.md", "100644", "blob", 5), inTree("eu", "040000", "tree", -1), inTree("eu/Main.TF", "100755", "blob", 0),
		inTree("linked/go.mod", "120000", "blob", 9), inTree("vendored.tf", "160000", "commit", -1),
	}})
	got, err := engine.CodeFiles("ada", wants)
	twelve, nothing := int64(12), int64(0)
	want := []module.CodeFile{{Path: "go.mod", ID: older, Size: &twelve}, {Path: "eu/Main.TF", ID: older, Size: &nothing}}
	same := func(a, b module.CodeFile) bool { return a.Path == b.Path && a.ID == b.ID && *a.Size == *b.Size }
	if err != nil || got.Over || !slices.EqualFunc(got.Files, want, same) {
		t.Errorf("the files are %+v (%v), want %+v", got, err, want)
	}

	// WHAT GITHUB CUT SHORT IS SAID, wherever in its answer it says so.
	row := `{"path":"go.mod","mode":"100644","type":"blob","sha":"` + older + `","size":12}`
	for name, answer := range map[string]string{
		"behind the files": `{"sha":"x","tree":[` + row + `],"truncated":true}`,
		"before them":      `{"truncated":true,"tree":[` + row + `]}`,
	} {
		hub.at(at, raw(answer))
		if got, err := engine.CodeFiles("ada", wants); err != nil || !got.Over || len(got.Files) > 0 {
			t.Errorf("%s: %+v (%v), want it over and without files", name, got, err)
		}
	}
	for name, answer := range map[string]string{
		"broken off":        `{"sha":"x","tree":[` + row,
		"broken off behind": `{"sha":"x","tree":[` + row + `]`,
		"no object":         `[` + row + `]`,
		"no list":           `{"tree":{}}`,
	} {
		hub.at(at, raw(answer))
		_, err := engine.CodeFiles("ada", wants)
		failed(t, err, "reading GitHub's list of the files of acme/web")
		_ = name
	}
	file := func(i int) any { return inTree(fmt.Sprintf("d%d/go.mod", i), "100644", "blob", 1) }
	for n, over := range map[int]bool{maxFiles: false, maxFiles + 1: true} {
		hub.at(at, obj{"truncated": false, "tree": many(n, file)})
		if got, err := engine.CodeFiles("ada", wants); err != nil || got.Over != over {
			t.Errorf("%d files are over: %t (%v)", n, got.Over, err)
		}
	}
	hub.at(at, nil)
	_, err = engine.CodeFiles("ada", wants)
	refused(t, err, "GitHub does not show the app of ada the files of acme/web.", "")
}

func TestAFile(t *testing.T) {
	hub := newGitHub(t)
	engine := company(t, hub)
	for name, content := range map[string]string{"some text": "module web\n", "nothing": "", "no text": "\x00\xff\xfe", "as much as is wanted": strings.Repeat("x", 100)} {
		id := fmt.Sprintf("%x", sha1.Sum(fmt.Appendf(nil, "blob %d\x00%s", len(content), content))) //nolint:gosec // see the import
		hub.at("/git/blobs/"+id, raw(content))
		got, err := engine.CodeFile("ada", module.CodeFileQuestion{Repository: web, ID: id, Most: 100})
		if err != nil || got.Over || string(got.Bytes) != content {
			t.Errorf("%s: %q, over: %t (%v)", name, got.Bytes, got.Over, err)
		}
	}
	hub.at("/git/blobs/"+older, raw(strings.Repeat("x", 101)))
	if got, err := engine.CodeFile("ada", module.CodeFileQuestion{Repository: web, ID: older, Most: 100}); err != nil || !got.Over || got.Bytes != nil {
		t.Errorf("one that is too long: %+v (%v)", got, err)
	}
	_, err := engine.CodeFile("ada", module.CodeFileQuestion{Repository: web, ID: newest, Most: 100})
	refused(t, err, "GitHub does not show the app of ada the file "+newest+" of acme/web.", "")
}
