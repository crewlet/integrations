package moduletest

import "testing"

// The engine names a bucket of Amazon S3's by its name, and so may any program that lists one:
// the two are one entry then. Everything else has the vendor's name in its key.
func TestWhoseKeyAnEntryHas(t *testing.T) {
	d := &definition{Name: "rack"}
	for _, of := range []struct {
		kind, key string
		takes     bool
	}{
		{"bucket", "rack/files", true},
		{"bucket", "s3/files", true},
		{"bucket", "desk/files", false},
		{"bucket", "crewlet/objects", false},
		{"queue", "s3/files", false},
		{"host", "addr/192.0.2.7", true},
		{"queue", "addr/192.0.2.7", false},
	} {
		if err := d.takesKey(of.kind, of.key); (err == nil) != of.takes {
			t.Errorf("a %s %s: %v", of.kind, of.key, err)
		}
	}
}
