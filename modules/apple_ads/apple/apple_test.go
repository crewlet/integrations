package apple

import (
	"slices"
	"strings"
	"testing"
)

// Where no two operations differ in the method and the path, a request says which one it is.
func TestTheTableIsWhole(t *testing.T) {
	seen := map[string]bool{}
	for _, o := range Operations() {
		if seen[o.ID] || seen[o.Method+" "+o.Path] {
			t.Errorf("%s stands there twice", o.ID)
		}
		seen[o.ID], seen[o.Method+" "+o.Path] = true, true
		if !strings.HasPrefix(o.Path, "/v1/") || strings.Count(o.Path, "{") > 1 || len(o.Roles) == 0 {
			t.Errorf("%s is %+v", o.ID, o)
		}
		if o.Method == "GET" && o.Class != Read || o.Method == "PUT" && o.Class == Read {
			t.Errorf("%s is a %s of the class %d", o.ID, o.Method, o.Class)
		}
		if o.Final() && o.Class != Admin {
			t.Errorf("%s can't be undone, and is of the class %d", o.ID, o.Class)
		}
		if o.Updates() && (o.Class < Spend || len(o.One().Fields) == 0 || o.One().Class > o.Class) {
			t.Errorf("%s changes several things at once, is of the class %d, and one of them is changed by %+v", o.ID, o.Class, o.One())
		}
		if o.Class != Read && slices.Contains(o.Roles, RoleAccountReadOnly) {
			t.Errorf("a role that only reads may make %s", o.ID)
		}
	}
}
