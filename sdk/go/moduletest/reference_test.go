package moduletest

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
)

// A PROGRAM IN ANOTHER LANGUAGE IS WRITTEN BY sdk/protocol.md, so these tests hold that
// page to the library and to this kit.

// questions are the page's sections about them, by their `do`. The one before them all is
// "".
func questions(t *testing.T) map[string]string {
	t.Helper()
	page, err := os.ReadFile("../../protocol.md")
	if dir, _ := os.Getwd(); err != nil && strings.Contains(dir, "@") {
		t.Skip("the page is not in the library as others fetch it")
	}
	if err != nil {
		t.Fatal(err)
	}
	_, all, _ := strings.Cut(string(page), "\n## Questions\n")
	first, rest, _ := strings.Cut(all, "\n### `")
	by := map[string]string{"": first}
	for section := range strings.SplitSeq(rest, "\n### `") {
		do, text, _ := strings.Cut(section, "`\n")
		by[do] = text
	}
	return by
}

var (
	codes    = regexp.MustCompile("`([^`]+)`")
	links    = regexp.MustCompile(`\]\(#([a-z_]+)\)`)
	examples = regexp.MustCompile("(?s)```json\n(.*?)\n```")
	defined  = regexp.MustCompile("(?s)```yaml\n(.*?)\n```")
)

// all are what a pattern's group matches in a text.
func all(pattern *regexp.Regexp, text string) (found []string) {
	for _, m := range pattern.FindAllStringSubmatch(text, -1) {
		found = append(found, m[1])
	}
	return found
}

// table is the rows of the section's table whose first column has this name.
func table(section, first string) (rows [][]string) {
	lines := strings.Split(section, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "| "+first+" |") || !strings.HasPrefix(lines[i+1], "|---") {
			continue
		}
		for _, line := range lines[i+2:] {
			if !strings.HasPrefix(line, "|") {
				return rows
			}
			rows = append(rows, strings.Split(strings.Trim(line, "|"), "|"))
		}
	}
	return rows
}

