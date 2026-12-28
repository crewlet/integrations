package module_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// shot is what a program hears of a file, whose name is the agent's.
var shot = module.File{Name: "a\"b\r\nc.png", Size: 48123, Type: "image/png", SHA256: strings.Repeat("9f2c", 16)}

// A PROGRAM HEARS WHAT A FILE IS, AND SAYS WHERE IT GOES: as all of a body, or at any place
// in one, as often as it likes.
func TestAFileInAPlan(t *testing.T) {
	image, sound := module.FileBytes("args.image"), module.FileBytes("args.sound")
	const file, other = `{"file":"args.image"}`, `{"file":"args.sound"}`
	for body, want := range map[string]string{
		image:                        file,
		"a" + image + "b" + sound:    `"a",` + file + `,"b",` + other,
		image + image:                file + "," + file,
		"\xff" + image + "\r\n":      `{"bytes":"/w=="},` + file + `,"\r\n"`,
		"FileBytes-AAAA-61726773-a.": `"FileBytes-AAAA-61726773-a."`,
	} {
		p := plans(func(ctx context.Context, _ *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
			var args struct{ Image module.File }
			if err := json.Unmarshal(q.Args, &args); err != nil || args.Image != shot {
				t.Errorf("the program hears of %+v, %v", args.Image, err)
			}
			return module.PlanAnswer{Class: module.ClassOperate, To: "tag it",
				Writes: []module.PlanWrite{{As: "key", Request: request(ctx, "PUT", apps, strings.NewReader(body))}}}, nil
		})
		asks(t, p, `{"do":"plan","tool":"t","args":{"image":{"name":"a\"b\r\nc.png","size":48123,"type":"image/png","sha256":"`+shot.SHA256+`"}}}`).ends(
			`{"answer":{"class":"operate","to":"tag it","writes":[{"method":"PUT","url":"` + apps + `","as":"key","body":[` + want + `]}]}}`)
	}
}

// formed is what a form is sent as, with the content of its file as "…", and its boundary.
func formed(t *testing.T, form *module.Multipart) (body, boundary string) {
	t.Helper()
	req, err := form.Request(t.Context(), http.MethodPost, apps)
	if err != nil {
		t.Fatal(err)
	}
	all, err := io.ReadAll(req.Body)
	kind, with, wrong := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err = errors.Join(err, wrong); err != nil || kind != "multipart/form-data" || req.Method != http.MethodPost || req.URL.String() != apps {
		t.Fatalf("it is %s %s as %s, %v", req.Method, req.URL, kind, err)
	}
	return strings.ReplaceAll(strings.ReplaceAll(string(all), module.FileBytes("args.image"), "…"), with["boundary"], "BOUNDARY"), with["boundary"]
}

// A FORM IS THE SAME EACH TIME, OR ITS PLAN NEVER HOLDS, and its boundary is of all that is in
// it. With one that an agent could know before, a text or a file could end its own part and
// add a field. What the agent called the file can't end its line either.
func TestAFormWithAFile(t *testing.T) {
	made := func(name, value, field, place string, file module.File) *module.Multipart {
		var form module.Multipart
		form.Add(name, value)
		form.AddFile(field, place, file)
		return &form
	}
	body, first := formed(t, made("caption", "Hi\r\n", "image", "args.image", shot))
	const want = "--BOUNDARY\r\nContent-Disposition: form-data; name=\"caption\"\r\n\r\nHi\r\n\r\n" +
		"--BOUNDARY\r\nContent-Disposition: form-data; name=\"image\"; filename=\"a\\\"b%0D%0Ac.png\"\r\nContent-Type: image/png\r\n\r\n…\r\n--BOUNDARY--\r\n"
	if body != want {
		t.Errorf("the form is\n%q\nwant\n%q", body, want)
	}
	if again, same := formed(t, made("caption", "Hi\r\n", "image", "args.image", shot)); again != body || same != first {
		t.Errorf("made again, it is\n%q\nof %s, and was of %s", again, same, first)
	}
	other := shot
	other.SHA256 = strings.Repeat("2c9f", 16)
	seen := map[string]string{first: "the first"}
	for name, form := range map[string]*module.Multipart{
		"another name":     made("title", "Hi\r\n", "image", "args.image", shot),
		"another text":     made("caption", "Hi", "image", "args.image", shot),
		"another field":    made("caption", "Hi\r\n", "photo", "args.image", shot),
		"another argument": made("caption", "Hi\r\n", "image", "args.sound", shot),
		"another file":     made("caption", "Hi\r\n", "image", "args.image", other),
		"nothing":          {},
	} {
		_, boundary := formed(t, form)
		if seen[boundary] != "" || len(boundary) != 64 {
			t.Errorf("with %s the boundary is %q, as with %s", name, boundary, seen[boundary])
		}
		seen[boundary] = name
	}
	if _, err := made("a", "b", "image", "args.image", shot).Request(t.Context(), "A B", apps); err == nil {
		t.Error("a request with a method that is none is made")
	}
}
