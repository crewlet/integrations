package moduletest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

const (
	// maxSent is how much the files in one request come to at the most.
	maxSent = 64 << 20

	// maxGiven is how many files a call has at the most.
	maxGiven = 20
)

const (
	aFile     = "file"  // an argument that is one
	someFiles = "files" // an argument that is a list of them
)

// File is one that an agent gives for an argument of `kind: file`. It stands among the args of
// [Engine.Plan] and [Engine.Allow] where an agent names one of the files it shares, and a list
// of them stands there for an argument of `kind: files`:
//
//	mug := moduletest.File{Name: "mug.png", Type: "image/png", Bytes: picture}
//	args := map[string]any{"picture": mug, "shots": []moduletest.File{mug, cup}}
type File struct {
	// Name is what it is called, and Type its media type.
	Name, Type string
	Bytes      []byte
}

// told is what a program learns of the file.
func (f File) told() module.File {
	sum := sha256.Sum256(f.Bytes)
	return module.File{Name: f.Name, Size: int64(len(f.Bytes)), Type: f.Type, SHA256: hex.EncodeToString(sum[:])}
}

// is reports whether f is the file that other is. A test has no other way to say so than to
// give the same again.
func (f File) is(other File) bool {
	return f.Name == other.Name && f.Type == other.Type && bytes.Equal(f.Bytes, other.Bytes)
}

// files are those among what an agent gives the tool, each by its place there (picture, or
// shots[0]), and heard is what a program learns of all that is given.
func (t *tool) files(args map[string]any) (files map[string]File, heard map[string]any, err error) {
	files, heard = map[string]File{}, maps.Clone(args)
	var all []error
	wrong := func(format string, about ...any) { all = append(all, fmt.Errorf(format, about...)) }
	for _, name := range slices.Sorted(maps.Keys(args)) {
		kind := t.Args[name].Kind
		switch given := args[name].(type) {
		case File:
			switch kind {
			case aFile:
				files[name], heard[name] = given, given.told()
			case someFiles:
				wrong("%s is a list of files, and a test gives it as a []File, even of one", name)
			default:
				wrong("%s is a File, and the definition takes none there", name)
			}
		case []File:
			if kind != someFiles {
				wrong("%s is a []File, and the definition takes no list of files there", name)
				continue
			}
			if len(given) == 0 {
				wrong("%s has no file in it, and a list of files has at least one", name)
			}
			told := make([]module.File, len(given))
			for i, f := range given {
				if slices.ContainsFunc(given[:i], f.is) {
					wrong("%s has the file %s twice, and a list has each file once", name, f.Name)
				}
				files[fmt.Sprintf("%s[%d]", name, i)], told[i] = f, f.told()
			}
			heard[name] = told
		default:
			switch kind {
			case aFile:
				wrong("%s is a file, and a test gives it as a File of this package and not as %v", name, given)
			case someFiles:
				wrong("%s is a list of files, and a test gives it as a []File of this package and not as %v", name, given)
			}
		}
	}
	if len(files) > maxGiven {
		wrong("it gives %d files, and all that a call has are %d at the most", len(files), maxGiven)
	}
	return files, heard, errors.Join(all...)
}

// takesFile is whether the tool has an argument that is a file, or a list of them.
func (t *tool) takesFile() bool {
	for _, arg := range t.Args {
		if arg.Kind == aFile || arg.Kind == someFiles {
			return true
		}
	}
	return false
}

// file is the one that a body names, by "args." and its place in what the agent gives.
func (r *run) file(place string) (File, error) {
	if r.files == nil {
		return File{}, refuse("a file is sent by the writes of a plan alone, and never by the program")
	}
	name, is := strings.CutPrefix(place, "args.")
	f, given := r.files[name]
	if !is || !given {
		return File{}, refuse("%q is no file of this call, and a body names one by its argument, such as args.picture, or by its place "+
			"in a list, such as args.shots[0]", place)
	}
	return f, nil
}
