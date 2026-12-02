package main

// Windows event logs around incidents.
//
// After an incident ends, LagSleuth reads Critical/Error/Warning events (plus a few informational ones that
// explain stalls) from the machine it runs on and from each affected host, for a window around the incident.
// The results are stored per incident and shown under it on the dashboard.

import (
	"bufio"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	logSettle       = 15.0 // after the "after" window has passed, wait this long more before collecting
	logMaxPerHost   = 1000 // events kept per host per incident
	logMaxPerLog    = 500  // events read from one log on one host
	logHostBackoff  = 30 * time.Minute
	localHostLabel  = "This PC"
	logParallelHost = 4
)

// LogChannel is one event log to read, with an XPath condition added to the time filter.
type LogChannel struct {
	Name string
	Cond string
}

// Critical/Error/Warning from the main logs, plus informational events that commonly explain a stall:
// clock changes, shadow copies / backups, scheduled tasks starting, Windows Update, disk timeouts.
var logChannels = []LogChannel{
	{"System", "(Level=1 or Level=2 or Level=3 or (Provider[@Name='Microsoft-Windows-Kernel-General'] and (EventID=1)) or Provider[@Name='volsnap'])"},
	{"Application", "(Level=1 or Level=2 or Level=3 or Provider[@Name='VSS'] or Provider[@Name='vmtools'] or Provider[@Name='VMTools'])"},
	{"Microsoft-Windows-TaskScheduler/Operational", "(EventID=100 or EventID=129 or EventID=200 or EventID=201 or Level=1 or Level=2 or Level=3)"},
	// Sysmon (if installed): every program that starts, however briefly, with what launched it
	{"Microsoft-Windows-Sysmon/Operational", "(EventID=1)"},
	{"Microsoft-Windows-Storage-Storport/Operational", "(Level=1 or Level=2 or Level=3)"},
	{"Microsoft-Windows-Time-Service/Operational", "(Level=1 or Level=2 or Level=3)"},
	{"Microsoft-Windows-WindowsUpdateClient/Operational", "(Level=1 or Level=2 or Level=3 or EventID=19 or EventID=43)"},
}

type LogEvent struct {
	TS       float64 `json:"ts"`
	Channel  string  `json:"channel"`
	Provider string  `json:"provider"`
	ID       int     `json:"id"`
	Level    int     `json:"level"` // 1 critical, 2 error, 3 warning, 4 information
	Computer string  `json:"computer"`
	Message  string  `json:"message"`
}

type HostLogs struct {
	Host    string     `json:"host"`
	Label   string     `json:"label"`
	Status  string     `json:"status"` // ok | no_access | skipped | error
	Error   string     `json:"error,omitempty"`
	Events  []LogEvent `json:"events"`
	Capped  bool       `json:"capped,omitempty"`
	Skipped []string   `json:"skipped,omitempty"` // extra logs that could not be read (e.g. need admin)
}

type IncidentLogs struct {
	Key       int64      `json:"key"` // incident start, whole seconds
	From      float64    `json:"from"`
	To        float64    `json:"to"`
	Collected float64    `json:"collected"`
	Hosts     []HostLogs `json:"hosts"`
}

// Collected logs live on disk, one file per incident (data/eventlogs/<key>.json). Memory holds only a small
// index with the counts the incidents table shows; a file is read when someone opens that incident's logs.
// (Up to 1.6.10 every collected event stayed in memory for the whole retention period and the lot was
// rewritten as one file after each collection, which grew without bound on a large estate.)

type logHostIdx struct {
	Host     string `json:"host"`
	Status   string `json:"status"`
	Events   int    `json:"events"`
	Warnings int    `json:"warnings"`
}

type logIdx struct {
	Key   int64        `json:"key"`
	To    float64      `json:"to"`
	Hosts []logHostIdx `json:"hosts"`
}

var (
	logIndex      = map[int64]*logIdx{}
	logStoreMu    sync.Mutex
	logIndexDirty bool
	logBusy       = map[int64]bool{}
	hostFailUntil = map[string]time.Time{}
	hostFailMu    sync.Mutex
)

func logsDir() string          { return filepath.Join(dataDir, "data", "eventlogs") }
func logFile(key int64) string { return filepath.Join(logsDir(), strconv.FormatInt(key, 10)+".json") }
func logIndexPath() string     { return filepath.Join(logsDir(), "index.json") }
func legacyLogsPath() string   { return filepath.Join(dataDir, "data", "eventlogs.json") }
func indexOf(l *IncidentLogs) *logIdx {
	ix := &logIdx{Key: l.Key, To: l.To, Hosts: make([]logHostIdx, len(l.Hosts))}
	for i, h := range l.Hosts {
		w := 0
		for _, e := range h.Events {
			if e.Level >= 1 && e.Level <= 3 {
				w++
			}
		}
		ix.Hosts[i] = logHostIdx{Host: h.Host, Status: h.Status, Events: len(h.Events), Warnings: w}
	}
	return ix
}

