package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// buildTestBinary builds the real rc binary with the approved core schema
// stamped into both ldflags variables, the same way scripts/build.go stamps a
// release. The schema is fetched from the spec release and verified against
// the pinned digest, so the test uses the real schema the bindings expect.
func buildTestBinary(t *testing.T) string {
	t.Helper()
	client := &http.Client{Timeout: 60 * time.Second}
	response, err := client.Get("https://github.com/runtimeconditions/spec/releases/download/v0.4.0/runtimeconditions.profile.schema.yaml")
	if err != nil {
		t.Fatalf("fetch core schema: %v", err)
	}
	defer response.Body.Close()
	schema, err := io.ReadAll(io.LimitReader(response.Body, 64*1024*1024+1))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(schema)) != "96d430c7936fcf7334aa9613f63bb306592e07cf56fe4154af57933d2c1480e6" {
		t.Fatal("core schema checksum mismatch")
	}
	encoded := base64.StdEncoding.EncodeToString(schema)
	ldflags := "-X github.com/runtimeconditions/go-rc-profiler/extensioncheck.installedCoreSchemaBase64=" + encoded +
		" -X github.com/runtimeconditions/rc-cli/internal/validate.coreSchemaBase64=" + encoded
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "rc")
	cmd := exec.Command("go", "build", "-ldflags", ldflags, "-o", bin, "./cmd/rc")
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build test binary: %v\n%s", err, out)
	}
	return bin
}

// writeGoFixture writes a minimal Go module that declares one cache Condition
// via the published common bindings, so the real Go profiler has a module to
// analyze. It imports only common v0.3.0: the env v0.3.0 manifest pins a wrong
// SHA-256 for common (rc-cli#23), so env cannot be profiled yet.
func writeGoFixture(t *testing.T, dst string) {
	t.Helper()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"go.mod": "module example.com/wize2e\n\ngo 1.25.0\n\nrequire runtimeconditions.io/x/rc/common v0.3.0\n",
		"go.sum": "runtimeconditions.io/x/rc/common v0.3.0 h1:mTeyDoHgLJBJFScmKOT29fS4grS32qqKG1nvLLHHrUA=\n" +
			"runtimeconditions.io/x/rc/common v0.3.0/go.mod h1:beMZgGrxl34T/+xl7iJjBfDbn0jCny+M9bkVSvh81yY=\n",
		"main.go": `package main

import "runtimeconditions.io/x/rc/common"

func declaration() {
	_ = common.Cache(common.KeyValue{Engine: &[]common.KeyValueEngine{common.KeyValueEngineRedis}[0]})
}

func main() { declaration() }
`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dst, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// stubDevBinder writes a fake rc-demos dev binder that records the PROFILE
// it was invoked with.
func stubDevBinder(t *testing.T, workDir string) {
	t.Helper()
	script := filepath.Join(workDir, "rc-demos", "portable-profile", "scripts", "run-dev.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "#!/bin/sh\necho \"bound PROFILE=$PROFILE\"\n"
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestWizardEndToEndLocalRun builds the real rc binary and drives the whole
// workload track with it, from a relative --dir in a scratch directory: the
// exact shape that produced regressions when run by hand. The validate stage
// downloads the extension definitions, so this test needs the network.
func TestWizardEndToEndLocalRun(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end wizard run needs the Go toolchain, module cache, and network")
	}
	work := t.TempDir()
	writeGoFixture(t, filepath.Join(work, "wizapp"))
	stubDevBinder(t, filepath.Join(work, "wizapp"))
	bin := buildTestBinary(t)

	cmd := exec.Command(bin, "wizard", "--language", "go", "--dir", "wizapp", "--out", "profile.yaml", "--next", "local")
	cmd.Dir = work
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("wizard exited %v\nstdout:\n%s\nstderr:\n%s", err, out.String(), errOut.String())
	}
	got := out.String()
	profileAbs := filepath.Join(work, "profile.yaml")
	for _, want := range []string{
		"Stage 2 done: Profile written to " + profileAbs,
		"Stage 3 done",
		"added default env configuration to 1 condition(s)",
		"bound PROFILE=" + profileAbs,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("output missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "not running it") {
		t.Fatalf("a repairable Profile must not be skipped:\n%s", got)
	}
	data, err := os.ReadFile(profileAbs)
	if err != nil {
		t.Fatalf("profile not written: %v", err)
	}
	if !strings.Contains(string(data), "configuration:") || !strings.Contains(string(data), "env-configuration:v1alpha2") {
		t.Fatalf("generated Profile should be repaired in place:\n%s", data)
	}
}

// TestRunDevBinderPropagatesChildExitCode checks that a failing binder script
// surfaces as the child's own exit code, not a wrapped "exit status" error.
func TestRunDevBinderPropagatesChildExitCode(t *testing.T) {
	work := t.TempDir()
	script := filepath.Join(work, "rc-demos", "portable-profile", "scripts", "run-dev.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho binder-failed >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	command, err := buildDevBinderCommand(work, "p.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	err = runDevBinderCommand(command, &out, &errOut)
	var exit processExit
	if !errors.As(err, &exit) || exit.code != 3 {
		t.Fatalf("expected processExit{3}, got %v", err)
	}
	if !strings.Contains(errOut.String(), "binder-failed") {
		t.Fatalf("child stderr lost, got %q", errOut.String())
	}
}

// TestWizardEndToEndMissingModuleRoot checks the one-line go.mod error from a
// relative directory.
func TestWizardEndToEndMissingModuleRoot(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	code, out, errOut := invoke(t, "wizard", "--language", "go")
	if code != 1 {
		t.Fatalf("code=%d out=%q errOut=%q", code, out, errOut)
	}
	if !strings.Contains(errOut, `"." has no go.mod`) || strings.Contains(errOut, "Usage:") {
		t.Fatalf("expected one-line go.mod error without usage, got:\n%s", errOut)
	}
}

// TestWizardEndToEndExtensionTask runs the extension track with the real
// scaffold and the real extension validator.
func TestWizardEndToEndExtensionTask(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	code, out, errOut := invoke(t, "wizard", "--task", "extension", "--namespace", "acme", "--name", "widgets", "--dir", ".")
	if code != 0 {
		t.Fatalf("code=%d out=%q errOut=%q", code, out, errOut)
	}
	for _, want := range []string{"acme/widgets@0.1.0: valid", "Stage 2 done", "Wizard complete"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	def := filepath.Join(work, "acme", "widgets", "releases", "0.1.0", "runtimeconditions.extension.yaml")
	data, err := os.ReadFile(def)
	if err != nil {
		t.Fatalf("scaffolded definition missing: %v", err)
	}
	if !strings.Contains(string(data), "- name: acme.widgets") {
		t.Fatalf("scaffolded kind not namespaced:\n%s", data)
	}
}
