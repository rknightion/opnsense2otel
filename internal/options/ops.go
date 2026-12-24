package options

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/alecthomas/kingpin/v2"
)

var (
	opnsenseProtocol = kingpin.Flag(
		"opnsense.protocol",
		"Protocol to use to connect to OPNsense API. One of: [http, https]",
	).Envar("OPN2OTEL_OPS_PROTOCOL").Default("").String()
	opnsenseAPI = kingpin.Flag(
		"opnsense.address",
		"Hostname or IP address of OPNsense API",
	).Envar("OPN2OTEL_OPS_API").Default("").String()
	opnsenseAPIKey = kingpin.Flag(
		"opnsense.api-key",
		"API key to use to connect to OPNsense API. This flag/ENV or OPN2OTEL_OPS_API_KEY_FILE (legacy alias OPS_API_KEY_FILE) may be set.",
	).Default("").Envar("OPN2OTEL_OPS_API_KEY").String()
	opnsenseAPISecret = kingpin.Flag(
		"opnsense.api-secret",
		"API secret to use to connect to OPNsense API. This flag/ENV or OPN2OTEL_OPS_API_SECRET_FILE (legacy alias OPS_API_SECRET_FILE) may be set.",
	).Default("").Envar("OPN2OTEL_OPS_API_SECRET").String()
	opnsenseInsecure = kingpin.Flag(
		"opnsense.insecure",
		"Disable TLS certificate verification",
	).Envar("OPN2OTEL_OPS_INSECURE").Default("false").Bool()
	opnsenseTimeout = kingpin.Flag(
		"opnsense.timeout",
		"Per-request HTTP timeout for calls to the OPNsense API. Transport timeouts are not retried. Firmware info (core/firmware/info) uses a request-local 60s floor, preserving longer configured timeouts without changing other endpoints. Other retryable failures may consume multiple attempts; backoff and concurrency-slot queue waits add to elapsed time. Caller deadlines, including the poll deadline, remain authoritative even when shorter than the firmware info floor. Prometheus scrape_timeout applies only to replaying /metrics.",
	).Envar("OPN2OTEL_OPS_TIMEOUT").Default("15s").Duration()
	opnsenseMaxRetries = kingpin.Flag(
		"opnsense.max-retries",
		"Maximum attempts for retryable OPNsense API failures (non-timeout transport errors and GET gateway errors). Transport timeouts are not retried. Retry backoff and concurrency-slot queue waits add to elapsed time; caller deadlines may end the sequence sooner.",
	).Envar("OPN2OTEL_OPS_MAX_RETRIES").Default("3").Int()
	opnsenseMaxConcurrentRequests = kingpin.Flag(
		"opnsense.max-concurrent-requests",
		"Maximum number of background OPNsense API requests in flight across all scheduled collector polls, including nested sub-requests. Bounds the simultaneous PHP/configd load on the firewall: lower it (e.g. 4-8) to protect a low-power appliance at the cost of queued or longer polls; raise it to let more independent polls progress concurrently on capable hardware. At most 8 collector polls run at once regardless of this value. It does not affect /metrics replay. Must be >= 1.",
	).Envar("OPN2OTEL_OPS_MAX_CONCURRENT_REQUESTS").Default("16").Int()
)

// ReadFirstLine opens a file and reads its first line.
// It returns the first line as a string and any error encountered.
func getLineFromFile(filePath string) (string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return "", err // Return an empty string and the error
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	if scanner.Scan() {
		return strings.TrimSpace(scanner.Text()), nil
	}

	if err := scanner.Err(); err != nil {
		return "", err
	}

	return "", nil
}

// opsAPISecret / opsAPIKey resolve the OPS API credentials through the shared
// resolveSecret helper, which guards against a set-but-empty *_FILE env var (a common
// templated-blank pattern) by falling back to the flag/env value instead of trying to
// open ""; the three secret families (OPS key/secret, Pyroscope/OTLP) thus share one
// precedence. A missing value is enforced later by OPNSenseConfig.Validate (#109).
func opsAPISecret() (string, error) {
	return ResolveOPSAPISecret(*opnsenseAPISecret)
}

func opsAPIKey() (string, error) {
	return ResolveOPSAPIKey(*opnsenseAPIKey)
}

