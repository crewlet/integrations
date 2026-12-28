package main

import (
	"fmt"
	"slices"
	"strings"
)

// tidy is all of them once, in order, without the empty ones.
func tidy(all []string) []string {
	all = slices.DeleteFunc(slices.Clone(all), func(s string) bool { return strings.TrimSpace(s) == "" })
	slices.Sort(all)
	return slices.Compact(all)
}

// some is the first three of them for a sentence, and how many more there are.
func some(all []string) string {
	if len(all) > 4 {
		all = append(slices.Clone(all[:3]), fmt.Sprintf("%d more", len(all)-3))
	}
	return strings.Join(all, "; ")
}
