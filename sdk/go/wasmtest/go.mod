// The library as programs run it. It is a module of its own, so that whoever builds on the
// SDK need not fetch a WebAssembly runtime.
module github.com/crewlet/integrations/sdk/go/wasmtest

go 1.27.0

require (
	github.com/crewlet/integrations/sdk/go v0.0.0
	github.com/tetratelabs/wazero v1.12.0
)

require (
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	golang.org/x/sys v0.44.0 // indirect
)

replace github.com/crewlet/integrations/sdk/go => ../