// ResolveOPSAPIKey resolves the OPNsense API key from OPN2OTEL_OPS_API_KEY_FILE
// / OPS_API_KEY_FILE (first set-and-non-empty file wins), falling back to flagValue. It is
// exported so other entrypoints — notably cmd/apicapture via `just capture` — resolve
// file-based secrets identically to the exporter itself (#157).
func ResolveOPSAPIKey(flagValue string) (string, error) {
	return resolveSecretMulti(flagValue,
		"OPN2OTEL_OPS_API_KEY_FILE", "OPS_API_KEY_FILE")
}

// ResolveOPSAPISecret resolves the OPNsense API secret from
// OPN2OTEL_OPS_API_SECRET_FILE / OPS_API_SECRET_FILE, falling back to flagValue.
// See ResolveOPSAPIKey.
func ResolveOPSAPISecret(flagValue string) (string, error) {
	return resolveSecretMulti(flagValue,
		"OPN2OTEL_OPS_API_SECRET_FILE", "OPS_API_SECRET_FILE")
}

// OPNSenseConfig holds the configuration for the OPNsense API.
type OPNSenseConfig struct {
	Protocol  string
	Host      string
	APIKey    string
	APISecret string
	Insecure  bool
	// Timeout is the per-request HTTP timeout; zero means the client default (15s).
	Timeout time.Duration
	// MaxRetries is the attempt count for a failed request; <=0 means the client
	// default (3).
	MaxRetries int
	// MaxConcurrentRequests caps upstream API requests in flight across scheduled
	// collector polls (including nested fan-out). Must be >= 1; validated in Validate.
	MaxConcurrentRequests int
}

func (c *OPNSenseConfig) validateFields(skipAPIKey, skipAPISecret bool) []error {
	var errs []error
	if c.Protocol != "http" && c.Protocol != "https" {
		errs = append(errs, errors.New("--opnsense.protocol (OPN2OTEL_OPS_PROTOCOL): protocol must be one of: [http, https]"))
	}
	if c.Host == "" {
		errs = append(errs, errors.New("--opnsense.address (OPN2OTEL_OPS_API): address must be set"))
	}
	if !skipAPIKey && c.APIKey == "" {
		errs = append(errs, errors.New("--opnsense.api-key (OPN2OTEL_OPS_API_KEY / OPN2OTEL_OPS_API_KEY_FILE): api-key must be set"))
	}
	if !skipAPISecret && c.APISecret == "" {
		errs = append(errs, errors.New("--opnsense.api-secret (OPN2OTEL_OPS_API_SECRET / OPN2OTEL_OPS_API_SECRET_FILE): api-secret must be set"))
	}
	if c.MaxConcurrentRequests < 1 {
		errs = append(errs, fmt.Errorf("--opnsense.max-concurrent-requests (OPN2OTEL_OPS_MAX_CONCURRENT_REQUESTS) must be >= 1, got %d", c.MaxConcurrentRequests))
	}
	return errs
}

// Validate checks if the configuration is valid, reporting all missing or
// invalid fields together.
func (c *OPNSenseConfig) Validate() error {
	return errors.Join(c.validateFields(false, false)...)
}

func OPNSense() (*OPNSenseConfig, error) {
	var errs []error
	apiKey, keyErr := opsAPIKey()
	if keyErr != nil {
		errs = append(errs, fmt.Errorf("--opnsense.api-key (OPN2OTEL_OPS_API_KEY): %w", keyErr))
	}
	apiSecret, secretErr := opsAPISecret()
	if secretErr != nil {
		errs = append(errs, fmt.Errorf("--opnsense.api-secret (OPN2OTEL_OPS_API_SECRET): %w", secretErr))
	}
	conf := &OPNSenseConfig{
		Protocol:   strings.TrimSpace(*opnsenseProtocol),
		Host:       strings.TrimSpace(*opnsenseAPI),
		APIKey:     apiKey,
		APISecret:  apiSecret,
		Insecure:   *opnsenseInsecure,
		Timeout:    *opnsenseTimeout,
		MaxRetries: *opnsenseMaxRetries,

		MaxConcurrentRequests: *opnsenseMaxConcurrentRequests,
	}

	errs = append(errs, conf.validateFields(keyErr != nil, secretErr != nil)...)
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	return conf, nil
}
