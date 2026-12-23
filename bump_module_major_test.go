package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestBumpModuleMajorKeepsReleaseHistory runs the bump script on a scratch
// repository: live references move to the new major, while the changelog and the
// upgrade notes keep the paths past releases were published under.
func TestBumpModuleMajorKeepsReleaseHistory(t *testing.T) {
	const base = "github.com/rknightion/opnsense2otel/v"
	script, err := os.ReadFile("scripts/bump-module-major.sh")
	if err != nil {
		t.Fatalf("read script: %v", err)
	}
	history := "`" + base + "5` becomes `" + base + "6`\n"
	repo, bin := t.TempDir(), t.TempDir()
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	write(filepath.Join(repo, "scripts", "bump-module-major.sh"), string(script), 0o755)
	write(filepath.Join(repo, "go.mod"), "module "+base+"6\n", 0o644)
	write(filepath.Join(repo, "docs", "upgrading.md"), history, 0o644)
	write(filepath.Join(repo, "CHANGELOG.md"), history, 0o644)
	// The script tidies and vendors afterwards; neither is under test.
	write(filepath.Join(bin, "go"), "#!/bin/sh\nexit 0\n", 0o755)

	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = repo
		// A clean environment, so that a hook's GIT_DIR cannot point git at the real repository.
		cmd.Env = []string{
			"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"HOME=" + bin, "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	run("git", "init", "-q")
	run("git", "add", "-A")
	run("bash", "scripts/bump-module-major.sh", "7")

	for path, want := range map[string]string{
		"go.mod":            "module " + base + "7\n",
		"docs/upgrading.md": history,
		"CHANGELOG.md":      history,
	} {
		got, err := os.ReadFile(filepath.Join(repo, path))
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if string(got) != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
}
