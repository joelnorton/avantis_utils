# Avantis Utils

A web-based utility for integrating **MixingStation**, **ProPresenter**, and the **Allen & Heath Avantis** console.

## Features

- **Mic monitoring** — 8 toggle buttons (green = active, red = inactive). Toggling a mic off triggers a "Clear Mics" macro in ProPresenter; toggling on fires its individual `*_On` macro.
- **Tap-rate detection** — Select an audio capture device, press **Set tap rate**, and the app listens for 5 seconds, measures the click-track tempo (median peak-to-peak interval), converts it to milliseconds, and sends it to the Avantis. The path is chosen by `tempoMode`: `mixing` (default) writes the delay FX time via MixingStation (`fx.rack.0.tl` by default, configurable); `ahnet` sets the console's Global Tempo directly over AH-Net. The result is shown as both **ms** and **BPM** on the page.
- **ProPresenter countdown monitor** — Connects to `http://<proServer>:<proPort>/v1/status/updates` and subscribes to `timer/video_countdown` and `presentation/current`. When ProPresenter shows a presentation named "Countdown Video", the monitor reads the current `timer/video_countdown` value and displays it as **Video Countdown** on the page (e.g. `0:00:05`). A **Monitor** toggle button enables/disables the live connection.
- **Avantis transport control** — `POST /transport/play` sends a MIDI Machine Control (MMC) _Play_ message (`F0 7F 7F 06 02 F7`) to the Avantis over its MIDI TCP/IP port (51325).
- **Avantis Global Tempo** — `POST /tempo?bpm=120` sets the console's Global Tempo directly over AH-Net (TCP 51321), with no MixingStation round-trip.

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
mixingLocation=fx.rack.0.tl   # Avantis parameter path for tap tempo (used when tempoMode=mixing)
avantisServer=192.168.1.104   # IP of the Allen & Heath Avantis (MIDI TCP/IP 51325 + AH-Net 51321)
tempoMode=mixing              # where the tap-rate button sends tempo: mixing (MixingStation) | ahnet (Avantis Global Tempo, direct)
avantisMidiChannel=12         # MIDI channel for scene recall / transport (1-16)
countdownScene=1              # scene recalled at 3:30 of the "Countdown Video"
countdownSceneBank=1          # bank for the countdown scene recall (1-128)
postServiceScene=5            # scene recalled when "Post-Service Slides" is shown
micColors="Red Blue Purple Yellow Green Pastor1 Pastor2 Orange" # space-separated mic names; each creates a <Name>_On macro
default_sound_source=Monitor of Starship/Matisse HD Audio Controller Analog Stereo # default capture device name (or substring) for tap-rate
```

### ProPresenter presentation-change automation

While the monitor is enabled, the app watches `presentation/current` and reacts whenever the presentation name changes:

| Current presentation                                           | Action                                                                                                                                                     |
| -------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Countdown Video**                                            | Arm/fire the countdown triggers (scene at 3:30, transport Play at 1:11).                                                                                   |
| **Epic News and Bumper**                                       | Also show the video countdown; arm/fire the same countdown triggers.                                                                                       |
| **Post-Service Slides**                                        | Recall `postServiceScene` on bank `countdownSceneBank`.                                                                                                    |
| **Pre-Service Slides**, **Hosting Slides**, **Wrap Up Slides** | No tempo action.                                                                                                                                           |
| **Any other (unknown) presentation**                           | Trigger tempo detection and setting. The actual service deck names change weekly, so only presentations we cannot pre-name are treated as service content. |

> **Mic names ** are defined in `.env` (`MicColors`). The mic buttons will trigger a stage message `CHECK color`

### Avantis transport control

Set `avantisServer` to the Avantis IP address. Transport commands are sent directly to the console over TCP port **51325** using MIDI Machine Control (MMC), as specified in the _Avantis MIDI TCP/IP Protocol_ (firmware V2.0+). No extra software is needed — the Avantis just has to be reachable on the network.

```bash
# Start playback on the Avantis
curl -X POST http://localhost:9352/transport/play
# -> {"status":"ok","transport":"play"}
```

The message sent is the MMC SysEx string `F0 7F 7F 06 02 F7` (Stop = `01`, Play = `02`, Fast Forward = `04`, Rewind = `05`, Record = `06`, Pause = `09`). The constants live in `midi.go`; `sendTransportControl` accepts any of them.

### Avantis Global Tempo (AH-Net)

Global Tempo is **not** part of the documented MIDI/TCP protocol on port 51325 — that protocol only exposes faders, mutes, sends, DCA/Mute Group assign, names/colours, scene recall, MMC transport, MIDI strips and softkeys. Tempo lives on the console's internal **AH-Net** service (TCP **51321**), the same protocol Director and MixPad use.

```bash
# Set the console's Global Tempo to 120 BPM
curl -X POST 'http://localhost:9352/tempo?bpm=120'
# -> {"bpm":120,"periodMs":500,"status":"ok"}

