# CLAUDE.md

Guidance for Claude Code when working in this repository (Go, hosted on GitHub).

## Project
Emetos is a code editor in the spirit of Visual Studio Code, written in Go. Its user interface is built on [Glutter](https://github.com/rm4n0s/glutter), a cgo-free GUI toolkit for Go with Flutter's framework API (Wayland/X11, Vulkan with an OpenGL ES 3.0 fallback). Emetos targets the Linux desktop and macOS 12+ (Apple silicon and Intel; the system's parts have `_linux.go` and `_darwin.go` files with the same function names, and tests that cannot run on both say why in `t.Skip`). Language features come from language servers (LSP) and debugging from debug adapters (DAP), so the editor itself stays language-agnostic.

**`docs/SPEC.md` is the source of truth.** Read the sections that cover a task before starting it. If the code and the spec disagree, or a task needs a decision the spec doesn't make, ask instead of guessing. When a decision changes, update the spec on the same branch.

## Commands
- Build: `go build ./...`. Emetos is cgo-free; `CGO_ENABLED=0 go build ./...` must always work
- Test all: `go test -race -tags debug_mode ./...` (the race detector needs cgo, so this one needs a C compiler). `-tags debug_mode` makes a debug build of Glutter (and of the settings' misuse checks); since Glutter 1.17 a build without tags is a release build. **The tests run in both modes** (the user, 2026-11-12): the race run as a debug build, the cgo-free run as a release build (SPEC §15.1). A test of a debug-only behavior skips in a release build (`if !foundation.DebugMode { t.Skip(...) }`, or `testutil.RequireDebugSemantics` for the semantics finders); the windows of the tests get the dev commands in both (`ProcessOptions.TestDevCommands`)
- Test the cgo-free path, as a release build: `CGO_ENABLED=0 go test ./...`
- Test one package: `go test ./internal/core/buffer -run TestName -v`
- Tests that need a real display/GPU: `go test -race -tags 'emetos_display debug_mode' ./...` (they drive the app with dev commands, which need a debug build)
- Update golden images: `go test ./... -run Golden -update-goldens`, then review every changed PNG
- Heavy commands (full test runs, lint, release builds, display tests, measurements): through `scripts/heavy.sh` (`--alone` for display tests and measurements), see "Memory (OOM)"
- Vet: `go vet ./...`
- Lint: `golangci-lint run`
- Format: `gofmt -w cmd internal assets extension extensions` (not `.`: `reference/` holds VS Code's Go test files)
- Generate: `go generate ./...`
- Run the editor: `go run -tags debug_mode ./cmd/emetos` (debug build; it uses your real configuration)
- On macOS run the tests with `TMPDIR=$(cd "$TMPDIR" && pwd -P)/ go test ...` (the temporary folder is under `/var`, a link to `/private/var`, and tests compare paths that the program resolves); the golden images were made on amd64, and a few differ by a pixel on arm64. A golden of a rig whose waits poll a real program (the fake debug adapter, a test run) puts the caret in a known half of its blink before `MatchesGolden` (`debugRig.caret`, `TestGoldenTestingInTheEditor`): each poll moves the fake clock, so a slower machine catches the caret hidden where a faster one shows it (2026-11-18, the whole suite passes on an Apple silicon Mac). There the race run of `internal/gui/app` takes about 18 minutes, more than `go test`'s default 10: add `-timeout 30m`
- Run the editor isolated from your configuration: `scripts/isolated.sh [--config <fixture dir>] -- go run -tags debug_mode ./cmd/emetos <args>`
- Make a proof screenshot: `scripts/proof.sh <out.png> [--config <dir>] [--after <duration>] [--commands '<json>'] -- <emetos args>` (docs/IMPLEMENTATION.md "Proof methods")
- Release build: `go build ./cmd/emetos` (a build without tags is a release build of Glutter since 1.17; `-tags debug_mode` makes a debug build)
- Fetch the pinned VS Code references into `reference/`: `scripts/fetch-reference.sh`
- After changing dependencies: `go mod tidy`

## Definition of done
Before reporting a task as finished, run `gofmt` (on `cmd`, `internal`, `assets`, `extension` and `extensions`), `go vet ./...`, `golangci-lint run` and `go test -race -tags debug_mode ./...` (a debug build), and fix anything they report. Say so explicitly if any step was skipped or failed. Also:
- `CGO_ENABLED=0 go build ./...` and `CGO_ENABLED=0 go test ./...` pass (proves the editor stays cgo-free, and runs every test as a release build)
- `scripts/error-tags.sh --untested` prints nothing (every error Tag has a test that asserts its route; `docs/ERROR-TAGS-UNTESTED.md` is the only exception list)
- Every new exported identifier has a doc comment
- Every changed golden image has been looked at, not just regenerated

## Layout
- `cmd/emetos/` is the editor's `main` package
- `internal/core/...` is the editor core (text buffer, documents, editing, languages, settings, keybindings, workspace, storage). It never imports Glutter or `internal/gui`, so it is tested without a UI
- `internal/gui/...` is the UI on Glutter: the widget kit, the editor widget, the workbench, views and dialogs. It imports the core, never the other way round
- `extension/` is the public API of extensions (no Emetos imports); `extensions/` holds the compiled-in extensions, one folder each, listed by `extensions.All()` in `extensions/all.go`; the host that runs them is `internal/gui/exthost` (SPEC §10.15)
- `internal/archtest/` checks the package boundaries and forbidden imports (SPEC §5.3)
- The UI is built on Glutter's `widgets` layer; no Material widgets (SPEC D9)
- `third_party/` holds the licenses of bundled assets (grammars, themes, icon fonts); `NOTICE` lists them
- `reference/` (git-ignored) holds the VS Code sources (and vscode-textmate, Emmet, vscode-go, Codicons) used for porting and for copying assets, at the versions pinned in `scripts/reference-versions.txt` (committed). `scripts/fetch-reference.sh` creates it. Never import or commit it; bundled assets are copied out of it by `scripts/update-assets.sh`
- Code ported from VS Code (MIT) says so with a `// Ported from VS Code: <path>` line
- `docs/SPEC.md` is the specification; `docs/IMPLEMENTATION.md` is the step-by-step plan; `docs/IMPLEMENTED.md` logs finished steps; `docs/implemented-proof-images/` holds each step's proof screenshots
- `scripts/` holds helper scripts
- Tests live next to the code (`foo_test.go`); golden images live in `testdata/goldens/` of their package
- The exact package list is defined in `docs/SPEC.md`

## Go conventions
- Never ignore a returned error; handle it or return it
- Pass `context.Context` as the first parameter of anything that does I/O (files, processes, language servers, debug adapters, network). Name it `ctx`. Name a Glutter `BuildContext` `bc`
- Tests are table-driven
- No global mutable state and no singletons. Package-level read-only values are fine and are never reassigned
- Prefer the standard library. Allowed dependencies: `github.com/rm4n0s/glutter` (v1.4.0 or newer), `github.com/rm4n0s/errors`, `github.com/dlclark/regexp2` (v1.12.0 or newer, only in `internal/core/regex`), and what Glutter brings in (`golang.org/x/text`, `golang.org/x/image`, `golang.org/x/sys`, `github.com/go-text/typesetting`), and for Remote Work (SPEC M15) `golang.org/x/crypto` (`ssh`, `ssh/agent`) and `github.com/quic-go/quic-go` with what they bring in, and for public keys by QR code (SPEC §10.18, step 15.5) `github.com/makiuchi-d/gozxing`, and for the database extensions (SPEC §10.21–§10.23, M19–M21) `github.com/jackc/pgx/v5`, `github.com/go-sql-driver/mysql`, `modernc.org/sqlite`, `github.com/microsoft/go-mssqldb`, `go.mongodb.org/mongo-driver/v2` and `github.com/redis/go-redis/v9` with what they bring in, and `github.com/godbus/dbus/v5` (already brought in by Glutter) used directly for the desktop keyring. The container extensions (§10.20) use no new module: the Docker and Podman APIs are HTTP over a Unix socket. A step that first imports one of them adds it with `go get <module>@<version>`. Ask before adding any other
- **No cgo**: never write `import "C"`. If a C library is ever needed, ask first
- Only Glutter's UI thread touches widgets and render objects. Other goroutines (file watchers, language servers, search) hand work over through `SetState` or the binding's `Post`
- Long-running work (search, indexing, language-server requests) never blocks the UI thread, and takes a `ctx` so it can be cancelled

## Glutter
- Follow Glutter's API conventions: `NewX(required..., opts ...XOpts) *X` constructors, options structs, `foundation.Opt[T]` for nullable options. Emetos's own widgets follow the same conventions
- When Glutter is missing something or has a bug, work around it in Emetos without stopping, and mark the workaround with a `// Glutter:` comment that says what it works around and what Glutter should provide instead
- Keep a list of these workarounds in `docs/GLUTTER-ISSUES.md` (what is missing or broken, where the workaround is, and what the fix in Glutter would be), and mention new entries in the report at the end of the task, so they can be fixed in Glutter later. Create the file with the first entry; remove an entry when the fix is in the Glutter version Emetos uses, and delete the file when no entry is left
- Read Glutter's source in the Go module cache when its behavior is unclear; its `docs/SPEC.md` describes its design

## Error handling
Use `github.com/rm4n0s/errors` for all errors. Never use `fmt.Errorf`, and never import the standard library `errors` package: this package re-exports `errors.Is`, `errors.As`, `errors.Unwrap` and `errors.Join`, so a single import covers everything. Read `AI_GUIDE.md` of github.com/rm4n0s/errors (in the Go module cache: `go list -m -f '{{.Dir}}' github.com/rm4n0s/errors`) before writing error code.

**Creating errors**
- New failure with a fixed message: `errors.New("Tag", "message", "key", value, ...)` (all metadata in this one call, never `New(...).SetMetadata(...)`)
  - Tag: short PascalCase name of the failure, e.g. `FileOpenFailed`
  - Trailing arguments are key/value metadata pairs, e.g. `"path", path`
- New failure with a formatted message: `errors.NewErrf("Tag", "format %s", arg)`
- Wrapping an error that is NOT already an `*errors.Error` (stdlib, third-party, Glutter errors that are not from this package): `errors.NewErr("Tag", err)`. Add metadata with one `.SetMetadata("key", value, "key2", value2)` call (a later call merges into the metadata, it does not replace it, but use one call unless the data only becomes available later)
- Every `New`, `NewErr` and `NewErrf` call captures the stack at that point
- Construct the error in the function that detects the failure, never in a helper that only builds it (`errNoWindow()`, `fail(tag, msg)`): the route is the stack at the constructor, so a helper puts its own name in every route. The tag is a string literal at the call
- Sentinels are struct literals, `&errors.Error{Tag: "X"}`, never a package-level `errors.New`: its stack is `init`, so every route through it is wrong

**Propagating errors**
- If the error already came from this package, return it untouched: `return err`. Re-wrapping it would replace the Tag and the stack and break route tests
- Functions return the plain `error` interface, never `*errors.Error` (avoids the non-nil-interface-holding-nil-pointer bug)
- `errors.FromError(err)` is a plain type assertion. It fails if something else wrapped the error, so don't wrap these errors with anything

**Goroutines** (errors v0.3.1, `AI_GUIDE.md` R7)
- A goroutine has its own stack, so an error made in it has a route that starts at the goroutine's function. When the error comes back to the code that started the work (a result slot, a channel, a callback, a `Post` to the UI thread, a log line), hand the work over through `errors.Async`: `work := errors.Async(func() error { return s.load(ctx) })` in the function that starts the goroutine, then `go func() { err := work(); ... }()`. The route then reads as if that function had called the work itself (`Service.Run->Service.Run.func1->Service.load.Tag`); no `go` statement, WaitGroup or Go runtime frame is in it
  - Call `errors.Async` **outside** the goroutine, never inside it (the parent would be lost). For a queue or a worker pool, call it where the job is submitted and keep the function it returns in the job
  - The function must **return** the error. A value the work produces is assigned to a variable from inside the closure. An error that is sent on a channel or handed to a callback from inside the function does not pass through `Async`
  - The route is put in place when the function that `Async` returned returns. An error that the work stored or logged before that is safe to read on another goroutine, but shows the goroutine's own route until then
  - The shared hand-offs do this already: `langfeatures`' provider fan-outs, `debug.Service` (`startCompound`, `Stop`), `testing.Service.RunTests`, `timeline.Service.Request`, `git.Queue.Coalesce`, `exthost`'s `Scope.fileOp`, `shellState.goDebug`, `goTesting`, `writeJob` and `runFileOp`, `Workspaces.backupForHide`, the HTTP client's `Extension.async`, and gitscm's `repository.mutate`, `compute`, `symlinkCandidates` and `includePaths`. New code that hands work to a goroutine does the same; the older `go func() { v, err := f(ctx); post(...) }()` blocks of the views and extensions are moved when they are touched
- **Work that a Glutter `State` starts and that returns an error uses `State.GoErr`** (Glutter v1.17.14; v1.17.15 for the report below), not `State.Go` with a hand-written `errors.Async`: `s.GoErr(func(ctx context.Context) error { ...; return err }, func(err error) { ... })`. It calls `errors.Async` itself on the UI thread, so the route is `callerMethod->StateOf[...].GoErr->StateOf[...].GoErr.func1->callerMethod.func1->...->Tag`, and it calls `done` with the error on the UI thread (not when the state was disposed meanwhile, and not after a panic: a panic in `fn` or `done` is reported as `CallbackPanicked` through the error reporter). The value the work produces is assigned to a variable of the caller, which `done` reads. Do not call `errors.Async` around it. Keep `State.Go` where the work has no error to carry, where the error never leaves the goroutine, where the work updates the UI several times, or where something must be released or aborted on the UI thread also when the state is gone (the `Post` of a document that was acquired, `writeJob`'s `job.Abort`): `done` would not run then. **An error that `GoErr` cannot hand to `done`** (`done` is nil, or the screen was closed while the work ran) is reported once to the error reporter as an error with the Tag `GoErrUndelivered` (`widgets.TagGoErrUndelivered`; Glutter v1.17.15): it is no panic, so Emetos's reporter (`Workspaces.errorReporter`, over Glutter's `DefaultErrorReporter`) logs it, with the Tag and the route of the original in the metadata (`originalTag`, `originalRoute`; `errors.All(err)[1:]` has the original), and does nothing else, and it never shows the "failed unexpectedly" notification of `background()`. Work that gives up when its `ctx` ends returns an error that has `ctx.Err()` as its cause (`errors.NewErr(tag, ctx.Err())`, never a tag or a text alone), so that closing a screen reports nothing; give every `GoErr` a `done`
- `errors.AsyncRecover` is `Async` that also turns a panic of the work into an error with the Tag `errors.TagPanic` (`"Panic"`). It changes a crash into an error: use it only where the spec asks for a panic to be survived, and ask first. **The user's permission covers every background goroutine of `internal/gui/app`** (SPEC §13: "a panic in a background goroutine is recovered, logged, reported once; the window stays open"; the user, 2026-11-26: "fix it"), so a new `go` statement there (and a `go` statement that is changed) hands its work over through `AsyncRecover`, made on the side that starts the goroutine, and never leaves a bare goroutine. Where the work has a failure path that logs and shows its error (`shellState.goDebug`, `goTesting`, `writeJob`, `runFileOp`, `Workspaces.backupForHide`, the tutor's copy, the write of `launch.json`), use `AsyncRecover` in place of `Async` and the panic takes that path. Where it has none (it returns nothing, or it is a reader, a watcher or a waiter), use `w.background().run("Listing the loaded scripts", func() error { ... return nil })` (`p.background()` for the process, which only logs; `internal/gui/app/background.go`): the panic is logged once with its route and shown once as "<what> failed unexpectedly: <value>". Whatever the goroutine must release when it ends (a lock, a busy flag, a channel, a `Done`, a callback that waits for an answer) is released by a `defer`, which also runs after a panic. Work of a Glutter `State` keeps Glutter's `CallbackPanicked`, and the extension host's guards keep their own Tags (`Extension...Panicked`). `runFileOp` runs its work through `AsyncRecover` inside `State.GoErr`, made on the UI thread before `GoErr` is called, so that a panic comes back as the error of the work and `done` runs (`GoErr` alone would report `CallbackPanicked` and never call `done`). Outside `internal/gui/app` the rule stays: ask first
- When several pieces of work can fail and all the failures matter, return `errors.Join(errs...)` (nil when every one is nil) and read it back with `errors.All(err)`, which gives every `*errors.Error` inside a joined or wrapped error: `errors.FromError` returns `ok=false` for a joined error. Keep the first error instead where the spec says "the first failure"
- An `*errors.Error` is not safe for concurrent use: no `SetMetadata`, `RemoveMetadata` or `SetMessage` on an error that another goroutine can still reach, and never on a sentinel

**Inspecting errors**
- `appErr, ok := errors.FromError(err)`, then use `appErr.Tag`, `appErr.Metadata`, `appErr.Message`
- Use `errors.Is` / `errors.As` / `errors.Unwrap` for the underlying cause stored in `OriginalErr`

**Testing errors**
- Every new failure case gets its own unique Tag and a test that asserts the route, not just that an error occurred:
  ```go
  appErr, ok := errors.FromError(err)
  if !ok {
      t.Fatalf("expected *errors.Error, got %T", err)
  }
  if !appErr.HasRoute("Workspace.Open->Buffer.Load.FileOpenFailed") {
      t.Errorf("unexpected failure path: %s", appErr.Route())
  }
  ```
- A route lists the call chain from outermost to innermost (`Type.Method` or `Func`, joined by `->`) and ends with the Tag. `HasRoute` matches by substring. Frames of the Go runtime (`goexit`, `main`, `gopanic`) are never in it
- A failure of work that runs on a goroutine is asserted across the boundary, from the function that started the work down to the Tag: `HasRoute("Service.Stop->Service.Stop.func1->Session.Terminate->Client.Request.DapResponseFailed")`. Errors that come back joined are checked one by one with `errors.All(err)`
- Log errors with `slog`, passing the error as an attribute (`l.Error("failed", "err", err)`): `*errors.Error` is a `slog.LogValuer`, so the log gets the Tag, Route, Metadata and stack frames, and the logged object can be replayed in a test via `errors.ErrorJson` and `errors.FromJson`. Do not call `ToJson` or `json.Marshal` on an error yourself

## Git and GitHub
- Never commit or push directly to `main`; work on a branch named `feat/...` or `fix/...`
- **Exception:** if `docs/IMPLEMENTATION.md` exists, follow its Rules section for the steps it lists. Each step is done on its own branch, one at a time. A finished step (all four Definition-of-done checks passing, its entry added to `docs/IMPLEMENTED.md` on that branch) is fast-forward merged into the local `main`, without a PR, and tagged `step-<id>` locally. **GitHub gets milestones, not steps:** `main` and the tags are pushed once, when the last step of a milestone (a `## M<n>` section of `docs/IMPLEMENTATION.md`) is merged (rule 14). Never commit work for a step directly on `main`. Everything not covered by that file (other changes, fixes outside the listed steps) still follows the rule above
- **Every time `main` is pushed to GitHub, also tag and push a new version** (`vMAJOR.MINOR.PATCH`; SPEC §16 "Build and runtime requirements"): choose the number yourself, without asking (the user, 2026-11-26: "change emetos rules to not ask me for version number"; this replaces §10.2's "ask the user before tagging a version" and the earlier rule to ask first): the next patch number after the newest `v*` tag for a fix, a dependency update or a change of documents, and the next minor number (patch 0) when the push adds a feature; a new major number is the user's, so ask only for that. Then `git tag -a vX.Y.Z -m ...` on the commit pushed and push the tag with it. This holds for every publish, not only a milestone's, until the user says otherwise (the user, 2026-11-05: "when publish add a version as well"). Bump `cmd/emetos`'s `devVersion` for the next cycle at the same time (CLAUDE.md elsewhere does not need to say this twice; see the constant's own doc comment)
- Commit messages: imperative mood, e.g. "Add retry to client"
- PRs: short description, link the issue (`Closes #123`), keep them small
- No `.github/` directory and no GitHub Actions workflows: never add them. The four Definition-of-done checks are run locally

## Working through the steps
- **Never stop until every step in `docs/IMPLEMENTATION.md` is implemented** (through the last one in the file; as the plan grows, the last step moves). A finished step is never the end of a turn: the turn's last action is a tool call that works on the next step, not a summary. Do not write "starting the next step now" and then end the turn; start it. Report a finished step (and a published milestone) in one or two lines in the middle of the work, and keep working
- **One agent only** (the user, 2026-11-05: "only one agent will work on the implementation and that will be you"): the session works on the steps itself, one at a time; it does not hand work to subagents
- Don't stop to ask for confirmation, and don't end a turn with a question such as "Should I start the next step?", until every step in `docs/IMPLEMENTATION.md` is finished (through the last one). After a step is merged (or a milestone published), report it briefly and start the next step in the same turn
- The only reasons to stop are the ones `docs/IMPLEMENTATION.md` names: its rule 9 (an ambiguous step, a wrong spec, a missing tool, a new dependency, `sudo`, a check that keeps failing), a push of a milestone that keeps failing (rule 14), and a step that says **ask the user**. Then stop, ask, and continue with the same step after the answer
- **Manual checks** don't stop the work: add them to `docs/MANUAL-CHECKS.md` (create it if needed) with the step id and the exact command for the user, write "pending, see docs/MANUAL-CHECKS.md" in the step's `IMPLEMENTED.md` entry, and go on. When the user answers, record the answer in that entry and remove the item from the list (delete the file when it is empty)
- A request such as "publish to main" that is already satisfied gets a one-line answer, then work continues with the next step

## Don't
- Don't edit generated files (`*_gen.go`); regenerate them with `go generate ./...`
- Don't commit secrets or `.env` files
- Don't let a Glutter type appear in the editor core's packages
- Don't leave processes running: every editor instance, compositor, language server or debug adapter started for a test, a proof or a check is stopped when it is no longer needed (run it under `timeout -k`, in its own process group), and `pgrep -a` shows nothing left before a task is reported done
- Never look for, list, open or read files outside this project folder (no home-directory databases, configs, logs or other projects). If something outside it is needed, ask the user to provide it. Exceptions: dependency source in the Go module cache (including Glutter's), and temporary folders your own tests and scripts create
- Never let a test, proof or check use the user's real Emetos configuration, state, cache, trash or socket: Go tests isolate the `XDG_*` folders (the helper of `internal/core/storage`), and scripts run the app through `scripts/isolated.sh` or `scripts/proof.sh` (SPEC §15.1)

## Memory (OOM)
A run that uses too much memory is killed by the OS (exit 137) and takes the session with it. Be careful:
- Run the race tests with `GOMEMLIMIT=3GiB go test -race -p 2 -tags debug_mode ./...`. At most two heavy test or build commands run at the same time on this machine (30 GB, 32 CPUs), counting those of every agent; real-input display tests, `scripts/realinput.sh`, `scripts/perf.sh` and other timing measurements run alone. `scripts/heavy.sh -- <command>` enforces it: it waits for one of two machine-wide slots, and `scripts/heavy.sh --alone -- <command>` takes both. Run every full test run (`./...`), `golangci-lint run`, release build and display or timing run through it
- Never run Go fuzzing (`-fuzz`) without `-parallel=1`, a short `-fuzztime` (30s at most) and a memory limit (`GOMEMLIMIT=2GiB`, `ulimit -v`); each fuzz worker grows its own memory. Prefer the seed corpus and seeded random tests
- Run the tests of one package (`go test ./internal/core/snippet`) while working; run `./...` only for the final checks
- Tests, proofs and scripts that start compositors, editors or language servers run under `timeout -k`, and a test that builds big inputs (large files, millions of lines) keeps them bounded
- If a command is killed (137), find out why before running it again: it may be a real memory bug (unbounded growth, a pathological regex) that needs a fix and a regression test

## Testing notes
- The editor core is tested with plain Go tests; no UI needed
- Widget tests use `gluttertest` (`PumpWidget`, `Pump`, `Tap`, finders) with a fake clock and the fake platform; no display needed
- Golden tests use `gluttertest`'s `MatchesGolden`, which renders through Glutter's software renderer, so they are deterministic and need no GPU
- Tests that open real windows carry the `emetos_display` build tag and are skipped by the default test run; proofs and display tests run in a headless compositor, never on the user's desktop unless a step says so
- **Never the NVIDIA card** (the user, 2026-10-30: "dont use my nvidia card to test"): nothing started for a test, a proof, a check or a measurement may open it. `scripts/gpu-env.sh` (sourced by `headless-wayland.sh`, `proof.sh` and `realinput.sh`) and `display.GPUEnv()` (the editors of the display tests) load Mesa only for EGL and GLX and hide NVIDIA's Vulkan driver; anything new that starts a GPU client uses one of them
- UI tests use the test fonts (Go Mono, Codicons, Seti) through `internal/gui/testutil`, never system fonts
- Tests that start language servers or debug adapters use fakes by default; tests against real servers (e.g. `gopls`) carry a build tag of their own and are skipped when the server is not installed
- Container and database tests use fakes by default (a fake engine API server, `database/sql` fakes, fake RESP and Mongo servers where practical). Tests against the user's **Docker** carry the build tag `emetos_docker`, and against **Podman** `emetos_podman`; they are skipped when the engine does not answer. They (the user's permission of 2026-10-27):
  - pull only pinned image tags listed in one place (`internal/testenv/images.go` or the step's equivalent), and run throwaway containers named `emetos-test-<random>` with the label `dev.emetos.test=1`, ports published on `127.0.0.1` only, removed in `t.Cleanup` (also when the test fails) and swept by `scripts/container-test-cleanup.sh`, which removes only labelled containers, networks and volumes;
  - never list-and-act on, stop, remove or change the user's own containers, images, networks or volumes; an assertion about a listing filters by the test's label;
  - are run on their own (`go test -tags emetos_docker ./extensions/...`), one engine at a time, not inside the four Definition-of-done checks; a step lists the exact command, and its `IMPLEMENTED.md` entry gives the result
  - `docker ps -a --filter label=dev.emetos.test=1` (and the same with `podman`) shows nothing before a task is reported done
- The tests of the Git extension (`extensions/gitscm`) use the real `git` program, in temporary repositories created under `t.TempDir()`, with their own `HOME`, `XDG_CONFIG_HOME`, `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_SYSTEM` and `GIT_CONFIG_NOSYSTEM` and a test author identity (`Ada Example <ada@example.com>`); this is what `extensions/gitscm/gittest` sets up. They never read or write the user's git configuration, credentials, SSH keys or repositories. They use no network: a push, fetch or clone goes to a local bare repository or to the local test server on `127.0.0.1`. They run in the normal test runs (`go test ./...`, the race and cgo-free runs) with no build tag, and call `gittest.Require(t)`, which skips them only when `git` is missing or older than 2.30. `pgrep -a git` shows nothing left when a task is reported done.
- Every error Tag has a route test
