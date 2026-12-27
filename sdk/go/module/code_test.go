package module_test

import (
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

// A FILE IS ASKED FOR BY ITS NAME, wherever it is and however that is written.
func TestWhichFilesAreAskedFor(t *testing.T) {
	q := module.CodeFilesQuestion{Names: []string{"Dockerfile", "*.tf", "requirements*.txt", "[half"}}
	for file, is := range map[string]bool{
		"Dockerfile": true, "web/dockerfile": true, "infra/eu/Main.TF": true, "requirements-dev.txt": true,
		"Dockerfile/readme.md": false, "main.tf.md": false, "docs/Dockerfiles": false, "[half": false, "": false,
	} {
		if q.Wants(file) != is {
			t.Errorf("%q is asked for: %v", file, !is)
		}
	}
}
