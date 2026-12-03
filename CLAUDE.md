# LagSleuth

Portable Windows multi-host ping monitor (Go, standard library only, no CGO).
User guide: `README.txt`.
Renamed from PingWatch in Nov 2026. Keep the compatibility shims in `main.go`: the old
`PINGWATCH_SIMULATE` env var and the old `%LOCALAPPDATA%\PingWatch` data folder are still honoured.

Built to investigate latency spikes that recur at the top of every hour: several
VMs on one virtualisation host stall for 10-30 s at :00, while traffic leaving the
host is unaffected.

## Reading the code cheaply (big files: grep first, then read a range)
- Never read `source/web/static/chart.umd.min.js` (205 KB minified, vendored Chart.js) or the `.syso` files.
- `source/web/index.html` is ~150 KB / 2,200 lines: CSS, then markup, then JS from ~line 680. Don't read it whole.
  JS sections start with `/* ---------------- name`; list them with `grep -n '^/\* ----' source/web/index.html`
  (ping graph, pie, time pattern, polling, host cards, edit dialog, server metrics, top processes, collapsible panels,
  incidents, event logs, what to collect, monitor self-check, controls, links to a view, server credentials),
  then read only that range.
- `source/main.go` (~1,700 lines) has sections `// ------ name`: config, storage, events, monitor, simulation,
  stats, history samples, time pattern, http, main. Find them with `grep -n '^// ----' source/main.go`; HTTP
  routes with `grep -n 'HandleFunc' source/*.go` (each feature file registers its own). `report.html` uses `/* ---------- name` (toolbar, charts, report).
- READMEs: grep for the heading and edit that part; don't read them whole. `README.md` and `README.txt` cover the
  same features, so change both. Check README.txt still has CRLF after editing:
  `python -c "d=open('README.txt','rb').read(); print(d.count(b'\r\n'), d.count(b'\n'))"` (the two numbers must match).
- Go runs natively on Windows here (`go vet`, `go test`, `go build` from `source/`), so no WSL needed. Windows can't delete an open
  file, so a test that writes through the shared `store` must `t.Cleanup(func() { store.Close(target) })` after
  `t.TempDir()` / `setupLearn`, or its TempDir cleanup fails.

## Layout
- `source/main.go` - config, storage, monitors, deviation/event logic, stats, pattern analysis, HTTP API
- `source/ping_windows.go` - native ICMP via iphlpapi `IcmpSendEcho`
- `source/ping_other.go` - Linux/macOS fallback via system `ping` (testing only)
- `source/incidents.go`, `source/eventlog*.go`, `source/metrics.go` - cross-host incidents, event logs, performance counters.
  Incident enrichment (metrics, processes, clean hosts) is cached per finished incident; the background log collector
  uses the cheap `groupIncidents`. Event logs are one file per incident under `data/eventlogs/` with a small in-memory
  index (never keep collected events in memory: that was the 1.6.10 memory growth on large estates)
- `source/targets.go` - per-target group, tags and learned / manual threshold (`target_info` in config.json), auto-learn
- Keep memory flat with many targets: monitor buffers are bounded (`trimTail`), startup reads only the last minutes,
  `memory_limit_mb` sets a soft Go memory limit, and the dashboard's Collect switches turn metrics / processes / event logs off live
- `source/creds.go`, `source/creds_windows.go` - server credentials, memory only: password encrypted with
  CryptProtectMemory, network-only logon token, wevtapi for event logs; one login can be applied to several
  servers or copied from a saved one (`POST /api/credentials` with `hosts` / `from`)
- `source/web/` - dashboard and report (vanilla JS + bundled Chart.js 4.4.4), embedded at build time
- Icon: sources in `assets/icon/` (`lagsleuth.svg` full detail for 40 px and up, `lagsleuth-small.svg` simplified for 16-32 px,
  `lagsleuth.ico` with both). `python assets/icon/make_syso.py` writes `source/rsrc_windows_{amd64,386,arm64}.syso` (stdlib-only
  COFF .rsrc writer; no go-winres needed); `go build` links the matching one automatically, so the build commands don't change.
  The version info comes from `var version`, so rerun it after a version bump (`docs/release/build-release.sh` does).
  Known trade-off, accepted by the owner: with resources in it, Smart App Control on the dev PC blocks the unsigned amd64 exe
  (386 runs, plain builds run; the PE layout is normal). Only code signing fixes that; Windows Server has no Smart App Control.
  The web UI uses `source/web/static/icon-small.svg` (header + favicon), `favicon.ico` (served at `/favicon.ico`) and `icon-256.png`

## Build and check (run from `source/`, Go 1.22+)
```
gofmt -l .            # must print nothing
go vet .
GOOS=windows go vet .
go test ./...         # incident grouping and pattern tests (synthetic data)
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dist/LagSleuth-amd64.exe .
```
Also build `386` and `arm64` for releases. Bump `var version` in main.go each release.

## Release assets (GitHub Releases, via `gh release create`)
- `LagSleuth-<version>-windows.zip`: `LagSleuth/LagSleuth.exe` (amd64), `LagSleuth/other-builds/LagSleuth-32bit.exe`
  and `LagSleuth-ARM64.exe`, `LagSleuth/README.txt`, `LagSleuth/source/`. Inside the zip the 64-bit exe stays `LagSleuth.exe`.
- Standalone exes are uploaded as `LagSleuth-64bit.exe`, `LagSleuth-32bit.exe` and `LagSleuth-ARM64.exe`
  (the 64-bit one is always uploaded with the `-64bit` suffix, never as plain `LagSleuth.exe`).

## Test without a network
`LAGSLEUTH_SIMULATE=1 go run . -no-browser -port 5077 -data /tmp/pwtest`
Synthetic history for pattern tests: write `data/<host>/YYYY-MM-DD.bin` files directly (13-byte records: float64 unix time, float32 RTT ms with NaN = timeout, 1-byte deviation flag).

## Screenshots and video (git-ignored tooling in `docs/`)
- `docs/demo/run.sh` (WSL) generates 9 h of fictional 10.20.30.x history (groups: *Network*, *VMware host A*) and builds a demo exe;
  start it on :5077 with `LAGSLEUTH_SIMULATE=1`, learn thresholds (`POST /api/targets/info` with `learn`), then
  `docs/demo/shoot.ps1` (1x into `screenshots/`) and `-Scale 2 -Out docs/video/shots2x` for the video
- `docs/video/render-scenes.ps1` renders the 10 scenes of `scenes.html`, `build-video.ps1` makes `media/lagsleuth-promo.mp4` and the README gif

## Rules
- Exes, `data/` and `config.json` are not committed. Publish exes as GitHub Releases.
- Keep it dependency-free and a single portable exe.
- `README.txt` ships with CRLF line endings.
- Credentials are never written anywhere (config, data folder, logs, Credential Manager) and never returned by the
  API; the password stays out of Go strings and is wiped after use. The credential endpoints accept only loopback
  requests at localhost with the `X-LagSleuth: 1` header.