func writeLogFile(l *IncidentLogs) error {
	os.MkdirAll(logsDir(), 0o755)
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	tmp := logFile(l.Key) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, logFile(l.Key))
}

func readLogFile(key int64) *IncidentLogs {
	b, err := os.ReadFile(logFile(key))
	if err != nil {
		return nil
	}
	var l IncidentLogs
	if json.Unmarshal(b, &l) != nil {
		return nil
	}
	return &l
}

func loadLogs() {
	migrateLegacyLogs()
	if b, err := os.ReadFile(logIndexPath()); err == nil {
		var list []*logIdx
		if json.Unmarshal(b, &list) == nil {
			for _, ix := range list {
				if _, err := os.Stat(logFile(ix.Key)); err == nil {
					logIndex[ix.Key] = ix
				}
			}
		}
	}
	// files without an index entry (index lost or written by an interrupted run): read them once
	files, _ := os.ReadDir(logsDir())
	for _, f := range files {
		k, err := strconv.ParseInt(strings.TrimSuffix(f.Name(), ".json"), 10, 64)
		if err != nil || !strings.HasSuffix(f.Name(), ".json") || logIndex[k] != nil {
			continue
		}
		if l := readLogFile(k); l != nil {
			logIndex[k] = indexOf(l)
			logIndexDirty = true
		}
	}
	saveLogs()
}

// migrateLegacyLogs splits the old single eventlogs.json into per-incident files, one incident at a time,
// so even a very large old file never has to fit in memory.
func migrateLegacyLogs() {
	f, err := os.Open(legacyLogsPath())
	if err != nil {
		return
	}
	dec := json.NewDecoder(bufio.NewReaderSize(f, 1<<16))
	ok := false
	if t, err := dec.Token(); err == nil && t == json.Delim('[') {
		ok = true
		for dec.More() {
			var l IncidentLogs
			if err := dec.Decode(&l); err != nil {
				ok = false
				break
			}
			if writeLogFile(&l) != nil {
				ok = false
				break
			}
		}
	}
	f.Close()
	if ok {
		os.Remove(legacyLogsPath())
	} else {
		os.Rename(legacyLogsPath(), legacyLogsPath()+".unreadable")
	}
}

// logRetentionDays: collected event logs are kept event_log_retention_days (default 7), never longer than the
// ping history they belong to.
func logRetentionDays() int {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	d := cfg.EventLogRetentionDays
	if d <= 0 {
		d = 7
	}
	if cfg.RetentionDays > 0 && cfg.RetentionDays < d {
		d = cfg.RetentionDays
	}
	return d
}

// saveLogs drops logs past the retention period and rewrites the (small) index when it changed.
func saveLogs() {
	cut := float64(time.Now().AddDate(0, 0, -logRetentionDays()).Unix())
	logStoreMu.Lock()
	var drop []int64
	for k, ix := range logIndex {
		if ix.To < cut {
			drop = append(drop, k)
			delete(logIndex, k)
			logIndexDirty = true
		}
	}
	if !logIndexDirty {
		logStoreMu.Unlock()
		return
	}
	list := make([]*logIdx, 0, len(logIndex))
	for _, ix := range logIndex {
		list = append(list, ix)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Key < list[j].Key })
	b, _ := json.Marshal(list)
	logIndexDirty = false
	logStoreMu.Unlock()
	for _, k := range drop {
		os.Remove(logFile(k))
	}
	os.MkdirAll(logsDir(), 0o755)
	tmp := logIndexPath() + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, logIndexPath())
	}
}

func incidentKey(inc Incident) int64 { return int64(inc.StartTS) }

// worthLogging: skip one-ping blips on a single host; they are frequent and rarely explained by a log entry.
func worthLogging(inc Incident) bool {
	return len(inc.Hosts) >= 2 || inc.DurationS >= 5 || inc.Timeouts >= 3
}

// logEligible says whether a target can have its logs read: host names and private IPv4/IPv6 addresses.
// Public addresses such as 8.8.8.8 are never Windows machines we manage.
func logEligible(host string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		return true
	}
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
}

func eventLogsEnabled() bool {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	return cfg.EventLogs
}

