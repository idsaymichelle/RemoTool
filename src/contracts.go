package main

import (
	"encoding/json"
	"sync/atomic"
)

type Metric struct {
	Key   string  `json:"k"`
	Unit  string  `json:"u,omitempty"`
	Value float64 `json:"v"`
}

var metricSources []func(dst []Metric) []Metric

var lastMetrics atomic.Pointer[[]Metric]

func metricsNow() []Metric {
	if p := lastMetrics.Load(); p != nil {
		return *p
	}
	return nil
}

func metricValue(key string) (float64, bool) {
	for _, m := range metricsNow() {
		if m.Key == key {
			return m.Value, true
		}
	}
	return 0, false
}

func metricsMatching(mask string) []Metric { return alMatch(metricsNow(), mask) }

func stateGet(key string, v any) bool {
	settingsMu.RLock()
	raw, ok := st.Modules[key]
	settingsMu.RUnlock()
	return ok && json.Unmarshal(raw, v) == nil
}

func statePut(key string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	settingsMu.Lock()
	if st.Modules == nil {
		st.Modules = map[string]json.RawMessage{}
	}
	st.Modules[key] = b
	settingsMu.Unlock()
	saveState()
}
