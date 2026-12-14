# adbmap requirements

adbmap is one global command (`~/.local/bin/adbmap`) that AI agents and people use to drive Android
phones, emulators and the app under test. It replaces the shell helpers each agent session wrote for
itself and an older single-file emulator script.

**The measure of every feature: fewer tool calls and less wall time per checked step.** Each agent
call re-reads the whole conversation; at a large context that is several seconds of model time before
the tool runs. Measured on a phone test session (40 minutes, 195 calls): device actions were 1.5
minutes of tool time, debug builds and reinstalls 3.2 minutes (7 rounds of a 204 MB APK), and the rest
was model time between small steps. adb itself answered in 35 to 40 ms; a screenshot took 0.55 s; the
UI dumps that wait for an idle screen failed after 9 to 12 s on any animation.

**Status**, kept current with every change: **[done]** works and is tested on a device, **[partial]**
some of it works (what is missing follows), **[improve]** works but is bad in a way that matters,
**[missing]** not started.

## Where it stands (0.1.0)

- Every requirement marked done was run on an emulator (API 36) with a Flutter app and a Gradle app
  on 2026-12-13; read-only ones on a phone too: the overview, device facts, app facts and lifecycle,
  the screen as text with acting steps, screenshots, recordings and a viewer window, logs with
  crashes and Flutter's error reports, app databases, benchmarks, Dart HTTP and socket profiles,
  mitmproxy capture, emulators set up for tests and booted from a snapshot, the held flutter run with
  hot reload, Gradle builds, installs, disk and clean with a weekly schedule, the SDK report, update.
- Biggest gaps: leases between sessions (D3), the person's dialog (D5), touch detection (D4), network
  changes with a restore deadline (C1), notifications (C4), saved flows (A2).

## 1. Agent ergonomics

- **A1 [done]** One call per step: `tap`, `type`, `key`, `swipe` act, wait (`--until`, `--gone`, or the
  screen settling), then print what changed and the app's warnings and errors from the step.
- **A2 [partial]** Several steps in one call. Missing: a script on stdin and saved flows per project.
- **A3 [done]** Targets by text (case and accents ignored), `#N`, `id=NAME` or `x,y`; a miss lists what
  is on screen; exactly one near match is used and said; `--nth` picks among several.
- **A4 [done]** Waits on conditions with a bound that says what it saw: text present or gone, a log line.
  Missing: the activity or route.
- **A5 [done]** The screen as text without the idle wait; status bar and keyboard folded unless `--all`;
  a diff against the last reading.
- **A6 [done]** Screenshots scaled to the logical width, JPEG, croppable to an element; full PNG on demand.
- **A7 [done]** Answers capped, cut with a hint, ending with `(adbmap: N chars, read it whole)`.
- **A8 [done]** Typing that works on Flutter fields: a field found by its label (the hint Flutter
  sets, read from uiautomator once per screen position and cached), the field under a label,
  one-call clear, text outside ASCII through the Android CLI (it replaces the field's text), typed
  passwords shown as stars.
- **A9 [done]** `adbmap help` on one screen, `adbmap prompt` for CLAUDE.md, typo hints for commands.

## 2. Devices

- **D1 [partial]** Aliases in the config, serials and AVD names anywhere on the line, a model or
  serial fragment as the first word, `emu` for the only emulator; a word that matches several says
  which. Missing: remembered devices shown while disconnected.
- **D2 [done]** The device from the line, the project, the config's default, or the only one connected.
- **D3 [missing]** Leases: a session claims a device; others see who holds it; destructive verbs refuse
  on a device another session holds.
- **D4 [missing]** Before acting, check for the person's touches in the last seconds and pause.
- **D5 [missing]** Steps that need the person open a desktop dialog (Done, Stop with a note) and the
  call returns with the answer.
- **D6 [done]** Unplugged, unauthorized or offline devices exit 3 with the person's fix and tell the
  agent to stop.
- **D7 [done]** Device facts in one call: memory, swap, pressure (CPU, memory, IO), cores and clocks,
  storage type, vendor, eMMC wear and pre-EOL, SD cards with free space and speed class when exposed,
  write speed, battery, thermal state, display and font scale, network, top processes, logcat's
  buffer size, warnings.

## 3. The app loop

- **F1 [done]** `run` holds `flutter run` (FIFO stdin, pid file); `reload` and `restart` in about a
  second with the compiler's errors; `stop`; `runs`. Native changes since the app became ready are
  said. Flutter's error reports, which reach only flutter run's console, are shown by the step that
  caused them.
- **F2 [done]** `install` skips an identical APK (on-device hash), else a delta through the Android
  CLI, else adb's streamed install; a signing mismatch says how to reinstall; refused while flutter
  run holds the app on that device.
- **F3 [done]** `build` for the device's ABI only, skipped when no source changed, under `nice`, one
  at a time across sessions. Gradle apps: `-Pandroid.injected.build.abi`, the APK taken from outputs or
  intermediates (AGP 9), so `run` builds, installs and starts a Kotlin change in under 3 seconds.
- **F4 [partial]** From the running app: Dart HTTP and socket profiles. Missing: the semantics tree and
  runtime errors from the VM service.
- **F5 [done]** `app kill` (background, then what the system does: pushes still arrive), `force-stop`
  named as what it is.
- **F6 [done]** App facts, permissions granted and denied, grant and revoke, app ops, clear and
  uninstall (each with --yes).
- **F7 [done]** Profile builds (`build --profile`, `run --profile`, where reload is refused) and
  `startup`: a Flutter app's cold-start timings from `--trace-startup`.
- **F8 [done]** `sh COMMAND`: an adb shell command on the named device, output capped.

## 4. Logs and evidence

- **L1 [done]** The app's lines by uid plus system lines about it at info and above, stack frames
  folded, repeats collapsed, level and pattern filters, new lines since the last call. Never `logcat -c`.
- **L2 [partial]** Crashes, ANRs, deaths and kills listed first. Missing: tombstones and dropbox entries.
- **L3 [missing]** The app's own log files pulled by name.
- **L4 [partial]** Screenshots and mp4 recordings (`record`, scrcpy) in a dated folder per device.
  Missing: the report table.
- **L5 [done]** `watch`: a scrcpy window on any device, headless emulators included, view only on
  request, closed by `watch stop`.

## 5. Data, traffic, performance

- **B1 [done]** `db`: SQLite files of debuggable apps (run-as) or any app on rooted emulators (su);
  describe tables, rows and columns (views and indexes that use a collation only the app registers are
  skipped, not fatal); read-only queries on a copy with its WAL folded in.
- **B2 [done]** `bench`: CPU per core and device, RSS, threads, PSS by heap, frames and jank
  percentiles, network bytes, storage, the emulator's host footprint.
- **N1 [done]** `net on|off|list|show`: mitmproxy with an addon writing one JSON line per HTTP exchange
  and WebSocket message, credentials masked; CA in the emulator's system store (API 34+ included),
  after which adbd goes back to non-root, as the Android CLI's screen reader needs. Phones: the proxy
  only, with what it cannot see said. Improve: Chrome keeps its own root store and refuses the CA
  (seen as NET::ERR_CERT_AUTHORITY_INVALID); a user-store copy would cover it.
- **N2 [done]** `http on|off|list|show|sockets`: dart:io's HTTP and socket profiles of a held run.
- **N3 [missing]** The emulator's own `-http-proxy` for raw sockets that ignore the guest proxy (it
  forces a cold boot and labels flows by IP).

