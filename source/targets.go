package main

// Per-target settings: a group, tags, and the target's own learned "normal" ping and alert threshold.
//
// Learning: once a target has at least learn_min_hours of history, LagSleuth looks at its pings over the last
// learn_hours (default 24 h) and sets
//
//	normal    = the median ping
//	threshold = the highest of normal x deviation_factor, normal + deviation_min_delta_ms and
//	            p75 + 3 x (p75 - p25), the usual "far out" fence for a host's own spread
//
// so a server that always answers in 0.5 ms and a WAN link that wanders between 20 and 40 ms each get a threshold
// that fits them. The fence only looks at the middle half of the pings, so even a host that is slow a quarter of
// the time (hourly freezes, say) does not learn its own problem as normal. A threshold typed in by hand ("manual") is never relearned automatically. Targets that have not
// learned yet fall back to the rolling baseline (median of the last baseline_window pings).

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

type TargetMeta struct {
	Group       string   `json:"group,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	NormalMs    *float64 `json:"normal_ms,omitempty"`    // learned typical ping (median)
	ThresholdMs *float64 `json:"threshold_ms,omitempty"` // a ping slower than this is a deviation
	Manual      bool     `json:"manual,omitempty"`       // threshold typed in by hand: never relearned automatically
	LearnedTS   float64  `json:"learned_ts,omitempty"`
	LearnedH    float64  `json:"learned_hours,omitempty"` // hours of history the last learning looked at
	LearnedN    int      `json:"learned_pings,omitempty"`
	// What to collect from this host on top of pings. Only "off" is stored (false); missing = on, as long as
	// the matching Collect switch on the dashboard is on (that switch is the master for every host).
	Metrics   *bool `json:"metrics,omitempty"`
	Processes *bool `json:"processes,omitempty"`
	EventLogs *bool `json:"event_logs,omitempty"`
}

func (m *TargetMeta) empty() bool {
	return m.Group == "" && len(m.Tags) == 0 && m.ThresholdMs == nil && m.NormalMs == nil &&
		m.Metrics == nil && m.Processes == nil && m.EventLogs == nil
}

// hostOn reports whether a host collects a kind of data (metrics / processes / event_logs). This PC and hosts
// without settings always do; the dashboard's Collect switches still decide for everyone.
func hostOn(t, kind string) bool {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	m := cfg.TargetInfo[t]
	if m == nil {
		return true
	}
	var p *bool
	switch kind {
	case "metrics":
		p = m.Metrics
	case "processes":
		p = m.Processes
	case "event_logs":
		p = m.EventLogs
	}
	return p == nil || *p
}

func onOff(on bool) *bool { // stored form: nil = on, false = off
	if on {
		return nil
	}
	f := false
	return &f
}

// metaOf returns a copy of a target's settings (zero value when it has none).
func metaOf(t string) TargetMeta {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	if m := cfg.TargetInfo[t]; m != nil {
		c := *m
		c.Tags = append([]string(nil), m.Tags...)
		return c
	}
	return TargetMeta{}
}

// allMeta returns a copy of every target's settings.
func allMeta() map[string]TargetMeta {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	out := make(map[string]TargetMeta, len(cfg.TargetInfo))
	for t, m := range cfg.TargetInfo {
		c := *m
		c.Tags = append([]string(nil), m.Tags...)
		out[t] = c
	}
	return out
}

// editMeta changes a target's settings under the config lock and saves config.json.
func editMeta(t string, f func(m *TargetMeta)) {
	cfgMu.Lock()
	if cfg.TargetInfo == nil {
		cfg.TargetInfo = map[string]*TargetMeta{}
	}
	m := cfg.TargetInfo[t]
	if m == nil {
		m = &TargetMeta{}
		cfg.TargetInfo[t] = m
	}
	f(m)
	if m.empty() {
		delete(cfg.TargetInfo, t)
	}
	saveConfig()
	cfgMu.Unlock()
	applyMeta(t)
}

// applyMeta hands a target's learned / manual threshold to its running monitor.
func applyMeta(t string) {
	monitorsMu.Lock()
	m := monitors[t]
	monitorsMu.Unlock()
	if m == nil {
		return
	}
	meta := metaOf(t)
	m.mu.Lock()
	m.fixedNormal, m.fixedTh = meta.NormalMs, meta.ThresholdMs
	m.updateBaseline()
	m.mu.Unlock()
}

func learnSettings() (on bool, hours, minHours float64) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	hours, minHours = cfg.LearnHours, cfg.LearnMinHours
	if hours <= 0 {
		hours = 24
	}
	if minHours <= 0 {
		minHours = 1
	}
	return cfg.AutoLearn, math.Min(hours, 24*30), math.Min(minHours, hours)
}

// learned is the outcome of looking at a target's history.
type learned struct {
	normal, threshold float64
	hours             float64
	pings             int
}

var errNotEnough = errors.New("not enough history yet")

// learnFrom reads a target's pings over the last hours and works out its normal and threshold.
// Memory use is a small histogram (0.1 ms steps), whatever the number of pings.
func learnFrom(t string, hours float64) (learned, error) {
	now := float64(time.Now().Unix())
	counts := map[int32]int{}
	first, last := 0.0, 0.0
	n := 0
	Scan(t, now-hours*3600, now+1, func(s Sample) {
		if first == 0 {
			first = s.TS
		}
		last = s.TS
		if s.timeout() {
			return
		}
		counts[int32(math.Round(s.RTT*10))]++
		n++
	})
	if n < 300 {
		return learned{}, errNotEnough
	}
	keys := make([]int32, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	pct := func(p float64) float64 {
		need, acc := float64(n)*p, 0
		for _, k := range keys {
			acc += counts[k]
			if float64(acc) >= need {
				return float64(k) / 10
			}
		}
		return float64(keys[len(keys)-1]) / 10
	}
	cfgMu.Lock()
	factor, delta, high := cfg.DeviationFactor, cfg.DeviationMinDeltaMs, cfg.HighMs
	cfgMu.Unlock()
	normal := math.Max(pct(0.5), 0.5)
	p25, p75 := pct(0.25), pct(0.75)
	th := math.Max(math.Max(normal*factor, normal+delta), p75+3*(p75-p25))
	if high > 0 {
		th = math.Min(th, high)
	}
	return learned{normal: normal, threshold: math.Ceil(th*10) / 10, hours: (last - first) / 3600, pings: n}, nil
}

// learnTarget learns a target now and stores the result (clearing a manual threshold).
func learnTarget(t string, hours float64) (learned, error) {
	l, err := learnFrom(t, hours)
	if err != nil {
		return l, err
	}
	editMeta(t, func(m *TargetMeta) {
		m.NormalMs, m.ThresholdMs, m.Manual = fptr(l.normal), fptr(l.threshold), false
		m.LearnedTS, m.LearnedH, m.LearnedN = float64(time.Now().Unix()), math.Round(l.hours*10)/10, l.pings
	})
	return l, nil
}

var (
	learnTried   = map[string]time.Time{}
	learnTriedMu sync.Mutex
)

// autoLearn learns each target once it has learn_min_hours of history, and once more when a full
// learn_hours is available, so the first threshold (from an hour or so) is soon replaced by a day's worth.
func autoLearn() {
	time.Sleep(30 * time.Second)
	for {
		on, hours, minHours := learnSettings()
		if on {
			now := time.Now()
			for _, t := range targetList() {
				m := metaOf(t)
				if m.Manual {
					continue
				}
				if m.ThresholdMs != nil && (m.LearnedH >= hours*0.95 || now.Sub(time.Unix(int64(m.LearnedTS), 0)) < time.Hour) {
					continue
				}
				// not learned yet: try every 10 minutes; learned from a short history: retry hourly
				gap := 10 * time.Minute
				if m.ThresholdMs != nil {
					gap = time.Hour
				}
				learnTriedMu.Lock()
				last := learnTried[t]
				if now.Sub(last) < gap {
					learnTriedMu.Unlock()
					continue
				}
				learnTried[t] = now
				learnTriedMu.Unlock()
				l, err := learnFrom(t, hours)
				if err != nil || l.hours < minHours*0.95 {
					continue
				}
				if m.ThresholdMs != nil && l.hours <= m.LearnedH+0.5 {
					continue // no more history than last time
				}
				editMeta(t, func(x *TargetMeta) {
					if x.Manual {
						return
					}
					x.NormalMs, x.ThresholdMs = fptr(l.normal), fptr(l.threshold)
					x.LearnedTS, x.LearnedH, x.LearnedN = float64(now.Unix()), math.Round(l.hours*10)/10, l.pings
				})
			}
		}
		time.Sleep(time.Minute)
	}
}

// ---------------------------------------------------------------------------- groups and tags

func cleanName(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == ',' || r == ';' {
			return -1
		}
		return r
	}, s)
	if len([]rune(s)) > max {
		s = string([]rune(s)[:max])
	}
	return s
}

func cleanTags(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, t := range in {
		for _, p := range strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == ';' }) {
			if p = cleanName(p, 40); p != "" && !seen[strings.ToLower(p)] {
				seen[strings.ToLower(p)] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func hasTag(tags []string, tag string) bool {
	for _, t := range tags {
		if strings.EqualFold(t, tag) {
			return true
		}
	}
	return false
}

// targetsBy returns the configured targets in a group and/or with a tag (empty = any).
func targetsBy(group, tag string) []string {
	meta := allMeta()
	out := []string{}
	for _, t := range targetList() {
		m := meta[t]
		if group != "" && !strings.EqualFold(m.Group, group) {
			continue
		}
		if tag != "" && !hasTag(m.Tags, tag) {
			continue
		}
		out = append(out, t)
	}
	return out
}

type targetInfoOut struct {
	Target string `json:"target"`
	TargetMeta
	Mode string `json:"mode"` // learned | manual | rolling (not learned yet)
}

func thresholdMode(m TargetMeta) string {
	switch {
	case m.ThresholdMs == nil:
		return "rolling"
	case m.Manual:
		return "manual"
	}
	return "learned"
}

func targetRoutes(mux *http.ServeMux) {
	// GET /api/targets/info -> every target's group, tags and threshold, plus the known groups and tags
	mux.HandleFunc("GET /api/targets/info", func(w http.ResponseWriter, r *http.Request) {
		meta := allMeta()
		list := []targetInfoOut{}
		groups, tags := map[string]bool{}, map[string]bool{}
		for _, t := range targetList() {
			m := meta[t]
			list = append(list, targetInfoOut{t, m, thresholdMode(m)})
			if m.Group != "" {
				groups[m.Group] = true
			}
			for _, g := range m.Tags {
				tags[g] = true
			}
		}
		keys := func(s map[string]bool) []string {
			o := []string{}
			for k := range s {
				o = append(o, k)
			}
			sort.Slice(o, func(i, j int) bool { return strings.ToLower(o[i]) < strings.ToLower(o[j]) })
			return o
		}
		on, hours, minHours := learnSettings()
		writeJSON(w, map[string]any{"targets": list, "groups": keys(groups), "tags": keys(tags),
			"auto_learn": on, "learn_hours": hours, "learn_min_hours": minHours})
	})

	// POST /api/targets/info -> change one or several targets:
	//   {"targets": [...], "group": "Web", "tags": [...] | "add_tags": [...] | "remove_tags": [...],
	//    "threshold_ms": 25 (manual) | "learn": true (learn now from history)}
	mux.HandleFunc("POST /api/targets/info", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Targets     []string `json:"targets"`
			Group       *string  `json:"group"`
			Tags        []string `json:"tags"`
			SetTags     bool     `json:"set_tags"` // replace the tags with "tags" (even when empty)
			AddTags     []string `json:"add_tags"`
			RemoveTags  []string `json:"remove_tags"`
			ThresholdMs *float64 `json:"threshold_ms"`
			Reset       bool     `json:"reset_threshold"` // forget the threshold: rolling baseline until learned again
			Learn       bool     `json:"learn"`
			Metrics     *bool    `json:"metrics"` // per host: collect metrics / processes / event logs (on or off)
			Processes   *bool    `json:"processes"`
			EventLogs   *bool    `json:"event_logs"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(400)
			writeJSON(w, map[string]string{"error": "invalid request"})
			return
		}
		known := targetSet(targetList())
		var targets []string
		for _, t := range body.Targets {
			if known[t] {
				targets = append(targets, t)
			}
		}
		if len(targets) == 0 {
			w.WriteHeader(400)
			writeJSON(w, map[string]string{"error": "no known targets given"})
			return
		}
		if body.ThresholdMs != nil && (*body.ThresholdMs <= 0 || *body.ThresholdMs > 60000) {
			w.WriteHeader(400)
			writeJSON(w, map[string]string{"error": "threshold must be between 0 and 60000 ms"})
			return
		}
		add, remove, set := cleanTags(body.AddTags), cleanTags(body.RemoveTags), cleanTags(body.Tags)
		for _, t := range targets {
			var rolling *float64 // read before taking the config lock (monitor locks are never taken inside it)
			if body.ThresholdMs != nil {
				if mon := monitorFor(t); mon != nil {
					rolling = mon.rollingNormal()
				}
			}
			editMeta(t, func(m *TargetMeta) {
				if body.Group != nil {
					m.Group = cleanName(*body.Group, 60)
				}
				if body.SetTags {
					m.Tags = set
				}
				for _, a := range add {
					if !hasTag(m.Tags, a) {
						m.Tags = append(m.Tags, a)
					}
				}
				if len(remove) > 0 {
					kept := []string{}
					for _, x := range m.Tags {
						if !hasTag(remove, x) {
							kept = append(kept, x)
						}
					}
					m.Tags = kept
				}
				if len(m.Tags) == 0 {
					m.Tags = nil
				}
				if body.Metrics != nil {
					m.Metrics = onOff(*body.Metrics)
				}
				if body.Processes != nil {
					m.Processes = onOff(*body.Processes)
				}
				if body.EventLogs != nil {
					m.EventLogs = onOff(*body.EventLogs)
				}
				if body.Reset {
					m.NormalMs, m.ThresholdMs, m.Manual, m.LearnedTS, m.LearnedH, m.LearnedN = nil, nil, false, 0, 0, 0
				}
				if body.ThresholdMs != nil {
					m.ThresholdMs, m.Manual = fptr(math.Round(*body.ThresholdMs*10)/10), true
					if m.NormalMs == nil {
						m.NormalMs = rolling
					}
				}
			})
		}
		res := map[string]any{"ok": true}
		if body.Learn {
			_, hours, _ := learnSettings()
			failed := []string{}
			for _, t := range targets {
				if _, err := learnTarget(t, hours); err != nil {
					failed = append(failed, t)
				}
			}
			res["not_learned"] = failed
		}
		writeJSON(w, res)
	})
}

func monitorFor(t string) *Monitor {
	monitorsMu.Lock()
	defer monitorsMu.Unlock()
	return monitors[t]
}
