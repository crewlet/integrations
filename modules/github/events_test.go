package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestATextHasItsWriterOnlyWhereItIsNew: an issue that somebody assigns a week later comes with
// its text, and anybody who may change it may have done so by then. To name who opened it would
// make them the writer of whatever stands there now. One that is moved to another repository opens
// there once more, with the text that it had.
func TestATextHasItsWriterOnlyWhereItIsNew(t *testing.T) {
	definition, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	fresh := regexp.MustCompile(`\baction: (opened|submitted|created)\b`)
	seen := map[bool]int{}
	moved := false
	for _, event := range strings.Split(string(definition), "\n    - when: ")[1:] {
		if !strings.Contains(event, "\n      text: ") {
			continue
		}
		when, _, _ := strings.Cut(event, "\n")
		if strings.Contains(when, "issues, action: opened, changes.old_issue: {present: true}") {
			moved = true
		} else if strings.Contains(when, "issues, action: opened") && !moved {
			t.Error("an issue that was moved here is taken for a new one, since the first event that holds counts")
		}
		isNew, named := fresh.MatchString(when) && !strings.Contains(when, "changes.old_issue"), strings.Contains(event, "\n      writer: ")
		if seen[isNew]++; named != isNew {
			t.Errorf("%s: its text is new: %t, and its writer is named: %t", when, isNew, named)
		}
	}
	if seen[true] == 0 || seen[false] == 0 {
		t.Errorf("the definition has %d events with a new text and %d that bring one again", seen[true], seen[false])
	}
}
