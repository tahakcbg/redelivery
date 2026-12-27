# Contributing

## Setup

You need Git, Go 1.27.5, Node.js 24 or later, and Make on macOS or Linux. Go 1.21 or later downloads 1.27.5 by itself. The Makefile and `web/package-lock.json` pin every other tool, and none is installed globally. Playwright keeps its browser in your user cache.

```sh
make hooks   # enable the commit-msg hook in this clone
make build   # build the inspector, then bin/redelivery
make check   # run every check except the release and commit-range checks
```

`go test ./...` works in a clean checkout. The two tests that need the built inspector are skipped until `make web` has run. `make check` always builds it first.

| Command | Checks |
|---|---|
| `make check-go` | module files, `go vet`, golangci-lint, govulncheck |
| `make check-web` | Prettier, ESLint, svelte-check, Vitest, npm audit |
| `make race` | all Go tests with the race detector |
| `make fuzz` | trace decoding and the queue model, 10 s each |
| `make browser` | Playwright against the compiled executable |
| `make bench` | measures speed and regenerates the tables in `docs/benchmarks.md` |
| `make release` | builds archives for four platforms from a clean clone of `HEAD`, verifies them and writes `dist/` |
| `scripts/smoke.sh ARCHIVE` | runs one archive and says whether it ran natively or translated |

### Inspector development

Serve a trace on port 4100, then start Vite in a second terminal. Vite reloads the page on every change to `web/src` and takes the trace from the first process.

```sh
./bin/redelivery inspect examples/demo.json --port 4100
cd web && npm run dev
```

## Code

- Prefer clear names to comments. Comment only on invariants the code cannot express.
- Test behavior through real boundaries: processes, SQLite files and loopback HTTP.
- Synchronize race tests explicitly. Do not add sleeps to make a test pass.
- A change to the trace format updates `internal/trace`, `web/src/lib/trace.ts` and the shared cases in `internal/trace/testdata`.
- After changing a dependency, run `make notices`.

## Commits

Commits follow [Conventional Commits 1.0.0](https://www.conventionalcommits.org/en/v1.0.0/):

```text
type(scope): imperative description
```

- Types: `feat`, `fix`, `perf`, `refactor`, `test`, `docs`, `build`, `ci`, `style`, `chore`, `revert`.
- The scope is required, lowercase and names the affected part, such as `queue` or `inspector`.
- The subject is at most 72 ASCII characters, in the imperative mood, without a trailing period.
- A breaking change needs both `!` before the colon and a `BREAKING CHANGE: description` footer.
- Add a body only to explain a decision the diff does not.

Each commit makes one coherent change, includes its tests and passes the checks. Keep refactoring and formatting apart from behavior changes.

The `commit-msg` hook and the `commits` CI job both run `scripts/check-commit-message.sh`. It checks the format, not whether the description is accurate.
