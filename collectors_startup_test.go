package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestEnableAllAvailableStartupLogs(t *testing.T) {
	if args := os.Getenv("COLLECTORS_STARTUP_ARGS"); args != "" {
		os.Args = append([]string{os.Args[0]}, strings.Split(args, "\n")...)
		main()
		return
	}

	for _, tc := range []struct {
		name     string
		fallback bool
	}{{"resolved", false}, {"unanswered", true}} {
		t.Run(tc.name, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case tc.fallback:
					w.WriteHeader(http.StatusForbidden)
				case r.URL.Path == "/api/tor/service/circuits", r.URL.Path == "/api/smart/service/list":
					http.NotFound(w, r)
				default:
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{}`)
				}
			}))
			defer api.Close()

			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			args := []string{"--opnsense.protocol=http", "--opnsense.address=" + strings.TrimPrefix(api.URL, "http://"),
				"--opnsense.api-key=synthetic", "--opnsense.api-secret=synthetic", "--log.format=json",
				"--web.listen-address=localhost:0", "--exporter.enable-all-available",
				"--exporter.enable-smart", "--no-exporter.enable-vnstat"}
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEnableAllAvailableStartupLogs$")
			cmd.Env = []string{"COLLECTORS_STARTUP_ARGS=" + strings.Join(args, "\n"), "HOME=" + t.TempDir()}
			pipe, err := cmd.StderrPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()

			enabled := make(map[string]any)
			var resolved, budget, effective map[string]any
			var listening, warned bool
			var output strings.Builder
			scanner := bufio.NewScanner(pipe)
			for scanner.Scan() {
				output.WriteString(scanner.Text() + "\n")
				var event map[string]any
				if json.Unmarshal(scanner.Bytes(), &event) != nil {
					continue
				}
				switch event["msg"] {
				case "collector switch enabled by --exporter.enable-all-available":
					flag, _ := event["flag"].(string)
					enabled[flag] = event["collector"]
				case "resolved enable-all-available against probed feature availability":
					resolved = event
				case "--exporter.enable-all-available turned on several collectors at once; check --exporter.series-budget against the resulting series count":
					budget = event
				case "availability probe returned nothing; enabling every opt-in collector":
					warned = true
				case "effective config: Collectors":
					effective = event
				case "Listening on":
					listening = true
				}
				if listening {
					break
				}
			}
			if !listening {
				t.Fatalf("exporter failed to listen (context: %v, scan: %v):\n%s", ctx.Err(), scanner.Err(), output.String())
			}

			wantTor := "off"
			if tc.fallback {
				wantTor = "on"
			}
			if effective["Tor"] != wantTor || effective["SMART"] != "on" || effective["Vnstat"] != "off" {
				t.Errorf("effective Tor, SMART, Vnstat = %v, %v, %v; want %s, on, off", effective["Tor"], effective["SMART"], effective["Vnstat"], wantTor)
			}
			if tc.fallback {
				if enabled["--exporter.enable-tor"] != "tor" || !warned || resolved != nil {
					t.Error("unanswered probe must warn and report Tor enabled without a resolution summary")
				}
			} else {
				if _, ok := enabled["--exporter.enable-tor"]; ok {
					t.Error("startup reported absent Tor as automatically enabled")
				}
				if warned || resolved["left_off_plugin_absent"] != float64(1) || resolved["enabled"] != float64(len(enabled)) {
					t.Errorf("availability summary = %v, want %d enabled and one left off", resolved, len(enabled))
				}
			}
			if enabled["--exporter.enable-pftop"] != "pftop" {
				t.Error("startup did not report the unprobed PF top collector as automatically enabled")
			}
			for _, flag := range []string{"--exporter.enable-smart", "--exporter.enable-vnstat"} {
				if _, ok := enabled[flag]; ok {
					t.Errorf("startup reported explicitly set %s as automatically enabled", flag)
				}
			}
			if budget["enabled"] != float64(len(enabled)) {
				t.Errorf("budget reminder enabled = %v, want %d", budget["enabled"], len(enabled))
			}
		})
	}
}
