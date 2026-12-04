package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/runtimeconditions/extensions/tooling/extension-bindings/orchestrator"
	"github.com/runtimeconditions/rc-cli/internal/plugins"
	"github.com/runtimeconditions/rc-cli/internal/process"
)

func TestWizardNonInteractiveRequiresLanguage(t *testing.T) {
	code, out, errOut := invoke(t, "wizard")
	if code != 2 {
		t.Fatalf("code=%d out=%q errOut=%q", code, out, errOut)
	}
	if !strings.Contains(errOut, "--language") {
		t.Fatalf("expected --language hint in stderr, got %q", errOut)
	}
	if !strings.Contains(out, "Runtime Conditions workflow:") {
		t.Fatalf("expected stage list on stdout, got %q", out)
	}
}

func TestWizardUnknownLanguage(t *testing.T) {
	code, _, errOut := invoke(t, "wizard", "--language", "cobol")
	if code != 2 || !strings.Contains(errOut, "cobol") {
		t.Fatalf("code=%d errOut=%q", code, errOut)
	}
}

// testWizardRoot builds the root command with the wizard wired to fake
// dependencies, the same way testGoRoot swaps in a fake Go profiler API.
// unexpectedBindings fails tests that reach the bindings pipeline without meaning to.
var unexpectedBindings bindingExecution = func(context.Context, string, string, orchestrator.Options, io.Writer, io.Writer) error {
	return errors.New("bindings execution not expected in this test")
}

func testWizardRoot(deps Dependencies, api goProfilerAPI, validateAPI profileValidateAPI) (*cobra.Command, *bytes.Buffer, *bytes.Buffer) {
	return testWizardRootWithRunner(deps, api, validateAPI, func(string, io.Writer, io.Writer) error { return nil }, unexpectedBindings)
}

func testWizardRootWithRunner(deps Dependencies, api goProfilerAPI, validateAPI profileValidateAPI, runner devBinderRunner, bindings bindingExecution) (*cobra.Command, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	root := NewRootCommand(BuildInfo{}, IOStreams{Out: &out, ErrOut: &errOut})
	current, _, _ := root.Find([]string{"wizard"})
	root.RemoveCommand(current)
	root.AddCommand(newWizardCommand(deps, api, validateAPI, runner, bindings))
	return root, &out, &errOut
}

func fakeValidateAPI(err error) profileValidateAPI {
	return profileValidateAPI{
		Validate: func([]byte, []string) error { return err },
		Client:   &http.Client{},
	}
}

func TestWizardGenerateGo(t *testing.T) {
	project := testGoProject(t)
	profilePath := filepath.Join(t.TempDir(), "p.yaml")
	root, out, errOut := testWizardRoot(DefaultDependencies(), testGoAPI(), fakeValidateAPI(nil))
	root.SetArgs([]string{"wizard", "--language", "go", "--dir", project, "--out", profilePath})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v (stderr %q)", err, errOut.String())
	}
	data, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatalf("profile not written: %v", err)
	}
	if string(data) != "kind: RuntimeConditionsProfile\n" {
		t.Fatalf("unexpected profile content %q", data)
	}
	for _, want := range []string{"1. language", "2. generate", "3. validate", "4. next", "Stage 2 done", "Stage 3 done", profilePath} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
}

type wizardFakeRunner struct {
	lastSpec process.Spec
}

func (r *wizardFakeRunner) Run(_ context.Context, spec process.Spec) (int, error) {
	if len(spec.Args) == 2 && spec.Args[0] == "--version" && spec.Args[1] == "--json" {
		fmt.Fprint(spec.Stdout, `{"name":"fake","version":"v1.0.0","coreSchemas":["0.4.0"]}`)
		return 0, nil
	}
	r.lastSpec = spec
	// Emulate the add-on writing the profile to --out so the validate stage can read it.
	if len(spec.Args) > 0 && spec.Args[0] == "generate" {
		for i, arg := range spec.Args {
			if arg == "--out" && i+1 < len(spec.Args) {
				if err := os.WriteFile(spec.Args[i+1], []byte("kind: RuntimeConditionsProfile\n"), 0o644); err != nil {
					return 1, err
				}
			}
		}
	}
	return 0, nil
}

