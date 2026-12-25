package repotest_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rknightion/opnsense2otel/v6/internal/repotest"
	"go.yaml.in/yaml/v2"
)

type workflowConcurrency struct {
	Group            string `yaml:"group"`
	CancelInProgress any    `yaml:"cancel-in-progress"`
}

type concurrencyJob struct {
	Concurrency workflowConcurrency `yaml:"concurrency"`
}

type concurrencyWorkflow struct {
	Concurrency workflowConcurrency       `yaml:"concurrency"`
	Jobs        map[string]concurrencyJob `yaml:"jobs"`
}

func readWorkflowConcurrency(t *testing.T, root, relPath string) concurrencyWorkflow {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, relPath))
	if err != nil {
		t.Fatalf("read %s: %v", relPath, err)
	}
	var wf concurrencyWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse %s: %v", relPath, err)
	}
	return wf
}

func isStaticNonCancelling(c workflowConcurrency) bool {
	if c.CancelInProgress == nil {
		return true
	}
	b, ok := c.CancelInProgress.(bool)
	return ok && !b
}

// TestGeoIPRefreshAndReleasePleaseShareConcurrencyGroup guards against :main
// image publish races between geoip-refresh.yml and release-please.yml without
// introducing a caller-callee deadlock through publish.yml.
func TestGeoIPRefreshAndReleasePleaseShareConcurrencyGroup(t *testing.T) {
	root, err := repotest.Root()
	if err != nil {
		t.Fatal(err)
	}

	geoip := readWorkflowConcurrency(t, root, ".github/workflows/geoip-refresh.yml")
	releasePlease := readWorkflowConcurrency(t, root, ".github/workflows/release-please.yml")
	publish := readWorkflowConcurrency(t, root, ".github/workflows/publish.yml")

	if releasePlease.Concurrency.Group == "" {
		t.Fatal(".github/workflows/release-please.yml has no workflow-level concurrency group")
	}
	if strings.Contains(releasePlease.Concurrency.Group, "${{") {
		t.Errorf(".github/workflows/release-please.yml concurrency group %q must be a static string without GitHub Actions expressions", releasePlease.Concurrency.Group)
	}
	if !isStaticNonCancelling(releasePlease.Concurrency) {
		t.Errorf(".github/workflows/release-please.yml must not cancel in progress (got cancel-in-progress=%v)", releasePlease.Concurrency.CancelInProgress)
	}

	if geoip.Concurrency.Group == "" {
		t.Errorf(".github/workflows/geoip-refresh.yml has no workflow-level concurrency group; must share %q with release-please.yml", releasePlease.Concurrency.Group)
	} else if geoip.Concurrency.Group != releasePlease.Concurrency.Group {
		t.Errorf(".github/workflows/geoip-refresh.yml concurrency group = %q, want %q (shared with release-please.yml)", geoip.Concurrency.Group, releasePlease.Concurrency.Group)
	}
	if !isStaticNonCancelling(geoip.Concurrency) {
		t.Errorf(".github/workflows/geoip-refresh.yml must not cancel in progress (got cancel-in-progress=%v)", geoip.Concurrency.CancelInProgress)
	}

	for name, job := range geoip.Jobs {
		if job.Concurrency.Group == geoip.Concurrency.Group && geoip.Concurrency.Group != "" {
			t.Errorf("geoip-refresh.yml job %s reuses workflow concurrency group %q (deadlock risk)", name, job.Concurrency.Group)
		}
	}
	for name, job := range releasePlease.Jobs {
		if job.Concurrency.Group == releasePlease.Concurrency.Group && releasePlease.Concurrency.Group != "" {
			t.Errorf("release-please.yml job %s reuses workflow concurrency group %q (deadlock risk)", name, job.Concurrency.Group)
		}
	}

	if publish.Concurrency.Group != "" {
		t.Errorf(".github/workflows/publish.yml declares workflow-level concurrency group %q; reusable must not hold a group that blocks on its caller", publish.Concurrency.Group)
	}
	for name, job := range publish.Jobs {
		if job.Concurrency.Group != "" {
			t.Errorf(".github/workflows/publish.yml job %s declares concurrency group %q; reusable must not hold a group that blocks on its caller", name, job.Concurrency.Group)
		}
	}
}
