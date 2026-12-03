package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func setupLearn(t *testing.T) {
	t.Helper()
	dataDir = t.TempDir()
	cfgPath = filepath.Join(dataDir, "config.json")
	cfg = defaultConfig()
	cfg.Targets = []string{"lan", "wan"}
	store = &Store{files: map[string]*os.File{}, days: map[string]string{}}
	monitors = map[string]*Monitor{}
	now := float64(time.Now().Unix())
	// 3 hours, one ping per second: lan answers in 0.5-1 ms, wan wanders 20-40 ms; both freeze for 20 s every
	// hour (about 0.6 % of pings), which must not drag the learned normal or threshold up
	for ts := now - 3*3600; ts < now; ts++ {
		i := int(ts)
		freeze := i%3600 < 20
		lan, wan := []float64{0.5, 0.5, 1}[i%3], 20+float64(i%21)
		if freeze {
			lan, wan = 800, 900
		}
		store.Append("lan", Sample{TS: ts, RTT: lan})
		store.Append("wan", Sample{TS: ts, RTT: wan})
	}
	store.Close("lan")
	store.Close("wan")
}

func TestLearnPerTarget(t *testing.T) {
	setupLearn(t)
	lan, err := learnFrom("lan", 24)
	if err != nil {
		t.Fatal(err)
	}
	if lan.normal != 0.5 || lan.threshold != 10.5 {
		t.Errorf("lan: normal %v threshold %v, want 0.5 and 10.5", lan.normal, lan.threshold)
	}
	if lan.hours < 2.9 || lan.hours > 3.1 {
		t.Errorf("lan: learned from %.2f hours, want about 3", lan.hours)
	}
	wan, _ := learnFrom("wan", 24)
	if wan.normal < 29 || wan.normal > 31 || wan.threshold < 80 || wan.threshold > 100 {
		t.Errorf("wan: normal %v threshold %v, want ~30 and ~90 (normal x 3)", wan.normal, wan.threshold)
	}
	if _, err := learnFrom("nothing", 24); err == nil {
		t.Error("a target without history should not learn")
	}
	// a host that is slow a fifth of the time must not learn the slowness as normal
	now := float64(time.Now().Unix())
	for ts := now - 3600; ts < now; ts++ {
		rtt := 0.5
		if int(ts)%5 == 0 {
			rtt = 500
		}
		store.Append("busy", Sample{TS: ts, RTT: rtt})
	}
	store.Close("busy")
	if b, _ := learnFrom("busy", 24); b.threshold > 20 {
		t.Errorf("busy: threshold %v, want ~10.5 (20%% of slow pings ignored)", b.threshold)
	}
}

func TestLearnedThresholdDrivesDeviations(t *testing.T) {
	setupLearn(t)
	if _, err := learnTarget("lan", 24); err != nil {
		t.Fatal(err)
	}
	m := newMonitor("lan")
	if m.threshold == nil || *m.threshold != 10.5 || m.baseline == nil || *m.baseline != 0.5 {
		t.Fatalf("monitor threshold %v baseline %v, want the learned 10.5 / 0.5", m.threshold, m.baseline)
	}
	if m.isDeviation(9) || !m.isDeviation(11) {
		t.Error("deviation should follow the learned threshold")
	}
	// the settings survive in config.json, with the group and tags
	editMeta("lan", func(x *TargetMeta) { x.Group, x.Tags = "Core", []string{"vm", "sql"} })
	b, _ := os.ReadFile(cfgPath)
	var c Config
	json.Unmarshal(b, &c)
	got := c.TargetInfo["lan"]
	if got == nil || got.Group != "Core" || len(got.Tags) != 2 || got.ThresholdMs == nil || *got.ThresholdMs != 10.5 {
		t.Fatalf("config.json target_info = %+v", got)
	}
	if ts := targetsBy("core", ""); len(ts) != 1 || ts[0] != "lan" {
		t.Errorf("group filter = %v", ts)
	}
	if ts := targetsBy("", "SQL"); len(ts) != 1 {
		t.Errorf("tag filter = %v", ts)
	}
}

