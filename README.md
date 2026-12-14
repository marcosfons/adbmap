<p align="center">
  <img src="docs/icon.svg" width="128" height="128" alt="adbmap icon">
</p>

<h1 align="center">adbmap</h1>

<p align="center">
  Android phones, emulators and the app under test from one command: a whole step per call,<br>
  the screen as text, hot reload instead of rebuilds, and answers your AI agent reads in one go.
</p>

<p align="center">
  <a href="https://github.com/marcosfons/adbmap/releases/latest"><img src="https://img.shields.io/github/v/release/marcosfons/adbmap?color=3ddc84" alt="Latest release"></a>
  <img src="https://img.shields.io/badge/apps-Flutter%20%7C%20Gradle-02569b" alt="Flutter and Gradle apps">
  <img src="https://img.shields.io/badge/go-1.27%2B%2C%20one%20binary-00add8" alt="Go 1.27+, one binary">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-97ca00" alt="MIT license"></a>
</p>

---

An agent testing an Android app spends most of its time between the steps, not in them. Measured on
real sessions: each tap was a full model turn, followed by a `sleep`, a full-resolution screenshot read
into the context and a guess at the next pixel coordinates; every Dart change meant a 25 to 45 second
debug build and a 200 MB reinstall; logs were read with `logcat | grep | tail`, sometimes after
`logcat -c`, which wipes them for everyone. The device itself answered in 40 ms.

adbmap is one command that does a whole step per call and knows the devices, the emulators and the
project it runs in:

```text
$ adbmap tap Entrar --until Pedidos
tapped "Entrar" at 270,432; "Pedidos" appeared after 1.7s
screen (3 elements):
1   btn   "Back" @42,78
2   text  "Pedidos" @167,78
3   text  "Nenhum pedido" @270,660
(adbmap: 160 chars, read it whole)

$ adbmap tap Pagar
tapped "Pagar" at 270,504
screen unchanged (8 elements; adbmap ui lists them)
flutter error during the step: EXCEPTION CAUGHT BY GESTURE
  Bad state: payment failed
  #0      _CartState.build.<anonymous closure> (package:shop/cart.dart:89:30)

$ adbmap reload
hot reload in 505ms
Reloaded 1 of 1051 libraries in 222ms (compile: 16 ms, reload: 97 ms, reassemble: 67 ms).
```

## Why it works well with agents

- **One call per step.** `tap`, `type`, `key` and `swipe` act, wait for a condition (`--until TEXT`,
  `--gone TEXT`, or until the screen stops changing), then print what changed on screen and the app's
  warnings and errors from that step, Flutter's own error reports included. No sleep, no screenshot to
  check a tap.
- **The screen as text.** `adbmap ui` lists what a person can read or act on, numbered, with centers,
  fields by their label (`field "(E-mail)"`) and flags (`password`, `checked`), status bar and keyboard
  folded away. Targets are what the screen says (`tap "nao tenho conta"` finds "Não tenho conta"),
  `#N`, `id=NAME` or `x,y`; a miss lists what is on screen, and exactly one near match is used and said.
- **Hot reload, not rebuilds.** `adbmap run` holds `flutter run` in the background; `adbmap reload`
  applies a Dart change in about half a second and says when native files changed and a rebuild is
  needed. Builds target only the device's ABI, are skipped when no source changed and wait for each
  other across sessions; installs are skipped when the same APK is there, else sent as a delta, and
  refused while a held run would lose the app. Gradle apps go through the same loop: a Kotlin change is
  built, installed and started in under 3 seconds.
- **Screenshots a model can read.** `adbmap shot` saves a JPEG at the screen's logical width (a 505 KB
  PNG became a 31 KB JPEG) and prints its path; `--crop` cuts to one element, `--full` keeps every pixel.
  `adbmap record` makes an mp4, and `adbmap watch` opens a scrcpy window so a person sees what the
  agent does, on a headless emulator too.
- **Logs by app, never wiped.** `adbmap log` reads the app's lines by uid (restarts keep their history)
  plus what the system says about it (deaths, ANRs), folds stack traces, collapses repeats, lists
  crashes first, and returns only what is new since the last call.
- **The device's real state.** `adbmap` and `adbmap dev` show memory and swap, CPU, memory and IO
  pressure, storage type (UFS, eMMC, virtual) with eMMC wear and end-of-life state, SD cards, write
  speed, battery, thermal state, display and the log buffer, and warn about what makes a test lie on
  a weak device.
- **Data and traffic.** `adbmap db` lists an app's SQLite files and describes or queries a consistent
  copy; `adbmap http` reads Dart's own HTTP and socket profile through the VM service (no proxy);
  `adbmap net` runs mitmproxy with the CA installed on emulators and logs HTTP and WebSocket messages;
  `adbmap usage` shows what an app cost in data, native traffic included, by mobile and Wi-Fi;
  `adbmap bench` samples CPU, memory, frames and jank, network and storage; `adbmap startup` times a
  Flutter app's cold start from a profile build.
