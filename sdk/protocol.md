# The program protocol

What the engine and a module's program say to each other, in version 1. With this page you can write a program in any language that compiles to WebAssembly. In Go you need none of it: the [library](go/module) speaks the protocol for you.

- [How a program runs](#how-a-program-runs)
- [The conversation](#the-conversation)
- [Requests](#requests)
- [Answers from the vendor](#answers-from-the-vendor)
- [The memory](#the-memory)
- [The end of a run](#the-end-of-a-run)
- [Bounds](#bounds)
- [Questions](#questions)

## How a program runs

A program is a WebAssembly command for WASI preview 1, the file `module.wasm` beside the definition. The definition names the version of the protocol, and says `by: program` wherever the engine is to ask the program:

```yaml
program:
  protocol: 1

tools:
  find_person:
    about: Find somebody by a part of their name.
    args: {name: {about: A part of the name.}}
    by: program
    writes: false
```

The engine starts the program for one question and ends it after its answer. The next question meets a new start, so nothing is left in a variable.

A program has its standard input and output, a clock and random numbers. It has no file, no socket, no argument and no environment variable, and nobody hands it a secret. What it writes to standard error is for people: the node's log shows it where a run fails.

It may hold 64 MiB of memory, and compute for ten seconds. The time it waits for the engine is not counted.

## The conversation

Both sides write lines of JSON: one object, in UTF-8, ended by `\n`. The engine begins with the question, and the program ends with its answer:

```
engine   {"protocol":1,"question":{"do":"tool","tool":"find_person","args":{"name":"ana"},…}}
program  {"call":1,"send":{"method":"GET","url":"https://api.example.com/v1/people?page=1","as":"company"}}
program  {"call":2,"send":{"method":"GET","url":"https://api.example.com/v1/people?page=2","as":"company"}}
engine   {"result":2,"status":200,"outcome":"yes","headers":{"content-type":"application/json"},"body":"[]"}
engine   {"result":1,"status":200,"outcome":"yes","headers":{"content-type":"application/json"},"body":"[{\"name\":\"Ana Torres\"}]"}
program  {"answer":{"output":"Ana Torres"}}
```

In between, the program writes any of these:

| Line | What it asks for |
|---|---|
| `{"call":1,"send":{…}}` | Send a [request](#requests) |
| `{"call":2,"more":1}` | The next piece of the answer to call 1 |
| `{"call":3,"read":"zones"}` | Read a key of the [memory](#the-memory) |
| `{"call":4,"write":{"key":"zones","value":[7]}}` | Write one. `null` clears it |
| `{"close":1}` | Nothing. The program does not want call 1, a `send`, any more, or the rest of its answer |
| `{"log":"read 7 zones","level":"info"}` | Nothing. A line for the node's log: `debug`, `info` (also where `level` is left out), `warn` or `error` |

**Each call has a number of the program's choice**, a whole number from 0, and gets one line back with the number in `result`. The lines come in the order in which things are done. So a program can write several calls and then read: it needs no threads.

A number is free again once the call is over: when its result has been read, and where that said `"more":true`, when the rest has been read or closed.

**What did not work** has a sentence in place of its result:

- `{"result":1,"refused":"…"}`: the engine did not do it, and asking again changes nothing. The request is wrong, or the definition is.
- `{"result":1,"failed":"…"}`: it did not work out this time. With `"unsure":true`, the request may have changed something at the vendor all the same, so look there before you ask again.

**What a program does not know it passes over**: a later engine may add keys to its lines. The other way round nothing is passed over. A key that the engine does not know breaks the protocol, since the program asks for something that would not be done.

**Read only what is owed to you.** A program that waits for its input while none of its calls is open waits for ever, and the engine ends the run. To wait for a result and for a time of your own at once, set standard input to not block (`fd_fdstat_set_flags`) and let `poll_oneoff` wait for both.

## Requests

```json
{"method": "POST", "url": "https://api.example.com/v1/keys?for=ada", "as": "company",
 "headers": {"content-type": "application/json"},
 "body": ["{\"name\":\"ada\"}"],
 "keeps": {"agent.token": "result.value"}}
```

| Key | What it holds |
|---|---|
| `method` | `GET`, `HEAD`, `POST`, `PUT`, `PATCH` or `DELETE` |
| `url` | The whole address with its query. Its host must be one of the definition's `hosts` |
| `as` | Who signs it: a name under the definition's `auth`, or `nobody` |
| `agent` | The handle of the agent whose own credential signs it, or is kept. Leave it out where the question is about one agent |
| `headers` | Each header once, as one text |
| `body` | A list of pieces, sent one after another. A piece is a text, or `{"bytes":"…"}` with base64 |
| `keeps` | What of the answer the engine is to keep |

**The engine signs the request**, and a program is refused what the auth or the engine writes itself: a header, a query parameter or a field of the body that the auth adds, and `Host`, `User-Agent`, `Accept-Encoding`, `Content-Length` and the other headers of the connection. An auth that adds to a body needs one to add to: a form, or a JSON object. An empty body counts as either.

**A question that only looks may send only what reads.** `GET` and `HEAD` do. For any other request that changes nothing, such as a search by `POST`, the definition says so:

```yaml
program:
  protocol: 1
  reads:
    - {post: "https://api.example.com/v1/*/search"}
    - {post: https://api.example.com/graphql, when: {json.operationName: [People, Teams]}}
```

A `*` is one part of the path. `when` looks into the request: `query.name`, `json.` and a path, or `form.name`. A field that is there twice matches nothing.

**A credential that a request brings is kept before the program reads the answer.** `keeps` names the place in full, `company.` or `agent.` and the name under the definition's `keeps`, which says `by: program` there. Beside it stands the path to the value in the answer. The program reads `[withheld]` in a secret's place, and its later requests are signed with the new value already.

A vendor's no keeps nothing. A yes keeps all of the request's values or none of them, and then the result has `"unkept":"…"`, which says why. The credential exists at the vendor by then, so take it back there.

## Answers from the vendor

```json
{"result": 1, "status": 200, "outcome": "yes", "headers": {"link": "<…>; rel=\"next\""}, "body": "…", "more": true}
```

| Key | What it holds |
|---|---|
| `status` | The status, whatever it is. A no of the vendor's is a result like any other |
| `outcome` | What the definition's `answers` make of it: `yes`, `refused` (the credential is not good), `forbidden` (it may not do this), `gone`, `busy`, `down` or `wrong` |
| `headers` | Lower-case names, each once, with several values joined by `, `. Cookies are left out |
| `body` or `bytes` | The body's first piece: a text, or base64 where it is none. Neither is there for an empty one |
| `more` | Whether there is more to ask for |
| `unkept` | Why nothing was kept of what the request asked to keep |

**No answer shows a secret that the engine holds** for the company, or for an agent the question is about. Where the vendor repeats one, the program reads `[withheld]`.

The engine waits where the vendor asks it to, and tries again what only reads, before a program hears `busy` or `down`. It follows a redirect to the same host, and to another one without the credential and only for a `GET` or a `HEAD`. Any other redirect is the answer.

A piece is 64 KiB at the most and cuts no character in two. Ask for the next one with `more`, one at a time. An answer that is not read to its end holds its place among the open calls, so close what you are done with.

## The memory

A connection has a small memory, so that a program need not ask the vendor twice for the same thing. **Nothing may rest on it.** It is in one node's memory, and it is gone when the node restarts, and when anything changes of what the company gave. What was learnt with one agent's credential goes under a key that names that credential, since the engine does not clear it for an agent.

While a person tries a form that is not saved yet, the program has an empty memory of its own.

## The end of a run

The last line is one of two:

- `{"answer":{…}}`, in the shape the question asks for. Whatever the question, `{"answer":{"refused":{"said":"…","remedy":"…","url":"…"}}}` says that a person has to do something first: what is wrong, and what to do about it and where, an `https` address. Only `said` has to be there.
- `{"failed":"…"}`, a sentence that says why there is no answer. That is a fault: the engine says that the module's program failed, and shows the sentence beside that.

A program answers once every call of its own has a result it has read. A call it closed is no matter, and neither is a `more` on its way. **An answer before that is no answer**, since nobody would look at what came of the request.

A run also ends without an answer when the program

- ends by itself before its last line, or runs past its time or its memory;
- breaks the protocol: it writes a line that is no JSON, says two things in one line, uses a key nobody knows or a number twice, closes what is no open request, or goes past a bound.

## Bounds

| What | At the most |
|---|---|
| `module.wasm` | 64 MiB |
| Memory | 64 MiB |
| Time of its own | 10 seconds |
| Calls open at once, `more` aside | 32 |
| One line, and the lines of all calls without a result together | 4 MiB |
| Calls in one run | 10,000 |
| One answer of the vendor's | 8 MiB |
| Answers not read to their end or closed, together | 32 MiB |
| The memory | 256 keys of 200 characters, 64 KiB for a value and 1 MiB for all |
| Lines for the log | 200 in one run, 2 KiB each |
| The sentence in `failed` | 2 KiB |

## Questions

Every question has these:

```json
{"do": "tool", "now": "2026-12-27T06:00:00Z", "until": "2026-12-27T06:01:00Z",
 "module": {"name": "tracker", "version": "1.2.0"}, "connection": "tracker",
 "company": {"region": "eu", "region.host": "api.eu.example.com", "api_token": true, "teams": ["a", "b"], "strict": false}}
```

| Key | What it holds |
|---|---|
| `do` | What is asked |
| `now`, `until` | The engine's clock, and when it waits no longer |
| `module` | The program's own name and version, as the definition has them |
| `connection` | What the company calls this connection |
| `company` | What the company answered, and what is kept for it, by the definition's names |

In `company`, and in an agent's `settings`, **a secret is `true`**, and what has no value is left out. A toggle is `true` or `false`, a list is a list of texts, and anything else is a text. A choice's further values stand under its name and their own, as `region.host` does.

The definition decides what is asked:

| `do` | Asked where the definition has | May write | `until` is |
|---|---|---|---|
| [`company`](#company) | `company.check: {by: program}` | Yes, but not with `"test":true` | 2 minutes away, for a test 1 minute |
| [`tool`](#tool) | `by: program` in a tool | Where the tool has `writes: true` | 1 minute away |

### `company`

Does what the company gave work, and what is left for a person to do at the vendor? The engine asks it before it turns the connection on and again and again after that.

It has `"test"`. With `true` a person tries what stands in the form, or wants to know how things are, so nothing may change and nothing is kept.

```json
{"ends": "2027-03-01T00:00:00Z",
 "keep": {"org": "acme"},
 "facts": [{"label": "Account", "value": "Acme"}],
 "found": [{"kind": "grant_short", "title": "No audit log", "said": "The token can't read it.",
            "remedy": "Add audit:read to the token.", "url": "https://example.com/tokens", "about": "api_token"}]}
```

Each key may be left out, and `{}` says that all is well.

| Key | What it holds |
|---|---|
| `ends` | When the company's credential stops working |
| `keep` | Ids and names to keep, by the names under `company.keeps` that say `by: program`. For a secret, use a request's `keeps` |
| `facts` | What a person reads beside a test that passed, 8 at the most |
| `found` | What somebody has to see to although it works, 20 at the most. `kind`, `title` and `said` have to be there, and `about` names a setting of the company's |

The kinds of what is found:

| `kind` | |
|---|---|
| `approval_required` | An app or a permission that a person has to install or approve at the vendor |
| `grant_short`, `grant_excess` | A credential that can do less than it is needed for, or more |
| `level_unavailable` | A level of access that the company's credential can't give an agent yet |
| `registration_orphaned` | Something this connection once made at the vendor and looks after no longer |
| `coverage_partial` | A connection that works, over less than it could reach |

Where nothing works, answer `refused`.

### `tool`

An agent calls a tool.

```json
{"tool": "find_person", "args": {"name": "ana"},
 "agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}}}
```

The engine has held `args` to the definition: what isn't `optional` is there, and each is of its kind, a text, a number, true or false, or a list of texts.

```json
{"output": "Ana Torres"}
```

`output` is what the agent reads, 24,000 characters at the most: a text as it is, and anything else as the JSON it is. A tool that has nothing to say leaves it out.
