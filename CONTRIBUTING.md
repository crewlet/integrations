# Contributing

The engine's [contributing guide](https://github.com/crewlet/crewlet/blob/main/CONTRIBUTING.md) holds here too: commit subjects and pull request titles are `type(scope): summary`, and every commit is signed off (`git commit -s`), which certifies the [DCO](DCO) over it.

What this repository adds:

- The scope is the module's folder name (`feat(datadog): …`), `sdk` or `store`.
- One pull request changes one module, the SDK or the store, never two of them.
- What a module cannot do with the SDK is fixed in the SDK or the engine, never around them in the module.
- Tests replay recorded answers. They never call a vendor, and no recording holds a real key, host or name.

## Releasing a module

1. **Raise `version` in its `module.yaml`** with every change to what its package holds: the definition, the program, the README, the logo and the licence. A published version keeps its bytes for good, so the checks refuse a change without a new one.
2. **Merge.** `main` publishes the package that was checked to `ghcr.io/crewlet/integrations/<name>`.
3. **List it** in [`store/`](store/README.md) with a second pull request. The run on `main` prints the lines to add.

To build and check one on your machine, with Go and Docker:

```sh
cd modules/<name>
go test ./...
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags="-s -w" -o module.wasm .
cd ../..
scripts/crewlet.sh module pack modules/<name>
```