# JSON body works too
curl -X POST -H 'Content-Type: application/json' -d '{"bpm":90}' http://localhost:9352/tempo
```

`ahnet.go` implements the minimum needed for a tempo write:

1. Connect to TCP **51321** and open a control session: `E0 00 04 01 03 <token hi> <token lo> E7`.
2. Wait for the console acknowledgement: `E0 00 04 02 03 xx xx E7` (2 s timeout).
3. Write the tempo SysEx: `F0 00 01 00 38 0F 0D 10 00 00 02 <period hi> <period lo> F7`, where the period is **milliseconds per beat** (`60000 / BPM`).

Accepted range is **20–300 BPM** with 1 ms resolution, so the returned `bpm` may differ slightly from the requested value (e.g. 90 BPM → 667 ms → 89.96 BPM).

Set `tempoMode=ahnet` in `.env` to make the **Set tap rate** button use this path — it converts the measured period to BPM and writes Global Tempo. The default `tempoMode=mixing` keeps the previous behaviour (delay time via MixingStation), so both paths coexist and can be switched without touching code.

### Countdown triggers (MIDI TCP/IP)

When the ProPresenter countdown monitor is connected to a presentation named "Countdown Video", two automatic triggers fire:

| Countdown time               | Action                              | Transport                                                      |
| ---------------------------- | ----------------------------------- | -------------------------------------------------------------- |
| 3 minutes 30 seconds (210 s) | Recall configurable scene on bank 1 | MIDI TCP/IP (port 51325) — Bank Select (CC 0) + Program Change |
| 1 minute 11 seconds (71 s)   | Transport Play (MMC Play)           | MIDI TCP/IP (port 51325)                                       |

Configuration via `.env`:

```
# MIDI channel for the Avantis (1-16, default 12)
avantisMidiChannel=12

# Scene to recall on bank 1 when countdown reaches 3:30 (default 1; set to 0 to disable)
countdownScene=1

# Bank number for scene recall (1-128, default 1)
countdownSceneBank=1
```

The triggers are edge-detected: they fire once per countdown session when the countdown crosses downwards past each threshold. If the countdown restarts, the triggers re-arm automatically.

> ⚠️ **Caveats**
>
> - AH-Net is Allen & Heath proprietary and undocumented; it may change or disappear in a firmware update. Firmware **2.0+** is required.
> - Global Tempo is the console-wide tempo, _not_ the delay FX time that `mixingLocation` (`fx.rack.0.tl`) sets through MixingStation. A tempo-synced delay will follow Global Tempo; a delay set in absolute milliseconds will not.
> - The console drops lightweight AH-Net sessions after roughly 30 seconds, so this implementation dials per request. If you later want live tempo feedback you will need a persistent session with a ~24 s renewal loop plus the registration/request messages (`F0 00 01 00 38 00 03 00 06 00 0A 00 00 0F 0D 10 00 10 00 00 01 F7` and `F0 00 01 00 38 0F 0D 00 08 00 00 F7`).
> - Treat this as privileged console access: use a trusted network.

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
