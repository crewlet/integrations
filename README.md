# Crewlet integrations

The apps [Crewlet](https://github.com/crewlet/crewlet) works with, as modules a company installs: what an app needs to be set up, how it wakes an agent, and which tools it gives them.

**Nothing here can be installed yet.** The module format is being built in [crewlet/crewlet#3722](https://github.com/crewlet/crewlet/issues/3722). Until it is, Crewlet's integrations are part of the engine, and each one moves here once its module passes the tests the engine holds it to.

| Folder | What it is for |
|---|---|
| `sdk/` | What a module is built on, by us and by anyone else: the protocol, a Go library and a test kit |
| `modules/` | The project's own modules, one folder each |
| [`store/`](store/README.md) | The list of modules the dashboard offers, and how one gets into it |

## What every module here is held to

- It stands alone: its own folder, version and release, and no code from another module.
- It is built on a released version of the SDK, never on the copy in `sdk/`. A change to the format reaches our modules the way it reaches everyone's.
- It reaches the store through the steps any other author's module takes.

## Licence

The modules and everything else here are under the [Elastic License 2.0](LICENSE), as the engine is. The SDK is under the [Apache License 2.0](sdk/LICENSE), so a module you build on it can carry any licence you choose.
