package moduletest

import (
	"strings"
	"testing"
)

// A vendor's answer nests as deep as the vendor likes, and the engine reads no more than 64
// elements in each other.
func TestAnAnswerInXMLIsReadToADepth(t *testing.T) {
	nested := func(n int) []byte {
		return []byte(strings.Repeat("<a>", n) + "b" + strings.Repeat("</a>", n))
	}
	if answered(nested(maxDepth)) == nil {
		t.Errorf("%d elements in each other were not read", maxDepth)
	}
	if v := answered(nested(maxDepth + 1)); v != nil {
		t.Errorf("%d elements in each other were read", maxDepth+1)
	}
}

// Half an answer is none: what is missing of it could be what matters.
func TestAnAnswerInXMLIsReadWhole(t *testing.T) {
	for _, text := range []string{"<a><b>1</b>", "<a><b>1</b></c>", "<a><b>1</b></a><a", "<", ""} {
		if v := answered([]byte(text)); v != nil {
			t.Errorf("%q is read as %v", text, v)
		}
	}
}