// EVERY KEY of a question and of its answer has a place in its section, or in one that
// this links to, and each example is one that a program is asked or can answer.
func TestTheReferenceHasEveryKey(t *testing.T) {
	sections := questions(t)
	type shapes struct{ question, answer any }
	of := map[string]shapes{
		"company": {module.CompanyQuestion{}, module.CompanyAnswer{}},
		"draw":    {module.DrawQuestion{}, module.DrawAnswer{}},
		"webhook": {module.WebhookQuestion{}, module.WebhookAnswer{}},
		"missed": {module.MissedQuestion{}, struct {
			Tries []module.Try `json:"tries"`
		}{}},
		"resend":   {module.ResendQuestion{}, module.ResendAnswer{}},
		"fetch":    {module.FetchQuestion{}, module.FetchAnswer{}},
		"options":  {module.Question{}, module.OptionsAnswer{}},
		"accounts": {module.AccountsQuestion{}, module.AccountsAnswer{}},
		"change": {module.ChangeQuestion{}, struct {
			module.ChangeAnswer
			Settles string `json:"settles"`
		}{}},
		"trip":      {module.TripQuestion{}, module.TripAnswer{}},
		"trip_back": {module.TripBackQuestion{}, module.TripBackAnswer{}},
		"check":     {module.CheckQuestion{}, module.CheckAnswer{}},
		"check_holds": {module.HoldsQuestion{}, struct {
			Holds bool `json:"holds"`
		}{}},
		"atlas": {module.AtlasQuestion{}, struct {
			Entries []module.Entry  `json:"entries"`
			Unread  []module.Target `json:"unread"`
			More    bool            `json:"more"`
			Over    int             `json:"over"`
		}{}},
		"tool": {module.ToolQuestion{}, struct {
			Output any `json:"output"`
		}{}},
		"plan": {struct {
			module.PlanQuestion
			Picture module.File `json:"picture"` // which is among the arguments
		}{}, struct {
			module.PlanAnswer
			Writes []planWrite `json:"writes"`
			Undo   *planWrite  `json:"undo"`
		}{}},
		"chat_thread": {module.ChatThreadQuestion{}, module.ChatThreadAnswer{}},
		"tracker_projects": {module.ProjectsQuestion{}, struct {
			Projects []string `json:"projects"`
		}{}},
		"knowledge_search": {module.KnowledgeSearchQuestion{}, struct {
			Pages []module.FoundPage `json:"pages"`
		}{}},
		"knowledge_pages": {module.KnowledgePagesQuestion{}, module.KnowledgePagesAnswer{}},
		"knowledge_read": {module.KnowledgeReadQuestion{}, struct {
			Pages []module.WikiPage `json:"pages"`
		}{}},
		"knowledge_spaces": {module.KnowledgeSpacesQuestion{}, struct {
			Spaces []string `json:"spaces"`
		}{}},
		"knowledge_write": {module.KnowledgeWriteQuestion{}, struct {
			module.WrittenPage
			NotMade string `json:"not_made"`
		}{}},
		"knowledge_delete": {module.KnowledgeDeleteQuestion{}, struct{}{}},
		"code_change":      {module.CodeChangeQuestion{}, module.CodeChangeAnswer{}},
		"code_checks":      {module.CodeChecksQuestion{}, module.CodeChecksAnswer{}},
		"code_contains": {module.CodeContainsQuestion{}, struct {
			Contains bool `json:"contains"`
		}{}},
		"code_merge": {module.CodeMergeQuestion{}, module.CodeMergeAnswer{}},
		"code_repositories": {module.CodeQuestion{}, struct {
			Repositories []module.CodeRepository `json:"repositories"`
		}{}},
		"code_branches": {module.CodeBranchesQuestion{}, module.CodeBranchesAnswer{}},
		"code_commit": {module.CodeCommitQuestion{}, struct {
			Commit string `json:"commit"`
		}{}},
		"code_files": {module.CodeFilesQuestion{}, module.CodeFilesAnswer{}},
		"code_file": {module.CodeFileQuestion{}, struct {
			Bytes []byte `json:"bytes"`
			Over  bool   `json:"over"`
		}{}},
	}
	var listed []string
	for _, row := range table(sections[""], "`do`") {
		listed = append(listed, all(codes, row[0])...)
	}
	slices.Sort(listed)
	if want := slices.Sorted(maps.Keys(of)); !slices.Equal(listed, want) || len(sections) != len(want)+1 {
		t.Errorf("the page lists %v and has %v, want %v", listed, slices.Sorted(maps.Keys(sections)), want)
	}
	has := func(section, key string) bool {
		return strings.Contains(section, "`"+key+"`") || strings.Contains(section, `"`+key+`"`)
	}
	for do, is := range of {
		said := sections[""] + sections[do]
		for _, linked := range all(links, said) {
			said += sections[linked]
		}
		for _, one := range []any{is.question, is.answer} {
			for _, key := range keys(reflect.TypeOf(one)) {
				if !has(said, key) {
					t.Errorf("%s: no word of the key %q", do, key)
				}
			}
		}
		for _, example := range all(examples, sections[do]) {
			body := struct { // a part of a request
				Body  []any             `json:"body"`
				Keeps map[string]string `json:"keeps"`
			}{}
			if err := reads(example, is.question); err != nil && reads(example, is.answer) != nil && reads(example, body) != nil {
				t.Errorf("%s: %v: neither a question nor an answer: %s", do, err, example)
			}
		}
	}
}

// keys are those of a type's JSON, and of all that is in it. What stands for itself, as a
// refusal does, has none here.
func keys(of reflect.Type) (all []string) {
	switch of {
	case reflect.TypeFor[time.Time](), reflect.TypeFor[module.Refused](), reflect.TypeFor[json.RawMessage]():
		return nil
	}
	switch of.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map:
		return keys(of.Elem())
	case reflect.Struct:
		for f := range of.Fields() {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			if name != "" {
				all = append(all, name)
			}
			all = append(all, keys(f.Type)...)
		}
	}
	return all
}

// reads is whether an example is one of these, with no key that these do not have.
func reads(example string, as any) error {
	d := json.NewDecoder(strings.NewReader(example))
	d.DisallowUnknownFields()
	return d.Decode(reflect.New(reflect.TypeOf(as)).Interface())
}

