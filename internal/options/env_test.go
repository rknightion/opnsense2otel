package options

import (
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/kingpin/v2"
)

func TestUnknownEnvVars_KnownVarsProduceNoWarning(t *testing.T) {
	RegisterAllFlags()
	var known []string
	for _, f := range kingpin.CommandLine.Model().Flags {
		if f.Envar != "" {
			known = append(known, f.Envar)
		}
	}
	known = append(known, FileSecretEnvVars...)

	if len(known) < 50 {
		t.Fatalf("expected full set of known env vars, got %d", len(known))
	}

	for _, name := range known {
		t.Run(name, func(t *testing.T) {
			if got := UnknownEnvVars([]string{name + "=some-value"}); len(got) != 0 {
				t.Errorf("known env var %q produced unexpected warning: %v", name, got)
			}
		})
	}
}

func TestUnknownEnvVars_Detection(t *testing.T) {
	const sentinel = "secret-sentinel-value"
	env := []string{
		"PATH=/usr/bin",
		"OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318",
		"OPNSENSE_EXPORTER_OPS_API=192.0.2.1",
		"OPS_OTHER=ignored",
		"OPN2OTEL_OPS_API=firewall.example.invalid",
		"OPN2OTEL_OPS_API_KEY_FILE=/run/secrets/key",
		"OPN2OTEL_ZETA_TYPO=" + sentinel,
		"OPN2OTEL_EMPTY_TYPO=",
		"OPN2OTEL_ALPHA_TYPO=other-value",
		"OPN2OTEL_ALPHA_TYPO=duplicate-value",
		"OPN2OTEL_CONFIG_CHECK=true",
		"OPN2OTEL_MALFORMED_NO_EQUALS",
	}

	got := UnknownEnvVars(env)
	want := []string{
		"OPN2OTEL_ALPHA_TYPO",
		"OPN2OTEL_CONFIG_CHECK",
		"OPN2OTEL_EMPTY_TYPO",
		"OPN2OTEL_ZETA_TYPO",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("UnknownEnvVars = %v, want %v", got, want)
	}
	for _, name := range got {
		if strings.Contains(name, sentinel) {
			t.Fatalf("UnknownEnvVars leaked value in %q", name)
		}
	}
}
