package options

import (
	"os"
	"slices"
	"strings"

	"github.com/alecthomas/kingpin/v2"
)

// FileSecretEnvVars are the environment variables read directly via os.LookupEnv
// in internal/options rather than bound to kingpin flags.
var FileSecretEnvVars = []string{
	"OPN2OTEL_OPS_API_KEY_FILE", "OPN2OTEL_OPS_API_SECRET_FILE",
	"OPN2OTEL_PYROSCOPE_AUTH_USER_FILE", "OPN2OTEL_PYROSCOPE_AUTH_PASSWORD_FILE",
	"OPS_API_KEY_FILE", "OPS_API_SECRET_FILE",
	"PYROSCOPE_AUTH_USER_FILE", "PYROSCOPE_AUTH_PASSWORD_FILE",
	"OPN2OTEL_OTLP_GRAFANA_CLOUD_INSTANCE_ID_FILE",
	"OPN2OTEL_OTLP_GRAFANA_CLOUD_TOKEN_FILE",
	"OPN2OTEL_OTLP_HEADERS_FILE",
	"OPN2OTEL_LOGS_ZENARMOR_AUTH_PASSWORD_FILE",
	"OPN2OTEL_ANNOTATIONS_TOKEN_FILE",
	"OPN2OTEL_GEOIP_DOWNLOAD_LICENSE_KEY_FILE",
}

// KnownEnvVars returns every environment variable name recognized by kingpin
// flags or the supported *_FILE secret lookups.
func KnownEnvVars() map[string]bool {
	RegisterAllFlags()
	known := make(map[string]bool, len(FileSecretEnvVars)+64)
	for _, f := range kingpin.CommandLine.Model().Flags {
		if f.Envar != "" {
			known[f.Envar] = true
		}
	}
	for _, name := range FileSecretEnvVars {
		known[name] = true
	}
	return known
}

// UnknownEnvVars returns the sorted, deduplicated names of OPN2OTEL_* entries
// in env that are neither a registered flag envar nor a supported *_FILE
// variable. Values are never retained or returned.
func UnknownEnvVars(env []string) []string {
	known := KnownEnvVars()
	seen := make(map[string]bool)
	var unknown []string
	for _, entry := range env {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(name, "OPN2OTEL_") {
			continue
		}
		if known[name] || seen[name] {
			continue
		}
		seen[name] = true
		unknown = append(unknown, name)
	}
	slices.Sort(unknown)
	return unknown
}

// UnknownProcessEnvVars inspects os.Environ() for unknown OPN2OTEL_* names.
func UnknownProcessEnvVars() []string {
	return UnknownEnvVars(os.Environ())
}
