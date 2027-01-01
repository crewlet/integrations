# Crewlet integrations: project conventions

This repository holds the module SDK and the project's own modules. [Crewlet Hub](https://github.com/crewlet/hublet) lists them. The plan is [crewlet/crewlet#3722](https://github.com/crewlet/crewlet/issues/3722); the engine's own conventions are in its [`CLAUDE.md`](https://github.com/crewlet/crewlet/blob/main/CLAUDE.md), and where this file says nothing, they hold.

- **This is a public repository.** Never commit a secret, a private host or a customer's name, in code, recordings or commit messages. Use `${VAR}` and `example.com`.
- **A module stands alone.** Its folder imports a released SDK and nothing else from this repository. A shortcut only our modules can take is a defect, because it hides what other authors run into.
- **Two licences.** `sdk/` is Apache License 2.0, everything else is Elastic License 2.0. Never move code from outside `sdk/` into it without asking.
- **`README.md`, `CONTRIBUTING.md`, `SECURITY.md` and `DCO` are canonical for process**, and this file may not contradict them.
- **Commits** are `type(scope): summary`, signed off, and 72 characters at most in the subject.
- **Write concisely.** Each thing once, in the fewest plain words that keep it exact.
