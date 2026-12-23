package logship

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rknightion/opnsense2otel/v6/internal/options"
)

func TestLogExporterClientPairFromEnvironment(t *testing.T) {
	for _, prefix := range []string{"OTEL_EXPORTER_OTLP_", "OTEL_EXPORTER_OTLP_LOGS_"} {
		t.Setenv(prefix+"CERTIFICATE", "")
		t.Setenv(prefix+"CLIENT_CERTIFICATE", "")
		t.Setenv(prefix+"CLIENT_KEY", "")
	}
	cfg := &options.OTLPConfig{Protocol: "http/protobuf"}
	if tc, err := buildLogTLSConfig(cfg); err != nil || tc != nil {
		t.Fatalf("absent pair: want default TLS, got config present=%t, err=%v", tc != nil, err)
	}

	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	for _, name := range []string{"OTEL_EXPORTER_OTLP_LOGS_CLIENT_KEY", "OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, filepath.Join(dir, "missing.pem"))
			exps, err := newLogExporters(t.Context(), cfg, 1)
			for _, exp := range exps {
				_ = exp.Shutdown(t.Context())
			}
			if err == nil || !strings.Contains(err.Error(), "configured together") {
				t.Fatalf("incomplete client pair: want pair validation before file access, got %v", err)
			}
		})
	}

	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE", certFile)
	t.Setenv("OTEL_EXPORTER_OTLP_CLIENT_KEY", filepath.Join(dir, "missing.pem"))
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_CLIENT_KEY", keyFile)
	tc, err := buildLogTLSConfig(cfg)
	if err != nil || tc == nil || len(tc.Certificates) != 1 {
		t.Fatalf("want general certificate with log-specific key, got err=%v", err)
	}
}
