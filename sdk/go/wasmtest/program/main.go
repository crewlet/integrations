// Command program is a module's program that does what the library has to get right under
// WebAssembly, where all goroutines share one thread.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

func main() {
	module.Serve(module.Program{Tools: map[string]module.Tool{
		"side_by_side": sideBySide, "slow": slow, "large": large, "prints": prints,
	}})
}

// sideBySide has twenty requests on their way at once.
func sideBySide(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
	failed := make([]error, 20)
	var all sync.WaitGroup
	for i := range failed {
		all.Go(func() {
			resp, err := get(ctx, run, fmt.Sprintf("https://api.example.com/%d", i))
			if failed[i] = err; err == nil {
				failed[i] = resp.Body.Close()
			}
		})
	}
	all.Wait()
	return fmt.Sprintf("%d answers", len(failed)), errors.Join(failed...)
}

// slow gives a request up after a while of its own.
func slow(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	resp, err := get(ctx, run, "https://api.example.com/slow")
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "given up", nil
	case err != nil:
		return nil, err
	}
	return "an answer", resp.Body.Close()
}

// large reads a list of people into memory.
func large(ctx context.Context, run *module.Run, _ module.ToolQuestion) (any, error) {
	resp, err := get(ctx, run, "https://api.example.com/people")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var people []struct {
		ID     string   `json:"id"`
		Name   string   `json:"name"`
		Email  string   `json:"email"`
		Scopes []string `json:"scopes"`
	}
	err = json.NewDecoder(resp.Body).Decode(&people)
	return len(people), err
}

func prints(context.Context, *module.Run, module.ToolQuestion) (any, error) {
	fmt.Println("a vendor's package prints this")
	return "done", nil
}

func get(ctx context.Context, run *module.Run, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return run.HTTP("company").Do(req)
}