// logWindow: seconds of log read before an incident starts and after it ends (event_log_before_s / _after_s).
func logWindow() (before, after float64) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	before, after = cfg.EventLogBeforeS, cfg.EventLogAfterS
	if before <= 0 {
		before = 180
	}
	if after <= 0 {
		after = 180
	}
	return math.Min(before, 3600), math.Min(after, 3600)
}

// collectFor reads the logs for one incident from this PC and every affected host, in parallel.
func collectFor(inc Incident) *IncidentLogs {
	before, after := logWindow()
	from, to := inc.StartTS-before, inc.EndTS+after
	type job struct{ host, label string }
	jobs := []job{{"", localHostLabel}}
	for _, h := range inc.Hosts {
		jobs = append(jobs, job{h.Target, h.Target})
	}
	out := &IncidentLogs{Key: incidentKey(inc), From: from, To: to, Hosts: make([]HostLogs, len(jobs))}
	sem := make(chan struct{}, logParallelHost)
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func(i int, j job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out.Hosts[i] = collectHost(j.host, j.label, from, to)
		}(i, j)
	}
	wg.Wait()
	out.Collected = float64(time.Now().Unix())
	return out
}

func collectHost(host, label string, from, to float64) HostLogs {
	hl := HostLogs{Host: host, Label: label, Events: []LogEvent{}}
	if host != "" && !logEligible(host) {
		hl.Status = "skipped"
		hl.Error = "public address - not a managed Windows host"
		return hl
	}
	if host != "" && !hostOn(host, "event_logs") {
		hl.Status = "skipped"
		hl.Error = "event logs are switched off for this host"
		return hl
	}
	hostFailMu.Lock()
	until, failing := hostFailUntil[host]
	hostFailMu.Unlock()
	if host != "" && failing && time.Now().Before(until) {
		hl.Status = "no_access"
		hl.Error = "skipped: no access on a recent attempt (retrying after " + until.Format("15:04") + ")"
		return hl
	}
	hl.Status = "ok"
	for i, ch := range logChannels {
		evs, err := queryEvents(host, ch, from, to, logMaxPerLog)
		if err != nil {
			if err == errChannelMissing {
				continue
			}
			if i == 0 { // System is read first: if that fails, the host itself is unreachable or refuses us
				hl.Status, hl.Error = "error", err.Error()
				if host != "" && isAccessError(err) {
					hl.Status = "no_access"
					hostFailMu.Lock()
					hostFailUntil[host] = time.Now().Add(logHostBackoff)
					hostFailMu.Unlock()
				}
				break
			}
			// an extra log we may not read (some operational logs need admin): note it and carry on
			hl.Skipped = append(hl.Skipped, ch.Name+" ("+err.Error()+")")
			continue
		}
		hl.Events = append(hl.Events, evs...)
	}
	sort.SliceStable(hl.Events, func(a, b int) bool { return hl.Events[a].TS < hl.Events[b].TS })
	if len(hl.Events) > logMaxPerHost {
		hl.Events, hl.Capped = hl.Events[:logMaxPerHost], true
	}
	return hl
}

