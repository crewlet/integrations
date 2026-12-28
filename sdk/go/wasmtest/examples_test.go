package wasmtest

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// THE EXAMPLES IN OTHER LANGUAGES KEEP TO THE PROTOCOL, as whoever begins with one relies on:
// they have both requests on their way at once, read an answer that comes in pieces, letters
// outside ASCII at their seams, and hand on what the app refuses. Each example's build.sh makes
// its program first.
func TestTheExamples(t *testing.T) {
	at, err := filepath.Glob("../../examples/*/module.yaml")
	if err != nil || len(at) == 0 {
		t.Fatalf("there are no examples: %v", err)
	}
	for _, file := range at {
		folder := filepath.Dir(file)
		t.Run(filepath.Base(folder), func(t *testing.T) {
			program := filepath.Join(folder, "module.wasm")
			if _, err := os.Stat(program); errors.Is(err, os.ErrNotExist) && os.Getenv("CI") == "" {
				t.Skipf("build it first: %s/build.sh", folder)
			}
			var together sync.WaitGroup
			together.Add(2)
			closed := false
			app := http.NewServeMux()
			app.HandleFunc("GET api.example.com/v1/people", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if closed {
					w.WriteHeader(http.StatusForbidden)
					fmt.Fprint(w, `{}`)
					return
				}
				together.Done()
				together.Wait()
				if r.URL.Query().Get("page") == "2" {
					fmt.Fprintf(w, `[{"name":"Žana Örn"},{"name":"%s"}]`, strings.Repeat("Ž", 100_000))
					return
				}
				fmt.Fprint(w, `[{"name":"Ana Torres"},{"name":"Bob"}]`)
			})
			engine := moduletest.New(t, file, compiled(t, program), app)
			engine.Given = module.Values{"key": "company-key"}
			engine.Agents["ada"] = &moduletest.Agent{}
			find := func() (string, error) { return engine.Tool("ada", "find_person", map[string]any{"name": "ANA"}) }
			if got, err := find(); err != nil || got != "Ana Torres\nŽana Örn" {
				t.Errorf("it finds %q, %v", got, err)
			}
			closed = true
			got, err := find()
			if refused, is := errors.AsType[*module.Refused](err); !is || refused.Said != "Example answered 403" {
				t.Errorf("where the app refuses, it says %q, %v", got, err)
			}
		})
	}
}
