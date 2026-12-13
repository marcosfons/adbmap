# Security

adbmap runs locally and talks to devices through adb. It never sends device data, screenshots, logs or
captured traffic anywhere: they stay in `~/.cache/adbmap` and `~/.local/state/adbmap` on this machine.

- Captured traffic (`adbmap net`) masks Authorization, Cookie, Set-Cookie, API key and CSRF headers
  before it is written; bodies are kept, capped, so treat the cache as sensitive.
- `adbmap net on` installs mitmproxy's CA only on emulators, in a tmpfs overlay that a reboot removes.
- `adbmap update` asks GitHub's API for the latest release once a day, in the background, sending
  only `adbmap/VERSION` as its user agent; `ADBMAP_UPDATE_CHECK=off` turns it off.
- `adbmap clean --schedule weekly` installs a user launchd agent that runs `adbmap clean --auto --yes`
  once a week; `--schedule off` removes it.

## Reporting a vulnerability

Please use GitHub's private vulnerability reporting (**Security > Report a vulnerability** on this
repository) rather than a public issue. Never attach real logs, screenshots, databases or captured
traffic to a report.
