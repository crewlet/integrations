package module_test

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// servesNow has this binary be a program, for a test that starts it as one.
const servesNow = "MODULE_TEST_SERVES"

func TestMain(m *testing.M) {
	if os.Getenv(servesNow) == "" {
		os.Exit(m.Run())
	}
	module.Serve(does(func(context.Context, *module.Run) (string, error) {
		fmt.Println("a vendor's package prints this")
		slog.Info("one zone", "id", 7)
		log.Print("another")
		return "done", nil
	}))
}

// A PROGRAM'S STANDARD OUTPUT IS THE ENGINE'S ALONE, whatever else in it prints or logs.
// One that nobody asked anything says so and ends with 1.
func TestServe(t *testing.T) {
	for name, c := range map[string]struct {
		in, out, said string
		exit          int
	}{
		"a question": {`{"protocol":1,"question":` + asked + `}` + "\n",
			`{"log":"one zone id=7","level":"info"}` + "\n" + `{"log":"another","level":"info"}` + "\n" + `{"answer":{"output":"done"}}` + "\n",
			"a vendor's package prints this\n", 0},
		"nothing": {"", "", "reading the question: EOF\n", 1},
	} {
		t.Run(name, func(t *testing.T) {
			var out, said bytes.Buffer
			cmd := exec.CommandContext(t.Context(), os.Args[0])
			cmd.Env = append(os.Environ(), servesNow+"=1")
			cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(c.in), &out, &said
			_ = cmd.Run()
			if out.String() != c.out || said.String() != c.said || cmd.ProcessState.ExitCode() != c.exit {
				t.Errorf("it writes\n%s\nand says %q and ends with %d; want\n%s\nand %q and %d",
					out.String(), said.String(), cmd.ProcessState.ExitCode(), c.out, c.said, c.exit)
			}
		})
	}
}
