package meta

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// AN OPERATION WITHOUT A CLASS, A METHOD OR A PLACE FOR ITS ID would be made as something it is not.
func TestEveryOperationIsWhole(t *testing.T) {
	seen := map[string]bool{}
	for _, o := range Operations() {
		if seen[o.ID] {
			t.Errorf("%s is there twice", o.ID)
		}
		seen[o.ID] = true
		// App events are the one call that takes no permission: whoever has the app may send them.
		if o.Class == 0 || o.About == "" || !strings.HasPrefix(o.Path, "/") ||
			o.Class != Never && (strings.Count(o.Path, "{") > 1 || len(o.Permissions) == 0 && o.ID != "application.activities.create") {
			t.Errorf("%+v is not whole", o)
		}
		if !slices.Contains([]string{"GET", "HEAD", "POST", "PUT", "DELETE"}, o.Method) {
			t.Errorf("%s has the method %s", o.ID, o.Method)
		}
		if (o.Class == Never) != (o.Why != "") {
			t.Errorf("%s has the class %d and the reason %q", o.ID, o.Class, o.Why)
		}
		if (o.Method == "GET" || o.Method == "HEAD") && o.Class != Read && o.Class != Never || o.Method == "DELETE" && o.Class == Read {
			t.Errorf("%s %s has the class %d", o.Method, o.ID, o.Class)
		}
		for _, task := range o.Tasks {
			if Tasks[task] == "" {
				t.Errorf("%s takes the task %s, which has no name", o.ID, task)
			}
		}
	}
	if len(seen) != 985 {
		t.Errorf("the table has %d operations", len(seen))
	}
}

// Reads that are made with a POST change nothing, and the definition names each of them so.
func TestTheReadsThatPost(t *testing.T) {
	var got []string
	for _, o := range Operations() {
		if o.Class == Read && o.Method == "POST" {
			got = append(got, o.Path[strings.LastIndexByte(o.Path, '/')+1:])
		}
	}
	slices.Sort(got)
	if want := []string{"adnetworkanalytics", "error_report", "insights", "insights", "insights", "insights", "preview", "value_rule_set_translation"}; !slices.Equal(got, want) {
		t.Errorf("they are %q", got)
	}
}

// A rule of an operation that is not in the table, or that only reads, holds nothing.
func TestTheRulesAreOfOperationsThatAreThere(t *testing.T) {
	for id := range maps.Keys(rulesOf) {
		if o, ok := Find(id); !ok || o.Class == Read || o.Class == Never {
			t.Errorf("%s has rules, and is %+v", id, o)
		}
		seen := map[string]bool{}
		for _, r := range rulesOf[id] {
			if seen[r.Field] || r.Class == 0 {
				t.Errorf("%s has the rule %+v", id, r)
			}
			seen[r.Field] = true
		}
	}
	for id := range eased {
		if o, ok := Find(id); !ok || o.Class <= Operate || o.Class == Never {
			t.Errorf("%s comes to less, and is %+v", id, o)
		}
	}
}

func TestAPathHasItsID(t *testing.T) {
	for id, want := range map[string]string{
		"campaign.update": "/v27.0/12", "campaign.copies.update": "/v27.0/12/copies", "ad_account.campaigns.create": "/v27.0/act_12/campaigns",
		"root.integrity_appeals_ads.create": "/v27.0/integrity/appeals/ads",
	} {
		if o, _ := Find(id); o.At("12") != want {
			t.Errorf("%s is at %s", id, o.At("12"))
		}
	}
}
