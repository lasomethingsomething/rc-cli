package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtensionScaffoldThenValidate(t *testing.T) {
	dir := t.TempDir()
	code, out, errOut := invoke(t, "extension", "scaffold", "--namespace", "acme", "--name", "widgets", "--dir", dir)
	if code != 0 {
		t.Fatalf("scaffold: code=%d out=%q errOut=%q", code, out, errOut)
	}
	target := filepath.Join(dir, "acme", "widgets")
	definition := filepath.Join(target, "releases", "0.1.0", "runtimeconditions.extension.yaml")
	data, err := os.ReadFile(definition)
	if err != nil {
		t.Fatalf("read scaffolded definition: %v", err)
	}
	for _, want := range []string{
		"id: https://runtimeconditions.io/extensions/acme/widgets/0.1.0/runtimeconditions.extension.yaml",
		"version: 0.1.0",
		"- name: acme.widgets",
		"- name: service",
	} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("scaffolded definition missing %q:\n%s", want, data)
		}
	}
	if _, err := os.Stat(filepath.Join(target, "examples", "example-profile.yaml")); err != nil {
		t.Fatalf("example profile missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "README.md")); err != nil {
		t.Fatalf("README missing: %v", err)
	}

	code, out, errOut = invoke(t, "extension", "validate", target)
	if code != 0 {
		t.Fatalf("scaffolded extension should validate: code=%d out=%q errOut=%q", code, out, errOut)
	}
	if !strings.Contains(out, "acme/widgets@0.1.0: valid") {
		t.Fatalf("expected valid status for scaffolded extension, got:\n%s", out)
	}
	if !strings.Contains(out, "1 valid, 0 invalid (1 extensions)") {
		t.Fatalf("expected cumulative total, got:\n%s", out)
	}
}

func TestExtensionScaffoldCustomInterfaceTypes(t *testing.T) {
	dir := t.TempDir()
	code, _, errOut := invoke(t, "extension", "scaffold", "--namespace", "acme", "--name", "widgets", "--dir", dir, "--interface-types", "http,key_value")
	if code != 0 {
		t.Fatalf("scaffold: code=%d errOut=%q", code, errOut)
	}
	target := filepath.Join(dir, "acme", "widgets")
	data, err := os.ReadFile(filepath.Join(target, "releases", "0.1.0", "runtimeconditions.extension.yaml"))
	if err != nil {
		t.Fatalf("read scaffolded definition: %v", err)
	}
	for _, want := range []string{
		"  interfaceTypes:\n  - name: http\n    targetKind: acme.widgets\n  - name: key_value\n    targetKind: acme.widgets\n",
		"appliesToInterfaceTypes:\n    - http",
		"targetType: http",
	} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("scaffolded definition missing %q:\n%s", want, data)
		}
	}
	example, err := os.ReadFile(filepath.Join(target, "examples", "example-profile.yaml"))
	if err != nil {
		t.Fatalf("read example profile: %v", err)
	}
	if !strings.Contains(string(example), "type: http") {
		t.Fatalf("example profile should use the first interface type, got:\n%s", example)
	}
	code, out, errOut := invoke(t, "extension", "validate", target)
	if code != 0 {
		t.Fatalf("scaffolded extension should validate: code=%d out=%q errOut=%q", code, out, errOut)
	}
	if !strings.Contains(out, "acme/widgets@0.1.0: valid") {
		t.Fatalf("expected valid status, got:\n%s", out)
	}
}

func TestExtensionScaffoldInterfaceTypesRejected(t *testing.T) {
	for _, tc := range []struct {
		flag string
		want string
	}{
		{"a,b,c,d", "at most 3 interface types"},
		{"http,http", "duplicate interface type"},
		{"Bad Name", "interface type"},
	} {
		code, _, errOut := invoke(t, "extension", "scaffold", "--namespace", "acme", "--name", "widgets", "--dir", t.TempDir(), "--interface-types", tc.flag)
		if code != 2 || !strings.Contains(errOut, tc.want) {
			t.Fatalf("flag %q: code=%d errOut=%q, want code 2 containing %q", tc.flag, code, errOut, tc.want)
		}
	}
}

