package cloud

import (
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"
)

// tidy is all of them once, in order.
func tidy(all []string) []string {
	all = slices.Clone(all)
	slices.Sort(all)
	return slices.Compact(all)
}

// without is those of all that are not among others.
func without(all, others []string) []string {
	return slices.DeleteFunc(slices.Clone(all), func(s string) bool { return slices.Contains(others, s) })
}

// list is all of them for a sentence: "a, b and c".
func list(all []string) string {
	if len(all) < 2 {
		return strings.Join(all, "")
	}
	return strings.Join(all[:len(all)-1], ", ") + " and " + all[len(all)-1]
}

// some is the first few of them, and how many more there are.
func some(all []string) string {
	const few = 6
	if len(all) > few+1 {
		all = append(slices.Clone(all[:few]), fmt.Sprintf("%d more", len(all)-few))
	}
	return list(all)
}

// count is a number with its noun: "1 project", "2 projects".
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func keysOf[V any](m map[string]V) iter.Seq[string] { return maps.Keys(m) }
