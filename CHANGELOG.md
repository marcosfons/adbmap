# Changelog

All notable changes to adbmap. Versions follow [Semantic Versioning](https://semver.org);
`adbmap version` prints the current one. What is still missing is tracked in REQUIREMENTS.md.

## [Unreleased]

## [0.2.0] - 2026-12-13

### Added
- `usage`: an app's network traffic from the kernel's counters (native stacks included), split by
  mobile and Wi-Fi, foreground and background, with `mark` and a delta since it.
- `set theme|animations|font|size|density`, `gps LAT LNG` on emulators, and `sh COMMAND`.
- Profile builds: `build --profile`, `run --profile` (reload is refused there), and `startup` with a
  Flutter app's cold-start timings.
- `app uninstall --yes`; `emu res W H DPI` and `emu camera webcam0|emulated`, applied at the AVD's
  next boot with its snapshot remade on its own.
- docs/emulators.md: traffic notes and gotchas.

### Fixed
- The emulator's GLES 3.1 warning is no longer repeated on API 36 images, where it does not apply.

## [0.1.0] - 2026-12-13

### Added
- The overview, `dev`, `apps` and `app`: devices with memory, pressure, storage type and wear, SD
  cards, battery and thermal state; apps with permissions, app ops and lifecycle verbs.
- The screen as text (`ui`), acting steps that wait and report (`tap`, `type`, `key`, `swipe`, `wait`)
  and screenshots scaled for a model (`shot`).
- The app loop: a held `flutter run` with `reload` and `restart`, builds for the device's ABI that are
  skipped when nothing changed, installs that are skipped or sent as a delta.
- `log`, `db`, `bench`, `net` (mitmproxy with HTTP and WebSocket messages), `http` (Dart's HTTP and
  socket profiles).
- `watch` (a scrcpy window for the person, headless emulators included) and `record` (an mp4 of the
  screen).
- Emulators: `emu list|up|down|snap|create|rm`, headless with the host GPU; `up` boots from a `ready`
  snapshot that a cold boot sets up for tests and saves, and never saves quickboot on exit.
- Storage: `disk`, `clean` with a weekly schedule, and `sdk`.
- `update`, with a daily background check for a new release and for older copies of `adbmap prompt`
  in agent files.
