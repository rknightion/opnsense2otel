package geoip

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// redirectingDownloader answers download.maxmind.com with a 302 to location(suffix)
// and serves the archive or checksum from wherever that leads. It records every
// request that followed a redirect.
func redirectingDownloader(t *testing.T, location func(suffix string) string) (*Downloader, *[]*http.Request) {
	t.Helper()
	archive := buildArchive(t, "x/GeoLite2-Country.mmdb", []byte("database"))
	sum := sha256.Sum256(archive)
	followed := &[]*http.Request{}
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		suffix := r.URL.Query().Get("suffix")
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r}
		if r.Response == nil {
			resp.StatusCode = http.StatusFound
			resp.Header.Set("Location", location(suffix))
			resp.Body = http.NoBody
			return resp, nil
		}
		*followed = append(*followed, r)
		body := string(archive)
		if suffix == "tar.gz.sha256" {
			body = hex.EncodeToString(sum[:]) + "  GeoLite2-Country.tar.gz\n"
		}
		resp.Body = io.NopCloser(strings.NewReader(body))
		return resp, nil
	})
	return &Downloader{
		AccountID: "account", LicenseKey: "key", Dir: t.TempDir(),
		Client: &http.Client{Transport: transport},
	}, followed
}

func TestFetchFollowsTheDocumentedDeliveryRedirect(t *testing.T) {
	const host = "mm-prod-geoip-databases.a2649acb697e2c09b632799562c076f2.r2.cloudflarestorage.com"
	for name, origin := range map[string]string{
		"default port":  "https://" + host,
		"explicit port": "https://" + host + ":443",
	} {
		t.Run(name, func(t *testing.T) {
			d, followed := redirectingDownloader(t, func(suffix string) string {
				return origin + "/db?suffix=" + suffix
			})
			res, err := d.Fetch(t.Context(), "GeoLite2-Country")
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if !res.Updated || len(*followed) != 2 {
				t.Fatalf("Updated=%v, followed %d redirects, want true and 2", res.Updated, len(*followed))
			}
			for _, r := range *followed {
				if r.Header.Get("Authorization") != "" {
					t.Errorf("credentials sent to the delivery host for %s", r.URL.Path)
				}
			}
		})
	}
}

func TestFetchRefusesOtherRedirects(t *testing.T) {
	const host = "mm-prod-geoip-databases.a2649acb697e2c09b632799562c076f2.r2.cloudflarestorage.com"
	for name, origin := range map[string]string{
		"plain HTTP, same host":     "http://download.maxmind.com",
		"other port, same host":     "https://download.maxmind.com:8443",
		"subdomain":                 "https://cdn.download.maxmind.com",
		"plain HTTP, delivery host": "http://" + host,
		"other port, delivery host": "https://" + host + ":8443",
		"other bucket":              "https://other.r2.cloudflarestorage.com",
		"loopback":                  "http://127.0.0.1:8080",
	} {
		t.Run(name, func(t *testing.T) {
			d, followed := redirectingDownloader(t, func(suffix string) string {
				return origin + "/db?signature=presigned&suffix=" + suffix
			})
			_, err := d.Fetch(t.Context(), "GeoLite2-Country")
			if err == nil {
				t.Error("Fetch succeeded, want the redirect refused")
			} else if strings.Contains(err.Error(), "presigned") {
				t.Errorf("error repeats the redirect query string: %v", err)
			}
			for _, r := range *followed {
				t.Errorf("request sent to %s://%s (Authorization set: %v)",
					r.URL.Scheme, r.URL.Host, r.Header.Get("Authorization") != "")
			}
		})
	}
}
