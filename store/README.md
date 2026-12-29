# The store

The modules Crewlet's Integrations page offers. Each has one file here, `<name>.yaml`, under the name the module gives itself:

```yaml
publisher: Acme
source: ghcr.io/acme/crewlet-stripe
versions:
  2.1.0:
    published: 2026-12-14
    digest: "sha256:…"
```

| Field | What it holds |
|---|---|
| `publisher` | Who makes the module, as the store shows it |
| `source` | The registry address its packages are at, without a version. Anyone must be able to read it without signing in |
| `versions` | Each version offered. `published` is its day, and `digest` is what `crewlet module push` printed for it |

The title, the logo, the README, the licence and what the module asks for are read out of the package, so none of them is written here.

## Listing a module

1. Publish it: `crewlet module push <folder> ghcr.io/acme/crewlet-stripe`, then make the package public.
2. Add its file here, or the new version to it, in a pull request. Never change a listed version's digest: publish a new version.
3. The `store` check fetches every version listed and reads it as an engine does. Run the same check yourself with `scripts/crewlet.sh module store store`.

**A module whose app is still part of the engine isn't listed.** Crewlet would offer it and then refuse to install it, because its own integration has the name.

A listed module is one we looked at once. It is still its author's: an engine shows what it asks for before a company installs it, and asks again when an update wants more.

## How it reaches an engine

When a change here lands on `main`, the last job of its checks builds the list, signs it and publishes it to `ghcr.io/crewlet/integrations/store`. An engine reads it from there and takes it only with our signature. Each module in the list carries its digest, so an engine installs exactly the bytes that were checked.
