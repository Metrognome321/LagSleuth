# LagSleuth

<img src="assets/icon/lagsleuth-256.png" alt="LagSleuth icon: a magnifying glass in a deerstalker hat" width="96" align="right">

**A portable Windows network latency monitor that finds out *when* and *why* ping goes high.**

LagSleuth pings any number of hosts every second, learns what "normal" looks like for each one, and flags anything that strays from it. When several hosts go slow together it groups them into one incident, then pulls in the CPU, memory and disk counters and the Windows event logs from those servers, so you can see what was happening at that moment. It was built to track down latency spikes that hit a group of virtual machines at the top of every hour.

Servers you can ping but not read as yourself? Enter a login for them in the dashboard: it's [kept in memory only](#credentials-for-a-server-kept-in-memory-only), encrypted while held, and never saved.

One exe. No install, no admin rights, no Python, no database, no internet connection, no saved passwords. The web dashboard is built in.

<sub>Formerly called PingWatch. Upgrading from it? Just swap the exe: config and history carry over.</sub>

[**⬇ Download the latest release**](https://github.com/Metrognome321/LagSleuth/releases/latest)

[![LagSleuth in 30 seconds: live ping graph, learned thresholds and groups, incidents across hosts, event logs, server metrics, top processes, the hourly time pattern and memory-only server credentials](media/lagsleuth-preview.gif)](https://github.com/Metrognome321/LagSleuth/raw/main/media/lagsleuth-promo.mp4)

▶ [**Download the 30-second video**](https://github.com/Metrognome321/LagSleuth/raw/main/media/lagsleuth-promo.mp4) (1080p MP4, 13 MB)

<sub>The video and screenshots use simulated, fictional hosts and data.</sub>

---

## Screenshots

**Dashboard:** host cards arranged by group, each with live ping, its learned normal and alert threshold, CPU, disk, top processes and tags, and the ping graph paused on an incident where six hosts stall at once.

![LagSleuth dashboard: host cards in a Network group and a VMware host A group, each showing its learned normal and alert threshold, CPU, disk, top processes and tags, above the ping graph paused on an incident where six hosts stall at once](screenshots/dashboard.png)

**Server metrics:** disk latency, CPU and VMware CPU stolen time from every server, on the same timeline as the ping graph.

![Server metrics graphs showing disk latency, CPU and CPU stolen spiking on the same hosts at the same moment as the ping stall](screenshots/metrics.png)

**Top processes:** which applications were using the CPU, per server, over any period.

![Top processes panel: CPU per process over 30 minutes with a spike from VSSVC and vmtoolsd at the top of the hour, and a ranking table](screenshots/processes.png)

**Incidents across hosts:** one row per incident, with the hosts hit, the hosts that stayed normal, server metrics, the busiest process, and the Windows event logs from 3 minutes either side, including (with Sysmon) the program that started at that second.

![Incidents table with an expanded event log panel showing, on each affected host, a backup agent started by Sysmon at the stall, then shadow copy, VMware Tools and disk retry events](screenshots/incidents.png)

**Time pattern:** spots problems that come back at the same minute every hour.

![Time pattern panel: by-minute chart and hour-by-minute heatmap showing high ping recurring at :00 past the hour](screenshots/pattern.png)

**Report:** a printable report for any period and for all hosts or the ones you pick, exportable to PDF.

![Printable report with summary, ping graph and server metric graphs over 8 hours, and the incidents table](screenshots/report.png)

---

## Features

### Ping monitoring
- Pings every host once a second using the native Windows ICMP API (the same one `ping.exe` uses).
- **Learns each host's own normal and alert threshold** from its history: after an hour of pings, and again once it has a full day, it sets normal to the median ping and the threshold to the highest of 3× normal, normal + 10 ms and the host's own spread (75th percentile + 3 × the gap between the 25th and 75th). The spread only looks at the middle half of the pings, so a host that is slow even a quarter of the time doesn't learn its problem as normal. A LAN server that answers in 0.5 ms and a WAN link that wanders between 20 and 40 ms each get a threshold that fits. You can relearn, or type in a threshold, per host or for many at once. A ping that times out or is slower than the threshold is a deviation. Until a host has learned, it is compared with the median of its last ~5 minutes.
- **Groups and tags**: put hosts in a group (*SQL cluster*, *Site B*) and tag them (*vmware*, *sql*). Cards are arranged by group or by tag, with a deviating count per group. Filter by name, group or tag, then tick just those hosts so the graphs, top processes and report cover only them, or open a report for one group.
- **Live, scrollable ping graph** per host or all hosts overlaid: pause, drag back through history, zoom from 30 seconds to 30 days, jump to a date and time. Long periods show the worst ping per time slice, so short spikes are never averaged away.
- **Grafana-style legend**: click a host to show only that host, click again to show all, Ctrl+click to add or remove one.
- **Copy image / Save PNG** of the graph, ready to paste into Teams or an email.

### Finding the pattern
- **Incidents across hosts**: slow spells on different hosts that start together become one row, showing which hosts were hit (worst first), which stayed normal, how long it lasted and how far apart the hosts went slow (*onset spread*).
- **Time pattern**: folds every hour on top of each other to spot things like *"high ping recurs at :00 past the hour, seen in 22 of 25 hours"*, with a by-minute chart and an hour × minute heatmap.
- **Response distribution**: pie chart and table of response times (exact ms or ranges).
- **Monitor self-check**: warns if LagSleuth itself was paused, so a hiccup on the monitoring machine is never mistaken for a network problem.

### Finding the cause
- **Live server metrics, every second** (adjustable from 1 to 60 s on the dashboard): CPU, CPU queue, **CPU stolen** (VMware: time the host made the VM wait), memory available / committed / paging / ballooned, **disk read and write latency**, disk queue and IOPS. They're shown on the host cards and in collapsible graphs on the same timeline as the ping graph.
- **Top processes**: the busiest applications on each server (CPU as a share of the machine, like Task Manager, plus memory), recorded every 5 seconds. You get a live "top:" line on each card, a CPU-per-process graph with a ranking table, and the busiest process during every incident.
- **Per-incident metrics**: each incident shows every affected host's worst disk latency, CPU and stolen time.
- **Show only some servers**: untick hosts on their cards (Ctrl+click = only that one) to filter the ping graph and every metric graph; the summary, time pattern and top processes follow the host you pick. Every graph has a clickable legend.
- **Credentials for servers you can't read**: enter a user name and password once, for one server or many, and reuse a saved login for more servers without retyping it. They're kept in memory only, encrypted while held, and never saved ([details](#credentials-for-a-server-kept-in-memory-only)).
- **Choose what to collect**: the **Collect** switches at the top turn server metrics, top processes and event logs on or off live. Pings always run. Turning something off frees the memory and remote connections it uses, which helps on a small VM watching hundreds of servers.
- **Choose per server**: collect metrics and event logs only from the servers you care about. Open ✎ on a host card (or *Edit…* on a group, or *Edit ticked…* for every ticked host) and use the **On / Off** buttons for Metrics, Processes and Event logs. Those servers keep being pinged; only the extra collection stops. ([details](#choosing-which-servers-to-collect-from))
- **Event logs around incidents**: after an incident, LagSleuth reads the Windows event logs from the monitoring PC and every affected host, from 3 minutes before it started to 3 minutes after it ended (both adjustable). It collects errors and warnings plus events that often explain a stall: clock changes, VSS / snapshots / VMware Tools, scheduled tasks, Windows Update, Storport and Time-Service, and, where Sysmon is installed, every program that started, with what launched it.

### Reporting
- **Printable report** for any period (preset or custom From / To), for every host or just the ones you pick: summary, ping graph, server metric graphs, incidents with per-host metrics and event-log counts, and a section per host.
- **Export PDF** (A4 landscape, high-resolution graphs) through the browser's *Save as PDF*.
- **CSV exports**: incidents, deviation events and every raw ping.

---

## Quick start

1. Download **LagSleuth-x.y.z-windows.zip** from [Releases](https://github.com/Metrognome321/LagSleuth/releases/latest) and unzip it anywhere.
2. Double-click **`LagSleuth.exe`**. The dashboard opens at **http://localhost:5055**.
3. Add hosts in the box at the top (paste a list separated by commas or spaces).
4. Keep the console window open while monitoring. Closing it stops LagSleuth.

Leave it running for at least 4 hours before relying on the time-pattern findings.

| Download | Use on |
|---|---|
| `LagSleuth-64bit.exe` (`LagSleuth.exe` in the zip) | 64-bit Windows 10/11 and Windows Server 2016+ (almost every machine) |
| `LagSleuth-32bit.exe` | 32-bit Windows 10 |
| `LagSleuth-ARM64.exe` | Windows on ARM (Snapdragon, Surface Pro X) |

The exes aren't code-signed, so SmartScreen warns on first run: click **More info → Run anyway**.

**Upgrading:** close LagSleuth, replace `LagSleuth.exe`, start it again. Config, history and events carry over.

**Start at logon:** put a shortcut to `LagSleuth.exe -no-browser` in `shell:startup`.

---

## Reading metrics and event logs from other servers

LagSleuth reads remote servers **as the Windows account it runs as** (or with [credentials you enter](#credentials-for-a-server-kept-in-memory-only), kept in memory only). If you start it while logged in with your domain account, it uses your account. On each server you want data from:

| For | Needs on that server |
|---|---|
| **Server metrics** | The account in **Performance Monitor Users** (or an admin), the **Remote Registry** service running, the **File and Printer Sharing** firewall rule allowed |
| **Event logs** | The account in **Event Log Readers** (or an admin), the **Remote Event Log Management** firewall rule allowed |
| **Sysmon process starts** | Sysmon installed; reading its log usually needs an **admin** account on that server |

Servers LagSleuth can't read show **"no access"** with the reason, and are retried automatically. Public addresses (such as `8.8.8.8`) are never queried. If the servers are in a different domain that doesn't trust yours, use an account from that domain.

### Choosing which servers to collect from

You don't have to read metrics and event logs from every server you ping. For example, ping your routers, switches and firewalls but collect only from the Windows servers, or skip a server you have no access to so it doesn't keep showing "no access".

1. Click **✎** on a host card. For several hosts, click *Edit…* on a group, or tick the hosts and click *Edit ticked…*.
2. Under **Collect from this host** (or *these hosts*), set **Metrics**, **Processes** and **Event logs** to **On** or **Off**. The change applies straight away and is saved to `config.json`.
3. The card then says what is off, e.g. *no metrics, logs*. If you edit several hosts that differ, the dialog shows *mixed* until you pick On or Off.

Pings always run, whatever you switch off. **Processes** needs **Metrics**. The **Collect** switches at the top of the dashboard are the master switches: if one is off there, nothing of that kind is collected from any host, whatever the per-host setting.

### Credentials for a server (kept in memory only)

For a server you can ping but not read (another domain, off the domain, a different admin account), click **🔑** in the top bar, or **🔑 credentials** next to "no access", and enter a user name (`DOMAIN\user`, `SERVER\user` or `user@domain`) and password. LagSleuth tests them on the server's System log straight away, and metrics reconnect with them within seconds.

**One login, many servers:** tick every server the login is for (or click *all without a login*) and enter it once. Once a login is saved, it shows under **Login** as *(saved)*: pick it, tick more servers, and save. You don't type the password again: LagSleuth copies the login in its own memory, and it is never sent back to the browser.

![Server credentials dialog: one saved login showing server and user name only, the saved login picked under Login, and a tick-list of servers to use it for](screenshots/credentials.png)

- **Never stored:** not in `config.json`, the data folder, Windows Credential Manager or any log. Closing LagSleuth wipes them; enter them again after a restart.
- **Encrypted while held:** the password stays encrypted in memory (Windows memory encryption, only this process can decrypt it) and is decrypted only for the moment it is handed to Windows to log on, then wiped.
- **Never on a command line**, where process logging such as Sysmon would record it: event logs are read through the Windows event log API and metrics through a network-only logon (like `runas /netonly`).
- **Never shown again:** the dashboard lists which servers have credentials and the user name, never the password.
- **Only from this PC:** credentials can be entered or removed only in a browser on the PC running LagSleuth, at `http://localhost:5055`, so they never cross the network.

---

## Configuration

Settings live in `config.json` next to the exe (or in `%LOCALAPPDATA%\LagSleuth` if that folder is read-only). Targets added or removed in the dashboard are saved automatically. Edit the file and restart LagSleuth for other changes.

| Key | Default | Meaning |
|---|---|---|
| `targets` | `8.8.8.8`, `1.1.1.1` | Hosts / IPs to ping |
| `interval_seconds` | `1` | Gap between pings, per host |
| `timeout_ms` | `1000` | Ping timeout |
| `baseline_window` | `300` | Successful pings used for the rolling normal (hosts that haven't learned yet) |
| `deviation_factor` | `3` | A deviation is slower than this × normal… |
| `deviation_min_delta_ms` | `10` | …and at least this many ms above normal |
| `auto_learn` | `true` | Learn each host's normal and threshold from its history (also a switch on the dashboard) |
| `learn_min_hours` | `1` | History a host needs before it is learned |
| `learn_hours` | `24` | History the learning looks at (a host is learned again once this much is available) |
| `target_info` | | Per-host group, tags, learned or typed-in threshold, and what is switched off for that host (written by the dashboard) |
| `high_ms` | `0` (off) | Anything at or above this always counts as a deviation |
| `event_close_after` | `5` | Normal pings in a row that end an event |
| `incident_window_s` | `10` | Slow spells starting this close together form one incident |
| `event_logs` | `true` | Collect Windows event logs around incidents |
| `event_log_before_s` | `180` | Event logs are read from this many seconds before an incident starts… |
| `event_log_after_s` | `180` | …to this many seconds after it ends (they are collected once that has passed) |
| `event_log_retention_days` | `7` | Collected event logs kept (one file per incident in `data\eventlogs`) |
| `metrics` | `true` | Read CPU / memory / disk counters from the hosts |
| `metrics_interval_seconds` | `1` | How often to read them (also changeable on the dashboard) |
| `metrics_retention_days` | `7` | Metric and process history kept (about 4.5 MB + 3 MB per host per day) |
| `process_interval_seconds` | `5` | How often the busiest processes are recorded |
| `processes` | `true` | Record the busiest processes (also a switch on the dashboard) |
| `memory_limit_mb` | `256` | Soft limit for LagSleuth's own memory: it tidies up harder as it gets close (`0` = none) |
| `retention_days` | `30` | Ping history and events kept |
| `host` / `port` | `0.0.0.0` / `5055` | Web listener (`127.0.0.1` = this PC only) |
| `open_browser` | `true` | Open the dashboard on start |

Reports and CSV exports also take `?group=SQL%20cluster` or `?tag=vmware` in place of a list of targets.

**Command line:** `-port 8080` (different web port), `-no-browser` (don't open a browser), `-data D:\pingdata` (keep config and data elsewhere).

---

## Building from source

LagSleuth is a single Go program using only the standard library (no external modules, no CGO). The dashboard and Chart.js are embedded into the exe.

Requires Go 1.22 or newer. From the `source` folder:

```bash
gofmt -l .        # must print nothing
go vet .
go test ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dist/LagSleuth.exe .
```

Use `GOARCH=386` and `GOARCH=arm64` for the 32-bit and ARM builds. On Windows PowerShell set the variables first, e.g. `$env:GOOS="windows"; $env:GOARCH="amd64"; $env:CGO_ENABLED="0"`.

**Try it without a network:** set `LAGSLEUTH_SIMULATE=1` for simulated pings, metrics and event logs, including a stall shared by several hosts every 3 minutes:

```bash
LAGSLEUTH_SIMULATE=1 go run . -no-browser -port 5077 -data /tmp/pwtest
```

| File | Contents |
|---|---|
| `main.go` | Config, storage, ping monitors, deviation detection, stats, time pattern, HTTP API |
| `incidents.go` | Cross-host incidents, incident time pattern, monitor self-check |
| `metrics.go`, `metrics_windows.go` | Performance counters (pdh.dll), storage, API |
| `processes.go` | Top processes per machine: sampling, history, API |
| `eventlog.go`, `eventlog_windows.go` | Event log collection (wevtutil) and API |
| `creds.go`, `creds_windows.go` | Server credentials in memory: encryption, network-only logon, event log API, HTTP routes |
| `ping_windows.go` | Native ICMP via iphlpapi.dll `IcmpSendEcho` |
| `*_other.go` | Non-Windows fallbacks (testing only) |
| `web/index.html`, `web/report.html` | Dashboard and report (vanilla JS + bundled Chart.js 4.4.4) |