func TestPerHostCollect(t *testing.T) {
	setupLearn(t)
	if !hostOn("lan", "metrics") || !hostOn("lan", "event_logs") {
		t.Fatal("hosts collect everything by default")
	}
	editMeta("lan", func(m *TargetMeta) { m.Metrics, m.EventLogs = onOff(false), onOff(false) })
	if hostOn("lan", "metrics") || hostOn("lan", "event_logs") || !hostOn("lan", "processes") || !hostOn("wan", "metrics") {
		t.Error("switching one host off must not touch its other switches or other hosts")
	}
	if hl := collectHost("lan", "lan", 0, 1); hl.Status != "skipped" {
		t.Errorf("event logs for a switched-off host: status %q, want skipped", hl.Status)
	}
	editMeta("lan", func(m *TargetMeta) { m.Metrics, m.EventLogs = onOff(true), onOff(true) })
	if _, ok := cfg.TargetInfo["lan"]; ok {
		t.Error("switching back on should leave no settings behind")
	}
}

func TestEventLogRetention(t *testing.T) {
	dataDir = t.TempDir()
	cfg = defaultConfig()
	logIndex = map[int64]*logIdx{}
	now := float64(time.Now().Unix())
	for _, age := range []float64{2, 10} { // days old
		k := int64(now - age*86400)
		storeLogs(&IncidentLogs{Key: k, From: float64(k), To: float64(k) + 60, Hosts: []HostLogs{{Host: "a", Status: "ok", Events: []LogEvent{}}}})
	}
	saveLogs()
	if len(logIndex) != 1 {
		t.Fatalf("%d incidents kept, want only the 2-day-old one (7-day retention)", len(logIndex))
	}
	if _, err := os.Stat(logFile(int64(now - 10*86400))); err == nil {
		t.Error("the 10-day-old log file should be deleted")
	}
}

func TestMonitorBuffersStayBounded(t *testing.T) {
	setupLearn(t)
	// record() appends to the shared store, which keeps the day file open; close it
	// before t.TempDir is removed (cleanups run last-in first-out), or Windows refuses
	// to delete the open file.
	t.Cleanup(func() { store.Close("wan") })
	m := newMonitor("wan")
	for i := 0; i < 20000; i++ {
		m.record(float64(time.Now().Unix())+float64(i), 25)
	}
	if cap(m.recent) > 4*recentKeep || cap(m.base) > 4*cfg.BaselineWindow {
		t.Errorf("buffers grew: recent cap %d, base cap %d", cap(m.recent), cap(m.base))
	}
	if b := m.baseline; b == nil || math.Abs(*b-25) > 0.01 {
		t.Errorf("baseline %v, want 25", b)
	}
}

func TestEventLogsMigrateToFiles(t *testing.T) {
	dataDir = t.TempDir()
	cfg = defaultConfig()
	logIndex = map[int64]*logIdx{}
	now := float64(time.Now().Unix())
	old := []*IncidentLogs{
		{Key: int64(now - 600), From: now - 800, To: now - 400, Hosts: []HostLogs{{Host: "a", Status: "ok",
			Events: []LogEvent{{Level: 2, Message: "x"}, {Level: 4, Message: "y"}}}}},
		{Key: int64(now - 300), From: now - 500, To: now - 100, Hosts: []HostLogs{{Host: "b", Status: "no_access", Events: []LogEvent{}}}},
	}
	b, _ := json.Marshal(old)
	os.MkdirAll(filepath.Join(dataDir, "data"), 0o755)
	os.WriteFile(legacyLogsPath(), b, 0o644)
	loadLogs()
	if _, err := os.Stat(legacyLogsPath()); err == nil {
		t.Error("old eventlogs.json should be gone after migrating")
	}
	if len(logIndex) != 2 {
		t.Fatalf("index has %d incidents, want 2", len(logIndex))
	}
	s := logSummary(Incident{StartTS: now - 600})
	if s.Status != "collected" || s.Events != 2 || s.Warnings != 1 {
		t.Errorf("summary %+v", s)
	}
	if l := readLogFile(int64(now - 600)); l == nil || len(l.Hosts[0].Events) != 2 {
		t.Error("per-incident file not readable")
	}
	// a restart rebuilds the index from index.json
	logIndex = map[int64]*logIdx{}
	loadLogs()
	if len(logIndex) != 2 {
		t.Errorf("after restart the index has %d incidents", len(logIndex))
	}
}
