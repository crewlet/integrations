package moduletest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// mug is a file that an agent gives. Its content is no text, and its name has a quote in it.
var mug = moduletest.File{Name: `mug "one".png`, Type: "image/png", Bytes: []byte("\x89PNG\r\n--\xff\x00")}

// shows is how a program plans a call that shows a picture, by this request.
func shows(does func(ctx context.Context, picture module.File) (*http.Request, error)) module.Plan {
	return func(ctx context.Context, _ *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
		var args struct {
			Picture module.File `json:"picture"`
		}
		if err := json.Unmarshal(q.Args, &args); err != nil {
			return module.PlanAnswer{}, err
		}
		req, err := does(ctx, args.Picture)
		plan := release()
		plan.Writes = []module.PlanWrite{{As: "key", Request: req}}
		return plan, err
	}
}

// uploads is a request with this body.
func uploads(body string) func(context.Context, module.File) (*http.Request, error) {
	return func(ctx context.Context, _ module.File) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodPut, api+"picture", strings.NewReader(body))
	}
}

// A FILE FROM THE AGENT'S CALL TO THE VENDOR, as a module's own test follows it. The program
// hears what it is and nothing of what is in it. The plan's request has its content for the
// test to read, and the vendor has it once the call is allowed.
func TestACallThatSendsAFile(t *testing.T) {
	var heard []string
	form := shows(func(ctx context.Context, picture module.File) (*http.Request, error) {
		var form module.Multipart
		form.Add("app", "a-1")
		form.AddFile("image", "args.picture", picture)
		return form.Request(ctx, http.MethodPost, api+"pictures")
	})
	program := plans(func(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
		var args any
		if err := json.Unmarshal(q.Args, &args); err != nil {
			return module.PlanAnswer{}, err
		}
		inOrder, _ := json.Marshal(args)
		heard = append(heard, string(inOrder))
		return form(ctx, run, q)
	})
	// has is what a server reads of a form.
	has := func(r *http.Request) string {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			return err.Error()
		}
		file, is, err := r.FormFile("image")
		if err != nil {
			return err.Error()
		}
		content, err := io.ReadAll(file)
		return fmt.Sprintf("%s %q %s %q %v", r.FormValue("app"), is.Filename, is.Header.Get("Content-Type"), content, err)
	}
	var got []string
	engine := opens(t, program, func(_ http.ResponseWriter, r *http.Request) { got = append(got, has(r)) })
	args := map[string]any{"app": "a-1", "picture": mug}
	want := fmt.Sprintf("a-1 %q image/png %q <nil>", mug.Name, mug.Bytes)

	plan, err := engine.Plan("ada", "illustrate", args)
	if err != nil {
		t.Fatal(err)
	}
	if said := has(plan.Writes[0].Request); said != want || len(got) != 0 {
		t.Errorf("the plan has %s, and the vendor %q; want %s and nothing", said, got, want)
	}
	const told = `{"app":"a-1","picture":{"name":"mug \"one\".png","sha256":"896a37b199b30e931eb277c1e00b694e40f1af45081879e049ebd4e9f38e90a2",` +
		`"size":10,"type":"image/png"}}`
	if len(heard) != 2 || heard[0] != told || heard[1] != told {
		t.Errorf("the program hears %q, want %q twice", heard, told)
	}
	if told, err := engine.Allow("ada", "illustrate", args); err != nil || len(told) != 1 || told[0].Outcome != moduletest.Made || !slices.Equal(got, []string{want}) {
		t.Errorf("the vendor has %q, and the agent reads %+v, %v; want %s", got, told, err, want)
	}
}

// WHERE A FILE CAN'T STAND, the engine does not take the plan. It is no field of a body that
// the auth adds to, and only the call's own files can be named.
func TestWhereNoFileStands(t *testing.T) {
	const (
		untaken = "the engine does not take the plan: writes[0]: "
		noFile  = " is no file of this call, and a body names one by its argument, such as args.picture"
		most    = "the files in one request come to 64 MiB at the most, and these to more"
	)
	large := func(n int) moduletest.File {
		return moduletest.File{Name: "a", Type: "image/png", Bytes: make([]byte, n)}
	}
	picture, sound := module.FileBytes("args.picture"), module.FileBytes("args.sound")
	adds := definedFrom(t, shop, `    headers: {Authorization: "Bearer {company.key}"}`, `    form: {key: "{company.key}"}`)
	for name, c := range map[string]struct {
		file           string
		body           string
		picture, sound moduletest.File
		want           string
	}{
		"one":                      {shop, picture, mug, mug, ""},
		"one between texts":        {shop, "a" + picture + "b", mug, mug, ""},
		"both":                     {shop, picture + sound, mug, mug, ""},
		"64 MiB":                   {shop, "a" + picture + sound, large(32 << 20), large(32 << 20), ""},
		"one byte more":            {shop, picture + sound, large(32 << 20), large(32<<20 + 1), untaken + most},
		"one that is there twice":  {shop, picture + picture, large(32<<20 + 1), mug, untaken + most},
		"an argument that is none": {shop, module.FileBytes("args.app"), mug, mug, untaken + `"args.app"` + noFile},
		"no such argument":         {shop, module.FileBytes("args.film"), mug, mug, untaken + `"args.film"` + noFile},
		"an argument's name alone": {shop, module.FileBytes("picture"), mug, mug, untaken + `"picture"` + noFile},
		"a form that the auth adds to": {adds, picture, mug, mug,
			untaken + `"key" adds to a body, and to none with a file in it`},
	} {
		t.Run(name, func(t *testing.T) {
			engine := opens(t, plans(shows(uploads(c.body))), nobody)
			if c.file != shop {
				engine = moduletest.New(t, c.file, plans(shows(uploads(c.body))), http.HandlerFunc(nobody))
				engine.Given["key"], engine.Agents["ada"] = "the-shops-key", &moduletest.Agent{Access: module.Access{Level: "manage"}, Given: module.Values{"token": "adas-token"}}
			}
			_, err := engine.Plan("ada", "illustrate", map[string]any{"app": "a-1", "picture": c.picture, "sound": c.sound})
			if said := fmt.Sprint(err); err != nil && said != c.want || err == nil && c.want != "" {
				t.Errorf("it says\n  %v\nwant\n  %s", err, c.want)
			}
		})
	}
}

