package opnsense

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// Feed the same synthetic body through the canary and the production client.
// The client deliberately tolerates scalar conversions that should still
// trigger drift in the upstream wire contract.
func TestHasyncVersionSchemaAndDecoder(t *testing.T) {
	schema := endpointSchema(t, "hasyncVersion")
	raw, err := os.ReadFile("testdata/schemas/exemptions.json")
	if err != nil {
		t.Fatal(err)
	}
	var exemptions map[string]SchemaExemption
	if err := json.Unmarshal(raw, &exemptions); err != nil {
		t.Fatal(err)
	}

	const remote = "response.firmware.version"
	const local = "response.firmware._my_version"
	for _, tc := range []struct {
		name, body string
		configured bool
		peer, own  string
		unverified bool
		missing    []string
		mismatches []Mismatch
	}{
		{name: "success", body: `{"response":{"base":{},"kernel":{},"firmware":{"version":"peer-marker","_my_version":"own-marker"}}}`, configured: true, peer: "peer-marker", own: "own-marker"},
		{name: "missing remote", body: `{"response":{"firmware":{"_my_version":"own-marker"}}}`, configured: true, missing: []string{remote}},
		{name: "missing local", body: `{"response":{"firmware":{"version":"peer-marker"}}}`, configured: true, peer: "peer-marker", missing: []string{local}},
		{name: "remote type", body: `{"response":{"firmware":{"version":42,"_my_version":"own-marker"}}}`, configured: true, peer: "42", own: "own-marker", mismatches: []Mismatch{{Path: remote, Expected: KindString, Got: "number"}}},
		{name: "local type", body: `{"response":{"firmware":{"version":"peer-marker","_my_version":false}}}`, configured: true, peer: "peer-marker", own: "false", mismatches: []Mismatch{{Path: local, Expected: KindString, Got: "boolean"}}},
		{name: "null remote", body: `{"response":{"firmware":{"version":null,"_my_version":"own-marker"}}}`, configured: true, mismatches: []Mismatch{{Path: remote, Expected: KindString, Got: "null"}}},
		{name: "null local", body: `{"response":{"firmware":{"version":"peer-marker","_my_version":null}}}`, configured: true, peer: "peer-marker", mismatches: []Mismatch{{Path: local, Expected: KindString, Got: "null"}}},
		{name: "null firmware", body: `{"response":{"firmware":null}}`, configured: true, unverified: true, mismatches: []Mismatch{{Path: "response.firmware", Expected: KindObject, Got: "null"}}},
		{name: "missing firmware", body: `{"response":{}}`, configured: true, missing: []string{"response.firmware"}},
		{name: "unconfigured", body: `{"response":false}`, unverified: true},
		{name: "null", body: `{"response":null}`, unverified: true},
		{name: "failure", body: `{"status":"error","message":"failure-marker"}`, configured: true, unverified: true},
		{name: "authentication", body: `{"response":"Authentication failed"}`, configured: true, unverified: true},
		{name: "missing response", body: `{}`, missing: []string{"response"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, mux, client := newTestClientWithMux(t)
			defer server.Close()
			hasyncRegisterHandlers(t, mux, tc.body, `{"rows":[]}`)
			got, callErr := client.FetchHasyncStatus()
			if callErr != nil || got.Configured != tc.configured || got.Reachable != (tc.peer != "") ||
				got.RemoteVersion != tc.peer || got.LocalVersion != tc.own {
				t.Error("unexpected HA decoder result")
			}

			res, err := ValidateResponseSchema(schema, []byte(tc.body), exemptions["hasyncVersion"])
			if err != nil {
				t.Fatal(err)
			}
			report, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(report), "-marker") || strings.Contains(string(report), "Authentication failed") {
				t.Fatal("validation disclosed a payload value")
			}
			if !slices.Equal(res.Missing, tc.missing) || !slices.Equal(res.Mismatches, tc.mismatches) ||
				len(res.UnknownPaths)+len(res.UnknownTopKeys) != 0 {
				t.Errorf("unexpected drift: missing=%v mismatches=%v", res.Missing, res.Mismatches)
			}
			for _, path := range []string{remote, local} {
				if slices.Contains(res.Unverified, path) != tc.unverified {
					t.Errorf("%s unverified, want %v, got %v", path, tc.unverified, res.Unverified)
				}
			}
		})
	}
}
