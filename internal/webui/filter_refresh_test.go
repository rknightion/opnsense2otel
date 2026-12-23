package webui

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestTableFiltersSurviveRefresh(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil && os.Getenv("CI") == "" {
		t.Skip("Node.js is needed to execute the rendered console script")
	}
	var page bytes.Buffer
	if err := renderPage(&page, view{RefreshMs: 1234}); err != nil {
		t.Fatalf("render console: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "testdata/filter_refresh.cjs")
	cmd.Stdin = &page
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("console filter regression: %v\n%s", err, out)
	}
}
