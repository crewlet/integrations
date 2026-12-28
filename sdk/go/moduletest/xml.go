package moduletest

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

// xmlBody is a document in XML as a path reads it: an element is an object of those in it,
// by their names without a namespace, or its text. Several of one name are a list.
type xmlBody map[string]any

// maxDepth is how deep elements may stand in each other.
const maxDepth = 64

// answered is a vendor's answer as a path reads it: JSON or XML, and nil for neither.
func answered(text []byte) any {
	if !bytes.HasPrefix(bytes.TrimLeft(text, "\ufeff \t\r\n"), []byte("<")) {
		return decoded(text)
	}
	type element struct {
		text   strings.Builder
		inside map[string]any
	}
	open := []*element{{}}
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(text, []byte("\ufeff"))))
	for {
		token, err := d.Token()
		top := open[len(open)-1]
		switch t := token.(type) {
		case xml.StartElement:
			if len(open) > maxDepth {
				return nil
			}
			open = append(open, &element{})
		case xml.CharData:
			top.text.Write(t)
		case xml.EndElement:
			var v any = top.inside
			if top.inside == nil {
				v = top.text.String()
				if strings.TrimSpace(top.text.String()) == "" {
					v = ""
				}
			}
			open = open[:len(open)-1]
			in := open[len(open)-1]
			if in.inside == nil {
				in.inside = map[string]any{}
			}
			switch before := in.inside[t.Name.Local].(type) {
			case nil:
				in.inside[t.Name.Local] = v
			case []any:
				in.inside[t.Name.Local] = append(before, v)
			default:
				in.inside[t.Name.Local] = []any{before, v}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) || top.inside == nil {
				return nil
			}
			return xmlBody(top.inside)
		}
	}
}