// NO PROGRAM SENDS A FILE ITSELF, not in a plan and not in a tool, and whether the request
// only reads or not. What it learns of one is all that it has.
func TestAProgramThatSendsAFile(t *testing.T) {
	var said []string
	tries := func(ctx context.Context, run *module.Run) {
		for _, at := range []string{"search", "pictures"} {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+at, strings.NewReader(module.FileBytes("args.picture")))
			if err == nil {
				_, err = run.HTTP("key").Do(req)
			}
			_, why, _ := strings.Cut(fmt.Sprint(err), `": `)
			said = append(said, why)
		}
	}
	program := plans(func(ctx context.Context, run *module.Run, _ module.PlanQuestion) (module.PlanAnswer, error) {
		tries(ctx, run)
		return release(), nil
	})
	program.Tools["archive"] = func(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
		tries(ctx, run)
		return "", nil
	}
	engine := opens(t, program, nobody)
	if _, err := engine.Plan("ada", "illustrate", map[string]any{"app": "a-1", "picture": mug}); err != nil {
		t.Error(err)
	}
	if _, err := engine.Tool("ada", "archive", nil); err != nil {
		t.Error(err)
	}
	if want := slices.Repeat([]string{"a file is sent by the writes of a plan alone, and never by the program"}, 6); !slices.Equal(said, want) {
		t.Errorf("the program is told %q", said)
	}
}

// A FILE IS GIVEN AS ONE, where the definition takes one and nowhere else.
func TestHowATestGivesAFile(t *testing.T) {
	const refused = "the engine does not make this call: "
	engine := opens(t, plans(shows(uploads(module.FileBytes("args.picture")))), nobody)
	for name, c := range map[string]struct {
		args map[string]any
		want string
	}{
		"a file":      {map[string]any{"app": "a-1", "picture": mug}, ""},
		"none":        {map[string]any{"app": "a-1"}, refused + "picture is missing"},
		"its name":    {map[string]any{"app": "a-1", "picture": "mug.png"}, refused + "picture is a file, and a test gives it as a File of this package and not as mug.png"},
		"what it is":  {map[string]any{"app": "a-1", "picture": map[string]any{"name": "a"}}, refused + "picture is a file, and a test gives it as a File of this package and not as map[name:a]"},
		"for a text":  {map[string]any{"app": mug, "picture": mug}, refused + "app is a File, and the definition takes none there"},
		"for nothing": {map[string]any{"app": "a-1", "picture": mug, "film": mug}, refused + "film is a File, and the definition takes none there"},
	} {
		if _, err := engine.Plan("ada", "illustrate", c.args); err != nil && err.Error() != c.want || err == nil && c.want != "" {
			t.Errorf("%s: it says\n  %v\nwant\n  %s", name, err, c.want)
		}
	}
	if _, err := engine.Tool("ada", "look", map[string]any{"app": mug}); err == nil || err.Error() != refused+"app is a File, and the definition takes none there" {
		t.Errorf("a tool that asks nobody says %v", err)
	}
}

// A FILE COUNTS FOR ITSELF, beside the 256 KiB of a plan's requests, and leaves whole and as
// it is.
func TestALargeFile(t *testing.T) {
	film := moduletest.File{Name: "film.mp4", Type: "video/mp4", Bytes: bytes.Repeat([]byte("a\x00\xff\n"), 1<<20)}
	var got []byte
	engine := opens(t, plans(shows(uploads(module.FileBytes("args.picture")))), func(_ http.ResponseWriter, r *http.Request) { got, _ = io.ReadAll(r.Body) })
	if told, err := engine.Allow("ada", "illustrate", map[string]any{"app": "a-1", "picture": film}); err != nil || told[0].Outcome != moduletest.Made || !bytes.Equal(got, film.Bytes) {
		t.Errorf("of %d bytes the vendor has %d: %+v, %v", len(film.Bytes), len(got), told, err)
	}
}
