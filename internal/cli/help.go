package cli

import "strconv"

const helpText = `adbmap: Android phones, emulators and apps for agents, one call per step.
Device: an alias, serial or AVD name anywhere (adbmap phone ui), a model word first, -d DEV, or the only one.
App: -p PACKAGE, else the project in this folder, else the app in front.

look      adbmap                     host, tools, every device, emulators, runs, project, storage
          dev [DEV]                  one device: memory, cpu pressure, storage type and wear, sdcard, battery
          apps [WORD] [--all]        installed packages
          app [PKG] [info|start|kill|force-stop|clear --yes|uninstall --yes|grant P|revoke P|op OP [MODE]]
screen    ui                         the screen as text: #N kind "label" id @x,y flags
          tap TARGET                 TARGET: text (accents ignored), #N, id=NAME or x,y; --nth N --long
          type TEXT [--into T] [--clear] [--enter]
          key back|home|enter|...    swipe up|down|left|right [--on T] [--times N]
          wait TEXT [--gone] | wait --log REGEX    [--timeout 15s]
          shot [NAME] [--full] [--crop T|x,y,w,h] [--width N]   JPEG scaled for a model; Read the path
          watch [--view-only] [--top] | watch stop   a scrcpy window for the person (headless emulators too)
          record [NAME] [--for 30s] | record stop   an mp4 of the screen, no window
          every action waits (--until TEXT, --gone TEXT, or until the screen settles), then prints
          what changed and the app's warnings and errors from the step
app loop  run [--rebuild] [--profile] [-- flutter args]   holds flutter run (Gradle apps: build, install, start)
          reload | restart | stop | runs      hot reload in about a second; no rebuild
          build [--profile|--release] [--force] only the device's ABI; skipped when nothing changed
          install [APK] [--reinstall]         skipped when identical, else a delta install
          startup                             Flutter cold-start timings (profile build, --trace-startup)
logs      log [PKG] [--since 5m|--all] [-l W] [-g RE] [--crash] [-n N]   new lines since your last call
data      db [PKG] [NAME] ["SELECT ..."]     app SQLite files: list, describe, query a copy
          bench [PKG] [--secs 20]            cpu, rss, pss, frames and jank, network, storage
network   net on|off|list|show ID [--ws] [-g RE]   mitmproxy: HTTP and WebSocket messages
          http on|off|list|show ID|sockets         Dart's own HTTP profile of a held flutter run
          usage [PKG] [mark|clear]                 the app's traffic by mobile/wifi and fg/bg, native too
device    set theme dark|light | animations on|off | font 1.3 | size WxH|reset | density N|reset
          gps LAT LNG (emulators) | sh COMMAND (adb shell, output capped)
emulators emu [list|up [AVD]|down|snap list|save N|load N|rm N|create|rm AVD --yes]
          emu res W H DPI [AVD] | emu camera webcam0|emulated [AVD]   from the next boot
          up: --window --cold --wipe --snapshot NAME --force (headless, host GPU, boots from "ready";
          a cold boot is set up for tests: animations off, awake, 16M log buffer, and saved as "ready")
storage   disk [CATEGORY] [--fresh]          what Android work keeps on disk, and what is unused
          clean [CATEGORY] [--yes] [--caches] [--schedule weekly|off]
          sdk [--refresh] | sdk update [ID]  packages, updates, Android CLI and Studio versions
other     config | prompt | version | update (newest release, in place) | --max N (answer size)

Exit 3 means a person must act (plug in, unlock, allow debugging): stop and ask them.
Output is sized and ends with "(adbmap: N chars, read it whole)": no head, tail or grep needed.
`

// promptVersion goes up whenever promptText changes, so a copy in an agent file can be told stale.
const promptVersion = 1

var promptText = "- **`adbmap`**: Android phones, emulators and the app under test, one call per step. Read its\n" +
	"  whole output (it is sized, ends with \"read it whole\"); never pipe it into head, tail or grep.\n" +
	"  - Start with `adbmap` (devices, their memory and storage, emulators, runs); `adbmap dev DEV` for one.\n" +
	"  - Emulator: `adbmap emu up` (about 3 s, set up for tests); `adbmap watch` opens a window for the person.\n" +
	"  - Flutter: `adbmap run` once, then `adbmap reload` after each Dart change (about a second).\n" +
	"    Never `flutter build apk` + `adb install` to try a change; `adbmap run --rebuild` when native\n" +
	"    files changed (it says so).\n" +
	"  - Screen as text: `adbmap ui`. Act by what the screen says: `adbmap tap Entrar --until Pedidos`,\n" +
	"    `adbmap type 'ana@x.com' --into E-mail --clear`, `adbmap key back`. Each action waits and\n" +
	"    prints what changed plus the app's warnings and errors: no sleep, no screenshot to check a tap.\n" +
	"  - Look only when the look matters: `adbmap shot NAME` (small JPEG; Read the path it prints).\n" +
	"  - Logs: `adbmap log` (new lines since your last call, stacks folded); never `adb logcat -c`.\n" +
	"  - Data: `adbmap db` / `adbmap db shop \"SELECT ...\"`; traffic: `adbmap http on` then `adbmap http`;\n" +
	"    `adbmap bench` for cpu, memory and jank.\n" +
	"  - `adbmap app kill` (pushes still arrive), not force-stop. Exit 3: a person must act; ask them.\n" +
	"  <!-- adbmap prompt " + strconv.Itoa(promptVersion) + ": adbmap prompt prints the current one -->\n"

func cmdHelp(c *ctx) error {
	c.out.Raw(helpText)
	return nil
}

func cmdPrompt(c *ctx) error {
	c.out.Raw(promptText)
	return nil
}
