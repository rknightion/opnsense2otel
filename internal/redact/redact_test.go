package redact

import (
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestURL(t *testing.T) {
	credentialURL := url.URL{
		Scheme: "https", Host: "service.example", Path: "/path",
		User: url.UserPassword("user", "pass"), RawQuery: "token=sample&x=1",
	}
	cases := map[string]string{
		credentialURL.String():                              "https://%5BREDACTED%5D@service.example/path?token=%5BREDACTED%5D&x=1",
		"https://service.example/a%2Fb?z=1&x=hello%20world": "https://service.example/a%2Fb?z=1&x=hello%20world",
		"relative?token=sample":                             "relative?token=sample",
	}
	for input, want := range cases {
		if got := URL(input); got != want {
			t.Errorf("URL(%q) = %q, want %q", input, got, want)
		}
	}
}

// TestSensitiveKeyMatchesUpstreamSecretFields checks the matcher against the
// secret field names upstream models declare. The fixture's header says how to
// refresh it.
func TestSensitiveKeyMatchesUpstreamSecretFields(t *testing.T) {
	data, err := os.ReadFile("testdata/upstream_secret_fields.txt")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	names := 0
	for _, line := range strings.Split(string(data), "\n") {
		name := strings.TrimSpace(line)
		if name == "" || strings.HasPrefix(name, "#") {
			continue
		}
		names++
		if !SensitiveKey(name) {
			t.Errorf("SensitiveKey(%q) = false for an upstream secret field", name)
		}
	}
	if names == 0 {
		t.Fatal("fixture lists no field names")
	}
}
