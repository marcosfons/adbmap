# Changelog

All notable changes to adbmap. Versions follow [Semantic Versioning](https://semver.org);
`adbmap version` prints the current one. What is still missing is tracked in REQUIREMENTS.md.

## [Unreleased]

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
