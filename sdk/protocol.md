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

A program has its standard input and output, a clock and random numbers. It has no file, no socket (so none of the language's own ways to fetch an address), no argument and no environment variable, and nobody hands it a secret. **Standard output is the conversation, and nothing else may be written there**, so a `console.log` or a `print` left in ends the run. What a program writes to standard error is for people: the node's log shows it where a run fails.

It may hold 64 MiB of memory, and compute for ten seconds, or for a tenth of the time until the question's [`until`](#questions) where that is more. The time it waits for the engine is not counted.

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

**Each call has a number of the program's choice**, a whole number from 0, and gets one line back with the number in `result`. The lines come in the order in which things are done. So a program can write several calls and then read: it needs no threads. No more than 32 may be open at once, so a longer list goes out in parts.

A number is free again once the call is over: when its result has been read, and where that said `"more":true`, when the rest has been read or closed.

**What did not work** has a sentence in place of its result:

- `{"result":1,"refused":"…"}`: the engine did not do it, and asking again changes nothing. The request is wrong, or the definition is. This is not the [outcome](#answers-from-the-vendor) `refused`, with which the vendor did answer.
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
| `url` | The whole address with its query. Its host must be one of the definition's `hosts`, and no part of its path may be `.` or `..`, where a `%2F` counts as a slash and a `%2E` as a dot |
| `as` | Who signs it: a name under the definition's `auth`, or `nobody` |
| `where` | What it is signed for, by name, where the auth has [`where`](#requests) |
| `agent` | The handle of the agent whose own credential signs it, or is kept. Leave it out where the question is about one agent |
| `headers` | Each header once, as one text |
| `body` | A list of pieces, sent one after another. A piece is a text, `{"bytes":"…"}` with base64, the place of a [secret for the vendor](#webhook), or in a write of a plan the place of [a file](#files-that-a-call-sends) or of [an id](#requests-that-build-on-each-other) |
| `keeps` | What of the answer the engine is to keep |

**The engine signs the request**, and a program is refused what the auth or the engine writes itself: a header, a query parameter or a field of the body that the auth adds, and `Host`, `User-Agent`, `Accept-Encoding`, `Content-Length` and the other headers of the connection. An auth that adds to a body needs one to add to: a form, or a JSON object. An empty body counts as either.

**What signs a request may be good for that one alone**, or show a secret that isn't sent. The definition says so under `auth`, and the program writes its requests as for any other:

```yaml
auth:
  scoped:  # a token that says which request it is for
    headers: {Authorization: "Bearer {jwt}"}
    jwt: {algorithm: ES256, key: "{company.key}", lasts: 10m, request: {claim: scope, without: [limit, cursor]}}
  proven:  # the hash of one secret under another
    headers: {Authorization: "Bearer {agent.token}"}
    query: {proof: "{hmac}"}
    hmac: {hash: sha256, signs: "{agent.token}", secret: "{company.app_secret}", value: "{hex}"}
  files:   # all of the request, by AWS's Signature Version 4
    sigv4: {service: s3, region: "{company.region}", key_id: "{company.key_id}", secret: "{company.key}", token: "{company.session}"}
```

- The claim of a `jwt` is a list of one text: the method, the path, and the query's parameters in the order of their names, none of it escaped, such as `GET /v1/apps?filter[name]=a b`. `without` names the parameters that the vendor leaves out of it.
- An `hmac` is written as `value` says, with `{hex}` or `{base64}`, in the place `{hmac}`. Its `hash` is `sha1`, `sha256` or `sha512`.
- **A key of the company's own** signs a `jwt` as `ES256`, where the engine makes it (`make: es256`), or vouches for the certificate that signs a request under `sigv4` (`make: authority`), as AWS's IAM Roles Anywhere takes one: `certificate: {by: "{company.authority}", name: "acme-{company.slug}-seat-{agent.short}", lasts: 15m}` in place of `key_id`, `secret` and `token`. The engine makes such a certificate for each request. The name says who signs in, so a program has no part in it.
- **One auth signs for all the hosts of a cloud** where a program chooses a part of a host's name. The definition says what may stand there, as one of some words or by a pattern: `hosts: [{host: "{service}.{region}.example.com", where: {service: [compute, queues], region: "[a-z]{2}-[0-9]"}}]`. Then `sigv4: {service: "{host.service}", region: "{host.region}", …}` signs for what stands in the request's address.
- **A program says what each request is signed for** where the vendor takes that in what signs it and nowhere else, such as whose project's files it lists. The definition says under the auth what may stand there, as it does for a part of a host's name: `files: {where: {project: "[a-z]{3}-[0-9]{4}"}, sigv4: {…, key_id: "{company.key_id}@{request.project}"}}`. The request brings the words: `"as": "files", "where": {"project": "abc-0001"}`. It is refused with one missing, one too many, or one that the definition does not allow. They are no secrets, and an administrator reads them beside a planned request. No request that the definition writes itself goes out as such an auth, and neither does a tool server's.
- With `sigv4` the engine adds `X-Amz-Date`, `X-Amz-Security-Token` where there is a `token`, `X-Amz-X509` where there is a `certificate`, `X-Amz-Content-Sha256` to `s3`, and `Authorization`. The address goes out as it is signed: its parameters in the order of their names and, to `s3`, a `%2F` in the path as a slash.

**A question that only looks may send only what reads.** `GET` and `HEAD` do. For any other request that changes nothing, such as a search by `POST`, the definition says so:

```yaml
program:
  protocol: 1
  reads:
    - {post: "https://api.example.com/v1/*/search"}
    - {post: "https://api.example.com/v1/projects/*:getIamPolicy"}
    - {post: https://api.example.com/graphql, when: {json.operationName: [People, Teams]}}
    - {put: https://api.example.com/v1/domains/crewlet-check.invalid, body: "{}"}
```

A `*` is one part of the path, whatever stands there, a verb behind a colon included. `*:getIamPolicy` is any one with that verb alone, as Google's APIs have one at the end of an address. `when` looks into the request: `query.name`, `json.` and a path, or `form.name`. A field that is there twice matches nothing. `body` is all that the request sends, to the letter.

The last line is how to ask what a credential may do where the vendor has no address for that: a change to something that can't exist, or one that says nothing. The vendor answers `403` where the credential may not make it, and something else, such as `404` or `422`, where it may. List only what the vendor is sure to refuse, with the whole address and the whole body.

**A credential that is `issued` in the definition is fetched as a request needs it.** Where the vendor says no to that, as for an app that somebody suspended there, the request is not sent. Its result is then a `401` that is `refused`, with what the vendor said to the fetch as its body, so a program needs no case of its own for it. A no that HTTP does not make one, such as a `400`, needs its rule in `answers`, so a module's test plays the vendor's no to the fetch, with its own status and words. In `accounts`, `change` and `trip_back`, and in `webhook` where one is wanted kept, it is a `failed` as long as an earlier change is still settling at the vendor, or nobody has said yet which account is the agent's, since the credential may be good in a moment.

**One that is fetched with what works once** says so with `next`: the company's setting that the request uses up, and where its answer has the next one. That is how some vendors renew an app's token.

```yaml
company:
  settings:
    refresh_token: {kind: secret, label: Refresh token}
  keeps:
    access:
      secret: true
      issued:
        post: https://api.example.com/oauth/rotate
        as: nobody  # it would be signed with what it brings otherwise
        form: {refresh_token: "{company.refresh_token}"}
        value: token
        expires: expires_in
        next: {refresh_token: refresh_token}
```

A person pastes the first one, and the engine goes on from there. One node asks, and seals what came for all of them before any request goes out with it. What a person pastes later begins anew. The setting stands in that one request alone, in its headers, query or body, and never in its address. It is the company's, since an agent's box asks for what it signs in with as often as it likes. A form has no test that would use one up, so saving is what tries it. An answer without the next one is a failure, whatever else it brings, and a clear no is shown at the setting.

**Where a person of the company has to sign in, the definition says where**, and the engine does the rest: it sends them to the vendor, keeps what comes back sealed, renews it and signs with it. This is OAuth 2's authorization code grant with PKCE.

```yaml
company:
  settings:
    client_id: {kind: text, label: Client ID}
    client_secret: {kind: secret, label: Client secret}
  keeps:
    token:
      label: Sign in to Acme
      secret: true
      sign_in:
        hint: As somebody who may invite members.
        authorize: https://api.example.com/oauth/authorize
        query: {access_type: offline}  # what the vendor wants beside OAuth's own
        token: https://api.example.com/oauth/token
        revoke: https://api.example.com/oauth/revoke
        client: {id: "{company.client_id}", secret: "{company.client_secret}", in: header}
        scopes: [members.read]
        separator: ","  # left out: a space
        optional: true  # left out: nothing works before somebody signed in
        refused: Acme ends every sign-in when its owner leaves.
        by_hand: "Remove Crewlet under [your apps](https://example.com/apps)."
agent:
  access:
    levels:
      - {value: read, label: Read}
      - {value: invite, label: Invite, scopes: [invitations.write]}
auth:
  company: {headers: {Authorization: "Bearer {company.token}"}}
```

- **The program has no part in it.** It reads `true` at `token` where somebody signed in and nothing where nobody did. What it remembers is forgotten once somebody signs in anew, and not when a token is renewed.
- **Without a sign-in that has to be there the program isn't asked anything.** For an `optional` one, look whether it is there before you send a request that is signed with it: that request is refused otherwise.
- **A sign-in that the vendor takes no longer** is a `401` that is `refused`, as for a credential that is `issued`. The engine renewed it first where it could, and tells the company itself that somebody has to sign in again.
- **A level's `scopes`** are asked for beside those of the sign-in once an agent has the level, so each level names all that it needs. Whether they were granted is the engine's to tell. A vendor can still say no to a single request.
- **`client` is an app that the company registers at the vendor.** The form shows the address that people come back to, so a step needs only to say where the app is made.
- **A product signs with the module's** as `{base.token}`, and may have a sign-in of its own with the same app: `client: {id: "{base.client_id}", …}`.

**A credential that a request brings is kept before the program reads the answer.** `keeps` names the place in full, `company.` or `agent.` and the name under the definition's `keeps`, which says `by: program` there. Beside it stands the path to the value in the answer. The program reads `[withheld]` in a secret's place, and its later requests are signed with the new value already.

A path reads an answer in XML too, from the document's own element on: `AssumeRoleResponse.AssumeRoleResult.Credentials.AccessKeyId`. Elements of one name are a list, and `[]` of a single one is that one. Attributes are not read. The program itself is given the answer's text.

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

The engine waits where the vendor asks it to, and tries again what only reads, before a program hears `busy` or `down`. It follows a redirect to the same host, unless what signs the request is good for its one address, and to another host without the credential and only for a `GET` or a `HEAD`. Any other redirect is the answer.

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
| Time of its own | 10 seconds, or a tenth of the time until `until` where that is more |
| Calls open at once, `more` aside | 32 |
| One line, and the lines of all calls without a result together | 4 MiB |
| Calls in one run | 10,000 |
| One answer of the vendor's | 8 MiB |
| Answers not read to their end or closed, together | 32 MiB |
| The memory | 256 keys of 200 characters, 64 KiB for a value and 1 MiB for all |
| The files in one write of a plan, together | 64 MiB |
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
| `product`, `base` | Of which of the module's products the question is, and what `company` is at the connection that the product's rests on. Both are left out where it is of the module itself |

In `company` and `base`, and in an agent's `settings`, **a secret is `true`**, and what has no value is left out. A toggle is `true` or `false`, a list is a list of texts, and anything else is a text. A choice's further values stand under its name and their own, as `region.host` does, and so do the named groups of a text's `shape.pattern`.

**A key that the engine makes for the company** (`make: es256` or `make: authority` under `keeps`) is `true` like any secret, and what a vendor is told to trust stands beside it: `key.jwks`, a JSON Web Key Set, with `key.id`, the key's name there, or `authority.certificate`, in PEM.

**Each agent has a `short`** beside its `handle` and its `name`: the front of the handle and a part of its hash, 27 characters at the most, such as `ada-fdee43`. It is what `{agent.short}` stands for in the definition, for a vendor that allows few characters. No two agents share one, so name what you make for an agent by it, and never cut a handle yourself.

**`{agent.scope.first}` stands for the entry of its scope that a person named first**, for what takes a single one, such as a tool's default project. It can stand in a box, a request or a header, but not in a host. Every agent has to name an entry then (`agent.access.scope` with `required: true`), and no group in the scope's pattern can have the name `first`. The kit fills it in where a request has it, and draws no box.

The definition decides what is asked:

| `do` | Asked where the definition has | May write | `until` is |
|---|---|---|---|
| [`company`](#company) | `company.check: {by: program}` | Yes, but not with `"test":true` | 2 minutes away, for a test 1 minute |
| [`draw`](#draw) | `run: {by: program}` in one of the company's settings | No request at all | 10 seconds away |
| [`webhook`](#webhook) | `webhook.register: {by: program}` | Yes, but not with `"test":true` | 1 minute away |
| [`missed`](#missed) | `webhook.missed: {by: program}` | No | 2 minutes away |
| [`resend`](#resend) | `webhook.missed: {by: program}` | Yes | 1 minute away |
| [`fetch`](#fetch) | `fetch: {by: program}` in one of `webhook.events` | No | 30 seconds away |
| [`options`](#options) | `agent.access` with a `scope`, `grants`, `company` or `levels: program`, or with `levels` or `permissions` and `by: program`, or with `spend` | No | 1 minute away at the most |
| [`accounts`](#accounts) | `agent.access: {by: program}` or `agent.check: {by: program}` | No | 90 seconds away at the most |
| [`change`](#change) | `agent.access: {by: program}` | Yes | 1 minute away |
| [`trip`](#trip) | `agent.access.trips` | No | 30 seconds away |
| [`trip_back`](#trip_back) | `agent.access.trips` | Yes | 1 minute away |
| [`check`](#check) | `by: program` in a check | No | 1 minute away |
| [`check_holds`](#check_holds) | `holds: {by: program}` in a check | No | 1 minute away |
| [`atlas`](#atlas) | `by: program` in a part of the atlas | No | 10 minutes away |
| [`tool`](#tool) | `by: program` in a tool without `asks` | Where the tool has `writes: true` | 1 minute away |
| [`plan`](#plan) | `by: program` in a tool with `asks` | No | 1 minute away |
| [`chat_thread`](#chat_thread) | `jobs.chat: {thread: {by: program}}` | No | 5 seconds away |
| [`tracker_projects`](#tracker_projects) | `jobs.tracker: {by: program}` | No | 1 minute away |
| [`knowledge_search`](#knowledge_search) | `jobs.knowledge: {by: program}` | No | 30 seconds away |
| [`knowledge_pages`](#knowledge_pages), [`knowledge_read`](#knowledge_read), [`knowledge_spaces`](#knowledge_spaces) | `jobs.knowledge: {by: program}` | No | 1 minute away |
| [`knowledge_write`](#knowledge_write), [`knowledge_delete`](#knowledge_delete) | `jobs.knowledge: {by: program}`, without `looks_as` | Yes | 1 minute away |
| [`code_change`](#code_change), [`code_checks`](#code_checks), [`code_contains`](#code_contains), [`code_repositories`](#code_repositories), [`code_branches`](#code_branches) | `jobs.code_host: {by: program}` | No | 1 minute away |
| [`code_merge`](#code_merge) | `jobs.code_host: {by: program}` | Yes, signed as the agent | 1 minute away |
| [`code_commit`](#code_commit), [`code_files`](#code_files), [`code_file`](#code_file) | `jobs.code_host: {by: program, files: true}` | No | 1 minute away |

**Where the company has no account of its own at the vendor, the program looks as the agents.** The definition says so:

```yaml
program:
  protocol: 1
  looks_as: agents
```

`check`, `check_holds`, `atlas`, `options`, `tracker_projects` and the four questions that read pages then have `agents`, but for a search as one agent: all that are on at the connection and can sign in, in the company's order, and never none.

```json
{"agents": [{"handle": "ada", "name": "Ada", "settings": {"account": "1042", "token": true}}]}
```

Each request names the one whose credential signs it, in `agent`. What one agent's account does not reach, another's may. The vendor can turn one of them away while the others are fine, so go on without that one, and say in the answer what is missing for it.

**A module may have products, which a company connects one by one.** They work with one account of the company's, and each has settings, agents and tools of its own. `module.yaml` is about that account and names them, and each has a definition of its own in `products/<name>.yaml`:

```yaml
products: [tracker_mail, tracker_forms]
```

One program answers for all of them, and a question says of which it is:

```json
{"do": "tool", "module": {"name": "tracker", "version": "1.2.0"}, "product": "tracker_mail", "connection": "tracker_mail",
 "company": {"domain": "acme.example"}, "base": {"region": "eu", "region.host": "api.eu.example.com", "api_token": true}}
```

A product's definition can sign its requests with what the company gave for the account (`{base.api_token}`), and names its own hosts. What a request about a product brings is kept at the product's connection, and never in `base`.

**What an answer says to people is shown as one line**: a title of up to 80 characters, a name of up to 200, a sentence of up to 600. The rest is cut. An id is never cut, and one of more than 256 characters is not taken. An address begins with `https://`, and any other is left out.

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

### `draw`

Some vendors keep no key of a company's, and trust one that the company has. Somebody with the rights to has to say so there once. What is the text they run for that?

```yaml
company:
  settings:
    slug: {kind: text, label: Short name, shape: {pattern: "[a-z0-9-]{1,20}", says: small letters and dashes}}
    anchor:
      kind: text
      label: Trust anchor
      shape: {pattern: "acme:(?P<account>[0-9]+):(?P<id>[a-z0-9]+)", says: "acme:, the account, a colon and its id"}
      run:
        by: program
        label: Setup script
        hint: Run it in the shell of the vendor's console.
        language: sh
        from: [company.slug, company.authority]
  keeps:
    authority: {secret: true, make: authority}
```

```json
{"setting": "anchor", "company": {"slug": "acme", "authority": true, "authority.certificate": "-----BEGIN CERTIFICATE-----\n…"}}
```

```json
{"text": "#!/bin/sh\nacme anchors create --name crewlet-acme …\n"}
```

| Key | What it holds |
|---|---|
| `setting` | The setting that the text is for. What the text prints answers it |
| `text` | All of the text, 64 KiB at the most |

- **It is asked while the person types**, before anything is saved, and again whenever something it is written from changes. So it sends no request, and `company` has only what `from` names. An answer that isn't there yet is left out: say what to do first with `refused`.
- **Somebody runs it as it is**, with all the rights they have. So it does no harm when it runs twice, and prints what the setting asks for at its end. A text with a private key in it, or with a character that nobody can see, is not taken.
- **What a person typed is data in it.** Quote each value for the language of the text.
- **`language` is what the form colours it as**: `sh`, `json`, `yaml` or `sql`, and `text` for one in none of them, such as a public key that somebody pastes.

### `webhook`

See to it that the vendor sends its events to the engine, or that it sends them no longer. The first is asked again and again, so look for the webhook before you make one.

**It is asked for one address at a time**: the company's, and each agent's own where `webhook.address` names `agent`. An address that has `webhook.steps` is a person's to give the vendor, and the program is not asked for it.

```json
{"want": "kept", "address": "https://crewlet.example.com/webhooks/tracker/ada", "test": false, "fingerprint": "5f1c0a9be274",
 "agent": {"handle": "ada", "name": "Ada", "settings": {"account": "1042", "token": true}}}
```

| Key | What it holds |
|---|---|
| `want` | `kept`: the vendor sends its events to the address, with the proof that the definition reads. `gone`: it sends none there any more |
| `address` | Where the engine takes them. It is empty only with `gone`, where the engine has no public address any more |
| `agent` | Whose address it is, once the engine can sign in as that agent, whose credential may then sign the requests. It is left out for the company's. With `gone` it may have left the company, and `settings` then has only what the engine keeps for it |
| `test` | `true` to only look. What is not as wanted is `found`, and left as it is |
| `fingerprint` | 12 letters and digits that change with the secret that proves the events of this address. It is there with `kept`, and only where the engine made that secret |

**An agent's app can be there without a webhook**, or with one that leads elsewhere: it was made before the engine had a public address, or the engine has moved since. So the answer to [`change`](#change) need not wait for the webhook, and this sets it.

**A webhook is to go once somebody disconnects.** So is an agent's own where a person made its account, and also when the agent is turned off or leaves the company. An account that the program makes takes its webhook along, and `gone` is never asked for it. This is the last question about the agent, just before the engine forgets what it signs in with, and holds none of that up: with `refused`, or without an answer, a person is told that the webhook may still be there. So have `refused` say where to delete it, and answer `{}` where there is none any more. Find it by its address, or by what you gave under `keep` when it was set.

The answer has `keep` and `found` as that of [`company`](#company) has them, and `{}` says that all is as wanted. At an agent's address both are that agent's: `keep` has names under `agent.keeps`, and what is found has no `about`. What can be found is `ingress_blocked`, a webhook that brings no events, `ingress_pending`, one that brings none yet, `deliveries_missed`, events that the vendor never sent because it had switched the webhook off, `approval_required`, `registration_orphaned` and `coverage_partial`.

**The vendor has to know the secret that proves its events, and the program does not.** Where the engine made it (`make` under `company.keeps` or `agent.keeps`), a request's body has its place between two texts:

```json
{"body": ["{\"url\":\"https://crewlet.example.com/webhooks/tracker/ada\",\"secret\":\"", {"secret": "agent.hook_secret", "in": "json"}, "\"}"]}
```

`in` is how the engine writes it: `json` within the quotes of a JSON text, `form` as a value of a form. It does so only for this question with `"want":"kept"` and without `"test":true`, and only for the secret that the definition's `webhook.proof` has for the address asked about.

**Where the vendor makes the secret**, it mostly shows it once, in its answer to the request that makes the webhook. The program then brings it, as the definition says, and that request [keeps](#requests) it, here from `{"webhook": {"id": 7, "secret": "…"}}`:

```yaml
company:
  keeps:
    hook_secret: {secret: true, by: program}
webhook:
  register: {by: program}
  proof: {kind: hmac, header: X-Signature, hash: sha256, value: "{hex}", signs: "{body}", secret: "{company.hook_secret}"}
```

```json
{"body": ["{\"url\":\"https://crewlet.example.com/webhooks/tracker\"}"], "keeps": {"company.hook_secret": "webhook.secret"}}
```

There is no `fingerprint` then. Where the webhook is there and the company's values have no `hook_secret`, as after a run that broke off, the vendor won't show it again: delete that webhook and make another.

**Some vendors never show which secret a webhook has.** Keep the `fingerprint` with `keep` once the vendor was told the secret, or write it where the vendor shows it, such as the webhook's description. Where the one that you find is another, the vendor still signs with an older secret, so tell it again.

### `missed`

What did the vendor try to deliver, and what came of it? Some vendors keep a log of that, and send an event again only when they are asked to. The definition says so, and how far back they can:

```yaml
webhook:
  missed: {by: program, horizon: 72h, pace: 1s}
```

The engine asks as a node of it begins to serve, for each of its addresses that the vendor sends events to. **It decides which are owed**, since it knows which it took, and has the program ask for each with [`resend`](#resend): three times at the most for one event, and no faster than `pace` says. So this only looks.

```json
{"address": "https://crewlet.example.com/webhooks/tracker/ada", "since": "2026-12-24T06:00:00Z",
 "agent": {"handle": "ada", "name": "Ada", "settings": {"account": "1042", "token": true}}}
```

| Key | What it holds |
|---|---|
| `address` | Where the engine takes the events. Leave out the tries of a webhook that leads elsewhere, as to where the engine was before: the vendor would send an event again to there |
| `agent` | Whose address it is. It is left out for the company's |
| `since` | How far back to look |

The answer has each try since then, in any order:

```json
{"tries": [{"delivery": "e-1", "id": "1", "hook": "h-1", "at": "2026-12-24T07:00:00Z", "status": 503},
           {"delivery": "e-1", "id": "2", "hook": "h-1", "at": "2026-12-24T08:00:00Z", "status": 0, "again": true}]}
```

| Key | What it holds |
|---|---|
| `tries` | 1,000 at the most, and an empty list where there are none, also where no webhook leads to the address. Where there are more, leave out the events that were taken in the end, each with all its tries, and after those the oldest |
| `delivery` | The event's id, as the definition's `webhook.id` reads it when it arrives. It has to be the vendor's own for the event, the same in every try and at every address, since the engine wakes an agent once for an id |
| `id` | What the vendor sends it again by: the try's own id, or for some vendors the event's |
| `hook` | The webhook that sent it, by the vendor's id for that, where several lead to the address |
| `at` | When that was |
| `status` | What the engine answered, and `0` where it did not |
| `again` | `true` where somebody asked for this try, and it is not the vendor's own. With a vendor that does not tell the two apart, it is `true` for every try but the event's oldest here |

`delivery`, `id`, `at` and `status` have to be there.

### `resend`

Have the vendor send an event once more.

```json
{"address": "https://crewlet.example.com/webhooks/tracker/ada", "id": "2", "hook": "h-1",
 "agent": {"handle": "ada", "name": "Ada", "settings": {"account": "1042", "token": true}}}
```

`id` and `hook` are those of the event's last try, and the other keys are as in [`missed`](#missed).

```json
{"status": 200, "keep": {"switched_on": "2026-12-27T05:00:00Z"}}
```

| Key | What it holds |
|---|---|
| `status` | What the engine answered to the event, and `0` where it did not, from a vendor that waits for that and says it. It is left out with one that sends it later |
| `keep` | The ids and names that this changed, by the definition's name for each: the company's for its address, and the agent's for that agent's. They are kept beside `refused` too, but nothing is of a program that fails. Name none that did not change, since the engine may ask for the [`webhook`](#webhook) at the same time |

Both can be left out, and then the answer is `{}`.

- **A webhook that fails again is let be**, and the engine goes on with the others. Many vendors switch one off that fails too often.
- **A vendor may send nothing through a webhook that it switched off.** Switch it on first, and look for that whenever you are asked for the [`webhook`](#webhook) too. What the vendor did not even try to deliver while it was off is lost, and stands in no log. So `keep` when you switched it on, here as there, and have the `webhook` question for that address find `deliveries_missed` for some days after.
- **Where the vendor asks to wait**, the engine has nothing more of that address sent again until the wait is over.

### `fetch`

What does this event leave out? Some vendors tell that a comment was written, and not what it says or whom it mentions. The event says so, and reads the rest from `fetched`:

```yaml
webhook:
  events:
    - when: {event: comment.created}
      fetch: {by: program}
      did: Somebody commented on a page
      for: {account: "fetched.mentions[]", waits: true, because: You were mentioned}
      by: author.id
      text: fetched.text
      comment: true
```

The program is asked once `when` holds, so `when` reads the delivery alone, and an event that nobody here has a use for costs no question. So does the account in `by`: without it nobody could tell an agent's own act, and the agent would wake itself. A name beside it may be fetched, for an app whose accounts are ids that say nothing to a reader: `by: {account: author.id, name: fetched.author}`. And `tells` is taken before the program is asked.

```json
{"event": 0,
 "delivery": {"headers": {"X-Tracker-Event": "comment"}, "query": {"site": "acme"},
              "body": {"event": "comment.created", "author": {"id": "u-7"}, "comment": {"id": "7"}}}}
```

| Key | What it holds |
|---|---|
| `event` | Which one it is, by its place under `webhook.events`, from 0 |
| `delivery` | What the vendor sent: its `body`, its `query`, and those of its `headers` that the definition reads. What proves it is left out |

```json
{"fetched": {"text": "Ada, can you look at this?", "mentions": ["u-ada"]}}
```

`fetched` is an object of at most 64 KiB, so shorten a long text yourself.

- **The engine routes nothing else meanwhile**, so ask for no more than the event reads. A program that fails is asked again, for some ten minutes in all, and is left alone in between for longer the more time it took.
- **With `refused`, or once those tries are over**, the event is judged by what the delivery itself says, with nothing under `fetched`. So refuse where the vendor won't tell, such as for a comment that is gone by now.
- **Nothing of it is kept.** An event that the vendor sends again is looked up again.

### `options`

What can an agent be given now, and which ad accounts can the company set limits for? The question has no keys of its own, but for the `agents` of a program that [looks as them](#questions). With nobody on yet it is not asked, and a person names the first agent's scope and the ad accounts themselves. While one that is on can't sign in, the engine takes the `scope` as `open`.

```json
{"levels": [{"value": "admin", "closed": {"why": "The company's token can't give it.", "fix": "Add members:write to the token.", "url": "https://example.com/tokens"}}],
 "scope": {"entries": [{"value": "p-7", "label": "Shop", "detail": "12 members", "group": "Web"}]},
 "grants": [{"value": "labels.write", "label": "Change labels", "in_level": "write"}],
 "spend": [{"id": "act_1234567890", "name": "Acme", "currency": "EUR"}],
 "where": "https://example.com/members", "vendor_account": "Acme"}
```

| Key | What it holds |
|---|---|
| `levels` | The levels that can't be given now, each `closed`. With `levels: program` it is all there are, least first, and each can have a `label`, a `note` and, where it can manage the vendor's own members or keys, `"administers":true` |
| `permissions` | Those of the definition's `permissions` that can't be given now, each as `{"value":"workflows","closed":{…}}` |
| `scope` | What an agent can be narrowed to, as `entries`. `"open":true` says that others can be named too, as for a list that is too long, and `why_not` why there is no list |
| `grants` | The permissions that can stand beside a level |
| `grant_scope` | What a grant can name, where that is not the scope's entries |
| `spend` | The ad accounts, where the definition has [`spend`](#plan): the `id` of each as a plan names it, its `name`, and its `currency` as three capital letters. A person types an account that is not among them, and the currency of one that comes without |
| `where` | The page at the vendor on which a person acts |
| `vendor_account` | What the company is called there |
| `own` | Where the definition has [`agent.access.company`](#tool): why your program can't make an agent an account now, written as a `closed`. Nobody can then choose one. Leave it out where it can |

`grants` has 2,000 entries at the most and any other list 500, and none names one twice. `closed` says why something can't be given yet, and maybe what opens it (`fix`) and where. An entry of `grants` has:

| Key | What it holds |
|---|---|
| `value`, `label`, `group` | The vendor's name for it, and what a person reads |
| `reads` | `true` for one that changes nothing. Any other is taken for one that does, and asks more of the person who gives it |
| `account` | `true` for one that holds for the whole account, and names no entry |
| `in_level` | The least level that has it already |
| `at_most_hours` | The longest it can be given for |
| `closed`, `note` | As for a level |

### `accounts`

What does each of these agents have at the vendor? Where the program makes the accounts, they are all that have one or are to have one, those that left the company included. Where a person makes them (`agent.check`), they are those that the connection is on for. The engine asks before it changes anything, and again and again after that.

```json
{"agents": [
  {"handle": "ada", "name": "Ada", "settings": {"token": true}, "on": true, "level": "read", "scope": ["p-7"],
   "account": {"id": "u-17", "name": "crewlet-ada"}, "credential": {"id": "k-4", "since": "2026-12-01T00:00:00Z"},
   "applied": {"level": "read", "scope": ["p-7"]}},
  {"handle": "bob", "name": "Bob", "settings": {}, "on": true, "level": "write", "tried": "2026-12-27T05:00:00Z"}]}
```

| Key | What it holds |
|---|---|
| `handle`, `name`, `settings` | The agent, and what was answered and is kept for it |
| `on`, `level`, `permissions`, `scope`, `grants` | What the company wants for it. `permissions` stand in place of a level, where the definition gives them one by one, as `{"contents":"write","issues":"read"}`: one that is not there is one it has no access to. A grant is `{"permission":"labels.write","scope":["p-7"]}`, and without `scope` it holds wherever it can |
| `account` | The account that the engine knows, with other ids under `also` by which the vendor's events name it |
| `credential` | What was made for it last: the `id` that a [change](#change) gave as `made`, and since when |
| `applied` | The access that it was given last. An account that has another one now was changed at the vendor |
| `tried` | When a `create` went out whose end nobody knows, or somebody came back from a [trip](#trip_back) |
| `beside` | Where else among the module's products the agent is, the module itself by its own name: `[{"name":"tracker_forms","on":true}]`. It is there where it is `on`, or where the engine knows of an account or has a `tried` |

```json
{"agents": {
  "ada": {"there": true, "on": true, "id": "u-17", "name": "crewlet-ada", "level": "read", "scope": ["p-7"],
          "credential": "good", "ends": "2027-03-01T00:00:00Z", "retired": [{"label": "k-3", "since": "2026-11-01T00:00:00Z"}]},
  "bob": {"there": false}}}
```

| Key | What it holds |
|---|---|
| `there` | Whether it has an account. With `false`, nothing else counts, and what a person gave for the agent is good no longer |
| `on` | Whether the account can be used |
| `id`, `name`, `also` | Who it is. `id` has to be there, and is the one in `account` where the program made that. `also` has 8 at the most |
| `level`, `permissions`, `scope`, `grants` | What it may do now, as the vendor says and not as the question does. Of an app whose tokens are made with what the company wants, a permission is the lower of that and what the vendor gave. `level` is the `value` of one, and 500 entries in the scope and 100 grants are the most |
| `ceiling` | What the vendor has the agent's app registered with, as `permissions` are, past which only a person there raises it. Leave it out where there is no such thing. A permission that the definition has not is passed over |
| `credential` | `good`, or `gone` where the vendor has it no longer. Leave it out where the vendor can't tell |
| `ends` | When what it signs in with stops working |
| `retired` | The program's own credentials that it still has besides the one in use, 20 at the most and each with a `label`. The engine asks for a `retire`, which deletes them, so leave out one that a person made |

Where a credential is `gone` or `ends` soon, the engine asks for a `mint`, or the person who gave it for another one.

- **No account is an agent's by its name alone**, since anybody can make one with that name. Look by the `id` in `account`. Only where there is a `tried`, or something `beside`, look for the mark that your program puts on the accounts it makes.
- **Products may share one account of the agent's**, with a right in it for each. The first one makes it, and the next finds it by the mark and gives it its own right. It is `there` for a product where the question has it under `account` or it has that product's right, and `on` only with the right. Turn the account itself off only where nothing beside is `on`, and delete it only where there is nothing `beside`. Else take away the product's own right alone.
- **What goes wrong with one agent is that one's alone**: `{"refused":{…}}` where a person can do something about it, and else `{"failed":"…"}` with a sentence. An agent you leave out counts as failed, never as one without an account.

### `change`

One step of a change to an agent's account.

```json
{"change": "create", "step": 1, "steps": 2,
 "agent": {"handle": "ada", "name": "Ada", "settings": {}, "on": true, "level": "read", "account": {"id": "u-17", "name": "crewlet-ada"}},
 "before": [{"id": "u-17", "name": "crewlet-ada"}]}
```

| Key | What it holds |
|---|---|
| `change` | What is to be done, in the table below |
| `step`, `steps` | Which step this is, from 0, and how many there are: one for each sentence that the definition has under `agent.access.changes`, and else one |
| `agent` | The agent, as [`accounts`](#accounts) has it, with the `account` that a step before this one made, and with the `credential` from before the change |
| `have` | What `accounts` last answered for it. It is left out where there was no account |
| `before` | What each step before this one answered: `id`, `name`, `also`, `off`, `gone` and `made` |
| `back`, `webhook` | The engine's own addresses, as a [`trip`](#trip) has them, where the definition has trips. Without any there is `webhook` alone, and only where `webhook.address` has `agent` |

| `change` | When it is asked, and for what |
|---|---|
| `create` | The agent is on and has no account. Make one with its level or permissions, its scope and its grants, and what it signs in with |
| `enable` | Its account is off. Turn it on with all of that, and make what it signs in with where `agent` has no `credential`, or `have` says that it is `gone` |
| `level`, `scope`, `grants` | The account has another one than the company wants. Give it that one. `level` is asked for `permissions` as well: where the vendor's owner has to let the app have one first, the answer [waits](#change) for them |
| `mint` | It has nothing to sign in with, or that is gone or ends soon. Make it |
| `disable` | The agent was turned off, or left the company. Turn its account off, and keep it |
| `revoke` | After that. Delete what it signs in with, but for what the vendor [gives out once](#a-secret-given-out-once) |
| `remove` | A person deletes the account of an agent that is off |
| `rotate` | A person wants another credential (`rotates: true`). Make it, and delete the old one |
| `retire` | `accounts` had something under `retired`. Delete that |

```json
{"made": "k-4", "settles": "2m"}
```

The answer `{}` says that the step is done. It can have more:

| Key | What it holds |
|---|---|
| `id`, `name`, `also` | The account that was made. A `create` has to say its `id` |
| `made` | The vendor's id for the credential that was made, by which you can delete it later |
| `off`, `gone` | `true` where the account can't be used any more, and where there is none any more |
| `dead` | The names under `agent.keeps` (`by: program`) whose value works no longer. The engine forgets them, as it does after a `revoke` all secrets but one [given out once](#a-secret-given-out-once) |
| `did` | What was done, where the step's sentence does not say it |
| `settles` | How long the vendor takes until the change holds, in `s`, `m` or `h`, such as `"90s"`. An hour at the most. Until then an answer of [`accounts`](#accounts) that says otherwise counts as one from before the change, and nobody is told of a change by hand. A `refused` and a `failed` count as they are |
| `waits` | What a person has to do first: `{"for":"Approve the app.","url":"https://example.com/apps"}`. Where that is a [trip](#trip), its name stands under `trip` in place of the `url`, and the agent's row has its button. It never stands beside a `refused` |

- **A credential is in no answer.** The request that makes one [`keeps`](#requests) it, and a change that was to make one and has kept none by its last step has failed. One that a [trip](#trip_back) has brought by then counts too, but for a `rotate`. Where a result has `unkept`, delete what was made, and answer `failed`.
- **A change can end halfway**, by a `refused`, a `waits`, a `failed` or a run that broke off. The engine records what was kept, and what an answer says was made, beside a `refused` or a `waits` too. Then it asks for `accounts` again, and for the change that is needed by then, from its first step. So each step has to come out right where a part of it is done already.
- **A step that deletes the old credential** finds it in `agent`. The new one is in `before`, as `made`, and a request as the agent is signed with it from the moment that it is kept. After a change that ended halfway, `agent` has the new one: the old one is then for `accounts` to name, under `retired`.

#### A secret given out once

A vendor may give a secret out a single time, such as the private key of an app that a person made. If the engine forgot that as it does others when an agent is turned off, the person would have to make another app to turn it on again. So the definition says `once`, and the secret stays:

```yaml
agent:
  keeps:
    private_key: {label: App private key, secret: true, by: program, once: true}
```

- **A `revoke` forgets the others alone.** Where every secret that the program brings is `once`, the engine never asks for one: a `disable` is then all that turns an agent off.
- **It goes with the account**, as a change or `accounts` says that this is gone, or once its own name is under `dead`.
- **`credential`, in what is said of an agent, is of the first secret that isn't `once`**, wherever the definition has it. Where each is, it is of the first.

### `trip`

Where does a person go who has just pressed a trip's button on the agent's row? A trip is for what the vendor lets only a person do, on its own pages, such as making the agent's app and letting it in:

```yaml
agent:
  access:
    by: program
    trips:
      create: {by: program, label: Create app in Tracker}
      install: {by: program, label: Let the app in}
```

```json
{"trip": "create", "state": "c3RhdGU", "agent": {"handle": "ada", "name": "Ada", "settings": {}, "on": true, "level": "read"},
 "back": "https://crewlet.example.com/trips/tracker", "webhook": "https://crewlet.example.com/webhooks/tracker/ada"}
```

| Key | What it holds |
|---|---|
| `trip` | Which one, by its name in the definition |
| `state` | What has to come back with the person, as `state` in the address's query. A vendor hands on the one it is sent |
| `agent` | The agent, as [`accounts`](#accounts) has it |
| `back` | Where the vendor sends the person back to: one address for every agent and every trip of the connection's |
| `webhook` | Where it sends the agent's events: an address of the agent's own where the definition's `webhook.address` has `agent`, and else the company's. It is left out where the vendor can reach none |

```json
{"send": {"url": "https://example.com/apps/new?state=c3RhdGU", "form": {"manifest": "{\"name\":\"Ada\"}"}}}
```

The answer has one of two. The engine keeps neither, and asks again for whoever presses the button next.

| Key | What it holds |
|---|---|
| `open` | An address for the person's browser to open |
| `send` | A `form` for it to send to the `url`, as a `POST`: 32 fields and 64 KiB at the most |

- **It leads to the vendor**: to one of the definition's `hosts`, or to where one of its `pages` is, with an address of 8 KiB at the most.
- **The `state` is in the address or in the form**, or your answer isn't taken. It is good once, for ten minutes, for the person who pressed the button.
- **The vendor may still send them back without it**, as from a settings page that hands nothing on. Then there is no `trip_back`: a page of the engine's has them press **Done, check again** on the agent's row, and the engine asks for `accounts`. So let that find what they did, with what is kept for the agent.
- **Somebody can press the button twice**, and go twice. So where a trip makes something, answer `refused` once the agent has that.

### `trip_back`

The person who left is back. What came of the trip?

```json
{"trip": "create", "query": {"code": "c-81"}, "agent": {"handle": "ada", "name": "Ada", "settings": {}, "on": true, "level": "read"},
 "back": "https://crewlet.example.com/trips/tracker", "webhook": "https://crewlet.example.com/webhooks/tracker/ada"}
```

`query` is what the vendor added to the address, by name and without the `state`. What was there twice is left out. The other keys are those of a [`trip`](#trip).

```json
{"then": "install"}
```

The answer `{}` says that it is done. With `then`, the person takes another trip at once, which stands further down in the definition.

- **What the trip brings is kept by the request that brings it.** [`keeps`](#requests) names it, such as the app's credential for the code in `query`. Where the result has `unkept`, the app is there and nobody can use it: delete it at the vendor, or answer `refused` and say where a person does.
- **`query` comes from a browser**, and proves only what the vendor makes of it. So ask the vendor which app the person approved. Where it is another agent's, give back what that brought, and answer `refused`.
- **Beside a `refused` nothing is kept**: what stood there before stands there again.
- **The engine asks for [`accounts`](#accounts) next**, whatever came of the trip. The agent has a `tried` there where the engine knows of no account. Where the trip brought a credential it has none under `credential`, since no change made that one, and `settings` says that it is there.

### `check`

A plan waits for something at the vendor, or an agent watches it.

```json
{"check": "build", "args": {"project": "p-7"}}
```

The engine has held `args` to the definition: what isn't `optional` is there, and each is a text. One that comes from the atlas (`from: {atlas: monitor}`) is what follows your vendor and the word for the kind in the entry's key: `7` for `tracker/monitor/7`. For a repository it is the path, and for a name, an address or a service the whole key.

```json
{"values": {"state": "running", "commit": "4f2a91c"}, "pending": true}
```

`values` has those of the definition's `fields` that have a value: a status, an id, a version, a number or a time, each a text of one line and 200 characters at the most. **None at all says that there is nothing there**, which is a reading as well. `pending` says that this is not settled yet, as for a build that still runs.

### `check_holds`

May the company's credential make a check, or any of the agents' where the program looks as them? It is offered as long as it may.

```json
{"check": "build"}
```

```json
{"holds": true}
```

A `refused` is a no.

### `atlas`

One part of what the company has at the vendor, for its atlas, the map of what it runs on.

```json
{"part": "monitors"}
```

```json
{"entries": [
  {"at": "monitors[0]", "kind": "monitor", "key": "tracker/monitor/7", "says": {"name": "Shop is up", "monitor_state": "ok"}},
  {"at": "monitors[0]", "kind": "service", "key": "shop", "named": true,
   "relates": [{"as": "monitored_by", "to": {"kind": "monitor", "key": "tracker/monitor/7"}}]}]}
```

| Key | What it holds |
|---|---|
| `at` | Where the vendor's answer has it, for whoever asks why something is not on the atlas |
| `kind`, `key` | What it is, and which one. A `vendor_account` without a `key` is the account that this connection is to |
| `named` | `true` where the vendor does not hold the thing itself and only tells something of it. Any other entry says that the thing exists |
| `says` | Its facts, each a text: a number in digits, a time as `2026-12-27T06:00:00Z` |
| `relates` | Its lines to other entries |

**Answer with all of the part, each time**, since the atlas forgets what is no longer among it. A listing that breaks off is a `failed`. A part that holds nothing is `{"entries":[]}`. For one with more than you can read, or than fits in a line of 4 MiB, answer `{"over":20000}` in place of the entries: the atlas keeps what it has, and says that there are more than that.

**What this read could not look at stays as it was**, where the answer says so beside its entries:

```json
{"entries": [], "unread": [{"kind": "repository", "key": "github.com/acme/shop"}], "more": true}
```

| Key | What it holds |
|---|---|
| `unread` | Entries that the vendor did not show, or not all of. What the part said of one before stays, and so does what it said of all under that one's key, such as the pipelines of a repository |
| `more` | `true` where there may be more than the entries and the program can't say what, as where one agent's credential was turned away. All that the part said before stays |

A pipeline leaves in spite of `more` where the entries have the repository that it builds. So give each repository whose pipelines were read whole, as `named` where another part holds it. The engine adds `more` itself where the program looks as the agents and one that is on can't sign in.

**A part says only what its `holds` names** in the definition. What else it says is left out, as are a key or a value that does not fit and one that looks like a credential. The rest counts. A kind, a fact or a relation that is not on this page is a fault, and then none of the answer counts.

These are the kinds. "Your own" is a key that begins with your vendor, which is `atlas.vendor` in the definition and else the module's name: `tracker/monitor/7`. A fact with a `*` can have several values: write the entry again for each.

| `kind` | What it is | `key` | Facts |
|---|---|---|---|
| `vendor_account` | An account of the company's at the vendor | None for the one that this connection is to. For another, your vendor and the account: `tracker/acme` | `account_ref`, `account_name`, `site`, `inbound_url`*, `region`*, `capability`* |
| `domain` | A zone that the company holds | `example.com` | |
| `hostname` | One name, or all below one | `api.example.com`, `*.example.com` | `url`* |
| `endpoint` | An address on which something answers | `https://api.example.com/v1` | |
| `certificate` | A TLS certificate that the vendor holds | Your own | `covers`*, `expires`, `issuer`, `validity`, `certificate_type` |
| `service` | Something the company runs, such as an app or a worker | Up to 40 lower-case letters, digits and hyphens: `shop` | |
| `workload` | One running unit of a service, such as a container | Your own | `image` |
| `host` | A server or a virtual machine | Your own, or `addr/192.0.2.7` for one that only its address names | `address`*, `port`, `open_port`*, `containers`, `region`* |
| `datastore` | A database or a cache | Your own | `engine`, `engine_version`, `port`, `region`* |
| `queue` | A broker, a topic or a queue | Your own | `engine`, `engine_version`, `port`, `region`* |
| `bucket` | Storage for objects | Your own, or `s3/example-files` for one of Amazon S3's, by its name. The engine names the one it keeps its own files in that way too, so the two are one entry. It is for a bucket at AWS itself, whose names are unique only there | `region`* |
| `repository` | A code repository | `github.com/acme/shop` | `default_branch`, `visibility`, `status`, `pull_mirror_of`, `push_mirror_to`, `imported_from` |
| `pipeline` | What builds or deploys code | The key of what it builds, a hash sign and its name: `github.com/acme/shop#ci.yml` | `last_result`, `pipeline_state`, `runner`, `required` |
| `monitor` | A monitor or an alert | Your own | `monitor_state`, `state_since` |

Each can also have a `name`, a `purpose`, an `environment` and an `importance`. The last three are for a person to decide, and from a program they are a suggestion.

A key of your own, and the name of a pipeline, is made of letters, digits and `. _ ~ : + -`. It has up to 128 characters between two slashes and 512 in all, and none of its parts begins with a dot. In a name of the vendor's, write every byte but letters, digits and `. _ + -` as `~` and its two hex digits, so that no two names have one key: `eu west` is `eu~20west`.

**Write no `key` for the account that this connection is to**, in an entry or in a line to it. The engine has an entry for it already, and makes its key of the settings, as `atlas.account` in the definition says: `Example Team` is `example-team` there. For another account, the vendor's id for it follows your vendor and a slash: up to 128 letters, digits and `. _ : / -`, of which the first and the last are a letter or a digit. The atlas has the key of an account and of a repository in lower case, whichever way you write it. A repository's is the address of its page without the scheme, a port and `.git`. That is what the engine makes of an address too, so what a program, a mirror and the repository's own files say comes to one entry.

| Fact | Its values |
|---|---|
| `environment` | `production`, `staging`, `development`, `test` |
| `importance` | `critical`, `standard`, `experimental` |
| `capability` | `chat`, `tracker`, `knowledge`, `code_hosting`, `ci`, `monitoring`, `alerting`, `dns`, `cdn`, `compute`, `object_storage`, `database`, `email`, `model_api`, `app_delivery`, `identity`, `analytics`, `monetization`, `advertising` |
| `validity` | `active`, `pending`, `failed`, `expired`, `inactive` |
| `certificate_type` | `universal`, `advanced`, `custom` |
| `engine` | `postgres`, `mysql`, `mariadb`, `sqlite`, `redis`, `valkey`, `mongodb`, `elasticsearch`, `opensearch`, `clickhouse`, `nats`, `kafka`, `rabbitmq`, `other` |
| `visibility` | `public`, `private`, `internal` |
| `status` | `importing`, `active`, `archived` |
| `last_result` | `queued`, `running`, `passed`, `failed`, `errored`, `cancelled`, `skipped` |
| `pipeline_state` | `active`, `disabled` |
| `runner` | `external`, which says that it runs at the vendor |
| `required` | Whether a change waits for it to pass: `yes`, `no` |
| `containers` | Whether the host runs any: `yes`, `no` |
| `monitor_state` | `ok`, `warn`, `alert`, `no_data`, `unknown` |
| `name`, `purpose`, `account_name`, `issuer` | A name, cut at 120 characters: `Shop is up` |
| `account_ref` | The vendor's id for the account, such as `acme` |
| `site`, `inbound_url`, `url`, `pull_mirror_of`, `push_mirror_to`, `imported_from` | An address with its scheme, such as `https://example.com/shop`, without a query or a password |
| `covers` | The name of a host, such as `example.com` or `*.example.com` |
| `address` | The name of a host, or an IP address such as `192.0.2.7` |
| `port`, `open_port` | From `1` to `65535` |
| `region` | The vendor's code for it, such as `eu-west-1` |
| `engine_version` | Up to 32 letters, digits, dots, plus signs and hyphens, such as `17.2` |
| `image` | As its registry names it, such as `registry.example.com/shop:1.2` |
| `default_branch` | A branch, such as `main` |
| `expires`, `state_since` | A time, such as `2027-03-01T00:00:00Z` |

And these are the relations:

| `as` | From | To |
|---|---|---|
| `runs_on` | `service`, `workload`, `datastore`, `queue` | `host`, `vendor_account` |
| `depends_on` | `service` | `service`, `datastore`, `queue`, `bucket`, `endpoint`, `vendor_account` |
| `exposes` | `service` | `endpoint` |
| `resolves_to` | `hostname` | `host`, `endpoint`, `hostname` |
| `in_zone` | `hostname`, `certificate` | `domain` |
| `served_by` | `domain` | `vendor_account` |
| `fronted_by` | `hostname`, `endpoint`, `service` | `vendor_account` |
| `built_from` | `service`, `pipeline` | `repository` |
| `deployed_by` | `service`, `endpoint`, `hostname` | `pipeline` |
| `monitored_by` | `service`, `endpoint`, `hostname`, `host`, `datastore`, `queue` | `monitor`, `vendor_account` |
| `secured_by` | `hostname` | `certificate` |
| `belongs_to` | `domain`, `hostname`, `endpoint`, `certificate`, `service`, `host`, `datastore`, `queue`, `bucket`, `repository`, `pipeline`, `monitor` | `vendor_account` |

### `tool`

An agent calls a tool.

```json
{"tool": "find_person", "args": {"name": "ana"},
 "agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}, "level": "read", "scope": ["p-7"]}}
```

The `level` or `permissions`, the `scope` and the `grants` are what the company gives the agent, as in [`accounts`](#accounts). **Where the vendor does not hold it to them, your program has to**, as where a key reaches a whole account.

**`as` says whom the call is for**, where the definition leaves the company that choice:

```yaml
agent:
  access: {by: program, company: default}
```

| `as` | |
|---|---|
| `own` | The agent has an account that your program made, which is there and can sign in. The engine refuses the calls of one whose account isn't there yet, and does not ask |
| `company` | The agent works with the company's account. Sign as the company: the engine sends nothing that signs with the agent's own, and `settings` has nothing of what is kept for it |

With `company: default` an agent works as the company until somebody gives it an account of its own, and with `company: allowed` it has its own until somebody chooses the company's. In [`accounts`](#accounts) and [`change`](#change), an agent that works as the company is one that is turned off: `"on":false`. Its account is turned off and kept. Without `company` in the definition there is no `as`.

The engine has held `args` to the definition: what isn't `optional` is there, and each is of its kind, a text, a number, true or false, or a list of texts.

```json
{"output": "Ana Torres"}
```

`output` is what the agent reads, 24,000 characters at the most: a text as it is, and anything else as the JSON it is. A tool that has nothing to say leaves it out.

### `plan`

An agent calls a tool that an administrator may have to allow. In place of `writes`, such a tool has `asks`: the most that a call of it may come to.

```yaml
tools:
  publish:
    about: Publish a change to an app.
    args: {version: {about: Which version.}}
    by: program
    asks: {for: public}
```

**The program plans the call, and the engine makes it.** The program looks, and answers what the call would change and the requests that do it. The engine shows that to an administrator, and sends the requests itself once they allow it.

```json
{"tool": "publish", "args": {"version": "2.1"},
 "agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}, "level": "write", "scope": ["p-7"]}}
```

This is the question of a [`tool`](#tool). The engine has the agent say why it calls, for the administrator to read, and that is not among the `args`.

```json
{"class": "public",
 "to": "release version 2.1 of Acme Mail and tell a customer",
 "final": true,
 "account": {"id": "1234567890", "name": "Acme Mail"},
 "target": "versions/8a2f",
 "changes": [
   {"about": "Version 2.1", "to": "release it to everyone",
    "fields": [{"name": "state", "label": "State", "before": "Pending release", "after": "On sale"}]},
   {"about": "The reply to a review", "to": "publish it",
    "text": "Version 2.1 is out, and its search is fast.", "at_most": 4000,
    "answers": {"excerpt": "The search is slow.", "rating": 2, "author": "Bo"}}],
 "notes": ["The key may not read the release notes, so nobody looked at them."],
 "judged": {"build": "42"},
 "each": false,
 "writes": [
   {"to": "release version 2.1", "method": "POST", "url": "https://api.example.com/v1/releases", "as": "company",
    "headers": {"content-type": "application/json"}, "body": ["{\"version\":\"8a2f\"}"],
    "answer": {"id": "data.id"}},
   {"to": "publish the reply", "method": "PUT", "url": "https://api.example.com/v1/reviews/7/reply", "as": "company",
    "body": ["Version 2.1 is out, and its search is fast."]}]}
```

| Key | What it holds |
|---|---|
| `class` | What kind of call it is. It has to be there |
| `to` | What the call does, as the middle of the question "May Ada … at Acme?": one line of at most 160 characters, with no full stop or question mark at its end. It has to be there |
| `final` | Whether nobody can undo it. The administrator then has to say that they know |
| `account` | What the call is made in, such as an app or an ad account: its `id`, and its `name` for people. The engine makes one allowed call at a time in it. Left out, it is the whole connection |
| `money` | What a call of the class `spend` [adds to a day](#what-a-call-spends) of its account. It has to be there for that class, with the `account`, and no other class has it |
| `target` | The id of the one thing that changes, for the access log. Left out where there are several |
| `changes` | What the administrator reads, 1 to 10. Only the class `operate` needs none |
| `notes` | What they should know besides, 10 at the most, each of up to 600 characters |
| `judged` | Whatever else the plan rests on, any JSON of at most 64 KiB |
| `each` | Whether every write stands by itself, as ten replies do |
| `staged`, `undo` | Whether [nothing takes effect before the last write](#a-call-that-is-done-whole-or-not-at-all), and the request that throws away what the others began |
| `writes` | The requests in their order, 1 to 50, whose addresses and bodies come to 256 KiB at the most. They have to be there |

The id of an account, and of a target, is at most 128 letters, digits and `_.:/-`, and begins with a letter or a digit.

Each class is above the ones before it. A plan has the highest that fits, and none above the tool's `asks`. A call that comes to more is refused, and the agent is told which of its tools is for that.

| `class` | The call |
|---|---|
| `operate` | Nobody outside the company sees it, and it costs nothing. The engine asks nobody, and makes it at once. So pausing an advert or lowering a budget is one, and nothing holds it up |
| `public` | Customers can see it, or anybody else outside |
| `spend` | It has to do with what an ad account can spend in a day, such as a budget, or a bid within one |
| `admin` | It manages the account itself, such as its members and its keys, or costs money that is no part of a day's, such as a refund |

A change has the keys below. Its words are shown in one line, all but the `text`, and what is too long for that is cut. That loses nothing, since the administrator has every request whole beside it.

| Key | What it holds |
|---|---|
| `about` | Which thing changes, in up to 200 characters. It has to be there |
| `to` | What becomes of it, where that differs from one change to the next. It is written as the plan's |
| `fields` | The values that change, 40 at the most: the `name` of each, a `label` of up to 80 characters where the name does not say it well, and what it is `before` and `after`, in up to 2,000 characters each |
| `text` | What is published, all of it, in at most 64 KiB. It is never cut. The text that it takes the place of is a field with a `before` alone |
| `at_most` | How many Unicode characters the vendor takes of the `text`. Leave it out where the vendor counts in another way. A plan with a longer text is not taken, so refuse the call yourself where it is too long: the agent then reads why |
| `answers` | What the text replies to: an `excerpt` of up to 1,000 characters, a `rating`, and the `author` in up to 200. Only the administrator sees the author, so name them nowhere else |

A write is a [request](#requests) without `agent`, `keeps` and the place of a secret. Where the auth signs with an agent's own, that is the agent who calls. It has three keys more:

| Key | What it holds |
|---|---|
| `name` | What later writes call it by, where they need [an id that it brings](#requests-that-build-on-each-other) |
| `to` | What it does, written as the plan's. It has to be there where there are several |
| `answer` | What the agent reads of the vendor's answer: the path to each value, by a name for it. A path to every item of a list, such as `items[].id`, brings all of them, and one to an object or to a whole list brings nothing. Without an `answer` the agent reads that it was done |

The name of a field, of a write, and one under `answer`, is written as those in the definition are: small letters and digits with single underscores between them, a letter first, and at most 40 characters.

**A plan comes out the same for as long as nothing has changed.** The engine asks as the agent calls, whenever somebody opens the call, and twice more once it is allowed. **The administrator allows all of it but the `notes`**, so where one word is another by then, nothing is sent, and the agent has to call again. Leave out the time and anything random, keep each list in one order, and leave out what moves by itself, such as a counter. What may move and is worth knowing all the same is a note. The amounts of `money` may move [within bounds](#what-a-call-spends).

Where there is nothing to do, that is a refusal: `{"refused": {"said": "Version 2.1 is on sale already."}}`.

**The writes go out one after another, in two minutes for all of them.** The first that fails stops the rest, unless `each` is `true`. None is sent a second time, except where the vendor said that it was busy. The program is not asked again. The agent reads of each write whether it was made, was refused, was not sent, or may have been done. It may have been done where no answer came, where one broke off or was too long to read, and where it was `down`: a gateway says that of a request that was done, too.

#### Requests that build on each other

A new ad set goes into a campaign that the same call creates. Its id is there only once the vendor has made it, and the program is not asked again between the two. So the plan says where the id goes:

```json
{"class": "operate",
 "to": "create the campaign Spring and its ad set, both paused",
 "writes": [
   {"name": "campaign", "to": "create the campaign", "method": "POST", "url": "https://api.example.com/v1/campaigns", "as": "company",
    "body": ["{\"name\":\"Spring\"}"], "answer": {"id": "data.id"}},
   {"to": "create its ad set", "method": "POST", "url": ["https://api.example.com/v1/campaigns/", {"from": "campaign.id"}, "/sets"],
    "as": "company", "body": ["{\"campaign\":\"", {"from": "campaign.id"}, "\"}"]}]}
```

**`{"from": "campaign.id"}` is a piece of a body or of a `url`**, which is then a list of texts and such pieces. It names an earlier write and one of the names under its `answer`. The administrator reads `{campaign.id}` in its place.

**Only an id goes there**, of the kind that an account has: at most 128 letters, digits and `_.:/-`, the first a letter or a digit. It is written as it is, so the quotes around it are the program's, and it can't be a host or a part of one. Where the vendor's answer has none, or several, the first write stands and nothing more is sent.

**Point the `answer` at the id that the vendor made**, and never at a text that the agent chose, such as a name. The administrator allows a request with a gap in it, and what fills the gap has to be the vendor's.

#### A call that is done whole or not at all

Some vendors have drafts: a few requests fill one, and the last publishes it. A plan for that has `staged`, two writes or more, and no `each`:

```json
{"class": "public",
 "to": "release version 2.1 to everyone",
 "changes": [{"about": "Version 2.1", "fields": [{"name": "state", "before": "Draft", "after": "On sale"}]}],
 "staged": true,
 "writes": [
   {"name": "edit", "to": "open an edit", "method": "POST", "url": "https://api.example.com/v1/edits", "as": "company", "answer": {"id": "id"}},
   {"to": "put version 2.1 in it", "method": "PUT", "url": ["https://api.example.com/v1/edits/", {"from": "edit.id"}, "/release"], "as": "company",
    "body": ["{\"version\":\"8a2f\"}"]},
   {"to": "publish it", "method": "POST", "url": ["https://api.example.com/v1/edits/", {"from": "edit.id"}, ":commit"], "as": "company"}],
 "undo": {"to": "throw the edit away", "method": "DELETE", "url": ["https://api.example.com/v1/edits/", {"from": "edit.id"}], "as": "company"}}
```

**The agent then reads one thing**: it was done, nothing was changed, or nobody knows.

| It stops because | `undo` | The agent reads |
|---|---|---|
| the first write is refused, or its answer has no id | Not sent: there is nothing to throw away, or nobody knows its id | Nothing was changed, and why |
| a later one is refused, has no answer or is out of time | Sent | The same |
| the last one is refused, or was never sent | Sent | The same |
| the last one has no answer | **Not sent**: it may have been done | It may have been done, so look first |

`undo` is a write without a `name`, an `answer` and a file. The administrator reads it with the others. Leave it out where the vendor drops a draft that nobody uses. Google Play gives [each edit a time at which it expires](https://developers.google.com/android-publisher/api-ref/rest/v3/edits), and an edit that is left over there is no harm.

#### What a call spends

A tool can ask for `spend` where the definition says which accounts the company limits:

```yaml
spend:
  account:
    label: Ad account
    hint: The number after act_ in the address of the page with your adverts.
    example: act_1234567890
    shape: {pattern: "act_[0-9]{1,18}", says: act_ and digits}
  note: Acme can spend more than a daily budget on a single day.
```

The company sets two limits for each of its accounts: what one call may add to what the account can spend in a day, and what a day may come to. The engine holds a plan to both, before it asks anybody and again before it sends anything. The program works the amounts out, and is not told the limits.

```json
{"class": "spend",
 "to": "raise the budget of Summer to 50 EUR a day",
 "account": {"id": "act_1234567890", "name": "Acme"},
 "money": {"currency": "EUR", "adds": "10000000", "daily": "320000000", "serves": true, "state": ""},
 "target": "campaigns/77",
 "changes": [{"about": "Summer", "fields": [{"name": "daily_budget", "label": "Daily budget", "before": "40 EUR", "after": "50 EUR"}]}],
 "writes": [{"method": "POST", "url": "https://api.example.com/v1/campaigns/77", "as": "company", "body": ["{\"daily_budget\":5000}"]}]}
```

| Key | What it holds |
|---|---|
| `currency` | The account's own, as the vendor has it now: three capital letters |
| `adds` | What the call adds to what the account can spend in a day. It is `"0"` for one that adds nothing, such as a bid, and below that for one that takes something off |
| `daily` | What the account can spend in a day without the call |
| `serves` | Whether the vendor shows the account's adverts. Where it does not, the engine refuses the call |
| `state` | The vendor's own word for why it does not |

**An amount is a whole number of millionths of the currency, as text**: `"10000000"` is 10 EUR. Work it out in whole numbers from what the vendor writes, since a number with a fraction loses some of them. An amount that is missing is not taken for 0.

**What an account can spend in a day** is the budgets of all its campaigns that are switched on and have not ended, also of those that show no adverts right now. A daily budget counts as it is, one that several campaigns share counts once, and one for a whole campaign counts as what is left of it over the days that are left, rounded up. `adds` counts in the same way.

**The amounts may have moved once the call is allowed**, since others work in the account too. Then `daily` may be any other, and `adds` less than what was allowed, but not more. The `currency` has to be the same. The engine holds the new amounts to the limits as they are by then. So of two calls that are allowed, each within the limits, the second is not made where the first has left no room for it.

#### Files that a call sends

An agent can give a tool one of the files it shares with the company, such as a screenshot. The argument is then of the `kind: file`, and the tool has `by: program` and `asks`:

```yaml
tools:
  illustrate:
    about: Show a picture beside a product.
    args: {product: {about: Which product.}, picture: {about: What to show., kind: file}}
    by: program
    asks: {for: public}
```

**The program learns what the file is, and never has its content:**

```json
{"tool": "illustrate",
 "args": {"product": "p-12",
          "picture": {"name": "mug.png", "size": 48000, "type": "image/png",
                      "sha256": "bb918147fe10391b43adeba4bd21b9ef32e5bd6c5076c3517733a05ed6dd0569"}},
 "agent": {"handle": "ada", "name": "Ada", "settings": {}}}
```

| Key | What it holds |
|---|---|
| `name` | What it is called, without the folders it is in |
| `size` | How many bytes it has |
| `type` | Its media type |
| `sha256` | The SHA-256 of its content, in hexadecimal with small letters |

**A write says where in its body the file goes**, by `args.` and the argument's name:

```json
{"class": "public",
 "to": "show a picture beside Mug",
 "changes": [{"about": "Mug", "to": "show mug.png beside it"}],
 "writes": [
   {"method": "PUT", "url": "https://api.example.com/v1/products/p-12/picture", "as": "company",
    "headers": {"content-type": "image/png"}, "body": [{"file": "args.picture"}]}]}
```

The engine reads the file as it sends the write, and sends it whole and as it is. The files in one write come to 64 MiB at the most, and the 256 KiB are for everything else. An auth that adds to a body signs none with a file in it. An API that takes a file in several parts and asks for its MD5, as App Store Connect does for screenshots, can't be sent one.

**An argument of the `kind: files` is a list of them**, in the agent's order, with at least one file in it and none twice. In all its arguments together a call has 20 files at the most. The program learns the same of each file:

```json
{"args": {"product": "p-12",
          "shots": [{"name": "front.png", "size": 48000, "type": "image/png",
                     "sha256": "bb918147fe10391b43adeba4bd21b9ef32e5bd6c5076c3517733a05ed6dd0569"},
                    {"name": "back.png", "size": 51200, "type": "image/png",
                     "sha256": "f0e4c2f76c58916ec258f246851bea091d14d4247a2fc3e18694461b1816e13b"}]}}
```

A write names one by its place in the list, counted from 0: `{"file":"args.shots[0]"}` is the first.

**In a form, the file is a piece between two texts. Work the boundary out of all that the form holds**, such as the SHA-256 of its texts and of each file's `sha256`. It then comes out the same each time the call is planned, and nothing in the form can hold it. With one that is known beforehand, whoever made the file, or gave one of the texts, could end their part early and add fields of their own. The `name` is theirs too, so escape it as a form has it.

**What an administrator allows is the file's content.** They see each file that the writes send, and can open it. Where it has another content by the time the call is made, nothing is sent. A file that no write sends is not shown to them.

**Only the writes of a plan send a file.** A request of the program's own that names one is refused.

### `chat_thread`

What was said in a thread? This is for an app that the company's people and agents talk in:

```yaml
jobs:
  chat:
    status:
      every: 45s
      set:
        post: https://api.chat.example.com/typing
        json: {channel: "{args.channel}", thread: "{args.thread}", text: "{args.text}"}
    thread: {by: program}

webhook:
  events:
    - when: {type: message}
      did: Somebody wrote in a channel
      for:
        - {account: "mentions[]", waits: true, because: You were named}
        - {followers: true, because: You are in this thread}
      by: user
      text: text
      chat: {channel: channel, message: id, thread: thread_id}
```

`chat` says where the message of an event stands, and what it belongs to follows from that, so such an event has no `about`. Leave `thread` out for an app that has none, and add `direct: true` to an event for direct messages, whose whole channel is one conversation. `status` is what the app shows while an agent works on an answer: a request that is sent again after each `every`, and `clear`, another one, where the app does not take it away by itself. `jobs: {chat: {}}` is enough for an app that has neither.

A message to everybody in a channel at once, such as Slack's `<!here>`, is an entry of its own in `events`, found by `has` in its text, that wakes by `addressee`: an agent that does not answer it is not in the thread afterwards.

**`followers` are the agents that an event about the same thing named before, or that acted in one**, for 90 days, in a chat as at any other app. `follows` on an event says how long it is for whoever acted: `follows: false` for not at all, or a length of time from `1h` to `2160h`. A comment such as "@bo, yours" hands a page over, so its writer should not hear of all that Bo does to it. Whoever an entry names follows for 90 days all the same, and an agent that followed before still does. The lead that `project` or `space` finds is told of that one event and does not follow by it.

The program is asked when an agent was woken by a message under another one. The agent is shown what was said there beside that message.

```json
{"agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}},
 "channel": "C7", "thread": "1042", "most": 100}
```

| Key | What it holds |
|---|---|
| `agent` | The agent that was woken, whose account reads the thread |
| `channel`, `thread` | Where it is, as the event had them: `thread` is the message that the others are under |
| `most` | How many messages are wanted: that one, and the newest |

```json
{"messages": [
  {"id": "1042", "by": "u-7", "text": "The build is red.", "files": ["log.txt"]},
  {"id": "1066", "name": "Deploy bot", "text": "Rolled back."}],
 "older": 12, "short": false}
```

| Key | What it holds |
|---|---|
| `messages` | They, the oldest first. The `id` is what the event of it calls the `message` |
| `by`, `name` | The account that wrote it, as an event names one: the engine reads off it which words are the agent's own. A message that no account wrote, such as a workflow's, has a `name` |
| `text`, `files` | What it says, 65,536 characters at the most, and the names of the files that came with it |
| `older` | How many are left out between the first and the others |
| `short` | Whether the newest are missing, as where the app lists a thread from its start and there was no time to come to its end |

A `refused` is that this account may not read the thread. After that, and after a `failed`, the agent works without it, and is told to read the thread itself.

### `tracker_projects`

Which of these projects are there? This is for an app that keeps work:

```yaml
jobs:
  tracker:
    by: program
    items: "https://{company.site}.example.com/browse/{key}"
```

A company chooses such an app as its tracker, by the name of its connection. `items` is where an item's page is, and links to one are then drawn with the app's logo and the item's key. It has `{key}` once, alone between two slashes, no query, and a value of the company's, so that nobody else's items pass for the company's. It asks the program nothing. Each of the two may be left out, and not both. An event has to say which item it is about (`work`), or the job is refused.

The engine asks while the company has the app as its tracker, on every look at the connection. The keys are what the company wrote as the `project` of a unit or an agent, in capital letters, 100 at the most in one question.

```json
{"keys": ["ENG", "OPS"]}
```

```json
{"projects": ["ENG"]}
```

`projects` are those of the `keys` that are there, in any case, and an empty list where none is. Each one that is left out is a problem on the connection's page: work there reaches nobody. So say nothing you don't know. A request that failed is a failed run or a `refused`, and never a shorter list. A program that [looks as the agents](#questions) names a project that any of them sees, and is asked only while all that are on can sign in.

### `knowledge_search`

Which pages is this best found in? This question and the five after it are for a wiki:

```yaml
jobs:
  knowledge:
    by: program
    pages: "https://{company.site}.example.com/wiki/{space}/{id}"

webhook:
  events:
    - when: {type: page_updated}
      did: A page was changed
      tells: {page: {id: page.id, space: page.space.key}}
```

A company chooses such an app as its knowledge base, by the name of its connection. **The engine keeps no copy of a page**: it searches the app each time an agent does, and an agent reads and writes pages with the module's own tools. The engine itself reads one space, where the company keeps the instructions for its agents' tools (its tool skills). And it has pages written, with the company's account, when an administrator publishes a folder of Markdown there (`crewlet knowledge import`).

- `pages` is where a page is, and links to one are then drawn with the app's logo. It has `{id}` once and may have `{space}`, the key of the page's space, each alone between two slashes. It has no query, and a value of the company's. It may be left out.
- `tells: {page: …}` on an event says that this page was written, moved, removed or brought back. It says its `id`, and its `space` where the delivery has the key. The engine then reads that page again at once, if it may be a tool skill. Without such an event it finds out within minutes.
- An event with a `space` in its `for` wakes whoever has that space. One in the space of the tool skills wakes nobody.

```json
{"agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}},
 "text": "how do we deploy", "within": ["ENG", "OPS"], "most": 15}
```

| Key | What it holds |
|---|---|
| `agent` | Whose account searches. Left out where it is the company's: the agent has none of its own there |
| `text` | What to look for, 400 bytes at the most. These are an agent's words and no query in the app's own language, so escape what means something there |
| `within` | The keys of the spaces to search. Left out, it is all that the agent's account can read. A search as the company always has some |
| `most` | How many pages are wanted, 15 at the most |

**With an `agent`, a request may be signed with the agent's own alone**, and one that is signed with the company's is refused. What this account may not read must not be found.

```json
{"pages": [{"id": "7", "space": "ENG", "title": "Deploying", "url": "https://acme.example.com/wiki/ENG/7",
            "text": "Tag the release, then wait for the checks.", "above": ["Runbooks"]}]}
```

`pages` are the best first, and an empty list where nothing was found. `id` and `title` are needed. A page whose `space` is none of `within` is not shown. `text` is what the page says or what the app shows of it, 64 KiB at the most, and an agent reads the piece of it where its words are. Leave it out where it costs a request for each page. `above` are the titles of the pages it is under, the outermost first, 50 at the most.

A `refused` is that this account may not search. The agent then reads whose account it was and what `said` and `remedy` say.

### `knowledge_pages`

Which pages does this space have?

```json
{"space": "TS"}
```

```json
{"pages": [{"id": "7", "title": "Deploying", "version": "12"}]}
```

These are all of them, with those under other pages and without those in the trash. **One that is left out is taken from every agent**, so an answer that may lack some is a failed run. A space that isn't there, or that nobody who looks can see, is a `refused` and never an empty list.

`version` is any text that is another one after every edit of the page's title or text. A page that has the same one as before is not read again. Leave it out where the app can't promise that.

A space with more than 1,000 pages is `{"over": true}` instead of `pages`.

**Before a page is published the question has `titles`**, 50 at the most, or a `label`, and never both. It is then about the pages of the space that have one of these titles, or that carry the label, and about no others:

```json
{"space": "ENG", "titles": ["Deploying", "Runbooks"]}
```

- A title is the same in any case. List every page that has one, as a wiki may have two of the same.
- A page whose title is only like one of them is refused: it would be written over. Most searches find such pages too, so compare the titles yourself.
- One that is left out is made a second time.

### `knowledge_read`

What do these pages say?

```json
{"ids": ["7", "8", "9"], "most": 65536}
```

```json
{"pages": [{"id": "7", "space": "TS", "title": "Deploying", "version": "12", "text": "Tag the release.\n"},
           {"id": "8", "gone": true},
           {"id": "9", "space": "TS", "title": "All that happened", "over": true}]}
```

There are 20 `ids` at the most, and each has to be in the answer once. `text` is the page as Markdown, up to `most` bytes, and `over` is that it says more: leave the text out then. `gone` is that the page is there no more, or in the trash, and needs nothing beside it. Any other page has its `space`, which may be another one by now.

**A block of code keeps its lines as they are.** Most wikis make something else of a `---`, so the head of a tool skill stands in such a block on the page, and has to come out as it was written. `version` is the one that `knowledge_pages` would give.

### `knowledge_spaces`

Which of these spaces are there? The engine asks while the company has the app as its knowledge base, on every look at the connection. The keys are what the company wrote as the `space` of a unit or an agent and under `knowledge`, in capital letters, 100 at the most in one question.

```json
{"keys": ["ENG", "TS"]}
```

```json
{"spaces": ["ENG"]}
```

It is answered as [`tracker_projects`](#tracker_projects) is: `spaces` are those of the `keys` that are there, and each one that is left out is a problem on the connection's page. It is asked before a folder is published too, about the spaces of its files.

### `knowledge_write`

Write a page with the company's account. A new one:

```json
{"space": "ENG", "under": "7", "title": "Deploying", "text": "Tag the release.\n", "labels": ["runbook"]}
```

Or one that is there, as it was at `version`:

```json
{"id": "8", "version": "12", "title": "Deploying", "text": "Tag the release.\n", "labels": ["runbook"]}
```

| Key | What it holds |
|---|---|
| `id`, `version` | The page to change, as [`knowledge_pages`](#knowledge_pages) said them. `version` is left out where that had none |
| `space`, `under` | Where a new page goes: the key of its space, and the id of the page it stands under. Without `under` it is at the top. **A page that is there is never moved**, so neither is said of one |
| `title` | A single line |
| `text` | All that the page says from now on, as Markdown, 512 KiB at the most. **A tool skill's begins with a block of code**, whose lines have to be on the page as they are here, since `knowledge_read` hands them back |
| `labels` | 20 at the most, to be added to those the page has. None is taken from it |

```json
{"id": "8", "version": "13", "url": "https://acme.example.com/wiki/ENG/8", "labels": ["runbook"]}
```

`id` is needed, and is the question's where that had one. `labels` are those of the question's that the page has now: one that the app didn't take is left out, and the page is written all the same. An app without labels has none in its answer, and its tool skills are then never taken away by an import.

**Somebody's edit is not written over.** Where the page is at another version by now, write nothing and answer `{"not_made": "moved"}`. Have the app itself compare it, where it can. A `refused` is a page that the account may not write, or that is locked: the administrator reads why, and the other pages are written.

### `knowledge_delete`

Take a page away with the company's account, to the app's trash where it has one:

```json
{"id": "8"}
```

```json
{}
```

The answer is the same where the page is there no more. The engine asks it only of a tool skill that an import wrote and no file is any more.

### `code_change`

How does a change stand? That is a pull request, or whatever the host calls one. This question and the eight after it are for an app that has the company's code:

```yaml
jobs:
  code_host:
    by: program
    called: pull request
    repositories: "https://code.example.com/{owner}/{name}"
    changes: "https://code.example.com/{owner}/{name}/pull/{number}"
    shown: "{repository}#{number}"
    under: ["{company.org}"]
```

**The program says how things stand, and the engine decides what follows**: whose approval counts, whether a change may be merged, and what goes on once it is.

```json
{"agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}},
 "repository": "acme/web", "number": 42, "reviews": true, "files": true}
```

| Key | What it holds |
|---|---|
| `agent` | Whose account the program looks with. Each of the nine is about one agent, and its answer is what that account sees |
| `repository` | Its path as `repositories` has it: `acme/web`, or more parts where that has `{repository}` |
| `number` | The change's |
| `reviews` | Whether `waits_for`, `reviewed`, `approved` and `merges_itself` are wanted |
| `files` | Whether `paths` and `whole` are. These and the reviews take more requests, and nobody reads them where they are not wanted |

```json
{"title": "Make the search fast", "state": "open", "author": "bo-lind", "draft": false,
 "head": "32fd02a4c8170a84154c5af73060d0cd1c79909f", "base": "main", "labels": ["search"], "added": 120, "removed": 14,
 "merges": "held", "why": "A review is missing",
 "waits_for": ["ana-torres"], "reviewed": ["cyd"], "approved": ["cyd"], "merges_itself": true,
 "paths": ["search/index.go", "search/find.go"], "whole": true}
```

| Key | What it holds |
|---|---|
| `title` | What people call it |
| `state` | `open`, `merged`, or `closed` without a merge. It has to be there |
| `at` | When it was merged or closed. It has to be there once it is |
| `author` | The account that opened it |
| `draft` | Whether its author says that it is not ready |
| `head`, `base` | Its newest commit, and the branch it goes into. An open one has both |
| `merged_as` | The commit that `base` moved to with it |
| `labels` | Their names, 500 at the most |
| `added`, `removed` | How many lines |
| `merges` | Whether the host would merge it now: `clean`, `conflict` where its base has changed the same lines, or `held` by a rule of the base. Leave it out while the host has not said |
| `why` | The host's own word on that |
| `waits_for` | The accounts that were asked for a review and have given none |
| `reviewed`, `approved` | The accounts that gave one of `head`, and those whose latest one approves it. The engine passes over the author's |
| `merges_itself` | Whether the host merges it as soon as it may |
| `paths`, `whole` | The files it touches, a renamed one by both its names, and whether these are all of them. The engine reads 10,000 |

A commit is its whole id, of 40 or 64 digits. An account is the id by which the definition's events name it, and 1,000 of them are the most.

**A `refused` is this account's alone**: it may not see the change, or for this account there is none. The engine asks with another agent's then, where any will do. The `remedy` is what would let this one. Leave it out where the account just does not reach the repository, since people are told the remedy of whoever has one. Everything else that goes wrong is a `failed`, also where the host asked for fewer requests: the engine has seen that itself, and gives the host time.

### `code_checks`

What does a branch require of a change before it is merged there, and what was reported on a commit?

```json
{"agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}},
 "repository": "acme/web", "branch": "main", "commit": "32fd02a4c8170a84154c5af73060d0cd1c79909f", "declared": false}
```

The `agent` and the `repository` are those of a [`code_change`](#code_change). Without a `commit` it is the branch's newest. `declared` is whether the company requires checks of its own. Where it doesn't, and the branch requires none either, nobody reads the reports, so leave them out.

```json
{"required": [{"name": "build", "by": "app-7"}], "unsaid": false,
 "reports": [{"name": "build", "by": "app-7", "account": "builder", "result": "passed"}],
 "unread": [{"needs": "Statuses: read", "unnamed": true}]}
```

| Key | What it holds |
|---|---|
| `required` | What the branch requires, by its `name`. A host that ties a check to one reporter says so in `by` |
| `unsaid` | Whether the account can't read what the branch requires. **That is not the same as none** |
| `reports` | Everything that was reported, the newest first. Where one reporter said two things of one check, the first counts. `by` is the reporter, by the same id as in `required`, and `account` the account behind the report |
| `unread` | The kinds of report that the account may not read: the permission that it `needs`, as the host's people know it, and whether such a report is `unnamed`, which is that it has no `by` |

| `result` | The check |
|---|---|
| `passed` | It is good |
| `failed` | It is not |
| `pending` | It has not ended |
| `skipped` | It did not run, and the host lets that stand |

**What an agent reports counts for nothing, and the engine tells an agent by the `account` alone.** So leave that out only for a report that no account can make, such as one of the host's own pipeline.

An answer has 5,000 checks and reports at the most. A longer one is not taken, since the check that failed could be among the rest.

### `code_contains`

Is a commit in the history of another one, or of a branch?

```json
{"agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}},
 "repository": "acme/web", "ancestor": "85de840f8b53a6677c4c23e9de47f3b377250cc9", "branch": "main"}
```

The `agent` and the `repository` are those of a [`code_change`](#code_change). The `ancestor` is looked for in the history of a `commit`, or of the newest one of a `branch`: the question has one of the two. A commit is in its own history.

```json
{"contains": true}
```

`contains` has to be there.

### `code_merge`

Merge a change.

```json
{"agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}},
 "repository": "acme/web", "number": 42, "head": "32fd02a4c8170a84154c5af73060d0cd1c79909f", "method": "squash"}
```

The `agent`, the `repository` and the `number` are those of a [`code_change`](#code_change), and the `method` is `merge` or `squash`. **The change is merged at `head` or not at all**, since that commit is what somebody approved. Have the host itself compare it, where it can.

```json
{"commit": "17549890bdd0f13d96d84d72cc6bfeffef52c67c"}
```

`commit` is the one that the base moved to. Where the host did not merge a change that the agent may merge, `not_made` says why, as in `{"not_made": "moved"}`:

| `not_made` | The change |
|---|---|
| `moved` | It has a newer commit than `head` |
| `held` | It has a conflict, or a rule of its base is in the way |

**The merge is the agent's own.** The engine sends no request of this run that may change something, unless its `as` signs with something of the agent's.

### `code_repositories`

Which repositories does this agent's account reach?

```json
{"agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}}}
```

The `agent` is that of a [`code_change`](#code_change).

```json
{"repositories": [{"path": "acme/web", "branch": "main", "stamp": "2026-12-26T18:04:11Z"}, {"path": "acme/shop", "branch": "trunk", "archived": true}]}
```

Each has its `path`, its default `branch`, and `archived` where nobody can change it any more. List one whose code the account may not read, too. A list of more than 10,000 is not taken.

`stamp` is any text of up to 1,000 bytes that is another one once the `branch` may have moved, such as the time of the last push. With the stamp it had when its [files](#code_files) were read, a repository is not asked about again. Leave it out where the host's list says nothing of the kind.

### `code_branches`

Which branches does a repository have?

```json
{"agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}}, "repository": "acme/web"}
```

The `agent` and the `repository` are those of a [`code_change`](#code_change).

```json
{"branches": ["main", "release/2"], "more": true}
```

`branches` has 500 at the most, and `more` is whether there are others.

### `code_commit`

Which commit is a branch at? This question and the two after it are for a code host with `files: true`:

```yaml
jobs:
  code_host:
    by: program
    files: true
    # and all that a code_change needs

atlas:
  parts:
    repositories:
      by: program
      label: Repositories
      needs: Read repositories
      holds: [{kind: repository}]
```

The engine reads the deploy and dependency files of each default branch that way, such as `compose.yaml` and `package.json`, and puts what they declare on the [atlas](#atlas). It stands beside the repository there, so a part of the atlas has to hold `repository`. **Which files are read, and what one means, is the engine's to say.**

```json
{"agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}}, "repository": "acme/web", "branch": "main"}
```

The `agent` and the `repository` are those of a [`code_change`](#code_change). The engine asks as an agent whose [`code_repositories`](#code_repositories) has the repository, and as the next one where that is `refused`.

```json
{"commit": "32fd02a4c8170a84154c5af73060d0cd1c79909f"}
```

`commit` is the whole id of the newest one, and `""` for a branch without any. It has to be there.

### `code_files`

Which files does a commit have?

```json
{"agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}},
 "repository": "acme/web", "commit": "32fd02a4c8170a84154c5af73060d0cd1c79909f", "names": ["package.json", "*.tf"]}
```

The `agent` and the `repository` are those of a [`code_change`](#code_change). `names` are what the last part of a file's path can be, whatever its case. A `*` stands for any number of characters. **Leave out every other file**, since an answer has no room for all of a large repository. The next release of the engine may ask for other names, so go by the question.

```json
{"files": [{"path": "package.json", "id": "21dde942b75016fc64a4580f459418492069e818", "size": 14}, {"path": "infra/main.tf", "id": "75db792903e4383a780562a4a25e5d90df8f69bc"}]}
```

| Key | What it holds |
|---|---|
| `path` | From the root of the repository, without a slash before it |
| `id` | The whole id that git gives the file's bytes, which is its blob's |
| `size` | In bytes. Leave it out where the host's list does not say it |

List regular files alone: no directory, no submodule and no symbolic link, whose content is a path. The most is 10,000. `over` is `true` where these are not all: the host does not list the whole tree, or there are more. The engine reads none of them then.

### `code_file`

What is in a file?

```json
{"agent": {"handle": "ada", "name": "Ada", "settings": {"token": true}},
 "repository": "acme/web", "id": "21dde942b75016fc64a4580f459418492069e818", "most": 65536}
```

The `agent` and the `repository` are those of a [`code_change`](#code_change), and the `id` is one of [`code_files`](#code_files).

```json
{"bytes": "eyJuYW1lIjoid2ViIn0="}
```

`bytes` are the file's in base64, just as git has them: the engine takes no others than those that git gives the `id` to. A file without any has `""`. For one with more than `most` bytes, answer `{"over": true}` in their place.
