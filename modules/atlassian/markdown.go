package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	htmlrenderer "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Confluence keeps a page as XHTML with elements of its own, its storage format. An agent
// reads and writes Markdown, in which a mention is [~accountid:<id>], as Jira writes one.

const (
	mentionOpens  = "[~accountid:"
	mentionCloses = "]"
)

var storage = goldmark.New(
	goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.Linkify),
	goldmark.WithParserOptions(parser.WithInlineParsers(util.Prioritized(mentions{}, 150))), // before links, which are at 200
	goldmark.WithRendererOptions(htmlrenderer.WithXHTML(), renderer.WithNodeRenderers(util.Prioritized(own{}, 100))),
)

// toStorage is Markdown as Confluence keeps it. HTML in the text is left out: what is no
// XHTML would have the whole page refused.
func toStorage(markdown string) (string, error) {
	var out bytes.Buffer
	err := storage.Convert([]byte(markdown), &out)
	return strings.TrimSpace(out.String()), err
}

// mention is somebody named in a text.
type mention struct {
	ast.BaseInline
	account string
}

var kindMention = ast.NewNodeKind("Mention")

func (*mention) Kind() ast.NodeKind { return kindMention }

func (m *mention) Dump(source []byte, level int) {
	ast.DumpHelper(m, source, level, map[string]string{"account": m.account}, nil)
}

// mentions reads them out of a text.
type mentions struct{}

func (mentions) Trigger() []byte { return []byte{'['} }

func (mentions) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, _ := block.PeekLine()
	rest, is := bytes.CutPrefix(line, []byte(mentionOpens))
	id, _, closed := bytes.Cut(rest, []byte(mentionCloses))
	if !is || !closed || len(id) == 0 || bytes.ContainsAny(id, " <>\"") {
		return nil
	}
	block.Advance(len(mentionOpens) + len(id) + len(mentionCloses))
	return &mention{account: string(id)}
}

// own writes what is Confluence's own: a mention, and a block of code.
type own struct{}

func (own) RegisterFuncs(to renderer.NodeRendererFuncRegisterer) {
	to.Register(kindMention, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if m, ok := n.(*mention); ok && entering {
			_, _ = fmt.Fprintf(w, `<ac:link><ri:user ri:account-id="%s" /></ac:link>`, html.EscapeString(m.account))
		}
		return ast.WalkContinue, nil
	})
	code := func(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		_, _ = w.WriteString(`<ac:structured-macro ac:name="code">`)
		if fenced, ok := n.(*ast.FencedCodeBlock); ok {
			if language := string(fenced.Language(source)); language != "" {
				_, _ = fmt.Fprintf(w, `<ac:parameter ac:name="language">%s</ac:parameter>`, html.EscapeString(language))
			}
		}
		var lines strings.Builder
		for i := range n.Lines().Len() {
			line := n.Lines().At(i)
			lines.Write(line.Value(source))
		}
		// The one text that can't stand in a CDATA section is its own end, so it stands in two.
		said := strings.ReplaceAll(strings.TrimSuffix(lines.String(), "\n"), "]]>", "]]]]><![CDATA[>")
		_, _ = fmt.Fprintf(w, "<ac:plain-text-body><![CDATA[%s]]></ac:plain-text-body></ac:structured-macro>\n", said)
		return ast.WalkSkipChildren, nil
	}
	to.Register(ast.KindFencedCodeBlock, code)
	to.Register(ast.KindCodeBlock, code)
	nothing := func(util.BufWriter, []byte, ast.Node, bool) (ast.WalkStatus, error) { return ast.WalkSkipChildren, nil }
	to.Register(ast.KindRawHTML, nothing)
	to.Register(ast.KindHTMLBlock, nothing)
}

// element is one of the storage format, or a text where it has no name.
type element struct {
	name     string // with its prefix, such as ac:link
	attrs    map[string]string
	children []*element
	text     string
}

func (e *element) find(name string) *element {
	for _, c := range e.children {
		if c.name == name {
			return c
		}
		if in := c.find(name); in != nil {
			return in
		}
	}
	return nil
}

// words are all texts in it.
func (e *element) words() string {
	if e.name == "" {
		return e.text
	}
	var out strings.Builder
	for _, c := range e.children {
		out.WriteString(c.words())
	}
	return out.String()
}

func named(n xml.Name) string {
	if n.Space != "" {
		return n.Space + ":" + n.Local
	}
	return n.Local
}

