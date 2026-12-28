// The program of the module for Google: Google Cloud itself, and each of the products that rest
// on its sign-in.
package main

import (
	"github.com/crewlet/integrations/modules/google_cloud/cloud"
	"github.com/crewlet/integrations/sdk/go/module"
)

func main() { module.Serve(cloud.Program()) }
