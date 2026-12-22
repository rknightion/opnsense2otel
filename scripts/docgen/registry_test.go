package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	yaml "go.yaml.in/yaml/v2"

	"github.com/rknightion/opnsense2otel/v6/internal/telemetry/sharednames"
)

var updateRegistry = flag.Bool("update-registry", false, "rewrite telemetry/registry/exporter.yaml from the source")

// TestRegistryMatchesInstruments compares telemetry/registry with the
// instruments the exporter registers, both ways: names, instrument kinds and,
// for collector metrics, attributes. docgen's own runtime gate keeps the source
// scan it uses in step with what the collectors describe.
//
// After adding or changing a metric, run:
//
//	go test ./scripts/docgen -run TestRegistryMatchesInstruments -update-registry
func TestRegistryMatchesInstruments(t *testing.T) {
	root := findRepoRoot()
	registry := filepath.Join(root, "telemetry", "registry")
	metrics, attributes := registeredInstruments(t, root)

	if *updateRegistry {
		if err := os.WriteFile(filepath.Join(registry, "exporter.yaml"), renderRegistry(metrics, attributes), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var shared struct {
		Imports struct {
			Metrics []string `yaml:"metrics"`
		} `yaml:"imports"`
	}
	readRegistryFile(t, filepath.Join(registry, "shared.yaml"), &shared)
	var wantShared []string
	for name, otlp := range sharednames.OTLPMetrics() {
		if _, ok := metrics[name]; !ok {
			t.Errorf("shared metric %s is not registered by the exporter", name)
		}
		delete(metrics, name) // defined by the shared registry, not by this one
		wantShared = append(wantShared, otlp.Name)
	}
	slices.Sort(wantShared)
	slices.Sort(shared.Imports.Metrics)
	if !slices.Equal(shared.Imports.Metrics, wantShared) {
		t.Errorf("shared.yaml imports %v, the exporter registers %v", shared.Imports.Metrics, wantShared)
	}

	declared := map[string]registryInstrument{}
	for _, file := range []string{"metrics.yaml", "exporter.yaml"} {
		var doc struct {
			Groups []struct {
				Type       string `yaml:"type"`
				Name       string `yaml:"metric_name"`
				Instrument string `yaml:"instrument"`
				Attributes []struct {
					Ref string `yaml:"ref"`
				} `yaml:"attributes"`
			} `yaml:"groups"`
		}
		readRegistryFile(t, filepath.Join(registry, file), &doc)
		for _, g := range doc.Groups {
			if g.Type != "metric" {
				continue
			}
			m := registryInstrument{kind: g.Instrument}
			for _, a := range g.Attributes {
				m.attributes = append(m.attributes, a.Ref)
			}
			slices.Sort(m.attributes)
			declared[g.Name] = m
		}
	}
	// The OTLP-only liveness gauge is checked by TestSemconvMetricAndAttributeParity.
	delete(declared, "up")

	for name, want := range metrics {
		got, ok := declared[name]
		switch {
		case !ok:
			t.Errorf("%s is registered but not in telemetry/registry", name)
		case got.kind != want.kind || !slices.Equal(got.attributes, want.attributes):
			t.Errorf("%s is a %s with %v, the registry says %s with %v", name, want.kind, want.attributes, got.kind, got.attributes)
		}
	}
	for name := range declared {
		if _, ok := metrics[name]; !ok {
			t.Errorf("%s is in telemetry/registry but the exporter does not register it", name)
		}
	}
}

type registryInstrument struct {
	kind       string
	help       string
	attributes []string // nil for a self-metric, whose labels the source scan does not read
}

// registeredInstruments returns every metric the exporter declares, and the
// attribute keys they use that this registry has to define.
func registeredInstruments(t *testing.T, root string) (map[string]registryInstrument, []string) {
	t.Helper()
	dir := filepath.Join(root, "internal", "collector")
	all := parseTopLevelMetrics(filepath.Join(dir, "collector.go"))
	for _, c := range parseAllCollectors(dir, parseSubsystemConstants(filepath.Join(dir, "collector.go"))) {
		all = append(all, c.Metrics...)
	}

	metrics := map[string]registryInstrument{}
	labels := map[string]bool{}
	otlp := sharednames.OTLPAttributes()
	for _, m := range all {
		attributes := []string{"opnsense_instance"}
		for _, l := range m.Labels {
			if key, ok := otlp[l]; ok {
				attributes = append(attributes, key)
				continue
			}
			attributes = append(attributes, l)
			labels[l] = true
		}
		slices.Sort(attributes)
		metrics[m.FullName] = registryInstrument{kind: strings.ToLower(m.Type), help: m.Help, attributes: slices.Compact(attributes)}
	}

	self, err := collectSelfMetrics(root, filepath.Join(root, "internal"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range self {
		if _, ok := metrics[m.FullName]; ok {
			continue
		}
		metrics[m.FullName] = registryInstrument{kind: strings.ToLower(m.Type)}
	}
	return metrics, slices.Sorted(maps.Keys(labels))
}

func readRegistryFile(t *testing.T, path string, out any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, out); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// taskReference matches a parenthesised issue or task id, such as "(#12)".
var taskReference = regexp.MustCompile(`\s*\((?:GitHub issue \d+|(?:#|OPN-)\d+[^()]*)\)`)

// renderRegistry writes the definitions of every metric this exporter does not
// take from the shared registry.
func renderRegistry(metrics map[string]registryInstrument, attributes []string) []byte {
	quote := func(s string) string {
		if u, err := strconv.Unquote(`"` + s + `"`); err == nil {
			s = u
		}
		// Task references in help text mean nothing to a reader of the registry.
		s = taskReference.ReplaceAllString(s, "")
		out, err := json.Marshal(s) // a JSON string is a YAML string
		if err != nil {
			panic(err)
		}
		return string(out)
	}
	var b strings.Builder
	b.WriteString("# Generated: go test ./scripts/docgen -run TestRegistryMatchesInstruments -update-registry\n")
	b.WriteString("groups:\n  - id: registry.opnsense_labels\n    type: attribute_group\n")
	b.WriteString("    brief: Labels on the metrics opnsense2otel emits.\n    attributes:\n")
	for _, a := range attributes {
		fmt.Fprintf(&b, "      - id: %s\n        type: string\n        stability: development\n        brief: The %s metric label.\n        examples: [\"example\"]\n", a, a)
	}
	shared := sharednames.OTLPMetrics()
	for _, name := range slices.Sorted(maps.Keys(metrics)) {
		if _, ok := shared[name]; ok {
			continue
		}
		m := metrics[name]
		help := m.help
		if help == "" {
			help = "Exporter self-metric " + name + "."
		}
		fmt.Fprintf(&b, "  - id: metric.%s\n    type: metric\n    metric_name: %s\n    stability: development\n", name, name)
		fmt.Fprintf(&b, "    brief: %s\n    instrument: %s\n    unit: \"\"\n", quote(help), m.kind)
		if len(m.attributes) == 0 {
			continue
		}
		b.WriteString("    attributes:\n")
		for _, a := range m.attributes {
			fmt.Fprintf(&b, "      - ref: %s\n        requirement_level: required\n", a)
		}
	}
	return []byte(b.String())
}
