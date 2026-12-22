package repotest_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rknightion/opnsense2otel/v6/internal/repotest"
	"go.yaml.in/yaml/v2"
)

func apiContractWorkflow(t *testing.T) enrichWorkflow {
	t.Helper()
	root, err := repotest.Root()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, ".github/workflows/api-contract.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf enrichWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	return wf
}

// runRefsStep runs the "Determine refs to check" script as the runner would, with a
// stub git that lists one stable branch, and returns what it wrote to GITHUB_OUTPUT.
func runRefsStep(t *testing.T, extraRefs string) (string, error) {
	t.Helper()
	var script string
	for _, step := range apiContractWorkflow(t).Jobs["contract"].Steps {
		if step.Name == "Determine refs to check" {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("no step determines the refs to check")
	}
	dir := t.TempDir()
	stub := "#!/bin/sh\nprintf 'abc\\trefs/heads/stable/26.1\\n'\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	// A file for an unexpanded glob to match.
	if err := os.WriteFile(filepath.Join(dir, "globbed"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "output")
	cmd := exec.CommandContext(t.Context(), "bash", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GITHUB_OUTPUT="+output, "EXTRA_REFS="+extraRefs)
	runErr := cmd.Run()
	written, err := os.ReadFile(output)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(written), runErr
}

func TestAPIContractRefsAreListedOnOneLine(t *testing.T) {
	for extra, want := range map[string]string{
		"":                       "list=master stable/26.1\n",
		"26.7.b1 26.1_4":         "list=master stable/26.1 26.7.b1 26.1_4\n",
		" 26.7\nstable/25.7\t ":  "list=master stable/26.1 26.7 stable/25.7\n",
		"feature/some-name 26.1": "list=master stable/26.1 feature/some-name 26.1\n",
	} {
		got, err := runRefsStep(t, extra)
		if err != nil || got != want {
			t.Errorf("extra_refs %q: output %q, error %v, want %q", extra, got, err, want)
		}
	}
}

func TestAPIContractRefusesMalformedRefs(t *testing.T) {
	for _, extra := range []string{
		"*", "-x", "a..b", "../x", "/x", "x/", "a//b", "a;b", "$(id)", "26.7\nname=value",
	} {
		got, err := runRefsStep(t, extra)
		if err == nil || got != "" {
			t.Errorf("extra_refs %q: output %q, error %v, want a failed step and no output", extra, got, err)
		}
	}
}

func TestAPIContractPullRequestsCannotWriteIssues(t *testing.T) {
	wf := apiContractWorkflow(t)
	if wf.Permissions["issues"] != "" {
		t.Error("the workflow grants an issues permission to every job")
	}
	writers := 0
	for name, job := range wf.Jobs {
		if job.Permissions["issues"] != "write" {
			continue
		}
		writers++
		if !strings.Contains(job.If, "github.event_name != 'pull_request'") {
			t.Errorf("job %s can write issues and runs on pull requests", name)
		}
		for _, step := range job.Steps {
			if strings.HasPrefix(step.Uses, "actions/checkout@") {
				t.Errorf("job %s can write issues and checks out the repository", name)
			}
		}
	}
	if writers != 1 {
		t.Errorf("%d jobs can write issues, want the one that reports drift", writers)
	}
}
