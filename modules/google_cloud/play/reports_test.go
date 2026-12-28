package play

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/crewlet/integrations/modules/google_cloud/growth/growthtest"
)

// widely is text as Google writes most of its reports.
func widely(order binary.ByteOrder, text string) string {
	var out bytes.Buffer
	_ = binary.Write(&out, order, utf16.Encode([]rune("\uFEFF"+text)))
	return out.String()
}

func packed(t *testing.T, name, text string) string {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	w, err := z.Create(name)
	if err == nil {
		_, err = w.Write([]byte(text))
	}
	if err == nil {
		err = z.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	return out.String()
}

const installs = "stats/installs/installs_" + shop + "_202611_overview.csv"

// A REPORT IS READ AS A TABLE, however Google wrote it: as UTF-16 in either order, as UTF-8 with a
// mark or without, or in a ZIP file.
func TestAReportIsRead(t *testing.T) {
	table := "Date,Package Name,Note\n2026-11-01," + shop + ",\"Zürich, 😀\"\n2026-11-02," + shop + ",\n"
	want := "Date | Package Name | Note\n2026-11-01 | " + shop + " | Zürich, 😀\n2026-11-02 | " + shop + " | \n"
	e, g := working(t, "administer", shop, games)
	e.Given["apps"], e.Given["reports_buckets"] = []any{shop, games}, []any{files}
	for name, object := range map[string]string{
		"UTF-16, the lower byte first":  widely(binary.LittleEndian, table),
		"UTF-16, the higher byte first": widely(binary.BigEndian, table),
		"UTF-8":                         table,
		"UTF-8 with a mark":             "\uFEFF" + table,
	} {
		g.objects = map[string]string{installs: object}
		said, err := e.Tool("ada", "report", map[string]any{"object": installs})
		if _, rows, _ := strings.Cut(said, "\n"); err != nil || rows != want || !strings.HasPrefix(said, installs+", 2 rows.") {
			t.Errorf("%s: an agent reads %q, %v", name, said, err)
		}
	}
	g.objects = map[string]string{"sales/salesreport_202611.zip": packed(t, "salesreport_202611.csv", table)}
	if said, err := e.Tool("ada", "report", map[string]any{"object": "sales/salesreport_202611.zip"}); err != nil || !strings.Contains(said, want) {
		t.Errorf("a packed one: an agent reads %q, %v", said, err)
	}
	g.objects = map[string]string{"sales/salesreport_202611.zip": packed(t, "readme.txt", table)}
	_, err := e.Tool("ada", "report", map[string]any{"object": "sales/salesreport_202611.zip"})
	growthtest.Refused(t, err, "There is no table")
}

// A LONG REPORT COMES IN PARTS, and no row is left out between them.
func TestALongReportGoesOn(t *testing.T) {
	e, g := working(t, "read", shop)
	e.Given["reports_buckets"] = []any{files}
	table := "Date,Count\n"
	for i := range 950 {
		table += fmt.Sprintf("row-%03d,%s\n", i, strings.Repeat("x", 60))
	}
	g.objects[installs] = table
	seen, from := 0, 0
	for range 10 {
		said, err := e.Tool("ada", "report", map[string]any{"object": installs, "limit": 1000, "from": from})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(said, "Date | Count") {
			t.Fatalf("a part from %d has no columns", from)
		}
		seen += strings.Count(said, "\nrow-")
		_, next, more := strings.Cut(said, "go on with from ")
		if !more {
			break
		}
		if _, err = fmt.Sscanf(next, "%d.", &from); err != nil || from != seen {
			t.Fatalf("after %d rows it goes on with %d, %v", seen, from, err)
		}
	}
	if seen != 950 {
		t.Errorf("an agent has read %d of 950 rows", seen)
	}
	if said, err := e.Tool("ada", "report", map[string]any{"object": installs, "from": 950}); err != nil || !strings.Contains(said, "There is no row 950.") {
		t.Errorf("behind the last row an agent reads %q, %v", said, err)
	}
	g.objects[installs] = strings.Repeat("x", mostReport+1<<20)
	_, err := e.Tool("ada", "report", map[string]any{"object": installs})
	growthtest.Refused(t, err, "has 9.0 MiB, and Crewlet reads up to 8.0 MiB")
}

// WHOSE A REPORT IS SAYS ITS NAME, and an agent neither reads nor is told of one that is not of its
// apps alone. An app's name can begin with a folder's.
func TestWhoseAReportIs(t *testing.T) {
	for object, want := range map[string]string{
		installs: shop,
		"stats/ratings_v2/ratings_v2_" + shop + "_202611_country.csv":                      shop,
		"stats/store_performance/store_performance_com.example.my_app_202611_country.csv":  "com.example.my_app",
		"stats/installs/ratings_" + shop + "_202611_overview.csv":                          "",
		"stats/installs/installs_" + shop + "_202611_overview.csv.bak":                     "",
		"reviews/reviews_" + shop + "_202611.csv":                                          shop,
		"subscriptions/cancellations/freeform_" + shop + ".csv":                            shop,
		"sales/salesreport_202611.zip":                                                     "",
		"earnings/earnings_202611_1.zip":                                                   "",
		"financial-stats/subscriptions/subscriptions_" + shop + "_gold_202611_country.csv": "",
	} {
		if got := appOf(object); got != want {
			t.Errorf("%s is about %q, want %q", object, got, want)
		}
	}

	e, g := working(t, "read", shop)
	e.Given["apps"], e.Given["reports_buckets"] = []any{shop, games}, []any{files}
	for _, object := range []string{installs, strings.ReplaceAll(installs, shop, games), "sales/salesreport_202611.zip"} {
		g.objects[object] = "Date\n"
	}
	said, err := e.Tool("ada", "report", map[string]any{})
	if err != nil || !strings.Contains(said, installs) || strings.Contains(said, games) || strings.Contains(said, "sales") {
		t.Errorf("an agent is told of %q, %v", said, err)
	}
	_, err = e.Tool("ada", "report", map[string]any{"object": "sales/salesreport_202611.zip"})
	growthtest.Refused(t, err, "takes the level administer")
	if len(g.Signed) == 0 || g.Signed[len(g.Signed)-1] != "reader-token" {
		t.Errorf("the bucket is read as %q", g.Signed)
	}

	delete(e.Given, "reader_id")
	_, err = e.Tool("ada", "report", map[string]any{"object": installs})
	growthtest.Refused(t, err, "is not there yet")
	e.Given["reader_id"] = "1"
	g.Refuse["GET storage.googleapis.com/storage/v1/b/"+files+"/o"] = "403 no access"
	_, err = e.Tool("ada", "report", map[string]any{})
	growthtest.Refused(t, err, "Google does not let "+growthtest.Reader+" read this bucket")
	delete(e.Given, "reports_buckets")
	_, err = e.Tool("ada", "report", map[string]any{})
	growthtest.Refused(t, err, "has named no bucket")
}

// AN AGENT IS TOLD OF NO REPORT THAT IT MAY NOT READ, not even by where a list goes on: Google's own
// page token is the name of the last report on the page.
func TestAListOfReportsGoesOn(t *testing.T) {
	e, g := working(t, "read", shop)
	e.Given["apps"], e.Given["reports_buckets"] = []any{shop, games}, []any{files}
	g.page = 25
	want := []string{}
	for i := range 400 {
		month := fmt.Sprintf("_%d%02d_", 2000+i/12, 1+i%12)
		mine := "stats/installs/installs_" + shop + month + "overview.csv"
		g.objects[mine], g.objects[strings.ReplaceAll(mine, shop, games)] = "Date\n", "Date\n"
		want = append(want, mine)
	}
	var got []string
	args := map[string]any{}
	for range 100 {
		said, err := e.Tool("ada", "report", args)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(said, games) || strings.Contains(said, base64.StdEncoding.EncodeToString([]byte("stats"))[:6]) {
			t.Fatalf("an agent is told of %q", said)
		}
		next := ""
		for line := range strings.Lines(said) {
			if name, _, is := strings.Cut(line, " | "); is {
				got = append(got, name)
			} else if _, page, is := strings.Cut(line, "go on with page "); is {
				next = strings.TrimSpace(page)
			}
		}
		if next == "" {
			break
		}
		args = map[string]any{"page": next}
	}
	if !slices.Equal(got, want) {
		t.Errorf("an agent is told of %d reports, want %d: %q", len(got), len(want), got)
	}

	// Nothing of its own for as long as the tool looks.
	g.page = 1
	_, err := e.Tool("ada", "report", map[string]any{})
	growthtest.Refused(t, err, "give a longer prefix")
	said, err := e.Tool("ada", "report", map[string]any{"prefix": "stats/installs/installs_" + shop + "_2001"})
	if err != nil || strings.Count(said, "overview.csv") != 12 {
		t.Errorf("by a prefix an agent is told of %q, %v", said, err)
	}
}

// VITALS ARE ASKED FOR AS GOOGLE TAKES THEM: whole days in Pacific time, and up to the day behind
// the last.
func TestVitalsAreRead(t *testing.T) {
	e, g := working(t, "read", shop)
	g.rows = []any{obj{
		"startTime":  obj{"year": 2026, "month": 11, "day": 3, "hours": 7},
		"dimensions": []any{obj{"dimension": "versionCode", "int64Value": "42"}, obj{"dimension": "deviceModel", "stringValue": "a/b", "valueLabel": "Phone B"}},
		"metrics":    []any{obj{"metric": "distinctUsers", "decimalValue": obj{"value": "120"}}, obj{"metric": "crashRate", "decimalValue": obj{"value": "0.01"}}},
	}}
	args := map[string]any{"app": shop, "metric_set": "crashRate", "metrics": []any{"crashRate", "distinctUsers"}, "dimensions": []any{"deviceModel", "versionCode"}, "start": "2026-11-01", "end": "2026-11-30"}
	said, err := e.Tool("ada", "vitals", args)
	if err != nil || !strings.Contains(said, "day | deviceModel | versionCode | crashRate | distinctUsers\n2026-11-03 | a/b (Phone B) | 42 | 0.01 | 120\n") {
		t.Errorf("an agent reads %q, %v", said, err)
	}
	at := "POST playdeveloperreporting.googleapis.com/v1beta1/apps/" + shop + "/crashRateMetricSet:query"
	when, _ := g.Bodies[at]["timelineSpec"].(obj)
	if got := fmt.Sprint(when); got != "map[aggregationPeriod:DAILY endTime:map[day:1 month:12 timeZone:map[id:America/Los_Angeles] year:2026] startTime:map[day:1 month:11 timeZone:map[id:America/Los_Angeles] year:2026]]" {
		t.Errorf("Google is asked for %s", got)
	}
	if g.Signed[len(g.Signed)-1] != "ada-vitals" {
		t.Errorf("Google is asked as %q", g.Signed)
	}
	if said, err = e.Tool("ada", "vitals", with(args, "hourly", true)); err != nil || !strings.Contains(said, "2026-11-03 07:00 | ") || !strings.Contains(fmt.Sprint(g.Bodies[at]), "HOURLY") {
		t.Errorf("by the hour an agent reads %q, %v", said, err)
	}
	for name, one := range map[string]struct {
		args map[string]any
		says string
	}{
		"a set of nobody's":     {with(args, "metric_set", "revenue"), "metric_set"},
		"hours of days":         {with(with(args, "metric_set", "slowStartRate"), "hourly", true), "by the hour, and no other"},
		"the end first":         {with(args, "start", "2026-12-01"), "the end is not before the start"},
		"no such day":           {with(args, "end", "2026-11-31"), "no day of the calendar"},
		"more than Google has":  {with(args, "limit", 1001), "limit is 1 to 1000"},
		"an app of somebody's":  {with(args, "app", theirs), "is not one of your apps"},
		"a set without metrics": {with(args, "metrics", []any{}), "metrics"},
	} {
		if _, err := e.Tool("ada", "vitals", one.args); err == nil || !strings.Contains(err.Error(), one.says) {
			t.Errorf("%s: %v, want %q", name, err, one.says)
		}
	}
	if _, err = e.Tool("ada", "vitals", map[string]any{"app": shop, "metric_set": "crashRate", "metrics": []any{"crashRate"}}); err != nil {
		t.Errorf("the usual days: %v", err)
	}
}
