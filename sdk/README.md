# The Crewlet module SDK

What the program of a Crewlet module is built on, by us and by anyone else.

| | What it is |
|---|---|
| [`protocol.md`](protocol.md) | What the engine and a program say to each other, for a program in any language |
| [`go/module`](go/module) | The library a program in Go is built on |
| [`go/moduletest`](go/moduletest) | Plays the engine in a program's own tests |

Most of a module is its definition, `module.yaml`, and one that needs nothing else brings no program. A program is for what the definition can't say, such as a tool that takes several requests, each resting on the last. It also plans the calls that an administrator has to allow, and the engine makes them. It sends a person to the app for what only they can do there, and keeps what they come back with. Where the company talks in the app, it reads what was said in a thread. Where the app has the company's code, it says how a pull request stands, and merges it, and it can hand over the files that say what runs where. Where the app keeps the events that nobody took, it has them sent again. The format is being built in [crewlet/crewlet#3722](https://github.com/crewlet/crewlet/issues/3722), so all of this can still change.

One module can hold several products of an app, which a company connects one by one. Each has a definition of its own, and one program answers for all of them.

## In Go

```sh
go get github.com/crewlet/integrations/sdk/go
```

A program is one `main` with a handler for each thing that the definition leaves to it (`by: program`). [`go/module`](go/module/doc.go) begins with an example, and says how to build it to the `module.wasm` that stands beside the definition. [`go/moduletest`](go/moduletest/doc.go) begins with a test of the same.

## Licence

Everything in this folder is under the [Apache License 2.0](LICENSE), unlike the rest of the repository, so a module you build on it can carry any licence you choose.
