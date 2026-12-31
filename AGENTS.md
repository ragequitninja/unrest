# Unrest

A backup plugin for Unraid 7.2+: a Go daemon that drives restic, a Vue page in the webGui, and the Slackware package that installs both. The daemon ships for linux/amd64 only.

## Commands

| Command | What |
|---|---|
| `make check` | Everything a change has to pass: generated code, vet, lint, Go tests, UI typecheck and tests |
| `make test` | Go tests. `RESTIC_BIN=/path/to/restic` adds the ones against real restic |
| `make ui` | UI typecheck and tests |
| `make generate` | Regenerate code from the API contract and the SQL |
| `make build-ui && make run` | The page and daemon on a fake server at http://127.0.0.1:8090. `ARGS=-empty` gives a new install |
| `make build VERSION=2026.12.30 && packaging/build.sh 2026.12.30` | The package and `.plg` in `dist/` |

## Layout

| Path | What |
|---|---|
| `cmd/unrest` | The daemon (`serve`) and the console commands |
| `cmd/dev` | The dev server behind `make run` |
| `internal/` | One package per concern. Each package comment says what it owns |
| `api/openapi.yaml` | The contract between the page and the daemon |
| `ui/` | The page: Vue 3, TypeScript, Vite |
| `plugin/` | What lands in the webGui: the tab, the PHP shim, event and rc scripts. See `plugin/README.md` |
| `packaging/` | Package build, `.plg` template, package tests, changelog |
| `contract/CONTRACT.md` | The repository format other programs can rely on |
| `docs/` | The owner's manual |

## Rules

- **Generated code is checked in and never edited by hand**: `internal/api/api.gen.go`, `internal/repository/db/` and `ui/src/api/schema.d.ts`. Change `api/openapi.yaml` or the SQL in `internal/repository/{queries,migrations}`, then run `make generate`. `make check` fails when they are stale.
- **The API starts in `api/openapi.yaml`.** `internal/handler` implements the generated interface and hands each operation to the package that does the work.
- **Code has to build and pass on macOS and Linux.** Vet and lint run for both. Linux-only code goes in `_linux.go` with an `_other.go` beside it.
- **Only `internal/restic` knows restic's flags and output.** Host programs are run through `run.Runner`. Tests use the fakes (`restic.Fake`, `run.Fake`, `docker/fake.go`, `fakehost`), not the real thing.
- **Errors the owner sees** are made with `internal/refuse`, in plain words. API errors are RFC 9457 problems from `internal/problem`.
- **Don't hard-code the plugin's name.** Go takes it from `internal/product`, and files in `plugin/` use `@NAME@`, filled in from `packaging/product.env`.
- **The page builds to one `app.js` and one `app.css`.** No code splitting or dynamic imports: nginx caches by version and a stray chunk would outlive an update.
- **A change in tags, paths or snapshot layout** is a change to `contract/CONTRACT.md`. Raise its version if an existing reader would get the new layout wrong.
- **A change the owner would notice** gets a line at the top of `packaging/CHANGES.md`, and an update to `docs/` where it changes how something is used.

## Writing

The UI, docs, errors and changelog are written for a server's owner, not a developer: short sentences, plain words, the names the page uses (destination, backup job, copy job, recovery key, pruning).
