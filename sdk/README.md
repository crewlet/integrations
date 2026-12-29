# The Crewlet module SDK

What the program of a Crewlet module is built on, by us and by anyone else.

| | What it is |
|---|---|
| [`protocol.md`](protocol.md) | What the engine and a program say to each other, for a program in any language |
| [`go/module`](go/module) | The library a program in Go is built on |
| [`go/moduletest`](go/moduletest) | Plays the engine in a program's own tests |
| [`examples`](examples) | A small module in TypeScript and one in Python, without a library |

Most of a module is its definition, `module.yaml`, and one that needs nothing else brings no program. A program is for what the definition can't say, such as a tool that takes several requests, each resting on the last. It also plans the calls that an administrator has to allow, and the engine makes them. It sends a person to the app for what only they can do there, and keeps what they come back with. Where the company talks in the app, it reads what was said in a thread. Where the app has the company's code, it says how a pull request stands, and merges it, and it can hand over the files that say what runs where. Where the app keeps the events that nobody took, it has them sent again.

[Writing an integration](https://github.com/crewlet/crewlet/blob/main/docs/guides/writing-an-integration.md) is the guide to all of it, and [the reference](https://github.com/crewlet/crewlet/blob/main/docs/reference/module-format.md) has every key of `module.yaml`. No release of Crewlet has modules yet, so the format can still change.

One module can hold several products of an app, which a company connects one by one. Each has a definition of its own, and one program answers for all of them.

## In Go

```sh
go get github.com/crewlet/integrations/sdk/go
```

A program is one `main` with a handler for each thing that the definition leaves to it (`by: program`). [`go/module`](go/module/doc.go) begins with an example, and says how to build it to the `module.wasm` that stands beside the definition. [`go/moduletest`](go/moduletest/doc.go) begins with a test of the same.

## In another language

Any language will do that compiles to a WebAssembly command for WASI preview 1 (`wasm32-wasip1`). There is a library for Go alone. A program in another speaks [the protocol](protocol.md) itself, and both examples show how little that takes:

| | Built by | The program | One run |
|---|---|---|---|
| [TypeScript](examples/typescript) | [Javy](https://github.com/bytecodealliance/javy), after `esbuild` | 1.4 MB | 13 ms |
| [Python](examples/python) | [py2wasm](https://pypi.org/project/py2wasm/), with Python 3.11 | 27 MB | 40 ms |

A run is one call of `find_person` that reads 200 KB in two requests, on a server with a warm program and without the time the app takes. The first one after a start takes longer.

To begin with one, copy its folder, write your `module.yaml`, and run `./build.sh`. The test kit plays a `module.wasm` from any language: [`go/wasmtest`](go/wasmtest/examples_test.go) has it play these two. Have the stand-in for the app hold its answers until it has all the requests that go out side by side: one that answers at once hides a program that has more open than the [32 there may be](protocol.md#bounds).

What the definition does without the program, such as whom an event wakes, `crewlet module try` shows from the folder alone.

## Licence

Everything in this folder is under the [Apache License 2.0](LICENSE), unlike the rest of the repository, so a module you build on it can carry any licence you choose.
