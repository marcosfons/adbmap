# adbmap

One Go binary that AI agents and people use to drive Android phones, emulators and the app under test.
Read `REQUIREMENTS.md` before a feature: every feature exists to save an agent a tool call or wall time,
and its IDs (A1, F2, ...) are how changes refer to it.

## Tracking the work

- `REQUIREMENTS.md` is the source of truth for what exists: every requirement carries `[done]`,
  `[partial]`, `[improve]` or `[missing]`. Update the status (and "Where it stands") in the same change
  that moves it; say what is still missing on a partial one.
- A new wish or a found flaw becomes a requirement line, not a TODO comment.

## Run and check

```sh
make build            # ./adbmap
make install          # link it into ~/.local/bin (a later make build updates it in place)
make check            # gofmt, vet, tests, leaks: before every commit
ADBMAP_HOME=/tmp/x    # config, cache and state in a scratch folder while trying things
```

- A change is done when `make check` passes and a real call still works on an emulator: `adbmap`,
  `adbmap emu ui`, a `tap ... --until`, and the command the change touched. Try on a throwaway AVD
  (`adbmap emu create probe`, then `adbmap emu rm probe --yes`) when another session uses yours.
- Emulator defaults change only with a measurement in `docs/emulators.md`.
- Never try writes on someone's phone (taps, installs, clear, network changes) without the person
  asking: use an emulator. Read-only calls (`dev`, `app`, `log`, `db`, `bench`) are fine on a phone.

## Layout

`internal/cli` parses the line and renders answers; each area is a package: `adb` (one device, one
round trip), `device` (facts, apps), `screen` (reading, matching, acting, screenshots), `app` (build,
install, held runs), `logs`, `appdb`, `bench`, `netcap` (mitmproxy and its addon), `dartvm` (VM service
client), `emu`, `storage` (disk, clean, schedule), `sdk`, `host`, `config`, `render`.

## Rules

- **One round trip per step.** A device script prints sections under `## name` headers and is parsed
  apart from where it runs, so the parser is testable with fixtures.
- **Android's shell tools cost 0.1 to 0.3 s each** (`sm`, `wm`, `pm`, `settings`, `dumpsys`): batch them,
  split them across parallel shells, never call one per element.
- **Output for a model**: everything on stdout, sized, ending with `(adbmap: N chars, read it whole)`;
  a cut says how to see more; no decorative lines.
- **A device the person must fix returns `blocked`** (exit 3) with what, why and the fix.
- **Never wipe or break shared state**: no `logcat -c`, no `force-stop` unless asked by name, no proxy
  left set, no adb server restart, `--yes` for anything that deletes data.
- **Concurrent sessions are normal**: shared files go through `config.WriteAtomic` or `config.Lock`;
  builds take the build lock.
- **No dead code. Dependencies at their latest release, three days old at least.**

## Code comments

- No comment by default. Names, types and small functions say what the code does.
- A comment only where the code is hard to follow without one: an outside constraint (an Android or
  tool quirk, a protocol rule), a why the code cannot show, a unit or format a value must keep. One or
  two lines.
- Never what the next line says, a section banner, commented-out code, a requirement id, a date, a name,
  or the story of a fix: the commit keeps those.
- A change deletes the comments it made wrong or needless, and adds none to explain itself.
- Directives stay: `//go:embed`, lint directives with their reason.

## Privacy (the repo may be public)

- Nothing about the projects adbmap serves goes in the repo: no company, client or product names, app
  packages, device serials, hosts, local paths, measurements tied to a named project. That covers code,
  tests, docs, help text and commit messages.
- Examples use the fictional set: `com.example.shop`, alias `phone` with serial `R5CX00000AB`, AVD
  `pixel_dev`, `~/work/shop`.
- Real context lives in `private/` (gitignored). `make leaks` (run by `make check`) refuses the patterns
  in `private/leaks.txt` in every file and commit message.

## Git and releases

- **Commit messages are one line**: a short imperative subject. No body, no trailer, no attribution.
- Remote `git@github.com:marcosfons/adbmap.git` (public). `main` is pushed; never rewrite pushed
  history unless the owner asks. No CI, on purpose: `make check` runs here before every commit.
- Release: add the version to `CHANGELOG.md`, bump `Version` in `internal/cli/cli.go`, update "Where it
  stands" in `REQUIREMENTS.md`, `make check`, commit, tag `vX.Y.Z`, push the tag, then
  `gh release create vX.Y.Z --title "adbmap X.Y.Z" --notes-file <that CHANGELOG section>`.
  `adbmap update` and the daily check read the latest GitHub release, so an untagged push reaches
  only clones. 0.x until every requirement for v1 is done.
- A change to `promptText` bumps `promptVersion` (help.go): agent files with the older mark are named.
