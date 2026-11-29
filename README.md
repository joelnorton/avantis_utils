# Avantis Utils

A web-based utility for integrating **MixingStation**, **ProPresenter**, and the **Allen & Heath Avantis** console.

## Features

- **Mic monitoring** — 8 toggle buttons (green = active, red = inactive). Toggling a mic off triggers a "Clear Mics" macro in ProPresenter; toggling on fires its individual `*_On` macro.
- **Tap-rate detection** — Select an audio capture device, press **Set tap rate**, and the app listens for 5 seconds, measures the click-track tempo (median peak-to-peak interval), converts it to milliseconds, and sends it to the Avantis via MixingStation delay FX (`fx.rack.0.tl` by default, configurable). The result is shown as both **ms** and **BPM** on the page.
- **ProPresenter countdown monitor** — Connects to `http://<proServer>:<proPort>/v1/status/updates` and subscribes to `timer/video_countdown` and `presentation/current`. When ProPresenter shows a presentation named "Countdown Video", the monitor reads the current `timer/video_countdown` value and displays it as **Video Countdown** on the page (e.g. `0:00:05`). A **Monitor** toggle button enables/disables the live connection.
- **Avantis transport control** — `POST /transport/play` sends a MIDI Machine Control (MMC) *Play* message (`F0 7F 7F 06 02 F7`) to the Avantis over its MIDI TCP/IP port (51325).

---

## Quick start

```bash
# Build (requires CGO for live audio capture)
go build -o avantis_utils .

# Run
./avantis_utils
```

The server listens on **http://localhost:9352**. Open it on a touchscreen or any browser.

---

## Configuration

Create a `.env` file in the project root (or alongside the binary):

```dotenv
proServer=192.168.1.140       # IP of the machine running ProPresenter
proPort=63234                 # ProPresenter network port

mixingServer=localhost        # IP of the machine running MixingStation
mixingPort=8080               # MixingStation REST port
mixingLocation=fx.rack.0.tl   # Avantis parameter path for tap tempo (default shown)
avantisServer=192.168.1.104   # IP of the Allen & Heath Avantis (MIDI TCP/IP, fixed port 51325)
micColors="Red Blue Purple Yellow Green Pastor1 Pastor2 Orange" # space-separated mic names; each creates a <Name>_On macro
default_sound_source=Monitor of Starship/Matisse HD Audio Controller Analog Stereo # default capture device name (or substring) for tap-rate
```

> **Mic names / macros** are defined in `main.go` (`MicColors` constant). Each mic triggers a macro named `<Name>_On` (e.g., `Red_On`, `Blue_On`, …). The "all off" macro is hard-coded as `Clear_Mics`.

### Avantis transport control

Set `avantisServer` to the Avantis IP address. Transport commands are sent directly to the console over TCP port **51325** using MIDI Machine Control (MMC), as specified in the *Avantis MIDI TCP/IP Protocol* (firmware V2.0+). No extra software is needed — the Avantis just has to be reachable on the network.

```bash
# Start playback on the Avantis
curl -X POST http://localhost:9352/transport/play
# -> {"status":"ok","transport":"play"}
```

The message sent is the MMC SysEx string `F0 7F 7F 06 02 F7` (Stop = `01`, Play = `02`, Fast Forward = `04`, Rewind = `05`, Record = `06`, Pause = `09`). The constants live in `midi.go`; `sendTransportControl` accepts any of them.

---

## Required setup on the other apps

### MixingStation (Avantis)

1. Open **Settings → Global**.
2. **Enable API: REST / WebSocket**.
3. Note the port (default 8080) — put it in `.env` as `mixingPort`.
4. The Avantis and the machine running MixingStation must be on the same network.

### ProPresenter

1. Open **Settings → Network**.
2. Check **Enable Network**.
3. Note the port (default 63234) — put it in `.env` as `proPort`.
4. Create macros in ProPresenter matching the names used by the app:
   - One macro per mic: `Red_On`, `Blue_On`, `Purple_On`, `Yellow_On`, `Green_On`, `Pastor1_On`, `Pastor2_On`, `Orange_On`
   - One "clear all" macro: `Clear_Mics`
     These macros should trigger the appropriate slide/text to indicate a mic problem.

---

## Building from source

```bash
# Clone
git clone https://github.com/joelnorton/avantis_utils.git
cd avantis_utils

# Install Go 1.23+ (CGO enabled)
# Ubuntu/Debian: sudo apt install gcc pkg-config libasound2-dev
# Fedora:       sudo dnf install gcc pkgconfig alsa-lib-devel

# Fetch dependencies (includes github.com/gen2brain/malgo for audio capture)
go mod tidy

# Build
go build -o avantis_utils .

# Run
./avantis_utils
```

> **Non-CGO build** (no live audio capture, WAV file analysis still works):
>
> ```bash
> CGO_ENABLED=0 go build -o avantis_utils .
> ```
>
> The tap-rate button will be disabled and the device list empty.

---

## Project structure

```
.
├── main.go                 # Entry point, reads .env, starts server
├── server.go               # HTTP server, page rendering, tap-rate logic
├── send_functions.go       # ProPresenter & MixingStation HTTP calls
├── structs.go              # Shared data types
├── templates/
│   └── index.html          # Embedded UI (mic grid + tap-rate form)
├── internal/
│   ├── clickrate/          # High-level measurement API (5 s capture → median ms)
│   ├── detect/             # Peak detector + statistics (pure Go)
│   └── live/               # Audio capture (malgo + cgo stub)
└── .env                    # Your local config (git-ignored)
```

---

## Touchscreen notes

- All buttons (mic toggles + Set tap rate + Monitor) are **120 × 120 px** for easy finger targeting.
- The page is a static HTML template served by Go; no JavaScript framework required.
- Works in kiosk mode: `chromium --kiosk http://localhost:9352`.

---

## License

MIT — use freely for your church/venue production.