// THE PAGE'S PLANS ARE SUCH AS THE ENGINE TAKES, of the tool, the call and the accounts that
// stand beside them, and its classes are this kit's in their order.
func TestTheReferenceHasAPlanThatIsTaken(t *testing.T) {
	section := questions(t)["plan"]
	def, err := readDefinition([]byte("program: {protocol: 1}\nhosts: [api.example.com]\nauth: {company: {headers: {X-Key: a}}}\n" + all(defined, section)[0]))
	if err != nil {
		t.Fatal(err)
	}
	found := all(examples, section)
	var call struct {
		Tool string
		Args map[string]any
	}
	answer := jsontext.Value(found[1])
	if err := errors.Join(json.Unmarshal([]byte(found[0]), &call), answer.Compact()); err != nil {
		t.Fatal(err)
	}
	engine := newEngine(t, def, theAnswer(answer), nil)
	engine.Agents["ada"] = &Agent{}
	if plan, err := engine.Plan("ada", call.Tool, call.Args); err != nil || len(plan.Changes) != 2 || len(plan.Writes) != 2 {
		t.Errorf("the engine does not take the page's plan: %+v, %v", plan, err)
	}

	for i, writes := range []int{2, 3} { // that build on each other, and one of which is staged
		if answer = jsontext.Value(found[2+i]); answer.Compact() != nil {
			t.Fatalf("the page's plan is no JSON: %s", answer)
		}
		engine = newEngine(t, def, theAnswer(answer), nil)
		engine.Agents["ada"] = &Agent{}
		plan, err := engine.Plan("ada", call.Tool, call.Args)
		if err != nil || len(plan.Writes) != writes || plan.Staged != (i == 1) || plan.Staged != (plan.Undo != nil) {
			t.Errorf("the engine does not take the page's plan of %d writes: %+v, %v", writes, plan, err)
		}
	}

	spends, err := readDefinition([]byte("program: {protocol: 1}\nhosts: [api.example.com]\nauth: {company: {headers: {X-Key: a}}}\n" +
		"tools: {set_budget: {by: program, asks: {for: spend}}}\n" + all(defined, section)[1]))
	if err != nil {
		t.Fatal(err)
	}
	if answer = jsontext.Value(found[4]); answer.Compact() != nil {
		t.Fatalf("the page's plan that spends is no JSON: %s", answer)
	}
	engine = newEngine(t, spends, theAnswer(answer), nil)
	engine.Agents["ada"] = &Agent{}
	engine.Spend["act_1234567890"] = Limits{Currency: "EUR", PerChange: 10_000_000, Daily: 330_000_000}
	if plan, err := engine.Plan("ada", "set_budget", nil); err != nil || plan.Money.Adds != 10_000_000 {
		t.Errorf("the engine does not take the page's plan that spends: %+v, %v", plan, err)
	}

	// The page's file is one of 48,000 zeros.
	mug := File{Name: "mug.png", Type: "image/png", Bytes: make([]byte, 48_000)}
	sends, err := readDefinition([]byte("program: {protocol: 1}\nhosts: [api.example.com]\nauth: {company: {headers: {X-Key: a}}}\n" + all(defined, section)[2]))
	if err != nil {
		t.Fatal(err)
	}
	answer = jsontext.Value(found[6])
	call.Args = nil
	if err := errors.Join(json.Unmarshal([]byte(found[5]), &call), answer.Compact()); err != nil {
		t.Fatal(err)
	}
	_, heard, err := sends.Tools[call.Tool].files(map[string]any{"product": "p-12", "picture": mug})
	if kit := decoded([]byte(asJSON(heard))); err != nil || !reflect.DeepEqual(decoded([]byte(asJSON(call.Args))), kit) {
		t.Errorf("the page's program hears %v, and the kit's %v, %v", call.Args, kit, err)
	}
	engine = newEngine(t, sends, theAnswer(answer), nil)
	engine.Agents["ada"] = &Agent{}
	plan, err := engine.Plan("ada", call.Tool, map[string]any{"product": "p-12", "picture": mug})
	if err != nil {
		t.Fatalf("the engine does not take the page's plan with a file: %v", err)
	}
	if sent, err := io.ReadAll(plan.Writes[0].Request.Body); err != nil || !bytes.Equal(sent, mug.Bytes) {
		t.Errorf("the page's write sends %d bytes, %v", len(sent), err)
	}

	var listed []module.Class
	for _, row := range table(section, "`class`") {
		listed = append(listed, module.Class(all(codes, row[0])[0]))
	}
	if !slices.Equal(listed, classes) {
		t.Errorf("the page has the classes %q, and the kit %q", listed, classes)
	}
}

