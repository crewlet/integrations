package moduletest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// maxSent is how much the files in one request come to at the most.
const maxSent = 64 << 20

// aFile is an argument that is a file.
const aFile = "file"

// File is one that an agent gives for an argument of `kind: file`. It stands among the args of
// [Engine.Plan] and [Engine.Allow] where an agent names one of the files it shares:
//
//	args := map[string]any{"picture": moduletest.File{Name: "mug.png", Type: "image/png", Bytes: mug}}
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

// files are those among what an agent gives the tool, each by its argument, and heard is what
// a program learns of all that is given.
func (t *tool) files(args map[string]any) (files map[string]File, heard map[string]any, err error) {
	files, heard = map[string]File{}, maps.Clone(args)
	var all []error
	for _, name := range slices.Sorted(maps.Keys(args)) {
		switch f, is := args[name].(File); {
		case is && t.Args[name].Kind != aFile:
			all = append(all, fmt.Errorf("%s is a File, and the definition takes none there", name))
		case is:
			files[name], heard[name] = f, f.told()
		case t.Args[name].Kind == aFile:
			all = append(all, fmt.Errorf("%s is a file, and a test gives it as a File of this package and not as %v", name, args[name]))
		}
	}
	return files, heard, errors.Join(all...)
}

// takesFile is whether the tool has an argument that is a file.
func (t *tool) takesFile() bool {
	for _, arg := range t.Args {
		if arg.Kind == aFile {
			return true
		}
	}
	return false
}

// file is the one that a body names, by "args." and its argument.
func (r *run) file(place string) (File, error) {
	if r.files == nil {
		return File{}, refuse("a file is sent by the writes of a plan alone, and never by the program")
	}
	name, is := strings.CutPrefix(place, "args.")
	f, given := r.files[name]
	if !is || !given {
		return File{}, refuse("%q is no file of this call, and a body names one by its argument, such as args.picture", place)
	}
	return f, nil
}