- **Emulators that boot in 3 seconds.** Headless with the host GPU, several at once, a RAM check before
  each start, set up for tests once (animations off, awake, no autofill popups, a 16 MB log buffer)
  and booted from that snapshot. [docs/emulators.md](docs/emulators.md) has the measurements behind
  each choice.
- **Storage under control.** `adbmap disk` sizes what Android work keeps (SDK, AVDs, Gradle, Flutter
  SDKs, build folders, Android Studio's old versions) and marks what nothing uses, from what the
  projects on disk actually pin; `adbmap clean` deletes it (dry run first), and `--schedule weekly`
  keeps the safe part clean on its own.
- **Never floods the context.** Every answer is capped, every cut says how to see more, and it ends with
  `(adbmap: N chars, read it whole)`. A device a person must fix (unplugged, unauthorized) exits 3 with
  the fix, so agents stop instead of retrying.

## Install

Needs Go 1.27+ and the Android SDK's platform-tools and emulator. Optional: Google's Android CLI
(faster screen reads, delta installs), scrcpy (`watch`, `record`), mitmproxy (`net`), sqlite3 (`db`).

```sh
go install github.com/marcosfons/adbmap@latest    # into $(go env GOPATH)/bin
```

Or from a clone, to follow `main`:

```sh
git clone https://github.com/marcosfons/adbmap.git
cd adbmap && make install    # builds ./adbmap and links it into ~/.local/bin
```

Update with `adbmap update`: a binary from `go install` installs the new release in the same folder
and removes the older copies Go keeps in its module cache; one built in a clone pulls and builds
there. Once a day adbmap asks GitHub for the latest release in the background (the call never waits
for it) and, when one is out, ends an answer with a line saying so, at most once a day;
`ADBMAP_UPDATE_CHECK=off` turns that off. To remove adbmap, delete the binary (or `make uninstall`),
run `adbmap clean --schedule off` if you scheduled it, and
`rm -rf ~/.cache/adbmap ~/.config/adbmap ~/.local/state/adbmap`.

## Set up

Nothing is required: the SDK is found from `ANDROID_HOME` or the usual places, the project from the
folder you run in. `adbmap config` prints every key with its default; the useful ones:

```toml
# ~/.config/adbmap/config.toml
roots = ["~/work"]         # where projects live, for disk and clean

[devices]
phone = "R5CX00000AB"      # adbmap phone ui

[emulator]
avd = "pixel_dev"          # adbmap emu create makes it: 540x1200 at 240 dpi is 360x800 dp
```

A project can add `.adbmap.toml` at its root: `package`, `device`, `run_args` (flavor, defines),
`tags` (extra logcat tags of the app), `activity`. A device is named by its alias, serial, AVD name,
a fragment of its model as the first word (`adbmap a15 dev`), or `emu` for the only emulator.

## Use

`adbmap help` is one screen. The usual loop:

```sh
adbmap                         # devices, emulators, runs, project, storage
adbmap emu up                  # an emulator in ~3 s (the first boot sets it up and saves it)
adbmap run                     # once: builds for this device and holds flutter run
adbmap ui                      # the screen as text
adbmap type ana@x.com --into E-mail
adbmap tap Entrar --until Pedidos
adbmap reload                  # after each Dart change
adbmap log                     # what the app logged since the last call
adbmap shot checkout           # only when the look matters
adbmap watch                   # a window for the person, closed with adbmap watch stop
adbmap set theme dark          # also animations, font, size, density; adbmap gps LAT LNG
```

## Teach your agent

`adbmap prompt` prints a ~15 line block for your `CLAUDE.md` (or `AGENTS.md`): to read the output
whole, to reload instead of rebuilding, to act by what the screen says, to stop and ask you on exit 3.
It carries a version mark, so adbmap says once a day when a copy in your agent files is older than the
binary. A global rule like "pipe long output through tail" needs an exception for adbmap, or agents
keep cutting its hints.

## How it works

```
device word --> adb serial --> one shell round trip per step (facts read by 3 shells at once)
screen      --> Android CLI layout without the idle wait --> field hints from uiautomator, cached
app loop    --> flutter run held on a FIFO + pid file (SIGUSR1 reload, SIGUSR2 restart) | gradlew
evidence    --> logcat by uid since a mark | Dart VM service | mitmproxy addon | scrcpy
```

One Go binary with no daemon: what lives across calls is a file. Held runs, log marks and the last
screen are in `~/.local/state/adbmap`; screenshots, recordings, pulled databases and captured
traffic are in `~/.cache/adbmap`, which `adbmap clean` ages out. Several agent sessions can use
adbmap at once: shared files are written atomically and builds take a lock.

## Not yet

Device leases between sessions, a desktop dialog for steps that need a person, touch detection before
acting, network changes that undo themselves, saved flows, notifications as text, iOS.
[REQUIREMENTS.md](REQUIREMENTS.md) tracks every requirement as done, partial, to improve or missing.

## License

[MIT](LICENSE). Changes are listed in [CHANGELOG.md](CHANGELOG.md).