// parsed is the storage format as a tree.
func parsed(body string) (*element, error) {
	d := xml.NewDecoder(strings.NewReader(body))
	d.Strict, d.Entity = false, xml.HTMLEntity
	root := &element{name: "page"}
	open := []*element{root}
	for {
		t, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			return root, nil
		}
		if err != nil {
			return nil, fmt.Errorf("the page's text can't be read: %w", err)
		}
		in := open[len(open)-1]
		switch t := t.(type) {
		case xml.StartElement:
			e := &element{name: named(t.Name), attrs: map[string]string{}}
			for _, a := range t.Attr {
				e.attrs[named(a.Name)] = a.Value
			}
			in.children = append(in.children, e)
			open = append(open, e)
		case xml.EndElement:
			// One that closes nothing is passed over, and one that was left open closes with
			// what it stands in.
			for i := len(open) - 1; i > 0; i-- {
				if open[i].name == named(t.Name) {
					open = open[:i]
					break
				}
			}
		case xml.CharData:
			in.children = append(in.children, &element{text: string(t)})
		}
	}
}

// reading is a page on its way to Markdown.
type reading struct {
	lost []string // what Markdown can't hold
}

func (r *reading) loses(what string) {
	if !slices.Contains(r.lost, what) {
		r.lost = append(r.lost, what)
	}
}

// toMarkdown is a text of Confluence's as Markdown, and what in it Markdown can't hold. A
// page that is written back from the Markdown has lost that.
func toMarkdown(body string) (markdown string, lost []string, err error) {
	page, err := parsed(body)
	if err != nil {
		return "", nil, err
	}
	r := &reading{}
	markdown = strings.Join(r.blocks(page.children), "\n\n")
	return markdown, r.lost, nil
}

var headings = map[string]int{"h1": 1, "h2": 2, "h3": 3, "h4": 4, "h5": 5, "h6": 6}

// inLine are the elements that stand in a line of text.
var inLine = []string{"", "a", "b", "strong", "i", "em", "u", "s", "del", "code", "br", "span", "sub", "sup", "time", "ac:link", "ac:emoticon", "ac:inline-comment-marker", "small"}

// blocks are the paragraphs, lists and so on of these.
func (r *reading) blocks(all []*element) []string {
	var out []string
	add := func(block string) {
		if block = strings.Trim(block, "\n"); strings.TrimSpace(block) != "" {
			out = append(out, block)
		}
	}
	for i := 0; i < len(all); i++ {
		from := i
		for i < len(all) && slices.Contains(inLine, all[i].name) {
			i++
		}
		if i > from {
			add(strings.TrimSpace(r.line(all[from:i])))
		}
		if i == len(all) {
			break
		}
		e := all[i]
		switch {
		case headings[e.name] > 0:
			add(strings.Repeat("#", headings[e.name]) + " " + strings.TrimSpace(r.line(e.children)))
		case e.name == "ul" || e.name == "ol":
			add(r.list(e))
		case e.name == "ac:task-list":
			add(r.tasks(e))
		case e.name == "blockquote":
			add(indented(strings.Join(r.blocks(e.children), "\n\n"), "> ", "> "))
		case e.name == "pre":
			add(fence("", e.words()))
		case e.name == "hr":
			add("---")
		case e.name == "table":
			add(r.table(e))
		case e.name == "ac:structured-macro":
			add(r.macro(e))
		case e.name == "ac:image":
			r.loses("a picture")
			add("(a picture)")
		case strings.HasPrefix(e.name, "ac:layout"), slices.Contains([]string{"p", "div", "tbody", "ac:rich-text-body", "section"}, e.name):
			if strings.HasPrefix(e.name, "ac:layout") {
				r.loses("the page's layout")
			}
			for _, block := range r.blocks(e.children) {
				add(block)
			}
		default:
			r.loses(e.name)
			for _, block := range r.blocks(e.children) {
				add(block)
			}
		}
	}
	return out
}

// macro is one of Confluence's. Code stays code, and of any other there is what it holds.
func (r *reading) macro(e *element) string {
	name := e.attrs["ac:name"]
	if name == "code" || name == "noformat" {
		language, said := "", ""
		for _, c := range e.children {
			switch {
			case c.name == "ac:parameter" && c.attrs["ac:name"] == "language":
				language = c.words()
			case c.name == "ac:plain-text-body":
				said = c.words()
			}
		}
		return fence(language, said)
	}
	r.loses("the macro " + name)
	out := []string{"(the macro " + name + ")"}
	for _, c := range e.children {
		if c.name == "ac:rich-text-body" {
			out = append(out, r.blocks(c.children)...)
		}
	}
	return strings.Join(out, "\n\n")
}

// fence is a block of code, with a fence that is longer than any in it.
func fence(language, code string) string {
	marks := "```"
	for strings.Contains(code, marks) {
		marks += "`"
	}
	return marks + language + "\n" + strings.Trim(code, "\n") + "\n" + marks
}

// indented puts first before the first line and rest before every other.
func indented(block, first, rest string) string {
	lines := strings.Split(block, "\n")
	for i, line := range lines {
		before := rest
		if i == 0 {
			before = first
		}
		lines[i] = strings.TrimRight(before+line, " ")
	}
	return strings.Join(lines, "\n")
}

