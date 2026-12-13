<p align="center">
  <img src="docs/icon.svg" width="128" height="128" alt="adbmap icon">
</p>

<h1 align="center">adbmap</h1>

<p align="center">
  Android phones, emulators and the app under test, for AI agents: one call per step,<br>
  the screen as text, hot reload instead of rebuilds, and answers sized to be read whole.
</p>

---

An agent testing an Android app spends most of its time between the steps, not in them. Measured on
real sessions: each tap was a full model turn, followed by a `sleep`, a full-resolution screenshot read
into the context and a guess at the next pixel coordinates; every Dart change meant a 25 to 45 second
debug build and a 200 MB reinstall; logs were read with `logcat | grep | tail` (sometimes after
`logcat -c`, which wipes them for everyone); every session wrote its own throwaway helpers. The device
itself answered in 40 ms.

adbmap is one command that does a whole step per call and knows the devices, the emulators and the
project it runs in:

```text
$ adbmap tap Entrar --until Pedidos
tapped "Entrar" at 540,1943; "Pedidos" appeared after 1.2s
screen: 9 new, 6 gone (14 elements; adbmap ui lists all)
+ 3   btn   "Pedidos" @180,2210 selected
+ 4   btn   "Carrinho" @540,2210
...
app log during the step (1 warnings and errors):
  14:02:11.310 W flutter: cart sync retry in 2s
(adbmap: 612 chars, read it whole)

$ adbmap reload
hot reload in 504ms
Reloaded 1 of 1051 libraries in 154ms (compile: 14 ms, reload: 70 ms, reassemble: 45 ms).
```

## Why it works well with agents

- **One call per step.** `tap`, `type`, `key` and `swipe` act, wait for a condition (`--until TEXT`,
  `--gone TEXT`, or until the screen stops changing), then print what changed on screen and the app's
  warnings and errors from that step. No sleep, no screenshot to check a tap.
- **The screen as text.** `adbmap ui` lists what a person can read or act on, numbered, with centers:
  Flutter's semantics included, status bar and keyboard folded away. Targets are what the screen says
  (`tap "nao tenho conta"` finds "Não tenho conta"), `#N`, `id=NAME` or `x,y`; a miss lists what is on
  screen, and exactly one near match is used and said.
- **Hot reload, not rebuilds.** `adbmap run` holds `flutter run` in the background; `adbmap reload`
  applies a Dart change in about a second and says when native files changed and a rebuild is needed.
  Builds target only the device's ABI, are skipped when no source changed, and wait for each other
  across sessions; installs are skipped when the same APK is there, else sent as a delta.
- **Screenshots a model can read.** `adbmap shot` saves a JPEG scaled to the screen's logical width
  (a 505 KB PNG became a 31 KB JPEG) and prints its path; `--crop` cuts to one element,
  `--full` keeps every pixel.
- **Logs by app, never wiped.** `adbmap log` reads the app's lines by uid (restarts keep their history)
  plus what the system says about it (deaths, ANRs), folds stack traces, collapses repeats, and returns
  only what is new since the last call.
- **The device's real state.** `adbmap` and `adbmap dev` show memory and swap, CPU, memory and IO
  pressure, storage type (UFS, eMMC, virtual) with eMMC wear and end-of-life state, SD cards, write
  speed, battery, thermal state and display, and warn about what makes a test lie on a weak device.
- **Data and traffic.** `adbmap db` lists an app's SQLite files and describes or queries a consistent
  copy; `adbmap http` reads Dart's own HTTP and socket profile through the VM service (no proxy);
  `adbmap net` runs mitmproxy with the CA installed on emulators and logs HTTP and WebSocket messages;
  `adbmap bench` samples CPU, memory, frames and jank, network and storage.
- **Emulators that boot in 3 seconds.** Headless with the host GPU, several at once, a RAM check before
  each start, named snapshots (`--snapshot ready` never saves over itself), and the emulator's log read
  so a snapshot that failed to load is said, not hidden behind a 17 second cold boot.
- **Storage under control.** `adbmap disk` sizes what Android work keeps (SDK, AVDs, Gradle, Flutter
  SDKs, build folders, Android Studio's old versions) and marks what nothing uses, from what the
  projects on disk actually pin; `adbmap clean` deletes it (dry run first), and `--schedule weekly`
  keeps the safe part clean on its own.
- **Never floods the context.** Every answer is capped, every cut says how to see more, and it ends with
  `(adbmap: N chars, read it whole)`. A device a person must fix (unplugged, unauthorized) exits 3 with
  the fix, so agents stop instead of retrying.

## Install

Needs Go 1.27+, the Android SDK's platform-tools and emulator. Optional: Google's Android CLI (faster
screen reads and delta installs), mitmproxy (`adbmap net`), sqlite3 (`adbmap db`), scrcpy (to watch).

```sh
git clone https://github.com/marcosfons/adbmap.git
cd adbmap && make install    # builds ./adbmap and links it into ~/.local/bin
```

## Set up

Nothing is required: the SDK is found from `ANDROID_HOME` or the usual places, the project from the
folder you run in. `adbmap config` prints the commented config; the useful parts:

```toml
# ~/.config/adbmap/config.toml
[devices]
phone = "R5CX00000AB"      # adbmap phone ui

[emulator]
avd = "pixel_dev"          # adbmap emu create makes it: 540x1200 at 240 dpi is 360x800 dp
```

A project can add `.adbmap.toml` at its root: `package`, `device`, `run_args` (flavor, defines),
`tags` (extra logcat tags of the app), `activity`.

## Use

`adbmap help` is one screen. The usual loop:

```sh
adbmap                         # devices, emulators, runs, project, storage
adbmap emu up --snapshot ready # an emulator in ~3 s
adbmap run                     # once: builds for this device and holds flutter run
adbmap ui                      # the screen as text
adbmap tap Entrar --until Pedidos
adbmap reload                  # after each Dart change
adbmap log                     # what the app logged since the last call
adbmap shot checkout           # only when the look matters
```

## Teach your agent

`adbmap prompt` prints a ~15 line block for your `CLAUDE.md` (or `AGENTS.md`). A global rule like
"pipe long output through tail" needs an exception for adbmap, or agents keep cutting its hints.

## How it works

One Go binary with no daemon: what lives across calls is a file. `flutter run` is started detached
with a FIFO as stdin and a pid file for its reload and restart signals; its state is in
`~/.local/state/adbmap/runs`. Device facts are read by three device shells at once. The screen comes
from the Android CLI's layout without the idle wait (it works on animated screens), with uiautomator as
the fallback. Screenshots, pulled databases and captured traffic live in `~/.cache/adbmap`, which
`adbmap clean` ages out. Several sessions can use adbmap at once: shared files are written atomically
and builds take a lock.

## Not yet

Device leases between sessions, a desktop dialog for steps that need a person, touch detection before
acting, network changes that undo themselves, saved flows, notifications as text, iOS.
[REQUIREMENTS.md](REQUIREMENTS.md) tracks every requirement.

## License

[MIT](LICENSE). Changes are listed in [CHANGELOG.md](CHANGELOG.md).
