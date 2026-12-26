# Contributing

The engine's [contributing guide](https://github.com/crewlet/crewlet/blob/main/CONTRIBUTING.md) holds here too: commit subjects and pull request titles are `type(scope): summary`, and every commit is signed off (`git commit -s`), which certifies the [DCO](DCO) over it.

What this repository adds:

- The scope is the module's folder name (`feat(datadog): …`), `sdk` or `store`.
- One pull request changes one module, the SDK or the store, never two of them.
- What a module cannot do with the SDK is fixed in the SDK or the engine, never around them in the module.
- Tests replay recorded answers. They never call a vendor, and no recording holds a real key, host or name.