// THE WORDS OF AN ANSWER ABOUT CODE are the same on the page as here.
func TestTheReferenceHasTheWordsAboutCode(t *testing.T) {
	sections := questions(t)
	// row is what a change's tables say of a key.
	row := func(key string) string {
		_, said, _ := strings.Cut(sections["code_change"], "\n| `"+key+"` |")
		said, _, _ = strings.Cut(said, "\n")
		return said
	}
	firsts := func(section, first string) (words []string) {
		for _, row := range table(sections[section], first) {
			words = append(words, all(codes, row[0])...)
		}
		return words
	}
	_, method, _ := strings.Cut(sections["code_merge"], "the `method` is ")
	method, _, _ = strings.Cut(method, ".")
	for what, words := range map[string]struct{ page, kit []string }{
		"a change":            {all(codes, row("state")), wordsOf(codeStates)},
		"whether it merges":   {all(codes, row("merges")), wordsOf(codeMerges)},
		"a report":            {firsts("code_checks", "`result`"), wordsOf(codeResults)},
		"how one is merged":   {all(codes, method), codeMethods},
		"why it was not made": {firsts("code_merge", "`not_made`"), wordsOf(codeNotMade)},
	} {
		if !slices.Equal(words.page, words.kit) {
			t.Errorf("%s: the page has %q, and the kit %q", what, words.page, words.kit)
		}
	}
}

func wordsOf[W ~string](all []W) (words []string) {
	for _, w := range all {
		words = append(words, string(w))
	}
	return words
}

// theAnswer is a program with this answer to whatever it is asked.
type theAnswer string

func (a theAnswer) Answer(_ context.Context, _ io.Reader, out io.Writer) error {
	_, err := fmt.Fprintf(out, `{"answer":%s}`+"\n", string(a))
	return err
}

// THE ATLAS'S WORDS are the same on the page as here: its kinds, their facts and what
// those take, and its relations.
func TestTheReferenceHasTheAtlassWords(t *testing.T) {
	atlas := questions(t)["atlas"]
	same := func(what string, page, kit []string) {
		t.Helper()
		slices.Sort(page)
		if kit = slices.Sorted(slices.Values(kit)); !slices.Equal(page, kit) {
			t.Errorf("%s: the page has %q, and the kit %q", what, page, kit)
		}
	}
	tracker := &definition{Name: "tracker"}

	facts := maps.Clone(everywhere())
	var named []string
	for _, row := range table(atlas, "`kind`") {
		kind := all(codes, row[0])[0]
		named = append(named, kind)
		same("the facts of a "+kind, all(codes, row[3]), slices.Collect(maps.Keys(kinds()[kind].facts)))
		maps.Copy(facts, kinds()[kind].facts)
		keys := all(codes, row[2])
		if strings.Contains(row[2], "Your own") {
			keys = append(keys, "tracker/monitor/7")
		}
		if len(keys) == 0 {
			t.Errorf("the page has no key of a %s", kind)
		}
		for _, key := range keys {
			if err := tracker.takesKey(kind, key); err != nil {
				t.Error(err)
			}
		}
	}
	same("the kinds", named, slices.Collect(maps.Keys(kinds())))

	named = nil
	for _, row := range table(atlas, "Fact") {
		values := all(codes, row[1])
		for _, fact := range all(codes, row[0]) {
			named = append(named, fact)
			takes := facts[fact]
			if words, is := strings.CutPrefix(takes.says, "one of "); is {
				same(fact, slices.Clone(values), strings.Split(words, ", "))
			}
			for _, value := range values {
				if takes.fits == nil || !takes.fits(value) {
					t.Errorf("%s can't be %q", fact, value)
				}
			}
		}
	}
	same("the facts", named, slices.Collect(maps.Keys(facts)))

	named = nil
	for _, row := range table(atlas, "`as`") {
		as := all(codes, row[0])[0]
		named = append(named, as)
		same("from what something "+as, all(codes, row[1]), relations()[as].from)
		same("to what something "+as, all(codes, row[2]), relations()[as].to)
	}
	same("the relations", named, slices.Collect(maps.Keys(relations())))

	part := &atlasPart{By: byProgram, Holds: holdings{{Kind: "monitor"}, {Relation: "monitored_by", From: texts{"service"}}}}
	tracker.Atlas.Parts = map[string]*atlasPart{"monitors": part}
	var example struct{ Entries []module.Entry }
	if err := json.Unmarshal([]byte(all(examples, atlas)[1]), &example); err != nil || len(example.Entries) == 0 {
		t.Fatalf("the page's part of an atlas has %d entries: %v", len(example.Entries), err)
	}
	for _, entry := range example.Entries {
		for _, err := range tracker.leavesOut(part, &entry) {
			t.Errorf("the atlas would not take the page's example: %v", err)
		}
	}
}
