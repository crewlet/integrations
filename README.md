# Crewlet integrations

The apps [Crewlet](https://github.com/crewlet/crewlet) works with, as modules a company installs: what an app needs to be set up, how it wakes an agent, and which tools it gives them.

## Install one

In Crewlet's dashboard, open **Company › Integrations › Add integration › Add one from an address or a file**, and give the module's address:

```
ghcr.io/crewlet/integrations/<name>:<version>
```

The name is its folder's in [`modules/`](modules), and the version stands in its `module.yaml`. Crewlet shows what the module asks for before it is installed.

- **Read the module's README first.** It says what your agents can do and what you do at the app. Where nobody has tried the module with a real account yet, it says so.
- **No release of Crewlet has modules yet.** They work with its `main`, and the format can still change.
- **Some apps are still part of the engine too.** Crewlet refuses their modules until its own integration is gone, which happens one by one ([crewlet/crewlet#3722](https://github.com/crewlet/crewlet/issues/3722)). Today these are Apple Ads, Atlassian, Google, Meta Ads and Slack.

## Write one

Anyone can. [Writing an integration](https://github.com/crewlet/crewlet/blob/main/docs/guides/writing-an-integration.md) goes from an empty folder to a published module, and [the reference](https://github.com/crewlet/crewlet/blob/main/docs/reference/module-format.md) has every key of `module.yaml`. You don't need this repository for it, only the SDK.

## What is here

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
