package play

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const (
	// mostReport is how large a report is read, which is as much as the engine hands over of an
	// answer. mostUnpacked is how much comes out of one that is packed, which is read row by row.
	mostReport   = 8 << 20
	mostUnpacked = 256 << 20

	// mostPages is how many pages of 1000 names one answer looks through, which takes Google some
	// seconds of the minute that a tool has. mostName is the longest name that Google gives one.
	mostPages = 20
	mostName  = 1024
)

var (
	statistics = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^stats/([a-z0-9_]+)/([^/]+)_[0-9]{6}_[a-z0-9_]+\.csv$`)
	})
	ofReviews     = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^reviews/reviews_([^/]+)_[0-9]{6}\.csv$`) })
	cancellations = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^subscriptions/cancellations/freeform_([^/]+)\.csv$`)
	})
)

// appOf is the app that a report is about, by the report's name, and empty for one about the whole
// developer account.
func appOf(object string) string {
	name := ""
	if m := statistics().FindStringSubmatch(object); m != nil {
		// Each folder's files begin with its own name, which can have a _ as an app's can.
		if of, is := strings.CutPrefix(m[2], m[1]+"_"); is {
			name = of
		}
	} else if m := ofReviews().FindStringSubmatch(object); m != nil {
		name = m[1]
	} else if m := cancellations().FindStringSubmatch(object); m != nil {
		name = m[1]
	}
	if !isPackage(name) {
		return ""
	}
	return name
}

// object refuses a report that is not of the agent's apps alone.
func (h holder) object(name string) error {
	if app := appOf(name); app != "" {
		return h.app(app)
	}
	what := growth.Line(name, 200) + " is about the whole developer account"
	if h.level != "administer" {
		return growth.Refuse("%s, and takes the level administer.", what)
	}
	return h.all(what)
}

// readable refuses to look in a bucket while the company's reader is not there.
func readable(q module.Question) error {
	if !q.Company.Has(growth.ReaderID) {
		return growth.Refuse("The account that reads reports for the company is not there yet. An administrator tests the connection of Google Play, which makes it.")
	}
	return nil
}

// unread is an error of a bucket as an agent reads it: nothing that it could change by itself.
func unread(err error, q module.Question) error {
	if growth.Came(err, module.OutcomeForbidden) || growth.Came(err, module.OutcomeRefused) {
		return &module.Refused{Said: "Google does not let " + growth.Reader(q) + " read this bucket",
			Remedy: "A person invites it in Play Console with View app information and download bulk reports, and for sales with View financial data"}
	}
	return growth.ToldAnyone(err, catalog.At)
}

// report lists the monthly reports of a bucket, or reads one.
func report(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
	var a struct {
		Bucket string  `json:"bucket"`
		Prefix string  `json:"prefix"`
		Object string  `json:"object"`
		Limit  float64 `json:"limit"`
		From   float64 `json:"from"`
		Page   string  `json:"page"`
	}
	if err := json.Unmarshal(q.Args, &a); err != nil {
		return nil, err
	}
	h := held(q.Question, q.Agent)
	if a.Bucket == "" && len(h.buckets) == 1 {
		a.Bucket = h.buckets[0]
	}
	limit, from := int(a.Limit), int(a.From)
	switch {
	case len(h.buckets) == 0:
		return nil, growth.Refuse("The company has named no bucket with reports. A person does, under Reports buckets in the settings of Google Play.")
	case a.Bucket == "":
		return nil, growth.Refuse("Say in bucket which one: %s.", strings.Join(h.buckets, ", "))
	case limit == 0:
		limit = usualRows
	case limit < 0 || limit > mostRows || from < 0:
		return nil, growth.Refuse("limit is 1 to %d, and from is not below 0.", mostRows)
	}
	if err := readable(q.Question); err != nil {
		return nil, err
	}
	c := run.HTTP(asBucket)
	if a.Object == "" {
		return h.objects(ctx, c, q.Question, a.Bucket, a.Prefix, a.Page)
	}
	call, err := catalog.New("storage.objects.get", map[string]string{"bucket": a.Bucket, "object": a.Object}, nil, nil)
	if call, _, err = h.made(call, err); err != nil {
		return nil, err
	}
	var is struct {
		Size json.Number `json:"size"`
	}
	if err = growth.Make(ctx, c, call, &is); err != nil {
		return nil, unread(err, q.Question)
	}
	if n, _ := is.Size.Int64(); n > mostReport {
		return nil, growth.Refuse("This report has %s, and Crewlet reads up to %s. A person can download it in Play Console.", size(n), size(mostReport))
	}
	raw, err := download(ctx, c, call.URL()+"?alt=media")
	if err != nil {
		return nil, unread(err, q.Question)
	}
	text, err := unpacked(a.Object, raw)
	if err != nil {
		return nil, err
	}
	return rows(a.Object, text, from, limit)
}

// objects lists the reports that the agent may read, from the one behind page on.
//
// GOOGLE'S PAGE TOKEN IS NOT HANDED ON: it is the name of the last report that Google came to, which
// can be one of another app. So the program follows the pages by itself, and page is a name.
func (h holder) objects(ctx context.Context, c *http.Client, q module.Question, bucket, prefix, page string) (any, error) {
	query := url.Values{"maxResults": {"1000"}, "fields": {"items(name,size,updated),nextPageToken"}}
	for name, v := range map[string]string{"prefix": prefix, "startOffset": page} {
		if v != "" {
			query.Set(name, v)
		}
	}
	var out strings.Builder
	last := ""
	for range mostPages {
		call, err := catalog.New("storage.objects.list", map[string]string{"bucket": bucket}, query, nil)
		if call, _, err = h.made(call, err); err != nil {
			return nil, err
		}
		var got struct {
			Items []struct {
				Name    string      `json:"name"`
				Size    json.Number `json:"size"`
				Updated string      `json:"updated"`
			} `json:"items"`
			Next string `json:"nextPageToken"`
		}
		if err = growth.Make(ctx, c, call, &got); err != nil {
			return nil, unread(err, q)
		}
		for _, one := range got.Items {
			if one.Name == page || h.object(one.Name) != nil {
				continue
			}
			line := fmt.Sprintf("%s | %s bytes | %s\n", growth.Line(one.Name, mostName), one.Size, growth.Line(one.Updated, 40))
			if last != "" && out.Len()+len(line) > mostText {
				return out.String() + "There are more: go on with page " + last + "\n", nil
			}
			out.WriteString(line)
			last = growth.Line(one.Name, mostName)
		}
		switch {
		case got.Next == "" && last == "":
			return "None of these reports is one that you may read.\n", nil
		case got.Next == "":
			return out.String(), nil
		}
		query.Set("pageToken", got.Next)
	}
	if last == "" {
		return nil, growth.Refuse("Crewlet looked at %d reports, and you may read none of them. There are more: give a longer prefix, such as stats/installs/installs_com.example.app_2026.", mostPages*1000)
	}
	return out.String() + "There can be more: go on with page " + last + "\n", nil
}

// download is an object as it is, which is no JSON.
func download(ctx context.Context, c *http.Client, at string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if outcome := module.OutcomeOf(resp); outcome != module.OutcomeYes {
		said, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
		return nil, &growth.Fault{Op: "GET " + req.URL.Host + req.URL.Path, Status: resp.StatusCode, Outcome: outcome, Said: growth.Line(string(said), 200)}
	}
	return io.ReadAll(resp.Body) // of which the engine hands over no more than mostReport
}

// unpacked is a report's text, out of the ZIP file that Google packs some of them in.
func unpacked(object string, raw []byte) (io.Reader, error) {
	if !strings.HasSuffix(object, ".zip") {
		return plainText(bytes.NewReader(raw)), nil
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("opening the report %s: %w", object, err)
	}
	for _, f := range z.File {
		if strings.HasSuffix(f.Name, ".csv") {
			content, err := f.Open()
			if err != nil {
				return nil, fmt.Errorf("opening the report %s: %w", object, err)
			}
			return plainText(&bounded{from: content, left: mostUnpacked}), nil
		}
	}
	return nil, growth.Refuse("There is no table in %s.", growth.Line(object, 200))
}

// bounded reads no more than what is left, and says where there is more.
type bounded struct {
	from io.Reader
	left int
}

func (b *bounded) Read(p []byte) (int, error) {
	if b.left <= 0 {
		return 0, growth.Refuse("This report has more than %s once it is unpacked, and Crewlet reads no more. A person can download it in Play Console.", size(mostUnpacked))
	}
	n, err := b.from.Read(p[:min(len(p), b.left)])
	b.left -= n
	return n, err
}

// plainText reads a report as UTF-8. Google writes most of them as UTF-16.
func plainText(from io.Reader) io.Reader {
	in := bufio.NewReader(from)
	switch mark, _ := in.Peek(3); {
	case bytes.HasPrefix(mark, []byte{0xFF, 0xFE}):
		return &wide{from: in, low: 0}
	case bytes.HasPrefix(mark, []byte{0xFE, 0xFF}):
		return &wide{from: in, low: 1}
	case bytes.Equal(mark, []byte{0xEF, 0xBB, 0xBF}):
		_, _ = in.Discard(3)
	}
	return in
}

// wide reads UTF-16, whose lower byte is the first of two or the second.
type wide struct {
	from  *bufio.Reader
	low   int
	begun bool
	kept  []byte
}

func (w *wide) unit() (rune, error) {
	var two [2]byte
	if _, err := io.ReadFull(w.from, two[:]); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			err = io.EOF
		}
		return 0, err
	}
	return rune(two[w.low]) | rune(two[1-w.low])<<8, nil
}

func (w *wide) Read(p []byte) (int, error) {
	for len(w.kept) < len(p) {
		r, err := w.unit()
		if err == nil && utf16.IsSurrogate(r) {
			var second rune
			if second, err = w.unit(); err == nil {
				r = utf16.DecodeRune(r, second)
			}
		}
		if err != nil {
			if len(w.kept) == 0 {
				return 0, err
			}
			break
		}
		if !w.begun { // the mark of the order of its bytes
			w.begun = true
			continue
		}
		w.kept = utf8.AppendRune(w.kept, r)
	}
	n := copy(p, w.kept)
	w.kept = append(w.kept[:0], w.kept[n:]...)
	return n, nil
}

// rows are some of a report's, below its columns, and how many there are.
func rows(object string, text io.Reader, from, limit int) (string, error) {
	r := csv.NewReader(text)
	r.FieldsPerRecord, r.LazyQuotes, r.ReuseRecord = -1, true, true
	var out strings.Builder
	var total, next int
	for i := -1; ; i++ {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			total = max(i, 0)
			break
		}
		if refused, is := errors.AsType[*module.Refused](err); is {
			return "", refused
		}
		if err != nil {
			return "", fmt.Errorf("reading the report %s: %w", object, err)
		}
		if i >= 0 && i < from || next > 0 {
			continue
		}
		cells := make([]string, len(row))
		for j, cell := range row {
			cells[j] = growth.Line(cell, 400)
		}
		line := strings.Join(cells, " | ") + "\n"
		if i-from >= limit || i > from && out.Len()+len(line) > mostText {
			next = i
			continue
		}
		out.WriteString(line)
	}
	head := fmt.Sprintf("%s, %d rows. Google writes a day's numbers some days later.\n", growth.Line(object, 200), total)
	switch {
	case from > 0 && from >= total:
		return head + fmt.Sprintf("There is no row %d.\n", from), nil
	case next > 0:
		fmt.Fprintf(&out, "There are more rows: go on with from %d.\n", next)
	}
	return head + out.String(), nil
}
