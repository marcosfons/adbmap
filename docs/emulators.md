# Emulators: what adbmap sets and why

Measured on an Apple M4 Pro (12 cores, 24 GB) with emulator 37.3.10 and an Android 16 (API 36)
Google APIs image, December 2026. Numbers move with the machine; the reasons do not.

## Boot

| Boot | Time |
| --- | --- |
| Cold, first boot of a new AVD | 21 s |
| From the `ready` snapshot | 2.6 to 3.1 s |
| Setting a cold-booted guest up for tests | 1.4 s, once per guest |
| Saving the `ready` snapshot | 11 s, once |
| Stop with `-no-snapshot-save` | 1.5 to 2 s |
| Stop of an emulator that saves quickboot on exit | 10.5 s |

- `adbmap emu up` boots from the snapshot named in the config (`ready`). When there is none, or it
  fails to load, the boot is cold: adbmap sets the guest up for tests and saves `ready`, so the
  next boot takes about 3 seconds.
- Every boot passes `-no-snapshot-save`. Quickboot writes the whole guest RAM (3 GB here) at
  every shutdown, which made stops five times slower and kept a second 3 GB copy next to `ready`.
- A snapshot loads only with the GPU mode and flags it was saved with. A boot with extra flags
  (`adbmap emu up -- -feature X`) never saves over `ready`, and neither does an asked-for
  `--cold` while `ready` exists.
- The emulator falls back to a cold boot without failing when a snapshot does not load; adbmap
  reads its log and says so.

## Test setup

Applied once per guest by `adbmap emu up` (a `debug.adbmap.prepared` property marks it; it lives in
RAM, so a snapshot keeps it and a cold boot clears it):

| Setting | Why |
| --- | --- |
| Window, transition and animator scales 0 | screens settle at once; `--until` and the settle wait return sooner. `animations = true` keeps them |
| `svc power stayon`, screen timeout at its maximum, lock screen off | a headless emulator that sleeps gives black screenshots and empty layouts |
| Package verifier off for adb installs | installs skip a scan |
| Autofill service and spell checker off | their popups cover fields and steal taps |
| `show_ime_with_hard_keyboard` 1 | the on-screen keyboard appears as on a phone, so layouts are tested with it |
| `logcat -G 16M` | the default 256 KB ring buffer rolls over between two `adbmap log` calls |

Phones are never changed this way: `adbmap dev` shows their log buffer and warns when it is under
1 MB (Developer options > Logger buffer sizes).

## GPU

`-gpu host` stays the default. The emulator warns that hardware OpenGL is deprecated on macOS and
suggests guest ANGLE; measured on the same AVD, scrolling Settings 20 times:

| Mode | Renderer in the guest | Frames | Janky | 99th percentile | Host CPU |
| --- | --- | --- | --- | --- | --- |
| `-gpu host` | GLES 3.0 through the host's OpenGL 4.1 (Metal) | 162 | 11.7% | 53 ms | 76% |
| `-gpu host -feature Vulkan,GuestAngle` | GLES 3.1 through ANGLE on Vulkan 1.3 (KosmicKrisp) | 17, then 5 | n/a | n/a | 402% |

With guest ANGLE the cold boot took 55 s instead of 21 s, System UI stopped answering (an ANR
dialog), the guest's load average reached 11.7 and the guest restarted. Try it again on a newer
emulator with `adbmap emu up AVD --cold -- -feature Vulkan,GuestAngle`; the snapshot is left alone.
API 37 images require GLES 3.1, so they need ANGLE or a software renderer until this improves.

## Image

- **Google APIs, not Google Play**: `adb root` works, which `adbmap net` needs for its CA and
  `adbmap db` for apps that are not debuggable. Play images refuse root.
- **No ATD image**: the Automated Test Device images stop at API 35 and turn hardware rendering
  off, which makes Flutter's frames slow and screenshots differ from a phone.
- **540x1200 at 240 dpi** is 360x800 dp, a common phone size, with a quarter of a 1080p screen's
  pixels to render, encode and screenshot.
- **3 GB of RAM, 4 cores**: the host process takes about 3.8 GB. `min_free_mb` keeps host memory
  for a second emulator, a build and the IDE.

## Disk

- A new AVD with its `ready` snapshot takes 5.5 GB: the snapshot is the guest's RAM (2.9 GB) and
  the data image 2.5 GB. The data image grows with what the guest writes (4.8 GB on an AVD used for
  weeks, while the guest counted 2.6 GB) and never shrinks when the guest deletes files.
- `adbmap disk avd` shows each AVD, its snapshots, and the quickboot snapshot adbmap never uses;
  `adbmap clean avd --yes` deletes what is marked unused. `adbmap emu up --wipe` starts the data
  image again from the system image, set up and saved as `ready` in about 35 seconds.
- System images no AVD uses are marked by `adbmap disk sdk`.

## Traffic

- `dart:io` ignores both the system proxy and the system CA store, so `adbmap net` sees no Dart
  traffic by default. `adbmap http` reads it from the Dart VM instead, with no proxy. To send
  Dart traffic through mitmproxy too, an app can install an `HttpOverrides.global` behind a
  compile-time define that is ANDed with `!kReleaseMode`, and the define can live in a
  git-excluded `.adbmap.toml` `run_args`, so CI and release scripts never pass it. Never invert it
  into a disable flag: forgetting to pass that would leave interception on.
- A profile build (`adbmap build --profile`) is AOT like release, so its timings are
  representative, while `kReleaseMode` stays false and such a define still works.
- The guest's proxy setting covers proxy-aware stacks (OkHttp, `HttpURLConnection`), and keeps
  hostnames in `CONNECT`. Raw sockets that ignore it would need the emulator's own `-http-proxy`,
  which forces a cold boot and labels flows by IP; adbmap does not do that yet.
- `10.0.2.2` is the host as the guest sees it; `localhost` in the guest is the guest.

## Gotchas

- Below about 2560 MB of guest RAM, Play Services thrash and cost more than they save.
- Switching an installed app between debug (JIT) and profile or release (AOT) needs a real
  uninstall: an incremental install can keep the old `libapp.so`, and the engine dies with
  "Could not resolve main entrypoint function". `adbmap install APK --reinstall`.
- Emulator frame times are not a phone's: use them to compare runs, and confirm anything
  jank-shaped on a phone. GPU-bound work translates least.
- `adbmap emu camera webcam0` points the back camera at this computer's webcam, so a QR code
  shown to it can be scanned; `emulated` switches back.
- Face verification SDKs cannot pass on an emulator: there is no real face. Use a phone.
