package main

import (
	"os"
	"strings"
	"testing"
)

// TestTheFileNamesWhatTheProgramNeeds: a permission that the program looks for and the
// steps don't name would leave a level closed on a token made just as they say.
func TestTheFileNamesWhatTheProgramNeeds(t *testing.T) {
	text, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	file := string(text)
	needs := append(at("secure"), ownPermissions...)
	for _, p := range atlasPermissions {
		needs = append(needs, p.permission)
	}
	for _, p := range needs {
		if !strings.Contains(file, "**"+p.shown+"**") {
			t.Errorf("no step names %s", p.shown)
		}
	}
	last := 0
	for _, l := range levels {
		at := strings.Index(file, "- value: "+l.value+"\n        label: "+l.label+"\n")
		if at < last {
			t.Errorf("the level %s is not where the program has it", l.value)
		}
		last = at
	}
	if n := strings.Count(file, "      - value: "); n != len(levels) {
		t.Errorf("the file has %d levels, and the program %d", n, len(levels))
	}
}
