# Handoff: mousejiggler-cli

_Status as of 2026-12-18. Latest release: **v1.0.2** (`main` @ `4fcfb89`)._

## What it is
A single Windows exe (`jiggler.exe`, Go) that keeps the monitors awake and Teams green on a schedule. It has no tray icon and no window, and the cursor ends where it started.

- **Schedule:** Mon–Fri 08:05–12:05 and 13:05–17:30 (the user's current setting).
- **Inside a window:** the display and system are kept awake, and every 60 s it jiggles: the cursor moves 1 px out and back in a single `SendInput` call.
- **Outside a window:** it does nothing, so Windows' screen timeout (15 min) turns the displays off. The PC itself never sleeps, by choice.
- **Interfaces:**
  - GUI: double-click, no args.
  - CLI: `install`, `uninstall`, `status [--json|--short]`, `pause [--for|--until|--days]`, `resume`, `toggle`, `once`, `test`, `run`.
  - Elgato Stream Deck plugin: the same exe; the key shows ACTIVE, IDLE, PAUSED, STOPPED or OFF.

## How it runs on the user's PC
- **Scheduled task `MouseJigglerCLI`:**
  - Triggers: at logon, plus weekdays at each window start (with WakeToRun).
  - Runs **elevated** (HighestAvailable) as `C:\Program Files\mousejiggler-cli\jiggler.exe run`.
  - Settings: IgnoreNew, no time limit.
- **State** in `%LOCALAPPDATA%\mousejiggler-cli\`:
  - `config.json`, `pause.json`
  - `jiggler.log`: window enter/exit, display ON/OFF/DIMMED, "jiggle did NOT reset", LOCKED/unlocked.
- **UAC:** Save & Install and Uninstall ask for admin and relaunch elevated. Pause, resume, status and the Stream Deck key don't.
- **Machine setup:** the PC uses autologon and never locks; the AMD auto-updater is disabled.

## Code map
| File | Purpose |
|---|---|
| `main.go` | command dispatch, `runLoop`, status/shortState, log |
| `schedule.go` / `config.go` / `pause.go` | windows/days parsing, config + flag merge, pause state |
| `task.go` | Task Scheduler XML |
| `platform_windows.go` | SendInput, keep-awake, idle/foreground/lock checks, display-state watcher, install/uninstall, mutexes |
| `elevate_windows.go` | `isElevated`, `runElevated` (ShellExecute runas + result file) |
| `gui_windows.go` | raw Win32 settings window |
| `selftest.go` | `jiggler test`: checks that jiggles reset the idle timer |
| `streamdeck.go` + `streamdeck/…sdPlugin/` | Stream Deck plugin (gorilla/websocket, **no Origin header**) |
| `.github/workflows/build.yml` | vet/test, builds amd64/arm64 + `.streamDeckPlugin`, attaches them to a release on `v*` tags |

## History of failures (and fixes)
1. **Stream Deck alert icon:** Stream Deck rejects websocket connections that send an Origin header → switched to gorilla/websocket.
2. **Screens dark at 9 am (Nov 24):** switched to the 1 px out-and-back jiggle and added display/idle logging. The self-test showed the old zero-pixel move *did* reset idle on this PC, so the root cause was unconfirmed.
3. **Teams yellow (Dec 9):** the log showed `foreground: AMDAutoUpdate.exe`. An elevated window in the foreground makes Windows drop input from non-elevated programs → the task now runs elevated (v1.0.2).

## Open items
- **Unexplained secure-desktop event:** on Dec 9, 09:12–09:16, the log shows `SendInput: Access is denied` followed by `session unlocked`. The PC was on a lock, UAC or Ctrl+Alt+Del screen even though it "never locks". Next step: `Select-String jiggler.log -Pattern "LOCKED|unlocked|NOT reset"`.
- **Unproven: does the jiggle wake displays that are already off at 08:05?** Expect `window entered` followed within about 2 s by `display ON (Windows)`. If that line is missing, add an explicit display-on signal at window start.
- **Monitor power over DDC/CI is a dead end:** the OLED supports neither D6 nor 8D, and the LG ignored D6 4. A black full-screen overlay (`jiggler blank`) was offered but not requested.
- **Known limits:** nothing can send input to the lock screen or a UAC prompt. A WakeToRun task holds a SYSTEM power request, which is fine because the PC is meant to stay on.

## Working notes for the next session
- **Branch:** `claude/cli-mouse-jiggler-scheduler-gx6nvw`. After each squash-merge, reset it with:
  ```
  git fetch origin main <branch>
  git checkout -B <branch> origin/main
  git merge -s ours origin/<branch>
  ```
  Force-push is blocked.
- **GitHub:** use `gh api` REST only (merge = `PUT pulls/N/merge`, checks = `commits/SHA/check-runs`). Tag pushes from the session fail, so **the user creates `v*` releases in the GitHub UI** (lowercase `v`, target `main`). Assets attach about a minute later.
- **Testing:** there's no real Windows here. Unit tests: `go test ./...`; also run `GOOS=windows go vet ./...` and `GOOS=windows GOARCH=arm64 go vet ./...`. Wine was crashing in the last container.
- **Triage on any report:** ask for `Get-Content "$env:LOCALAPPDATA\mousejiggler-cli\jiggler.log" -Tail 30` plus `jiggler status`.