func TestWizardExtensionTaskInterfaceTypes(t *testing.T) {
	dir := t.TempDir()
	code, out, errOut := invoke(t, "wizard", "--task", "extension", "--namespace", "acme", "--name", "widgets", "--dir", dir, "--interface-types", "api,grpc")
	if code != 0 {
		t.Fatalf("code=%d out=%q errOut=%q", code, out, errOut)
	}
	if !strings.Contains(out, "interface types: api, grpc") {
		t.Fatalf("output missing interface types summary:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(dir, "acme", "widgets", "releases", "0.1.0", "runtimeconditions.extension.yaml"))
	if err != nil {
		t.Fatalf("read scaffolded definition: %v", err)
	}
	for _, want := range []string{"- name: api\n    targetKind: acme.widgets", "- name: grpc\n    targetKind: acme.widgets", "targetType: api"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("scaffolded definition missing %q:\n%s", want, data)
		}
	}
}

func TestExtensionScaffoldRefusesExisting(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "acme", "widgets"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := invoke(t, "extension", "scaffold", "--namespace", "acme", "--name", "widgets", "--dir", dir)
	if code == 0 || !strings.Contains(errOut, "already exists") {
		t.Fatalf("code=%d errOut=%q", code, errOut)
	}
}

func TestExtensionScaffoldRejectsBadSlug(t *testing.T) {
	code, _, errOut := invoke(t, "extension", "scaffold", "--namespace", "Acme", "--name", "widgets", "--dir", t.TempDir())
	if code != 2 || !strings.Contains(errOut, "namespace") {
		t.Fatalf("code=%d errOut=%q", code, errOut)
	}
}

func TestExtensionScaffoldRequiresFlagsWhenNotInteractive(t *testing.T) {
	code, _, errOut := invoke(t, "extension", "scaffold", "--dir", t.TempDir())
	if code != 2 || !strings.Contains(errOut, "required when not running interactively") {
		t.Fatalf("code=%d errOut=%q", code, errOut)
	}
}

func TestExtensionValidateReportsInvalid(t *testing.T) {
	root := t.TempDir()
	code, _, errOut := invoke(t, "extension", "scaffold", "--namespace", "acme", "--name", "widgets", "--dir", root)
	if code != 0 {
		t.Fatalf("scaffold good extension: %s", errOut)
	}
	badDir := filepath.Join(root, "acme", "broken", "releases", "0.1.0")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bad := `apiVersion: runtimeconditions.io/v1alpha1
kind: RuntimeConditionsExtensionDefinition
metadata:
  id: https://runtimeconditions.io/extensions/acme/broken/0.1.0/runtimeconditions.extension.yaml
  version: 0.1.0
spec:
  kinds:
  - name: other.thing
`
	if err := os.WriteFile(filepath.Join(badDir, "runtimeconditions.extension.yaml"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := invoke(t, "extension", "validate", root)
	if code == 0 {
		t.Fatalf("expected non-zero exit, got out:\n%s", out)
	}
	for _, want := range []string{
		"acme/widgets@0.1.0: valid",
		"acme/broken@0.1.0: invalid",
		"kind other.thing is not namespaced under acme.",
		"1 valid, 1 invalid (2 extensions)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestExtensionValidateJSON(t *testing.T) {
	dir := t.TempDir()
	code, _, errOut := invoke(t, "extension", "scaffold", "--namespace", "acme", "--name", "widgets", "--dir", dir)
	if code != 0 {
		t.Fatalf("scaffold: %s", errOut)
	}
	code, out, errOut := invoke(t, "extension", "validate", filepath.Join(dir, "acme", "widgets"), "--output", "json")
	if code != 0 {
		t.Fatalf("code=%d out=%q errOut=%q", code, out, errOut)
	}
	if !strings.Contains(out, `"valid": 1`) || !strings.Contains(out, `"invalid": 0`) || !strings.Contains(out, "acme/widgets@0.1.0") {
		t.Fatalf("unexpected json output:\n%s", out)
	}
}

func TestWizardExtensionTask(t *testing.T) {
	dir := t.TempDir()
	code, out, errOut := invoke(t, "wizard", "--task", "extension", "--namespace", "acme", "--name", "widgets", "--dir", dir)
	if code != 0 {
		t.Fatalf("code=%d out=%q errOut=%q", code, out, errOut)
	}
	for _, want := range []string{
		"task: extension",
		"Stage 1 done: extension scaffolded at",
		"acme/widgets@0.1.0: valid",
		"Stage 2 done",
		"Stage 3 (bindings):",
		"skipped",
		"catalog/acme/widgets",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "acme", "widgets", "releases", "0.1.0", "runtimeconditions.extension.yaml")); err != nil {
		t.Fatalf("scaffolded definition missing: %v", err)
	}
}

func TestWizardUnknownTask(t *testing.T) {
	code, _, errOut := invoke(t, "wizard", "--task", "bogus")
	if code != 2 || !strings.Contains(errOut, "bogus") {
		t.Fatalf("code=%d errOut=%q", code, errOut)
	}
}
