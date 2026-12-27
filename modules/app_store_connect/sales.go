package main

import (
	"bufio"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/crewlet/integrations/modules/app_store_connect/apple"
	"github.com/crewlet/integrations/sdk/go/module"
)

// mostReport is how far a report is unzipped. A large app's day in every territory is far
// below it.
const mostReport = 64 << 20

// report is one of Apple's, a gzip of lines with tabs between their columns, read a line at
// a time.
type report struct {
	header string
	line   string
	fields []string
	column map[string]int
	lines  *bufio.Scanner
	left   *io.LimitedReader
}

func openReport(from io.Reader) (*report, error) {
	unzipped, err := gzip.NewReader(from)
	if err != nil {
		return nil, fmt.Errorf("the report is no gzip: %w", err)
	}
	r := &report{column: map[string]int{}, left: &io.LimitedReader{R: unzipped, N: mostReport + 1}}
	r.lines = bufio.NewScanner(r.left)
	r.lines.Buffer(nil, 1<<20)
	if !r.next() {
		return nil, cmp.Or(r.err(), errors.New("the report is empty"))
	}
	r.header = r.line
	for i, name := range r.fields {
		r.column[strings.TrimSpace(name)] = i
	}
	return r, nil
}

// next goes to the next line that has anything.
func (r *report) next() bool {
	for r.lines.Scan() {
		if r.line = strings.TrimRight(r.lines.Text(), "\r"); r.line != "" {
			r.fields = strings.Split(r.line, "\t")
			return true
		}
	}
	return false
}

func (r *report) err() error {
	if r.left.N == 0 {
		return refuse("The report has more than %d MiB. Ask for a shorter time, or for one that says less.", mostReport>>20)
	}
	return r.lines.Err()
}

func (r *report) has(column string) bool { _, there := r.column[column]; return there }

func (r *report) get(column string) string {
	if i, there := r.column[column]; there && i < len(r.fields) {
		return strings.TrimSpace(r.fields[i])
	}
	return ""
}

// sold says which of the agent's apps a row of a sales report is about, and whether it is
// one of them: an app's row has the app's own ID, and one of something sold in it has the
// app's SKU as its parent.
func (d *desk) sold(ctx context.Context, r *report) (func() (string, bool), error) {
	all, err := d.all(ctx, false)
	if err != nil {
		return nil, err
	}
	bySKU := map[string]string{}
	for _, a := range all {
		if a.SKU != "" && slices.Contains(d.scope, a.ID) {
			bySKU[a.SKU] = a.ID
		}
	}
	return func() (string, bool) {
		if parent := r.get(parentColumn); parent != "" {
			app, mine := bySKU[parent]
			return app, mine
		}
		return r.get(itemColumn), slices.Contains(d.scope, r.get(itemColumn))
	}, nil
}

// sale is what the lines of a report are added up by. Money of two currencies is never
// added.
type sale struct{ app, title, territory, kind, currency string }

// sales reads one day's units and proceeds of the agent's apps.
func sales(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		Date string  `json:"date"`
		From float64 `json:"from"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	pacific, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return nil, err
	}
	day := cmp.Or(strings.TrimSpace(a.Date), "yesterday")
	if day == "yesterday" {
		day = q.Now.In(pacific).AddDate(0, 0, -1).Format(time.DateOnly)
	}
	if _, err = time.Parse(time.DateOnly, day); err != nil {
		return nil, refuse("date is a day such as 2026-01-31.")
	}
	vendor := q.Company.Text("vendor_number")
	if vendor == "" {
		return nil, refuse("The connection has no vendor number, which Apple files sales under. An administrator adds it in the connection's settings.")
	}
	op, _ := apple.Find("salesReports_getCollection")
	d := deskOf(ctx, run, q.Agent, q.Now)
	defer d.done(ctx)
	if err = d.may(op); err != nil {
		return nil, err
	}
	if err = d.spare(ctx); err != nil {
		return nil, err
	}
	resp, err := d.open(ctx, op.Path, url.Values{
		"filter[frequency]": {"DAILY"}, "filter[reportType]": {"SALES"}, "filter[reportSubType]": {"SUMMARY"},
		"filter[vendorNumber]": {vendor}, "filter[reportDate]": {day},
	}, apple.Shapes()[op.ID].Accept)
	if f, ok := errors.AsType[*fault](err); ok && f.status == http.StatusNotFound {
		return "Apple has no report of " + day + ". It has one by about 8 a.m. Pacific time the day after, and none of a day without sales.", nil
	}
	if err != nil {
		return nil, told(err)
	}
	defer resp.Body.Close()
	sums, err := d.sums(ctx, resp.Body)
	if err != nil {
		return nil, told(err)
	}
	if len(sums) == 0 {
		return "Your apps sold nothing on " + day + ", Pacific time.", nil
	}
	out := &window{from: max(0, int(a.From))}
	fmt.Fprintln(out, "app\ttitle\tterritory\tkind of product\tunits\tproceeds\tcurrency")
	for _, s := range slices.SortedFunc(maps.Keys(sums), func(a, b sale) int {
		return cmp.Or(cmp.Compare(a.app, b.app), cmp.Compare(a.title, b.title), cmp.Compare(a.territory, b.territory),
			cmp.Compare(a.kind, b.kind), cmp.Compare(a.currency, b.currency))
	}) {
		fmt.Fprintln(out, strings.Join([]string{s.app, s.title, s.territory, s.kind, strconv.FormatInt(sums[s].units, 10),
			money(sums[s].micros), s.currency}, "\t"))
	}
	return out.after("Sales of "+day+", Pacific time", ""), nil
}

type sum struct{ units, micros int64 }

func (d *desk) sums(ctx context.Context, from io.Reader) (map[sale]*sum, error) {
	r, err := openReport(from)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{itemColumn, parentColumn, "Title", "Country Code", "Product Type Identifier", "Units",
		"Developer Proceeds", "Currency of Proceeds"} {
		if !r.has(name) {
			return nil, fmt.Errorf("the sales report has no column %q", name)
		}
	}
	whose, err := d.sold(ctx, r)
	if err != nil {
		return nil, err
	}
	sums := map[sale]*sum{}
	for r.next() {
		app, mine := whose()
		if !mine {
			continue
		}
		units, err := strconv.ParseInt(r.get("Units"), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("a line of the sales report has the units %q", r.get("Units"))
		}
		each, err := micros(r.get("Developer Proceeds"))
		if err != nil {
			return nil, err
		}
		of := sale{app, inLine(r.get("Title"), 100), r.get("Country Code"), r.get("Product Type Identifier"), r.get("Currency of Proceeds")}
		if sums[of] == nil {
			sums[of] = &sum{}
		}
		sums[of].units += units
		sums[of].micros += units * each
	}
	return sums, r.err()
}

// micros reads an amount such as "-0.70" in millionths, for no fraction of money may be lost
// in a float.
func micros(text string) (int64, error) {
	whole, part, _ := strings.Cut(strings.TrimPrefix(text, "-"), ".")
	n, err := strconv.ParseInt(whole+(part + "000000")[:6], 10, 64)
	if err != nil || n < 0 || len(part) > 6 || whole == "" {
		return 0, fmt.Errorf("a line of the sales report has the proceeds %q", text)
	}
	if strings.HasPrefix(text, "-") {
		n = -n
	}
	return n, nil
}

// money writes what micros reads.
func money(micros int64) string {
	sign := ""
	if micros < 0 {
		sign, micros = "-", -micros
	}
	return sign + strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%d.%06d", micros/1e6, micros%1e6), "0"), ".")
}
