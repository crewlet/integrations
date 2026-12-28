package module

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
)

// File is what a program learns of a file that an agent gives for an argument of
// `kind: file`: one stands there in [PlanQuestion.Args], and for one of `kind: files` a list of
// them, in the agent's order. THE PROGRAM NEVER HAS ITS CONTENT. A write of its plan says where
// that goes ([FileBytes], [Multipart]), and the engine reads the file as it sends the write.
//
// Where an administrator allows the call, they allow this content. If the file has another by
// then, nothing is sent.
type File struct {
	// Name is what it is called, without the folders it is in. The agent chose it.
	Name string `json:"name"`

	// Size is how many bytes it has, and Type its media type, such as "image/png".
	Size int64  `json:"size"`
	Type string `json:"type"`

	// SHA256 is that of its content, in hexadecimal.
	SHA256 string `json:"sha256"`
}

// FileBytes stands in the body of a [PlanWrite]'s Request for the content of a file, by
// "args." and the argument that an agent gave it for: FileBytes("args.picture"). The files of
// a list are counted from 0: FileBytes("args.shots[0]") is the first. The engine writes the
// file there whole and as it is. So it is all of a body or a part of a form ([Multipart]), and
// never a value in a JSON text. The files of one request come to 64 MiB at the most.
//
// THIS IS A MARK, as [Secret] is one. A request that the program sends itself can't have it.
func FileBytes(place string) string { return marked(isFile, place) }

// sent is a piece of a body that the engine writes a file in the place of.
type sent struct {
	File string `json:"file"`
}

// Multipart is a form with files in it, as the body of a [PlanWrite]'s Request:
//
//	var form module.Multipart
//	form.Add("caption", args.Caption)
//	form.AddFile("image", "args.picture", args.Picture)
//	req, err := form.Request(ctx, http.MethodPost, "https://api.example.com/v1/pictures")
//
// THE BOUNDARY IS MADE OF ALL THAT IS IN THE FORM. So it is the same each time the call is
// planned, which the one of mime/multipart is not. And nothing in the form can hold it: with a
// boundary that an agent knows, a text or a file of theirs could end its own part, and add
// fields that nobody asked for.
type Multipart struct {
	fields []formField
}

// formField is one of a form.
type formField struct {
	Name, Value string

	// File is what the field has in place of a value, from Place.
	File  *File  `json:",omitempty"`
	Place string `json:",omitempty"`
}

// Add adds a field with a value.
func (m *Multipart) Add(name, value string) {
	m.fields = append(m.fields, formField{Name: name, Value: value})
}

// AddFile adds a field with the content of the file at place ([FileBytes]), which is file.
func (m *Multipart) AddFile(name, place string, file File) {
	m.fields = append(m.fields, formField{Name: name, File: &file, Place: place})
}

// Request is one that has the form as its body.
func (m *Multipart) Request(ctx context.Context, method, url string) (*http.Request, error) {
	all, err := json.Marshal(m.fields)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(all)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err = form.SetBoundary(hex.EncodeToString(sum[:])); err != nil {
		return nil, err
	}
	for _, f := range m.fields {
		if err = f.into(form); err != nil {
			return nil, err
		}
	}
	if err = form.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, url, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	return req, nil
}

func (f formField) into(form *multipart.Writer) error {
	if f.File == nil {
		return form.WriteField(f.Name, f.Value)
	}
	to, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {multipart.FileContentDisposition(f.Name, f.File.Name)},
		"Content-Type":        {f.File.Type},
	})
	if err != nil {
		return err
	}
	_, err = io.WriteString(to, FileBytes(f.Place))
	return err
}
