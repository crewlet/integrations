package wasmtest

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// wasm is a program as the engine runs it: a new instance for each question, with 64 MiB.
type wasm struct {
	runtime wazero.Runtime
	program wazero.CompiledModule
}

func build(t *testing.T) *wasm {
	t.Helper()
	at := filepath.Join(t.TempDir(), "module.wasm")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-ldflags=-s -w", "-o", at, "./program")
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return compiled(t, at)
}

// compiled is the program in the file at.
func compiled(t *testing.T, at string) *wasm {
	t.Helper()
	binary, err := os.ReadFile(at)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the program is %.1f MiB", float64(len(binary))/(1<<20))
	ctx := context.Background()
	w := &wasm{runtime: wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigCompiler().WithMemoryLimitPages(64<<20>>16))}
	t.Cleanup(func() { _ = w.runtime.Close(ctx) })
	wasi_snapshot_preview1.MustInstantiate(ctx, w.runtime)
	if w.program, err = w.runtime.CompileModule(ctx, binary); err != nil {
		t.Fatal(err)
	}
	return w
}

// Answer runs the program once. Its input is a real pipe, since the runtime lets a program
// wait for that and for a time of its own at once, as the engine does.
func (w *wasm) Answer(ctx context.Context, in io.Reader, out io.Writer) error {
	read, write, err := os.Pipe()
	if err != nil {
		return err
	}
	defer read.Close()
	go func() {
		_, _ = io.Copy(write, in)
		_ = write.Close()
	}()
	var said bytes.Buffer
	_, err = w.runtime.InstantiateModule(ctx, w.program, wazero.NewModuleConfig().WithName("").
		WithStdin(read).WithStdout(out).WithStderr(&said).
		WithSysWalltime().WithSysNanotime().WithSysNanosleep().WithRandSource(rand.Reader))
	if exit, is := errors.AsType[*sys.ExitError](err); is && exit.ExitCode() == 0 {
		err = nil
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, &said)
	}
	return nil
}

// ALL GOROUTINES SHARE ONE THREAD HERE, so whatever makes that thread wait stops them all.
// The vendor below answers no request before it has all twenty, and hears of the one that
// is given up from the program's own timer.
func TestUnderWebAssembly(t *testing.T) {
	const people = 10_000
	var together sync.WaitGroup
	together.Add(20)
	vendor := http.NewServeMux()
	vendor.HandleFunc("api.example.com/{n}", func(http.ResponseWriter, *http.Request) {
		together.Done()
		together.Wait()
	})
	vendor.HandleFunc("api.example.com/slow", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	vendor.HandleFunc("api.example.com/people", func(w http.ResponseWriter, _ *http.Request) {
		one := `{"id":"3f0c1b7e-8f1e-4c0e-9a51-0d6f6f3a2b11","name":"Ana Torres","email":"ana.torres@example.com","scopes":["issues:read","issues:write","people:read"]}`
		fmt.Fprint(w, "["+strings.Repeat(one+",", people-1)+one+"]")
	})
	engine := moduletest.New(t, "program/module.yaml", build(t), vendor)
	engine.Given = module.Values{"key": "company-key"}
	engine.Agents["ada"] = &moduletest.Agent{}
	for tool, want := range map[string]string{
		"side_by_side": "20 answers", "slow": "given up", "large": fmt.Sprint(people), "prints": "done",
	} {
		if got, err := engine.Tool("ada", tool, nil); err != nil || got != want {
			t.Errorf("%s says %q, %v; want %q", tool, got, err, want)
		}
	}
}
