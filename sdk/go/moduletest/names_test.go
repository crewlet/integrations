package moduletest

import (
	"fmt"
	"strings"
	"testing"
)

// TestANameThatTheEngineWouldNotTake: a name is as long as the engine lets it be, and not one
// character longer, wherever the definition chooses one.
func TestANameThatTheEngineWouldNotTake(t *testing.T) {
	read := func(module, rest string) error {
		_, err := readDefinition([]byte("name: " + module + "\nprogram: {protocol: 1}\n" + rest))
		return err
	}
	long := strings.Repeat("a", 40)
	for _, place := range []string{
		"company: {settings: {%s: {kind: text}}}", "company: {keeps: {%s: {}}}", "agent: {settings: {%s: {kind: text}}}", "agent: {keeps: {%s: {}}}",
		"auth: {%s: {}}", "pages: {%s: {}}", "atlas: {parts: {%s: {by: program, label: x, needs: x, holds: {kind: vendor_account}}}}", "tools: {x: {args: {%s: {}}}}",
	} {
		if err := read("tracker", fmt.Sprintf(place, long)); err != nil {
			t.Errorf("%s: 40 characters are refused: %v", place, err)
		}
		for _, name := range []string{long + "a", "Upper", "two__lines", "ends_", "1st"} {
			if err := read("tracker", fmt.Sprintf(place, name)); err == nil || !strings.Contains(err.Error(), "at most 40 characters") {
				t.Errorf("%s: %s is told %v", place, name, err)
			}
		}
	}
	if err := read(long+"a", ""); err == nil {
		t.Error("a module of 41 characters is taken")
	}

	// An agent calls a tool by both names, and a harness lists it by the module's twice.
	for _, c := range []struct {
		module, tool int
		taken        bool
	}{{7, 40, true}, {8, 39, true}, {8, 40, false}, {20, 15, true}, {20, 16, false}, {27, 1, true}, {28, 1, false}} {
		err := read(strings.Repeat("m", c.module), "tools: {"+strings.Repeat("t", c.tool)+": {}}")
		if (err == nil) != c.taken || err != nil && !strings.Contains(err.Error(), "too long beside a module called") {
			t.Errorf("a tool of %d characters beside a module of %d is told %v", c.tool, c.module, err)
		}
	}
}