func (r *reading) list(e *element) string {
	var out []string
	for _, item := range e.children {
		if item.name != "li" {
			continue
		}
		mark := "- "
		if e.name == "ol" {
			mark = fmt.Sprintf("%d. ", len(out)+1)
		}
		out = append(out, indented(tight(r.blocks(item.children)), mark, strings.Repeat(" ", len(mark))))
	}
	return strings.Join(out, "\n")
}

// tight are an item's blocks, a list in it right under its text.
func tight(blocks []string) string {
	var out strings.Builder
	for i, block := range blocks {
		if i > 0 {
			out.WriteString("\n")
			if !strings.HasPrefix(block, "- ") && !strings.HasPrefix(block, "1. ") {
				out.WriteString("\n")
			}
		}
		out.WriteString(block)
	}
	return out.String()
}

func (r *reading) tasks(e *element) string {
	r.loses("a list of tasks")
	var out []string
	for _, task := range e.children {
		if task.name != "ac:task" {
			continue
		}
		mark, said := "- [ ] ", ""
		for _, c := range task.children {
			switch {
			case c.name == "ac:task-status" && c.words() == "complete":
				mark = "- [x] "
			case c.name == "ac:task-body":
				said = strings.Join(r.blocks(c.children), " ")
			}
		}
		out = append(out, mark+said)
	}
	return strings.Join(out, "\n")
}

// table is one with a line for each row. A cell with more than a line in it has it in one.
func (r *reading) table(e *element) string {
	var lines []string
	var walk func(*element)
	walk = func(in *element) {
		for _, c := range in.children {
			if c.name != "tr" {
				walk(c)
				continue
			}
			var cells []string
			for _, cell := range c.children {
				if cell.name != "td" && cell.name != "th" {
					continue
				}
				if cell.attrs["colspan"] > "1" || cell.attrs["rowspan"] > "1" {
					r.loses("cells of a table that are joined")
				}
				blocks := r.blocks(cell.children)
				if len(blocks) > 1 || strings.Contains(strings.Join(blocks, ""), "\n") {
					r.loses("paragraphs in a cell of a table")
				}
				said := strings.ReplaceAll(strings.Join(blocks, " "), "\n", " ")
				cells = append(cells, strings.ReplaceAll(said, "|", `\|`))
			}
			lines = append(lines, "| "+strings.Join(cells, " | ")+" |")
			if len(lines) == 1 {
				lines = append(lines, "|"+strings.Repeat(" --- |", len(cells)))
			}
		}
	}
	walk(e)
	return strings.Join(lines, "\n")
}

// marks are what stands around a text in Markdown.
var marks = map[string]string{"strong": "**", "b": "**", "em": "*", "i": "*", "s": "~~", "del": "~~"}

// line is a line of text.
func (r *reading) line(all []*element) string {
	var out strings.Builder
	for _, e := range all {
		switch {
		case e.name == "":
			out.WriteString(strings.Join(fields(e.text), " "))
		case marks[e.name] != "":
			if said := r.line(e.children); strings.TrimSpace(said) != "" {
				out.WriteString(marks[e.name] + strings.TrimSpace(said) + marks[e.name])
			}
		case e.name == "code":
			out.WriteString("`" + e.words() + "`")
		case e.name == "br":
			out.WriteString("\\\n")
		case e.name == "a":
			out.WriteString("[" + r.line(e.children) + "](" + e.attrs["href"] + ")")
		case e.name == "time":
			r.loses("a date")
			out.WriteString(e.attrs["datetime"])
		case e.name == "ac:emoticon":
			r.loses("an emoji")
			out.WriteString(e.attrs["ac:emoji-fallback"])
		case e.name == "ac:link":
			out.WriteString(r.link(e))
		default: // what only looks another way, and a place that a comment is on
			if e.name == "ac:inline-comment-marker" {
				r.loses("where a comment stands in the text")
			}
			out.WriteString(r.line(e.children))
		}
	}
	return out.String()
}

// fields are the words of a text, with an empty one at an end that has a space.
func fields(s string) []string {
	words := strings.Fields(s)
	if len(words) == 0 {
		if s == "" {
			return nil
		}
		return []string{"", ""}
	}
	if strings.TrimLeft(s, " \t\r\n") != s {
		words = append([]string{""}, words...)
	}
	if strings.TrimRight(s, " \t\r\n") != s {
		words = append(words, "")
	}
	return words
}

// link is a mention, or a link to another page of the site's by its title.
func (r *reading) link(e *element) string {
	if user := e.find("ri:user"); user != nil {
		return mentionOpens + user.attrs["ri:account-id"] + mentionCloses
	}
	r.loses("a link to another page")
	said := ""
	for _, c := range e.children {
		if strings.HasSuffix(c.name, "link-body") {
			said = strings.TrimSpace(c.words())
		}
	}
	if page := e.find("ri:page"); page != nil {
		title := "“" + page.attrs["ri:content-title"] + "”"
		if said == "" || said == page.attrs["ri:content-title"] {
			return title
		}
		return said + " (" + title + ")"
	}
	return said
}
