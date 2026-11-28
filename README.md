<p align="center">
  <img src="docs/img/icon-128.png" width="96" alt="ClickHound icon">
</p>

<h1 align="center">ClickHound</h1>

<p align="center">
  A tiny, free auto clicker and mouse recorder for Windows.<br>
  Live cursor position · precise click timing · named recordings · repeat &amp; schedules
</p>

<p align="center">
  <a href="https://github.com/NoxDog/ClickHound/releases/latest/download/ClickHound.exe"><b>⬇ Download ClickHound.exe</b></a> ·
  <a href="https://noxdog.github.io/ClickHound/">Website</a> ·
  <a href="https://ko-fi.com/noxdog">☕ Support on Ko-fi</a>
</p>

<p align="center">
  <img src="docs/img/clicker.jpg" width="320" alt="Clicker tab">
  &nbsp;
  <img src="docs/img/recordings.jpg" width="320" alt="Recordings tab">
</p>

## Features
- **Live mouse position:** a large X/Y readout across all monitors. Press **F8** anywhere to save the current spot.
- **Precise interval:** set hours, minutes, seconds and milliseconds (down to 10 ms), with optional ± randomizing.
- **Click options:** left, middle or right; single or double; click wherever the mouse is or at a fixed spot,
  optionally putting the mouse back afterwards.
- **Repeat:** until stopped or a set number of clicks, with a start countdown.
- **Recordings:** press **F9** to record mouse moves, clicks, drags and scrolling, then name and save the recording.
  - Play once, a set number of times, or in a loop, with a wait between plays, at 0.5×–4× speed.
  - Schedule it **one time**, **daily** on chosen days, or **every N minutes**.
- **Safety:**
  - **F6** stops everything from any app.
  - Playback stops if you grab the mouse.
  - Moving the mouse into the top-left corner is a fail-safe stop.
  - Held buttons are always released.
- **Lightweight:** a single ~3 MB exe with nothing to install. It uses the Edge WebView2 runtime that comes with Windows 10/11.

## Hotkeys
| Key | Action |
|---|---|
| **F6** | Start / stop the clicker, or the selected recording on the Recordings tab |
| **F8** | Save the current mouse position as the fixed click spot |
| **F9** | Start / stop recording |
| **Esc** | Stop, while the ClickHound window is focused |

## Notes
- **First run:** Windows SmartScreen may warn about an unsigned app. Click **More info → Run anyway**.
- Schedules only run while ClickHound is open; minimized is fine.
- To click inside programs running as administrator, run ClickHound as administrator too.
- Some online games prohibit auto clickers or macro tools. Check the rules before using it there.
- Settings and recordings are stored in `%APPDATA%\ClickHound`. Nothing is uploaded.

## Build from source
Requires Go 1.22+. You can cross-compile from any OS:
```sh
go install github.com/tc-hib/go-winres@latest
go-winres make --in winres/winres.json --arch amd64
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-H windowsgui -s -w" -o ClickHound.exe .
```
Run the tests with `go test ./...`. For UI work on Linux or macOS, `go run .` serves the interface at
http://127.0.0.1:8766 with a simulated mouse.

## Support
ClickHound is free. If it saves you some clicks, you can [buy me a coffee on Ko-fi](https://ko-fi.com/noxdog) ☕

---
## License
ClickHound is free software, licensed under the [GNU General Public License v3.0 or later](LICENSE).
You can use, study, share and modify it. If you distribute a modified version, you must also release
its source code under the GPL. Third-party components and their licenses are listed in
[THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES).

---
Made by [NightHound Dev](https://nighthounddev.fyi)