func TestWizardGenerateAddOnPassesArgsThrough(t *testing.T) {
	runner := &wizardFakeRunner{}
	deps := Dependencies{
		Finder: plugins.Finder{
			LookPath: func(string) (string, error) { return "/fake/rc-profiler-java", nil },
			Getenv:   func(string) string { return "" },
		},
		Runner: runner,
	}
	project := testGoProject(t)
	profilePath := filepath.Join(t.TempDir(), "p.yaml")
	root, out, errOut := testWizardRoot(deps, testGoAPI(), fakeValidateAPI(nil))
	root.SetArgs([]string{"wizard", "--language", "java", "--dir", project, "--out", profilePath})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v (stderr %q)", err, errOut.String())
	}
	wantArgs := []string{"generate", "--project", project, "--out", profilePath}
	if len(runner.lastSpec.Args) != len(wantArgs) {
		t.Fatalf("add-on args = %v, want %v", runner.lastSpec.Args, wantArgs)
	}
	for i := range wantArgs {
		if runner.lastSpec.Args[i] != wantArgs[i] {
			t.Fatalf("add-on args = %v, want %v", runner.lastSpec.Args, wantArgs)
		}
	}
	if !strings.Contains(out.String(), "Stage 2 done") {
		t.Fatalf("output missing stage completion:\n%s", out.String())
	}
}

