package growth

import (
	"regexp"
	"sync"
	"time"
)

var dayShape = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`) })

// Days are the first and the last day of a report: start and end where an agent gives them, and
// else those of a named range, which is the last 28 days up to yesterday where it gives none.
// today says what the time is where the days are counted.
func Days(name, start, end string, today time.Time) (string, string, error) {
	ago := func(n int) string { return today.AddDate(0, 0, -n).Format(time.DateOnly) }
	switch {
	case name != "" && start+end != "":
		return "", "", Refuse("Give range, or start and end, and not both.")
	case start+end != "":
		if !dayShape().MatchString(start) || !dayShape().MatchString(end) || end < start {
			return "", "", Refuse("start and end are days such as 2026-01-31, and the end is not before the start.")
		}
		return start, end, nil
	case name == "yesterday":
		return ago(1), ago(1), nil
	case name == "last_7_days":
		return ago(7), ago(1), nil
	case name == "month_to_date":
		return ago(today.Day() - 1), ago(0), nil
	}
	return ago(28), ago(1), nil
}
