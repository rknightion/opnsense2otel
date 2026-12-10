package syslog

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"testing"
	"time"
)

// The #1202 replay, run against the rule as committed. It feeds a day of captured-shape
// kea-dhcp6 lines through the parser and the deriver, turns the counter increments into
// the evaluation the alert performs, and measures how long that evaluation stays
// breached. A breach shorter than the rule's pending period never reaches Alerting;
// what #1202 is about is that it also should not keep OPNsenseDHCP6AllocationFailures
// in Pending for the whole day.

const allocFailRuleManifest = "../../../grafana/alerts/grafana-managed/opnsense-dhcp6-alloc-failures.json"

// allocFailRule is the part of the committed rule the replay evaluates: the window of
// its rate() and its pending period, read from the manifest so the test cannot drift
// from the rule it claims to exercise.
func allocFailRule(t *testing.T) (window, pending time.Duration, excluded []string) {
	t.Helper()
	raw, err := os.ReadFile(allocFailRuleManifest)
	if err != nil {
		t.Fatalf("read rule manifest: %v", err)
	}
	var doc struct {
		Spec struct {
			For         string `json:"for"`
			Expressions struct {
				A struct {
					Model struct {
						Expr string `json:"expr"`
					} `json:"model"`
				} `json:"A"`
			} `json:"expressions"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse rule manifest: %v", err)
	}
	// rate(metric[window]) or rate(metric{matchers}[window]); the matchers may exclude reasons.
	m := regexp.MustCompile(`rate\([a-z0-9_]+(?:\{([^}]*)\})?\[(\d+[smh])\]\)`).FindStringSubmatch(doc.Spec.Expressions.A.Model.Expr)
	if m == nil {
		t.Fatalf("no rate window in %q", doc.Spec.Expressions.A.Model.Expr)
	}
	for _, ex := range regexp.MustCompile(`reason!="([a-z_]+)"`).FindAllStringSubmatch(m[1], -1) {
		excluded = append(excluded, ex[1])
	}
	if window, err = time.ParseDuration(m[2]); err != nil {
		t.Fatal(err)
	}
	if pending, err = time.ParseDuration(doc.Spec.For); err != nil {
		t.Fatal(err)
	}
	return window, pending, excluded
}

type replayEvent struct {
	at   time.Time
	line string
}

// breachRuns evaluates `rate(counter[window]) > 0` once a minute over [start, end] given
// the instants at which the counter incremented, and returns the longest run of
// consecutive breached evaluations and the total number of breached ones. After the
// first increment the counter is non-decreasing, so the rate is positive exactly when
// an increment fell inside the window.
func breachRuns(increments []time.Time, start, end time.Time, window time.Duration) (longest, total time.Duration) {
	run := time.Duration(0)
	for at := start; !at.After(end); at = at.Add(time.Minute) {
		breached := false
		for _, inc := range increments {
			if inc.After(at.Add(-window)) && !inc.After(at) {
				breached = true
				break
			}
		}
		if breached {
			run += time.Minute
			total += time.Minute
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	return longest, total
}

// replayCounts feeds events in time order through one deriver and returns when the
// alloc-fail counter incremented for a reason the rule counts (excluded reasons are
// dropped, as the rule's label matcher drops them). tracker nil replays the pre-#1202
// behaviour (count every cause line).
func replayCounts(t *testing.T, tr *dhcp6Tracker, events []replayEvent, excluded []string) []time.Time {
	t.Helper()
	sort.SliceStable(events, func(i, j int) bool { return events[i].at.Before(events[j].at) })
	sink := &fakeSink{}
	var out []time.Time
	for _, e := range events {
		before := len(callsOf(sink, "dhcp6_alloc_fail"))
		feedDHCP6(t, sink, tr, e.at, e.line)
		calls := callsOf(sink, "dhcp6_alloc_fail")
		for _, c := range calls[before:] {
			if !slices.Contains(excluded, c.args[0]) {
				out = append(out, e.at)
			}
		}
	}
	return out
}

// retransmitOffsets is the cadence one stuck transaction showed: the gap between
// retransmissions doubles from one second (RFC 8415 backoff) until it reaches half an
// hour, then it is roughly hourly for 16 hours.
func retransmitOffsets() []time.Duration {
	offs := []time.Duration{0}
	for gap := time.Second; gap < 30*time.Minute; gap *= 2 {
		offs = append(offs, offs[len(offs)-1]+gap)
	}
	for range 16 {
		offs = append(offs, offs[len(offs)-1]+time.Hour)
	}
	return offs
}

// AC5. Five Thread border routers each send an IA_PD-only SOLICIT that is refused,
// and retransmit the same tid hourly; one of them then restarts and starts a new
// transaction. The day-long refusal of those is not a lease outage.
func TestDHCP6AllocFailReplayBorderRoutersDoNotHoldThePendingState(t *testing.T) {
	window, pending, excluded := allocFailRule(t)
	start := time.Date(2026, 8, 14, 2, 0, 0, 0, time.UTC)
	end := start.Add(18 * time.Hour)

	var events []replayEvent
	routers := make([]string, 5)
	for i := range routers {
		routers[i] = fmt.Sprintf("00:01:00:01:ee:ee:ee:ee:03:00:00:00:00:%02x", i+1)
		// Staggered so each router's rate window is its own, not merged with a sibling's.
		first := start.Add(time.Duration(i*11) * time.Minute)
		tid := fmt.Sprintf("0x%x", 0x2edf40+i)
		for _, off := range retransmitOffsets() {
			events = append(events, replayEvent{first.Add(off), keaExhausted(routers[i], tid)})
		}
	}
	// One restart: router 0 comes back with a new tid six hours in and walks the whole
	// backoff ladder again.
	restart := start.Add(6 * time.Hour)
	for _, off := range retransmitOffsets() {
		events = append(events, replayEvent{restart.Add(off), keaExhausted(routers[0], "0x7c0de1")})
	}

	counted := replayCounts(t, newDHCP6Tracker(), append([]replayEvent(nil), events...), excluded)
	if len(counted) != 6 {
		t.Fatalf("counted %d failures, want 6 (five transactions and one restart): %v", len(counted), counted)
	}
	longest, total := breachRuns(counted, start, end, window)
	if longest >= pending {
		t.Fatalf("the replay holds the rule breached for %v, at or over its %v pending period", longest, pending)
	}
	if longest > window+time.Minute {
		t.Fatalf("longest breach = %v, want at most one window (%v): each failed transaction should light the window once", longest, window)
	}
	if want := 6 * window; total > want {
		t.Fatalf("total breached time = %v, want at most %v (six transactions, one window each)", total, want)
	}
	// Steady state: once every transaction has been counted, no evaluation breaches at all.
	steady := restart.Add(time.Hour)
	if l, _ := breachRuns(counted, steady, end, window); l != 0 {
		t.Fatalf("still breached for %v after every transaction was counted", l)
	}

	// The old behaviour, for contrast: counting every cause line keeps the rule breached
	// all day. (Guards against this test passing because the replay was empty.)
	old := replayCounts(t, nil, events, excluded)
	if len(old) <= 6*10 {
		t.Fatalf("the stateless replay counted only %d lines; the replay does not exercise retransmissions", len(old))
	}
	if l, tot := breachRuns(old, steady, end, window); l == 0 || tot < 3*time.Hour {
		t.Fatalf("stateless replay breached for only %v after the restart; the contrast case is not holding the rule", tot)
	}
}

// AC5, the other half: a continuous refusal of DISTINCT transactions (a full pool, a
// missing address pool: every client fails, each with its own tid) still holds the rule
// breached for longer than its pending period, so it still fires.
func TestDHCP6AllocFailReplayDistinctTransactionsStillFire(t *testing.T) {
	window, pending, excluded := allocFailRule(t)
	start := time.Date(2026, 8, 14, 2, 0, 0, 0, time.UTC)
	var events []replayEvent
	for i := 0; i < int(pending/time.Minute)+10; i++ {
		// A different client with a different tid every two minutes.
		duid := fmt.Sprintf("00:01:00:01:ff:ff:ff:ff:04:00:00:00:%02x:%02x", i>>8, i&0xff)
		events = append(events, replayEvent{start.Add(time.Duration(i) * 2 * time.Minute), keaExhausted(duid, fmt.Sprintf("0x%x", 0x100000+i))})
	}
	counted := replayCounts(t, newDHCP6Tracker(), events, excluded)
	if len(counted) != len(events) {
		t.Fatalf("counted %d of %d distinct failed transactions", len(counted), len(events))
	}
	longest, _ := breachRuns(counted, start, start.Add(time.Duration(len(events))*2*time.Minute), window)
	if longest <= pending {
		t.Fatalf("continuous refusal of distinct transactions breached for only %v, want more than the %v pending period", longest, pending)
	}
}

// keaExhausted is the bare ALLOC_FAIL cause line: pools were tried and every candidate
// address was taken, the reason the rule counts.
func keaExhausted(duid, tid string) string {
	return "WARN  [kea-dhcp6.alloc-engine.0x4b6ab5a79810] ALLOC_ENGINE_V6_ALLOC_FAIL duid=[" + duid + "], [no hwaddr info], tid=" + tid + ": failed to allocate an IPv6 lease after 3 attempt(s)"
}

// The rule excludes reason="no_pools" (by design here: kea has no pd-pools, so every
// IA_PD-only SOLICIT is refused). A day of those must never breach it, while the same
// replay still shows the exporter counting them.
func TestDHCP6AllocFailReplayNoPoolsIsExcludedFromTheRule(t *testing.T) {
	window, _, excluded := allocFailRule(t)
	if !slices.Contains(excluded, keaAllocFailReasonNoPools) {
		t.Fatalf("rule excludes %v, want it to exclude %q", excluded, keaAllocFailReasonNoPools)
	}
	start := time.Date(2026, 8, 14, 2, 0, 0, 0, time.UTC)
	var events []replayEvent
	for _, off := range retransmitOffsets() {
		events = append(events, replayEvent{start.Add(off), keaNoPools("00:01:00:01:ee:ee:ee:ee:03:00:00:00:00:01", "0x2edf40")})
	}
	if got := replayCounts(t, nil, append([]replayEvent(nil), events...), nil); len(got) == 0 {
		t.Fatal("the exporter counted no no_pools failures, so this replay proves nothing")
	}
	counted := replayCounts(t, nil, events, excluded)
	if len(counted) != 0 {
		t.Fatalf("%d no_pools failures reach the rule, want 0", len(counted))
	}
	if l, _ := breachRuns(counted, start, start.Add(18*time.Hour), window); l != 0 {
		t.Fatalf("no_pools held the rule breached for %v", l)
	}
}
