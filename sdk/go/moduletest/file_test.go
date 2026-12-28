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
		noFile  = " is no file of this call, and a body names one by its argument, such as args.picture, or by its place in a list, such as args.shots[0]"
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

// SEVERAL FILES ARE A LIST, which the program hears in the agent's order. A write names each by
// its place there, and one that is not there is a fault of the program's.
func TestACallThatSendsSeveralFiles(t *testing.T) {
	picture := func(name string) moduletest.File {
		return moduletest.File{Name: name, Type: "image/png", Bytes: []byte("the picture " + name)}
	}
	args := map[string]any{"app": "a-1", "picture": mug, "shots": []moduletest.File{picture("b"), picture("a"), picture("c")}}
	const noFile = " is no file of this call, and a body names one by its argument, such as args.picture, or by its place in a list, such as args.shots[0]"
	for place, want := range map[string]string{
		"args.shots[0]": "the picture b", "args.shots[1]": "the picture a", "args.shots[2]": "the picture c", "args.picture": string(mug.Bytes),
		"args.shots[3]": "", "args.shots[-1]": "", "args.shots[01]": "", "args.shots": "", "args.shots.0": "", "shots[0]": "", "args.picture[0]": "",
	} {
		var heard []string
		program := plans(func(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
			var args struct{ Shots []module.File }
			if err := json.Unmarshal(q.Args, &args); err != nil {
				return module.PlanAnswer{}, err
			}
			heard = nil
			for _, f := range args.Shots {
				heard = append(heard, fmt.Sprint(f.Name, " ", f.Size, " ", f.Type, " ", len(f.SHA256)))
			}
			return shows(uploads(module.FileBytes(place)))(ctx, run, q)
		})
		var got string
		engine := opens(t, program, func(_ http.ResponseWriter, r *http.Request) { body, _ := io.ReadAll(r.Body); got = string(body) })
		told, err := engine.Allow("ada", "illustrate", args)
		if want == "" {
			if fault := fmt.Sprintf("the engine does not take the plan: writes[0]: %q%s", place, noFile); err == nil || err.Error() != fault {
				t.Errorf("a write that names %s says\n  %v\nwant\n  %s", place, err, fault)
			}
			continue
		}
		if err != nil || len(told) != 1 || told[0].Outcome != moduletest.Made || got != want {
			t.Errorf("by %s the vendor has %q, want %q: %+v, %v", place, got, want, told, err)
		}
		if order := []string{"b 13 image/png 64", "a 13 image/png 64", "c 13 image/png 64"}; !slices.Equal(heard, order) {
			t.Errorf("the program hears %q, want %q", heard, order)
		}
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
	shots := func(given any) map[string]any { return map[string]any{"app": "a-1", "picture": mug, "shots": given} }
	several := func(n int) []moduletest.File {
		out := make([]moduletest.File, n)
		for i := range out {
			out[i] = moduletest.File{Name: fmt.Sprint(i, ".png"), Type: "image/png", Bytes: []byte(fmt.Sprint(i))}
		}
		return out
	}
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

		"several":                        {shots(several(2)), ""},
		"as many as a call has":          {shots(several(19)), ""},
		"one more":                       {shots(several(20)), refused + "it gives 21 files, and all that a call has are 20 at the most"},
		"an empty list":                  {shots([]moduletest.File{}), refused + "shots has no file in it, and a list of files has at least one"},
		"one twice":                      {shots(append(several(2), several(1)...)), refused + "shots has the file 0.png twice, and a list has each file once"},
		"one for a list":                 {shots(mug), refused + "shots is a list of files, and a test gives it as a []File, even of one"},
		"names for a list":               {shots([]string{"mug.png"}), refused + "shots is a list of files, and a test gives it as a []File of this package and not as [mug.png]"},
		"a list for a file":              {map[string]any{"app": "a-1", "picture": several(1)}, refused + "picture is a []File, and the definition takes no list of files there"},
		"one name with other bytes":      {shots(append(several(1), moduletest.File{Name: "0.png", Type: "image/png"})), ""},
		"one name of another type":       {shots(append(several(1), moduletest.File{Name: "0.png", Type: "image/gif", Bytes: []byte("0")})), ""},
		"the same bytes by another name": {shots(append(several(1), moduletest.File{Name: "1.png", Type: "image/png", Bytes: []byte("0")})), ""},
		"one that another argument has":  {shots([]moduletest.File{mug}), ""},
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
