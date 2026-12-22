package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestDevicePFStatesStartup crosses the actual flag, scheduler and console
// boundaries. Wait for the first poll to finish before priming the Devices cache.
func TestDevicePFStatesStartup(t *testing.T) {
	if args := os.Getenv("DEVICE_PF_STARTUP_ARGS"); args != "" {
		os.Args = append([]string{os.Args[0]}, strings.Split(args, "\n")...)
		main()
		return
	}
	for _, tc := range []struct {
		name   string
		optIn  bool
		status int
	}{
		{"default private", false, http.StatusOK},
		{"enabled", true, http.StatusOK},
		{"denied", true, http.StatusForbidden},
		{"unsupported", true, http.StatusNotFound},
		{"deadline", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			var hits atomic.Int32
			listed := netip.IPv6Loopback()
			peer := listed.Next()
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/diagnostics/firewall/query_pf_top":
					hits.Add(1)
					switch tc.status {
					case 0:
						_, _ = io.Copy(io.Discard, r.Body)
						select {
						case <-r.Context().Done():
						case <-ctx.Done():
						}
					case http.StatusOK:
						_, _ = fmt.Fprintf(w, `{"rows":[{"src_addr":%[1]q,"dst_addr":%[1]q},{"src_addr":%[2]q,"gw_addr":%[1]q}]}`, listed.String(), peer.String())
					default:
						w.WriteHeader(tc.status)
					}
				case "/api/diagnostics/firewall/query_pf_top_summary":
					t.Error("unexpected PF summary request")
					http.NotFound(w, r)
				case "/api/diagnostics/interface/search_arp":
					_, _ = fmt.Fprintf(w, `{"rows":[{"ip":%q,"hostname":"listed"}],"total":1}`, listed.String())
				default:
					_, _ = io.WriteString(w, `{}`)
				}
			}))
			defer api.Close()
			args := []string{"--opnsense.protocol=http", "--opnsense.address=" + strings.TrimPrefix(api.URL, "http://"),
				"--opnsense.api-key=synthetic", "--opnsense.api-secret=synthetic", "--log.format=json", "--opnsense.timeout=2s",
				"--web.listen-address=localhost:0", "--web.ui-enabled", "--exporter.enable-pftop"}
			if tc.optIn {
				args = append(args, "--web.ui-device-pf-states")
			}
			base := startDevicesExporter(t, ctx, args)
			get := func(route string) string {
				t.Helper()
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+route, nil)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				if err != nil || resp.StatusCode != http.StatusOK {
					t.Fatalf("%s: %s, %v", route, resp.Status, err)
				}
				return string(body)
			}
			ticker := time.NewTicker(150 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					t.Fatal("no scheduled PF poll")
				case <-ticker.C:
				}
				metrics := get("/metrics?collect[]=pftop")
				if strings.Contains(metrics, `opnsense_exporter_scrape_collector_success{io_m7kni_exporter_collector_name="pftop"`) {
					break
				}
			}
			if hits.Load() != 1 {
				t.Fatalf("scheduled PF requests = %d, want one", hits.Load())
			}
			page := get("/")
			if !strings.Contains(page, `id="devBody"`) || strings.Contains(page, `id="devPF"`) != tc.optIn {
				t.Fatal("unexpected PF visibility on Devices tab")
			}
			for range 2 {
				body := get("/api/devices.json")
				var v struct {
					Error  string
					Report struct {
						Devices []struct {
							IP, Hostname string
							PFStates     *int
						}
					}
				}
				if err := json.Unmarshal([]byte(body), &v); err != nil {
					t.Fatal(err)
				}
				rows := v.Report.Devices
				if v.Error != "" || len(rows) != 1 || rows[0].IP != listed.String() || rows[0].Hostname != "listed" || strings.Contains(body, peer.String()) {
					t.Fatalf("unexpected inventory: %s", body)
				}
				if tc.optIn && tc.status == http.StatusOK {
					if rows[0].PFStates == nil || *rows[0].PFStates != 2 {
						t.Fatalf("expected two participating states: %s", body)
					}
				} else if strings.Contains(body, "PFState") {
					t.Fatalf("unexpected PF data: %s", body)
				}
				if hits.Load() != 1 {
					t.Fatalf("Devices triggered extra PF request: %d", hits.Load())
				}
			}
		})
	}
}

func startDevicesExporter(t *testing.T, ctx context.Context, args []string) string {
	t.Helper()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDevicePFStatesStartup$")
	cmd.Env = []string{"DEVICE_PF_STARTUP_ARGS=" + strings.Join(args, "\n"), "HOME=" + t.TempDir()}
	pipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	scanner := bufio.NewScanner(pipe)
	var logs strings.Builder
	for scanner.Scan() {
		logs.WriteString(scanner.Text() + "\n")
		var event struct{ Msg, Address string }
		if json.Unmarshal(scanner.Bytes(), &event) == nil && event.Msg == "Listening on" && event.Address != "" {
			go func() { _, _ = io.Copy(io.Discard, pipe) }()
			return "http://" + event.Address
		}
	}
	t.Fatalf("exporter failed to listen: %v\n%s", scanner.Err(), logs.String())
	return ""
}