## 6. Device conditions

- **C1 [missing]** Wi-Fi, mobile data, airplane mode with a restore deadline.
- **C2 [partial]** `set theme`, `set animations`, `set font`, `set size`, `set density`. Missing:
  locale, doze, lock and unlock, and undoing each at the end.
- **C3 [done]** `usage`: an app's traffic from the kernel's counters, native stacks included, split by
  mobile and Wi-Fi, foreground and background; `mark` and the delta with a per-minute rate; a reboot
  since the mark is said.
- **C4 [missing]** Notifications posted by the app, and acting on their buttons.
- **C5 [partial]** `gps LAT LNG` on emulators, `emu camera webcam0` to scan a real QR code. Missing:
  a mock location on phones.

## 7. Emulators

- **E1 [done]** `emu create` from the config's spec (display in dp, RAM, cores, persistent userdata);
  `emu res` and `emu camera` change an AVD from its next boot, the snapshot remade on its own.
- **E2 [done]** Named snapshots (save, load, list, rm), `up --snapshot NAME` that never saves over it,
  and the boot kind read from the emulator's log. `up` boots from the config's snapshot (`ready`); a
  cold boot sets the guest up for tests (animations off, awake, no verifier, autofill or spell
  checker, keyboard shown, 16 MB log buffer) and saves it; quickboot is never saved on exit.
- **E3 [done]** Headless by default with the host GPU passed explicitly; `--window` on request; extra
  emulator flags after `--`, never saved into the snapshot. Guest ANGLE was measured and left off
  (docs/emulators.md).
- **E4 [partial]** A free-memory check before each start; several emulators on their own ports.
  Missing: stopping an idle emulator nobody uses.
- **E5 [done]** The emulator's host footprint and CPU in the overview and `emu`.

## 8. Storage and tools

- **T1 [done]** `disk`: SDK parts, AVDs and snapshots, Gradle versions and wrappers, Flutter SDKs and the
  pub cache, build folders, Android Studio's folders, adbmap's own cache; unused marked from what
  projects pin (wrappers, ndkVersion, .fvmrc, fvm's global, the Flutter SDKs' own NDK).
- **T2 [done]** `clean`: dry run, `--yes`, categories, `--caches`, `--auto` (the safe set); SDK
  packages removed through sdkmanager; an older Studio's settings kept until the new one imported them.
- **T3 [done]** `clean --schedule weekly|off`: a launchd agent on macOS, a crontab line elsewhere.
- **K1 [done]** `sdk`: installed packages and updates (a day's cache), the Android CLI and Studio
  versions with the newer ones out; `sdk update`.
- **K2 [done]** `update`: the newest release in place (a clone pulls and builds, a `go install` binary
  installs the tag and prunes Go's module cache); a daily background check ends one answer a day with
  the news; agent files holding an older `adbmap prompt` are named once a day.

## 9. Safety and privacy

- **P1 [done]** Destructive verbs ask for `--yes` (app clear, emu rm, clean).
- **P2 [done]** Secrets: headers with credentials masked in captured traffic and Dart profiles; typed
  passwords shown as stars when the target names a password.
- **P3 [done]** The repo holds nothing about the projects it serves; `make leaks` checks it.
