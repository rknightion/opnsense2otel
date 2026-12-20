package opnsense

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// unboundStats keeps the custom decoder outside unboundDNSStatusResponse.
// The schema walker still checks every static field, while data.thread*
// remains dynamic and varies with the resolver's worker count.
type unboundStats struct {
	unboundDNSStatusResponse
	workers UnboundWorkers
}

// UnboundWorkers describes one stats_noreset observation. Count includes workers
// with missing counters. Queries is nil unless the whole sample is comparable.
type UnboundWorkers struct {
	Count                     int
	Queries                   map[string]int64
	Observed, Boot, LastReset time.Duration
}

func (s *unboundStats) UnmarshalJSON(raw []byte) error {
	if err := json.Unmarshal(raw, &s.unboundDNSStatusResponse); err != nil {
		return err
	}
	var envelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil
	}
	s.workers = s.decodeWorkers(envelope.Data)
	return nil
}

func (s *unboundStats) decodeWorkers(fields map[string]json.RawMessage) UnboundWorkers {
	var sample UnboundWorkers
	queries := make(map[string]int64)
	remaining, err := strconv.ParseInt(s.Data.Total.Num.Queries, 10, 64)
	for key, raw := range fields {
		suffix, ok := strings.CutPrefix(key, "thread")
		if !ok {
			continue
		}
		id, e := strconv.ParseUint(suffix, 10, 64)
		if e != nil || strconv.FormatUint(id, 10) != suffix {
			continue
		}
		sample.Count++
		var worker struct {
			Num struct {
				Queries string `json:"queries"`
			} `json:"num"`
		}
		if json.Unmarshal(raw, &worker) != nil {
			continue
		}
		n, e := strconv.ParseInt(worker.Num.Queries, 10, 64)
		if e != nil || n < 0 || n > remaining {
			continue
		}
		remaining -= n
		queries[key] = n
	}
	// Unbound prints the total from the same worker observations. A mismatch
	// can indicate a missing worker, even when every visible counter parses.
	if err != nil || remaining != 0 || sample.Count == 0 || len(queries) != sample.Count {
		return sample
	}
	// remote.c print_uptime derives both durations from the same time.now.
	// Compare epochs at wire precision to catch resets followed by rapid growth.
	now, nowErr := time.ParseDuration(s.Data.Time.Now + "s")
	up, upErr := time.ParseDuration(s.Data.Time.Up + "s")
	elapsed, elapsedErr := time.ParseDuration(s.Data.Time.Elapsed + "s")
	if nowErr != nil || upErr != nil || elapsedErr != nil || now < 0 || up < 0 || elapsed < 0 {
		return sample
	}
	sample.Observed = now
	sample.Boot = now - up
	sample.LastReset = now - elapsed
	sample.Queries = queries
	return sample
}