func isAccessError(err error) bool {
	s := strings.ToLower(err.Error())
	for _, k := range []string{"access is denied", "rpc server is unavailable", "timed out", "network path was not found",
		"not found or access", "unknown host", "failed to open event query", "no such host", "logon failure", "endpoint mapper",
		"could not be reached"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// logCollector runs in the background: once an incident's "after" window has fully passed, collect its logs.
func logCollector() {
	for range time.Tick(15 * time.Second) {
		if !eventLogsEnabled() {
			saveLogs() // still drop logs past their retention while collection is off
			continue
		}
		_, after := logWindow()
		now := float64(time.Now().Unix())
		for _, inc := range groupIncidents(now-3*3600-after, now) {
			if inc.Ongoing || now-inc.EndTS < after+logSettle || !worthLogging(inc) {
				continue
			}
			k := incidentKey(inc)
			logStoreMu.Lock()
			done, busy := logIndex[k] != nil, logBusy[k]
			if !done && !busy {
				logBusy[k] = true
			}
			logStoreMu.Unlock()
			if done || busy {
				continue
			}
			storeLogs(collectFor(inc))
		}
		saveLogs()
	}
}

func storeLogs(l *IncidentLogs) {
	err := writeLogFile(l)
	logStoreMu.Lock()
	if err == nil {
		logIndex[l.Key] = indexOf(l)
		logIndexDirty = true
	}
	delete(logBusy, l.Key)
	logStoreMu.Unlock()
}

// LogSummary is the per-incident line shown in the incidents table.
type LogSummary struct {
	Status   string `json:"status"` // collected | pending | collecting | off | not_needed
	Events   int    `json:"events"`
	Warnings int    `json:"warnings"` // errors + criticals + warnings
	NoAccess int    `json:"no_access"`
}

func logSummary(inc Incident) LogSummary { return logSummaryFor(inc, nil) }

// logSummaryFor counts only the logs of the hosts in keep (plus this PC); nil keep = every host.
func logSummaryFor(inc Incident, keep map[string]bool) LogSummary {
	k := incidentKey(inc)
	logStoreMu.Lock()
	l, busy := logIndex[k], logBusy[k]
	logStoreMu.Unlock()
	switch {
	case l != nil:
		s := LogSummary{Status: "collected"}
		for _, h := range l.Hosts {
			if keep != nil && h.Host != "" && !keep[h.Host] {
				continue
			}
			if h.Status == "no_access" {
				s.NoAccess++
			}
			s.Events += h.Events
			s.Warnings += h.Warnings
		}
		return s
	case busy:
		return LogSummary{Status: "collecting"}
	case !eventLogsEnabled():
		return LogSummary{Status: "off"}
	case !worthLogging(inc):
		return LogSummary{Status: "not_needed"}
	}
	return LogSummary{Status: "pending"}
}

func findIncident(key int64) (Incident, bool) {
	for _, inc := range groupIncidents(float64(key)-3600, float64(key)+3600) {
		if incidentKey(inc) == key {
			return inc, true
		}
	}
	return Incident{}, false
}

func eventLogRoutes(mux *http.ServeMux) {
	// GET /api/eventlogs?key=<incident start> -> the stored logs for that incident
	mux.HandleFunc("GET /api/eventlogs", func(w http.ResponseWriter, r *http.Request) {
		key, _ := strconv.ParseInt(r.URL.Query().Get("key"), 10, 64)
		logStoreMu.Lock()
		known := logIndex[key] != nil
		logStoreMu.Unlock()
		var l *IncidentLogs
		if known {
			l = readLogFile(key)
		}
		if l == nil {
			w.WriteHeader(404)
			writeJSON(w, map[string]string{"error": "no logs collected for this incident yet"})
			return
		}
		writeJSON(w, l)
	})
	// POST /api/eventlogs/collect?key=<incident start> -> collect (or re-collect) now
	mux.HandleFunc("POST /api/eventlogs/collect", func(w http.ResponseWriter, r *http.Request) {
		key, _ := strconv.ParseInt(r.URL.Query().Get("key"), 10, 64)
		inc, ok := findIncident(key)
		if !ok {
			w.WriteHeader(404)
			writeJSON(w, map[string]string{"error": "incident not found"})
			return
		}
		logStoreMu.Lock()
		if logBusy[key] {
			logStoreMu.Unlock()
			writeJSON(w, map[string]any{"ok": true, "status": "collecting"})
			return
		}
		logBusy[key] = true
		logStoreMu.Unlock()
		if r.URL.Query().Get("retry") == "1" { // manual retry ignores the no-access backoff
			hostFailMu.Lock()
			for _, h := range inc.Hosts {
				delete(hostFailUntil, h.Target)
			}
			hostFailMu.Unlock()
		}
		go func() { storeLogs(collectFor(inc)); saveLogs() }()
		writeJSON(w, map[string]any{"ok": true, "status": "collecting"})
	})
}

var errChannelMissing = errors.New("event log channel not found")

// parseEvents reads wevtutil "/f:RenderedXml /e:Events" output.
func parseEvents(out []byte) ([]LogEvent, error) {
	var doc struct {
		Events []struct {
			System struct {
				Provider struct {
					Name string `xml:"Name,attr"`
				} `xml:"Provider"`
				EventID     int `xml:"EventID"`
				Level       int `xml:"Level"`
				TimeCreated struct {
					SystemTime string `xml:"SystemTime,attr"`
				} `xml:"TimeCreated"`
				Channel  string `xml:"Channel"`
				Computer string `xml:"Computer"`
			} `xml:"System"`
			EventData struct {
				Data []struct {
					Name  string `xml:"Name,attr"`
					Value string `xml:",chardata"`
				} `xml:"Data"`
			} `xml:"EventData"`
			Rendering struct {
				Message string `xml:"Message"`
			} `xml:"RenderingInfo"`
		} `xml:"Event"`
	}
	// wevtutil writes in the console code page; make sure the XML parser only sees valid UTF-8
	if err := xml.Unmarshal([]byte(strings.ToValidUTF8(string(out), "?")), &doc); err != nil {
		return nil, fmt.Errorf("could not read event log output: %v", err)
	}
	evs := make([]LogEvent, 0, len(doc.Events))
	for _, e := range doc.Events {
		t, err := time.Parse(time.RFC3339Nano, e.System.TimeCreated.SystemTime)
		if err != nil {
			continue
		}
		data := map[string]string{}
		vals := make([]string, 0, len(e.EventData.Data))
		for _, d := range e.EventData.Data {
			data[d.Name] = strings.TrimSpace(d.Value)
			vals = append(vals, strings.TrimSpace(d.Value))
		}
		msg := strings.TrimSpace(e.Rendering.Message)
		if e.System.Provider.Name == "Microsoft-Windows-Sysmon" && e.System.EventID == 1 && data["Image"] != "" {
			msg = sysmonProcessMsg(data) // the full Sysmon text is ~25 lines; keep what identifies the program
		}
		if msg == "" {
			msg = strings.Join(vals, " · ")
		}
		if len(msg) > 2000 {
			msg = msg[:2000] + "…"
		}
		evs = append(evs, LogEvent{TS: float64(t.UnixNano()) / 1e9, Channel: e.System.Channel, Provider: e.System.Provider.Name,
			ID: e.System.EventID, Level: e.System.Level, Computer: e.System.Computer, Message: msg})
	}
	return evs, nil
}

// sysmonProcessMsg condenses a Sysmon "Process Create" event to: program started · launched by · command line · user.
func sysmonProcessMsg(d map[string]string) string {
	parts := []string{"Process started: " + d["Image"]}
	if d["ParentImage"] != "" {
		parts = append(parts, "launched by "+d["ParentImage"])
	}
	if c := d["CommandLine"]; c != "" && !strings.EqualFold(strings.Trim(c, `" `), d["Image"]) {
		parts = append(parts, "command: "+c)
	}
	if d["User"] != "" {
		parts = append(parts, "user "+d["User"])
	}
	return strings.Join(parts, " · ")
}

// simEvents produces plausible events in simulation mode so the dashboard can be tried without Windows logs.
func simEvents(host string, ch LogChannel, from, to float64) []LogEvent {
	if host == "10.0.0.6" {
		return nil
	}
	before, _ := logWindow()
	mid := from + before
	pc := host
	if pc == "" {
		pc = "LAGSLEUTH-PC"
	}
	if ch.Name == "Microsoft-Windows-Sysmon/Operational" {
		return []LogEvent{{TS: mid - 0.3, Channel: ch.Name, Provider: "Microsoft-Windows-Sysmon", ID: 1, Level: 4, Computer: pc,
			Message: sysmonProcessMsg(map[string]string{"Image": `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
				"ParentImage": `C:\Windows\System32\svchost.exe`, "CommandLine": `powershell.exe -NoProfile -File C:\Scripts\hourly-inventory.ps1`,
				"User": `NT AUTHORITY\SYSTEM`})}}
	}
	if ch.Name != "System" && ch.Name != "Application" {
		return nil
	}
	if ch.Name == "Application" {
		return []LogEvent{
			{TS: mid - 1.2, Channel: "Application", Provider: "VSS", ID: 8224, Level: 4, Computer: pc, Message: "The VSS service is shutting down due to idle timeout."},
			{TS: mid + 0.4, Channel: "Application", Provider: "vmtools", ID: 1000, Level: 3, Computer: pc, Message: "[ warning] [vmsvc] Freeze/thaw: guest quiesced for snapshot."},
		}
	}
	evs := []LogEvent{{TS: mid + 0.8, Channel: "System", Provider: "Microsoft-Windows-Kernel-General", ID: 1, Level: 4, Computer: pc,
		Message: "The system time has changed to ‎2026‎-‎11‎-‎18T12:00:01 from ‎2026‎-‎11‎-‎18T12:00:00."}}
	if rand.Intn(2) == 0 {
		evs = append(evs, LogEvent{TS: mid + 2.5, Channel: "System", Provider: "disk", ID: 153, Level: 3, Computer: pc,
			Message: "The IO operation at logical block address 0x2a3f10 for Disk 0 was retried."})
	}
	return evs
}

// fmtSystemTime formats a unix time for an event log XPath filter (UTC, millisecond precision).
func fmtSystemTime(ts float64) string {
	return time.Unix(0, int64(ts*1e9)).UTC().Format("2006-01-02T15:04:05.000Z")
}

func logQuery(ch LogChannel, from, to float64) string {
	return fmt.Sprintf("*[System[%s and TimeCreated[@SystemTime>='%s' and @SystemTime<='%s']]]", ch.Cond, fmtSystemTime(from), fmtSystemTime(to))
}
