// Command specgen reads Apple's own client of the Apple Ads Platform API against the package
// apple. The client is apple/apple-ads-platform-api-java at GitHub, and the file is its
// src/main/java/com/apple/ads/api/AppleAdsApi.java, whose annotations have the method and the
// path of every operation:
//
//	go run ./specgen -client AppleAdsApi.java
//
// It lists the operations that the client adds, which each need a class, those that it no
// longer has, and those with another ID.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
)

func main() {
	path := flag.String("client", "", "Apple's AppleAdsApi.java")
	flag.Parse()
	if *path == "" || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: specgen -client AppleAdsApi.java")
		os.Exit(2)
	}
	if err := run(os.Stdout, *path); err != nil {
		fmt.Fprintln(os.Stderr, "specgen:", err)
		os.Exit(1)
	}
}

func run(out io.Writer, path string) error {
	source, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	theirs, err := readClient(string(source))
	if err != nil {
		return err
	}
	report := differ(theirs, apple.Operations())
	for _, line := range report {
		_, _ = fmt.Fprintln(out, line)
	}
	if len(report) > 0 {
		return errors.New("the table is not that of the client")
	}
	_, _ = fmt.Fprintf(out, "the table has all %d operations of the client\n", len(theirs))
	return nil
}

var (
	annotation = regexp.MustCompile(`@(GET|POST|PUT|PATCH|DELETE)\("([^"]*)"\)`)
	method     = regexp.MustCompile(`Call<[^\n]*?>\s+([A-Za-z0-9_]+)\s*\(`)
)

// readClient reads every annotated method of a client, whose name is Apple's ID of the
// operation.
func readClient(source string) ([]apple.Operation, error) {
	var out []apple.Operation
	for _, m := range annotation.FindAllStringSubmatchIndex(source, -1) {
		verb, path := source[m[2]:m[3]], source[m[4]:m[5]]
		name := method.FindStringSubmatch(source[m[1]:])
		if name == nil {
			return nil, fmt.Errorf("no method follows @%s(%q)", verb, path)
		}
		out = append(out, apple.Operation{ID: name[1], Method: verb, Path: "/v1/" + strings.TrimPrefix(path, "/")})
	}
	if len(out) == 0 {
		return nil, errors.New("the file has no operation: is it AppleAdsApi.java?")
	}
	return out, nil
}

// differ is what the client and the table don't have in common, in order.
func differ(client, table []apple.Operation) []string {
	at := func(o apple.Operation) string { return o.Method + " " + o.Path }
	ours, theirs := map[string]string{}, map[string]string{}
	for _, o := range table {
		ours[at(o)] = o.ID
	}
	var out []string
	for _, o := range client {
		theirs[at(o)] = o.ID
		switch id, there := ours[at(o)]; {
		case !there:
			out = append(out, "new: "+at(o)+" ("+o.ID+")")
		case id != o.ID:
			out = append(out, "renamed: "+at(o)+" is "+o.ID+", and the table has "+id)
		}
	}
	for _, o := range table {
		if theirs[at(o)] == "" {
			out = append(out, "gone: "+at(o)+" ("+o.ID+")")
		}
	}
	slices.Sort(out)
	return out
}