func TestWizardNextStepsDefaultListsAll(t *testing.T) {
	project := testGoProject(t)
	profilePath := filepath.Join(t.TempDir(), "p.yaml")
	root, out, _ := testWizardRoot(DefaultDependencies(), testGoAPI(), fakeValidateAPI(nil))
	root.SetArgs([]string{"wizard", "--language", "go", "--dir", project, "--out", profilePath})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	for _, want := range []string{"Stage 4", "- local:", "- kratix:", "- docs:", "--next"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
}

func TestWizardNextStepCommands(t *testing.T) {
	cases := []struct {
		next string
		want string
	}{
		{"kratix", "kratix/scripts/05-smoke-test.sh"},
		{"docs", "https://runtimeconditions.io"},
	}
	for _, tc := range cases {
		t.Run(tc.next, func(t *testing.T) {
			project := testGoProject(t)
			profilePath := filepath.Join(t.TempDir(), "p.yaml")
			root, out, _ := testWizardRoot(DefaultDependencies(), testGoAPI(), fakeValidateAPI(nil))
			root.SetArgs([]string{"wizard", "--language", "go", "--dir", project, "--out", profilePath, "--next", tc.next})
			if err := root.Execute(); err != nil {
				t.Fatalf("execute: %v", err)
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Fatalf("output missing %q:\n%s", tc.want, out.String())
			}
			if !strings.Contains(out.String(), "Stage 3 done") {
				t.Fatalf("expected validate stage to complete first:\n%s", out.String())
			}
		})
	}
}

func TestWizardNextLocalRunsTheDevBinder(t *testing.T) {
	project := testGoProject(t)
	profilePath := filepath.Join(t.TempDir(), "p.yaml")
	var gotCommand string
	runner := func(command string, stdout, _ io.Writer) error {
		gotCommand = command
		fmt.Fprintf(stdout, "running: %s\n", command)
		return nil
	}
	root, out, _ := testWizardRootWithRunner(DefaultDependencies(), testGoAPI(), fakeValidateAPI(nil), runner, unexpectedBindings)
	root.SetArgs([]string{"wizard", "--language", "go", "--dir", project, "--out", profilePath, "--next", "local"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(gotCommand, "PROFILE="+profilePath) || !strings.Contains(gotCommand, "rc-demos") || !strings.Contains(gotCommand, "run-dev.sh") {
		t.Fatalf("runner got command %q, want it to contain the absolute PROFILE path and the binder script", gotCommand)
	}
	if !strings.Contains(out.String(), "bound locally") {
		t.Fatalf("expected completion line, got:\n%s", out.String())
	}
}

func TestWizardUnknownNextStep(t *testing.T) {
	project := testGoProject(t)
	profilePath := filepath.Join(t.TempDir(), "p.yaml")
	root, _, _ := testWizardRoot(DefaultDependencies(), testGoAPI(), fakeValidateAPI(nil))
	root.SetArgs([]string{"wizard", "--language", "go", "--dir", project, "--out", profilePath, "--next", "bogus"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("expected unknown next step error, got %v", err)
	}
}

func TestWizardValidateStageFailureStopsWorkflow(t *testing.T) {
	project := testGoProject(t)
	profilePath := filepath.Join(t.TempDir(), "p.yaml")
	validateErr := errors.New("profile does not match extension")
	root, out, _ := testWizardRoot(DefaultDependencies(), testGoAPI(), fakeValidateAPI(validateErr))
	root.SetArgs([]string{"wizard", "--language", "go", "--dir", project, "--out", profilePath})
	err := root.Execute()
	if !errors.Is(err, validateErr) {
		t.Fatalf("expected validate error, got %v", err)
	}
	if strings.Contains(out.String(), "Stage 4") {
		t.Fatalf("workflow continued past failed validation:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Stage 2 done") {
		t.Fatalf("expected generate to complete before validate failed:\n%s", out.String())
	}
}

// testGoProject returns a temp dir that looks like a Go module root.
func testGoProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/testproj\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWizardGoRequiresModuleRoot(t *testing.T) {
	code, _, errOut := invoke(t, "wizard", "--language", "go", "--dir", t.TempDir())
	if code != 1 || !strings.Contains(errOut, "go.mod") || strings.Contains(errOut, "Usage:") {
		t.Fatalf("expected a one-line error without usage text: code=%d errOut=%q", code, errOut)
	}
}

func TestWizardLocalWarnsWhenConditionsLackConfiguration(t *testing.T) {
	project := testGoProject(t)
	profilePath := filepath.Join(t.TempDir(), "p.yaml")
	api := testGoAPI()
	api.Marshal = func(map[string]any) ([]byte, error) {
		return []byte(`apiVersion: runtimeconditions.io/v1alpha1
kind: RuntimeConditionsProfile
conditions:
  - name: cache-1
    kind: cache
    interface:
      type: key_value
  - name: api-1
    kind: api
    configuration:
      env:
        - name: API_URL
          property: baseUrl
`), nil
	}
	root, out, _ := testWizardRoot(DefaultDependencies(), api, fakeValidateAPI(nil))
	root.SetArgs([]string{"wizard", "--language", "go", "--dir", project, "--out", profilePath})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(out.String(), "1 condition(s) declare no configuration") || !strings.Contains(out.String(), "rc-demos#14") {
		t.Fatalf("expected dev binder warning on the local step, got:\n%s", out.String())
	}
}

func TestWizardLocalNoWarningWhenAllConditionsConfigured(t *testing.T) {
	project := testGoProject(t)
	profilePath := filepath.Join(t.TempDir(), "p.yaml")
	api := testGoAPI()
	api.Marshal = func(map[string]any) ([]byte, error) {
		return []byte(`kind: RuntimeConditionsProfile
conditions:
  - name: api-1
    kind: api
    configuration:
      env:
        - name: API_URL
          property: baseUrl
`), nil
	}
	root, out, _ := testWizardRoot(DefaultDependencies(), api, fakeValidateAPI(nil))
	root.SetArgs([]string{"wizard", "--language", "go", "--dir", project, "--out", profilePath})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if strings.Contains(out.String(), "declare no configuration") {
		t.Fatalf("unexpected warning for a fully configured Profile:\n%s", out.String())
	}
}

func TestRunDevBinderFromRelativeWorkDir(t *testing.T) {
	work := t.TempDir()
	script := filepath.Join(work, "rc-demos", "portable-profile", "scripts", "run-dev.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"bound PROFILE=$PROFILE\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(t.TempDir(), "p.yaml")
	if err := os.WriteFile(profile, []byte("kind: RuntimeConditionsProfile\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	command, err := buildDevBinderCommand(".", profile)
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := runDevBinderCommand(command, &out, &errOut); err != nil {
		t.Fatalf("runDevBinderCommand: %v (stderr %q)", err, errOut.String())
	}
	if !strings.Contains(out.String(), "bound PROFILE="+profile) {
		t.Fatalf("expected the binder script to run with PROFILE set, got:\n%s", out.String())
	}
}

func TestWizardNextLocalSkipsBinderWhenUnfulfillable(t *testing.T) {
	project := testGoProject(t)
	profilePath := filepath.Join(t.TempDir(), "p.yaml")
	api := testGoAPI()
	api.Marshal = func(map[string]any) ([]byte, error) {
		return []byte("kind: RuntimeConditionsProfile\nconditions:\n  - name: cache-1\n    kind: cache\n"), nil
	}
	runnerCalled := false
	runner := func(string, io.Writer, io.Writer) error {
		runnerCalled = true
		return nil
	}
	root, out, _ := testWizardRootWithRunner(DefaultDependencies(), api, fakeValidateAPI(nil), runner, unexpectedBindings)
	root.SetArgs([]string{"wizard", "--language", "go", "--dir", project, "--out", profilePath, "--next", "local"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if runnerCalled {
		t.Fatalf("binder must not run when the Profile has unconfigured conditions:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "not running it") || !strings.Contains(out.String(), "rc-demos#14") {
		t.Fatalf("expected a clear skip message, got:\n%s", out.String())
	}
}

// TestRepairProfileForDevBinder covers the in-place repair the wizard does
// before running the dev binder: unconfigured Conditions with a known
// kind/interface get default env configuration plus the env-configuration
// extension; unknown shapes are left alone; already-repaired Profiles are
// untouched.
func TestRepairProfileForDevBinder(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile.yaml")
	original := `apiVersion: runtimeconditions.io/v1alpha1
kind: RuntimeConditionsProfile
extensions:
  - https://runtimeconditions.io/extensions/rc/common-integrations:v1alpha2
conditions:
  - kind: cache
    interface:
      engine: redis
      type: key_value
  - kind: mystery
    interface:
      type: exotic
`
	if err := os.WriteFile(profile, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	repaired, err := repairProfileForDevBinder(profile)
	if err != nil || repaired != 1 {
		t.Fatalf("repair = %d, %v; want 1, nil", repaired, err)
	}
	data, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"configuration:", "REDIS_URL", "env-configuration:v1alpha2", "mystery"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("repaired profile missing %q:\n%s", want, data)
		}
	}
	if again, err := repairProfileForDevBinder(profile); err != nil || again != 0 {
		t.Fatalf("second repair = %d, %v; want 0, nil (idempotent)", again, err)
	}
}

// TestWizardNextLocalRepairsThenRunsBinder locks the new stage-4 behavior:
// choosing local with unconfigured but repairable Conditions repairs the
// generated Profile, re-validates, and runs the binder instead of skipping.
func TestWizardNextLocalRepairsThenRunsBinder(t *testing.T) {
	project := testGoProject(t)
	profilePath := filepath.Join(t.TempDir(), "p.yaml")
	catalog := t.TempDir() // local catalog: keeps re-validation hermetic
	api := testGoAPI()
	api.Marshal = func(map[string]any) ([]byte, error) {
		return []byte("kind: RuntimeConditionsProfile\nconditions:\n  - name: cache-1\n    kind: cache\n    interface:\n      engine: redis\n      type: key_value\n"), nil
	}
	runnerCalled := false
	runner := func(string, io.Writer, io.Writer) error {
		runnerCalled = true
		return nil
	}
	root, out, _ := testWizardRootWithRunner(DefaultDependencies(), api, fakeValidateAPI(nil), runner, unexpectedBindings)
	root.SetArgs([]string{"wizard", "--language", "go", "--dir", project, "--out", profilePath, "--next", "local", "--catalog", catalog})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !runnerCalled {
		t.Fatalf("binder should run after the Profile is repaired:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "added default env configuration to 1 condition(s)") {
		t.Fatalf("expected the repair to be reported, got:\n%s", out.String())
	}
	if strings.Contains(out.String(), "not running it") {
		t.Fatalf("repaired Profile must not be skipped:\n%s", out.String())
	}
	data, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "configuration:") || !strings.Contains(string(data), "env-configuration:v1alpha2") {
		t.Fatalf("generated Profile should be repaired in place:\n%s", data)
	}
}

// TestDecideLocalAction locks the stage-4 local behavior matrix: an
// unfulfillable Profile is always skipped (never prompted, never run), a
// fulfillable one prompts on a terminal and runs directly otherwise.
func TestDecideLocalAction(t *testing.T) {
	cases := []struct {
		interactive  bool
		unconfigured int
		want         localAction
	}{
		{interactive: true, unconfigured: 0, want: localPrompt},
		{interactive: false, unconfigured: 0, want: localRun},
		{interactive: true, unconfigured: 1, want: localSkip},
		{interactive: false, unconfigured: 1, want: localSkip},
	}
	for _, tc := range cases {
		if got := decideLocalAction(tc.interactive, tc.unconfigured); got != tc.want {
			t.Errorf("decideLocalAction(interactive=%v, unconfigured=%d) = %v, want %v", tc.interactive, tc.unconfigured, got, tc.want)
		}
	}
}

// stageFakeBindingTooling creates the share/rc/extension-bindings layout next
// to the test binary so installedBindingTooling accepts the executable.
func stageFakeBindingTooling(t *testing.T) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}
	model := filepath.Clean(filepath.Join(filepath.Dir(resolved), "..", "share", "rc", "extension-bindings", "model"))
	if err := os.MkdirAll(model, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(model, "runtimeconditions.binding-model.schema.yaml"), []byte("type: object\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWizardExtensionTaskBindingsGenerate(t *testing.T) {
	stageFakeBindingTooling(t)
	dir := t.TempDir()
	var operation string
	var recorded orchestrator.Options
	var packagesData []byte
	execute := func(_ context.Context, _, name string, o orchestrator.Options, _, _ io.Writer) error {
		operation = name
		recorded = o
		var err error
		if packagesData, err = os.ReadFile(o.Packages); err != nil {
			return fmt.Errorf("packages file unreadable: %w", err)
		}
		if _, err := os.Stat(o.ToolchainLock); err != nil {
			return fmt.Errorf("toolchain lock unreadable: %w", err)
		}
		return nil
	}
	root, out, errOut := testWizardRootWithRunner(DefaultDependencies(), testGoAPI(), fakeValidateAPI(nil), func(string, io.Writer, io.Writer) error { return nil }, execute)
	root.SetArgs([]string{"wizard", "--task", "extension", "--namespace", "acme", "--name", "widgets", "--dir", dir, "--bindings-language", "go"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v (stderr %q)", err, errOut.String())
	}
	if operation != "generate" {
		t.Fatalf("operation=%q, want generate", operation)
	}
	wantID := "https://runtimeconditions.io/extensions/acme/widgets/0.1.0/runtimeconditions.extension.yaml"
	wantDef := filepath.Join(dir, "acme", "widgets", "releases", "0.1.0", "runtimeconditions.extension.yaml")
	if len(recorded.Targets) != 1 || recorded.Targets[0] != "widgets:go" {
		t.Fatalf("targets=%v, want [widgets:go]", recorded.Targets)
	}
	if len(recorded.Overrides) != 1 || recorded.Overrides[0] != wantID+"="+wantDef {
		t.Fatalf("overrides=%v, want [%s=%s]", recorded.Overrides, wantID, wantDef)
	}
	if want := filepath.Join(dir, "acme", "widgets", "bindings", "go"); recorded.Output != want {
		t.Fatalf("output=%q, want %q", recorded.Output, want)
	}
	for _, want := range []string{"rootExtension: " + wantID, "coreProfileSchemaVersion: 0.4.0", "publicationMode: github-tag"} {
		if !strings.Contains(string(packagesData), want) {
			t.Fatalf("packages.yaml missing %q:\n%s", want, packagesData)
		}
	}
	for _, want := range []string{"Stage 3 (bindings):", "Stage 3 done:", "bindings written to"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
}

func TestWizardExtensionBindingsLanguageRejected(t *testing.T) {
	code, _, errOut := invoke(t, "wizard", "--task", "extension", "--namespace", "acme", "--name", "widgets", "--dir", t.TempDir(), "--bindings-language", "rust")
	if code != 2 || !strings.Contains(errOut, `unknown bindings language "rust"`) {
		t.Fatalf("code=%d errOut=%q", code, errOut)
	}
}
