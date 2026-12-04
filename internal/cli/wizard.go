package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"github.com/runtimeconditions/go-rc-profiler/extractor"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"
	"golang.org/x/term"

	"github.com/runtimeconditions/rc-cli/internal/plugins"
	"github.com/runtimeconditions/rc-cli/internal/validate"
)

// ErrWizardCancelled signals the user aborted an interactive wizard step.
var ErrWizardCancelled = errors.New("wizard cancelled")

// errNotInteractive means stdin is not a terminal, so no huh form can run.
var errNotInteractive = errors.New("not interactive")

// wizardCancelBinding aborts the form with esc or ctrl+c and is appended to the
// form footer so the cancel option is visible at the bottom of every prompt.
var wizardCancelBinding = key.NewBinding(key.WithKeys("esc", "ctrl+c"), key.WithHelp("esc", "cancel"))

// wizardKeyMap is the default huh keymap with esc added to the quit binding.
func wizardKeyMap() *huh.KeyMap {
	km := huh.NewDefaultKeyMap()
	km.Quit = wizardCancelBinding
	return km
}

// selectWithFooter wraps a huh select so the footer help also lists the cancel key.
type selectWithFooter[T comparable] struct {
	*huh.Select[T]
}

func (s selectWithFooter[T]) KeyBinds() []key.Binding {
	return append(s.Select.KeyBinds(), wizardCancelBinding)
}

// inputWithFooter wraps a huh input so the footer help also lists the cancel key.
type inputWithFooter struct {
	*huh.Input
}

func (i inputWithFooter) KeyBinds() []key.Binding {
	return append(i.Input.KeyBinds(), wizardCancelBinding)
}

// runWizardForm runs one huh form on a terminal, with a blank line before it so
// it does not crowd the stage listing above. A nil theme uses huh's default.
func runWizardForm(cmd *cobra.Command, field huh.Field, theme *huh.Theme) error {
	fmt.Fprintln(cmd.OutOrStdout())
	form := huh.NewForm(huh.NewGroup(field)).WithKeyMap(wizardKeyMap())
	if theme != nil {
		form = form.WithTheme(theme)
	}
	return form.Run()
}

// runWizardSelect shows a huh select when stdin is a terminal and returns the
// chosen id. It returns errNotInteractive otherwise, and ErrWizardCancelled
// when the user aborts with Esc.
func runWizardSelect(cmd *cobra.Command, title string, options []huh.Option[string]) (string, error) {
	in := cmd.InOrStdin()
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return "", errNotInteractive
	}
	chosen := ""
	picker := huh.NewSelect[string]().
		Title(title).
		Options(options...).
		Value(&chosen)
	if err := runWizardForm(cmd, selectWithFooter[string]{picker}, nil); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return "", ErrWizardCancelled
		}
		return "", err
	}
	return chosen, nil
}

// runWizardInput shows a huh text input when stdin is a terminal and returns the
// entered value. It returns errNotInteractive otherwise, and ErrWizardCancelled
// when the user aborts with Esc.
func runWizardInput(cmd *cobra.Command, title, placeholder string) (string, error) {
	in := cmd.InOrStdin()
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return "", errNotInteractive
	}
	value := ""
	input := huh.NewInput().
		Title(title).
		Placeholder(placeholder).
		Value(&value)
	if err := runWizardForm(cmd, inputWithFooter{input}, nil); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return "", ErrWizardCancelled
		}
		return "", err
	}
	return strings.TrimSpace(value), nil
}

// chooseWizardDir resolves the app directory to profile: --dir when it was
// passed, otherwise a prompt on a terminal where enter accepts the current
// directory. Non-interactive runs keep the --dir default (".").
func chooseWizardDir(cmd *cobra.Command, flag string) (string, error) {
	if cmd.Flags().Changed("dir") || !isTerminal(cmd) {
		return flag, nil
	}
	value, err := runWizardInput(cmd, "Path to the app that needs to be profiled (enter for the current directory)", ".")
	if err != nil {
		return "", err
	}
	if value == "" {
		return ".", nil
	}
	return value, nil
}

// chooseWizardInput resolves a value from a flag, prompting interactively when
// the flag is empty and stdin is a terminal. Without either it is a usage error.
func chooseWizardInput(cmd *cobra.Command, flag, title, placeholder string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	value, err := runWizardInput(cmd, title, placeholder)
	if err != nil {
		if errors.Is(err, errNotInteractive) {
			return "", usageError{fmt.Errorf("%s is required when not running interactively", title)}
		}
		return "", err
	}
	return value, nil
}

// wizardPalette styles the wizard's stage listing. Styles bind to the command's
// output, so piped output stays plain and only a terminal gets color.
type wizardPalette struct {
	title  lipgloss.Style
	label  lipgloss.Style
	name   lipgloss.Style
	detail lipgloss.Style
	done   lipgloss.Style
}

func newWizardPalette(w io.Writer) wizardPalette {
	r := lipgloss.NewRenderer(w)
	return wizardPalette{
		title:  lipgloss.NewStyle().Renderer(r).Bold(true),
		label:  lipgloss.NewStyle().Renderer(r).Foreground(lipgloss.Color("250")),
		name:   lipgloss.NewStyle().Renderer(r).Bold(true),
		detail: lipgloss.NewStyle().Renderer(r).Foreground(lipgloss.Color("245")),
		done:   lipgloss.NewStyle().Renderer(r).Foreground(lipgloss.Color("10")),
	}
}

// printWizardHeader prints the workflow title, the chosen task, and its stages.
func printWizardHeader(stdout io.Writer, p wizardPalette, task wizardTask, stages []wizardStage) {
	fmt.Fprintln(stdout, p.title.Render("Runtime Conditions workflow:"))
	fmt.Fprintf(stdout, "  %s %s\n", p.label.Render("task:"), p.name.Render(task.id)+p.detail.Render(": "+task.detail))
	for i, stage := range stages {
		fmt.Fprintf(stdout, "  %s %s %s\n",
			p.label.Render(fmt.Sprintf("%d.", i+1)),
			p.name.Render(stage.name+":"),
			p.detail.Render(stage.detail))
	}
}

// wizardStage is one named step of the guided workflow.
type wizardStage struct {
	name   string
	detail string
}

func wizardStages() []wizardStage {
	return []wizardStage{
		{"language", "choose the workload language"},
		{"generate", "generate a Profile from the workload's declarations"},
		{"validate", "validate the Profile against the spec and its extensions"},
		{"next", "pick how to fulfill the Profile: local dev, Kratix, or docs"},
	}
}

// extensionStages are the guided steps of the extension contributor workflow.
func extensionStages() []wizardStage {
	return []wizardStage{
		{"scaffold", "scaffold a new extension definition"},
		{"validate", "validate it against the extension specification"},
		{"bindings", "optionally generate local bindings for one language (go) with rc bindings generate"},
		{"next", "contribute it: in the extensions repo it lives under catalog/, then open a PR"},
	}
}

// wizardTask is a top-level track of the wizard.
type wizardTask struct {
	id      string
	display string
	detail  string
}

func wizardTasks() []wizardTask {
	return []wizardTask{
		{"profile", "Profile a workload", "generate a Profile from the workload's declarations, validate it, pick a fulfillment"},
		{"extension", "Contribute an extension", "scaffold a new extension definition and validate it"},
	}
}

// chooseWizardTask resolves the track from --task, or interactively with a huh
// select on a terminal. Without a flag and without a terminal it defaults to
// the profile track so existing scripts keep working.
func chooseWizardTask(cmd *cobra.Command, flag string) (wizardTask, error) {
	tasks := wizardTasks()
	if flag != "" {
		for _, t := range tasks {
			if t.id == flag {
				return t, nil
			}
		}
		ids := make([]string, 0, len(tasks))
		for _, t := range tasks {
			ids = append(ids, t.id)
		}
		return wizardTask{}, usageError{fmt.Errorf("unknown task %q: want one of %s", flag, strings.Join(ids, ", "))}
	}
	options := make([]huh.Option[string], 0, len(tasks))
	for _, t := range tasks {
		options = append(options, huh.NewOption(t.display, t.id))
	}
	chosen, err := runWizardSelect(cmd, "What do you want to do?", options)
	if err != nil {
		if errors.Is(err, errNotInteractive) {
			return tasks[0], nil
		}
		return wizardTask{}, err
	}
	for _, t := range tasks {
		if t.id == chosen {
			return t, nil
		}
	}
	return wizardTask{}, usageError{fmt.Errorf("unknown task %q", chosen)}
}

// chooseWizardBindingsLanguage resolves the local bindings language from
// --bindings-language. Only go is supported, because rc links the Go emitter
// and profiler natively; interactively the user may also skip. Non-interactive
// runs without the flag skip, and the next-steps stage says how to opt in.
func chooseWizardBindingsLanguage(cmd *cobra.Command, flag string) (string, error) {
	if flag != "" {
		if flag != "go" {
			return "", usageError{fmt.Errorf("unknown bindings language %q: local generation supports only \"go\"", flag)}
		}
		return flag, nil
	}
	if !isTerminal(cmd) {
		return "", nil
	}
	return runWizardSelect(cmd, "Generate local bindings for which language?", []huh.Option[string]{
		huh.NewOption("Go (built into rc)", "go"),
		huh.NewOption("Skip for now", ""),
	})
}

// runWizardBindingsGenerate runs `rc bindings generate` against the freshly
// scaffolded extension: a minimal local package project in a temp dir points
// at the extension definition through an override, and the one language
// target is generated into out.
func runWizardBindingsGenerate(cmd *cobra.Command, execute bindingExecution, extensionID, definitionFile, namespace, name, version, language, out string) error {
	work, err := os.MkdirTemp("", "rc-bindings-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	packageKey := name
	packages := fmt.Sprintf(`apiVersion: runtimeconditions.io/package-catalog/v1alpha1
kind: RuntimeConditionsPackageCatalog
repositoryUrl: https://github.com/runtimeconditions/extensions
packages:
  %s:
    rootExtension: %s
    coreProfileSchemaVersion: %s
    languages:
      %s:
        coordinate: runtimeconditions.io/x/rc/%s/%s
        name: %s
        version: %s
        sourceDirectory: bindings/%s/%s
        languageVersion: %s
        publicationMode: github-tag
`, packageKey, extensionID, coreSchemaVersion, language, namespace, name, name, version, name, language, strings.TrimPrefix(runtime.Version(), "go"))
	toolchain := "apiVersion: runtimeconditions.io/toolchain-lock/v1alpha1\nkind: RuntimeConditionsToolchainLock\nstatus: development\n"
	if err := os.WriteFile(filepath.Join(work, "packages.yaml"), []byte(packages), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(work, "toolchain.lock.yaml"), []byte(toolchain), 0o644); err != nil {
		return err
	}
	bindings := newBindingCommands(execute, bindingProfilerFunc)
	bindings.SetIn(cmd.InOrStdin())
	bindings.SetOut(cmd.OutOrStdout())
	bindings.SetErr(cmd.ErrOrStderr())
	bindings.SetArgs([]string{
		"generate",
		"--output", out,
		"--packages", filepath.Join(work, "packages.yaml"),
		"--toolchain-lock", filepath.Join(work, "toolchain.lock.yaml"),
		"--extension-override", extensionID + "=" + definitionFile,
		"--target", packageKey + ":" + language,
	})
	return bindings.ExecuteContext(cmd.Context())
}

// runWizardExtension runs the extension contributor track: scaffold a new
// extension under dir, validate it, optionally generate local bindings, then
// print the contribution steps.
func runWizardExtension(cmd *cobra.Command, dir, namespace, name, version string, interfaceTypes []string, bindingsLanguage, bindingsOut string, bindingsExecute bindingExecution, palette wizardPalette) error {
	stdout := cmd.OutOrStdout()
	if version == "" {
		version = "0.1.0"
	}
	namespace, err := chooseWizardInput(cmd, namespace, "Namespace (e.g. azure, stripe, slack, rc)", "namespace")
	if err != nil {
		return err
	}
	name, err = chooseWizardInput(cmd, name, "Extension name (e.g. eventgrid, api, sqlite)", "name")
	if err != nil {
		return err
	}
	interfaceTypes, err = chooseWizardInterfaceTypes(cmd, interfaceTypes)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "\n%s scaffolding %s\n", palette.name.Render("Stage 1 (scaffold):"), palette.name.Render(namespace+"/"+name)+palette.detail.Render(" (interface types: "+strings.Join(interfaceTypes, ", ")+") in "+dir))
	target, err := scaffoldExtension(stdout, dir, namespace, name, version, interfaceTypes)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s extension scaffolded at %s\n", palette.done.Render("Stage 1 done:"), target)
	fmt.Fprintf(stdout, "%s validating %s\n", palette.name.Render("Stage 2 (validate):"), target)
	results, err := validate.ValidateExtensions([]string{target})
	if err != nil {
		return err
	}
	if err := printExtensionResults(stdout, results, "text"); err != nil {
		return err
	}
	fmt.Fprintln(stdout, palette.done.Render("Stage 2 done"))
	bindingsLanguage, err = chooseWizardBindingsLanguage(cmd, bindingsLanguage)
	if err != nil {
		return err
	}
	if bindingsLanguage == "" {
		fmt.Fprintf(stdout, "\n%s %s\n", palette.name.Render("Stage 3 (bindings):"), palette.detail.Render("skipped; re-run with --bindings-language go to generate local Go bindings"))
	} else {
		definitionFile := filepath.Join(target, "releases", version, validate.DefinitionFile)
		extensionID := validate.ExtensionIDURL(namespace, name, version)
		out := bindingsOut
		if out == "" {
			out = filepath.Join(target, "bindings", bindingsLanguage)
			if isTerminal(cmd) {
				entered, ierr := runWizardInput(cmd, "Output directory for the generated bindings", out)
				if ierr != nil {
					return ierr
				}
				if entered != "" {
					out = entered
				}
			}
		}
		fmt.Fprintf(stdout, "\n%s generating local %s bindings for %s into %s\n", palette.name.Render("Stage 3 (bindings):"), bindingsLanguage, namespace+"/"+name, out)
		if err := runWizardBindingsGenerate(cmd, bindingsExecute, extensionID, definitionFile, namespace, name, version, bindingsLanguage, out); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s bindings written to %s\n", palette.done.Render("Stage 3 done:"), out)
	}
	fmt.Fprintf(stdout, "\n%s\n", palette.name.Render("Stage 4 (next steps):"))
	fmt.Fprintf(stdout, "  %s in a clone of runtimeconditions/extensions, place it at catalog/%s/%s and run: rc extension validate catalog/%s/%s\n", palette.label.Render("-"), namespace, name, namespace, name)
	fmt.Fprintf(stdout, "  %s edit %s, then open a PR\n", palette.label.Render("-"), filepath.Join(target, "releases", version, validate.DefinitionFile))
	fmt.Fprintf(stdout, "\n%s\n", palette.done.Render("Wizard complete: extension scaffolded and validated at "+target+"; the steps above contribute it."))
	return nil
}

// wizardLanguage is a selectable workload language. Go is built into rc; the
// rest are add-ons discovered by internal/plugins.
type wizardLanguage struct {
	id      string
	display string
	hint    string
}

func wizardLanguages() []wizardLanguage {
	langs := []wizardLanguage{{id: "go", display: "Go (built into rc)"}}
	for _, language := range plugins.Languages() {
		langs = append(langs, wizardLanguage{id: language.ID, display: language.Display, hint: language.InstallHint})
	}
	return langs
}

func wizardLanguageIDs(langs []wizardLanguage) string {
	ids := make([]string, 0, len(langs))
	for _, l := range langs {
		ids = append(ids, l.id)
	}
	return strings.Join(ids, ", ")
}

// chooseWizardLanguage resolves the language from --language, or interactively
// with a huh select when stdin is a terminal. Without a flag and without a
// terminal it is a usage error, so scripts and CI always pass --language.
func chooseWizardLanguage(cmd *cobra.Command, flag string) (wizardLanguage, error) {
	langs := wizardLanguages()
	if flag != "" {
		for _, l := range langs {
			if l.id == flag {
				return l, nil
			}
		}
		return wizardLanguage{}, usageError{fmt.Errorf("unknown language %q: want one of %s", flag, wizardLanguageIDs(langs))}
	}
	options := make([]huh.Option[string], 0, len(langs))
	for _, l := range langs {
		options = append(options, huh.NewOption(l.display, l.id))
	}
	chosen, err := runWizardSelect(cmd, "Workload language", options)
	if err != nil {
		if errors.Is(err, errNotInteractive) {
			return wizardLanguage{}, usageError{fmt.Errorf("--language is required when not running interactively (one of %s)", wizardLanguageIDs(langs))}
		}
		return wizardLanguage{}, err
	}
	for _, l := range langs {
		if l.id == chosen {
			return l, nil
		}
	}
	return wizardLanguage{}, usageError{fmt.Errorf("unknown language %q", chosen)}
}

// languageByID finds an add-on language by its command word.
func languageByID(id string) (plugins.Language, bool) {
	for _, language := range plugins.Languages() {
		if language.ID == id {
			return language, true
		}
	}
	return plugins.Language{}, false
}

// runWizardGenerate runs the existing generate path for the chosen language:
// the linked Go profiler directly, or the installed add-on as a subprocess with
// the same arguments the manual `rc profile <language> generate` command passes.
func runWizardGenerate(cmd *cobra.Command, deps Dependencies, goAPI goProfilerAPI, languageID, dir, out string) error {
	if languageID == "go" {
		return generateGoProfile(cmd.Context(), goGenerateOptions{
			Directory: dir,
			Output:    out,
			Identity:  extractor.GeneratedOptions{WorkloadVersion: "dev"},
		}, goAPI, cmd.OutOrStdout())
	}
	language, ok := languageByID(languageID)
	if !ok {
		return usageError{fmt.Errorf("unknown language %q", languageID)}
	}
	langCmd := newLanguageCommand(language, deps)
	langCmd.SetIn(cmd.InOrStdin())
	langCmd.SetOut(cmd.OutOrStdout())
	langCmd.SetErr(cmd.ErrOrStderr())
	langCmd.SetArgs([]string{"generate", "--project", dir, "--out", out})
	return langCmd.ExecuteContext(cmd.Context())
}

// wizardNext is a fulfillment option for a validated Profile.
type wizardNext struct {
	id      string
	display string
	detail  string
}

func wizardNextSteps() []wizardNext {
	return []wizardNext{
		{"local", "Fulfill locally with the dev binder", "runs the dev binder from rc-demos against your Profile (via PROFILE=); it fulfills Conditions that declare env configuration, like the request logger (portable-profile)"},
		{"kratix", "Deploy on a KinD cluster with Kratix", "Kratix fulfills the Profile from Promises and the catalog (rc-demos kratix scripts 00-05)"},
		{"docs", "Read the guides", "https://runtimeconditions.io plus the Documentation section of the rc-demos README"},
	}
}

// chooseWizardNext resolves the fulfillment choice from --next, or interactively
// with a huh select on a terminal. Without a flag and without a terminal it
// returns nil so the caller prints all options.
func chooseWizardNext(cmd *cobra.Command, flag string) (*wizardNext, error) {
	options := wizardNextSteps()
	if flag != "" {
		for i := range options {
			if options[i].id == flag {
				return &options[i], nil
			}
		}
		ids := make([]string, 0, len(options))
		for _, o := range options {
			ids = append(ids, o.id)
		}
		return nil, usageError{fmt.Errorf("unknown next step %q: want one of %s", flag, strings.Join(ids, ", "))}
	}
	huhOptions := make([]huh.Option[string], 0, len(options))
	for _, o := range options {
		huhOptions = append(huhOptions, huh.NewOption(o.display, o.id))
	}
	chosen, err := runWizardSelect(cmd, "How do you want to fulfill the Profile?", huhOptions)
	if err != nil {
		if errors.Is(err, errNotInteractive) {
			return nil, nil
		}
		return nil, err
	}
	for i := range options {
		if options[i].id == chosen {
			return &options[i], nil
		}
	}
	return nil, usageError{fmt.Errorf("unknown next step %q", chosen)}
}

// countUnconfiguredConditions returns how many Conditions in the Profile at
// profilePath declare no configuration block. The rc-demos dev binder only
// fulfills Conditions with env configuration (rc-demos#14), so the wizard
// warns next to the local option when this is non-zero. Unreadable or
// unparseable Profiles count as zero: validation already reported those.
func countUnconfiguredConditions(profilePath string) int {
	data, err := os.ReadFile(profilePath)
	if err != nil {
		return 0
	}
	var doc struct {
		Conditions []struct {
			Configuration map[string]any `yaml:"configuration"`
		} `yaml:"conditions"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return 0
	}
	count := 0
	for _, condition := range doc.Conditions {
		if len(condition.Configuration) == 0 {
			count++
		}
	}
	return count
}

// localStepWarning is appended to the local next-step when the Profile has
// Conditions the dev binder cannot fulfill.
func localStepWarning(unconfigured int) string {
	if unconfigured == 0 {
		return ""
	}
	return fmt.Sprintf("; warning: %d condition(s) declare no configuration, which the dev binder rejects (rc-demos#14)", unconfigured)
}

// envConfigurationExtensionID is the extension that defines the env
// configuration field the rc-demos dev binder fulfills (rc-demos#14).
const envConfigurationExtensionID = "https://runtimeconditions.io/extensions/rc/env-configuration:v1alpha2"

// defaultEnvConfiguration returns the env configuration the dev binder needs
// for a Condition of the given kind and interface type, or nil when there is
// no sensible default. The shapes mirror the canonical request-logger-http
// Profile in rc-demos/artifacts and the env-configuration extension schema.
func defaultEnvConfiguration(kind, interfaceType string) map[string]any {
	switch {
	case kind == "cache" && interfaceType == "key_value":
		return map[string]any{
			"alternatives": []any{
				map[string]any{"env": []any{map[string]any{"name": "REDIS_URL", "property": "url"}}},
				map[string]any{"env": []any{
					map[string]any{"name": "REDIS_HOST", "property": "hostname"},
					map[string]any{"name": "REDIS_PORT", "property": "port"},
				}},
			},
		}
	case kind == "api" && interfaceType == "http":
		return map[string]any{
			"env": []any{map[string]any{"name": strings.ToUpper(kind) + "_URL", "property": "baseUrl"}},
		}
	}
	return nil
}

// repairProfileForDevBinder adds default env configuration to every Condition
// that declares none, so the rc-demos dev binder can fulfill the Profile
// (rc-demos#14), and adds the env-configuration extension the configuration
// field needs. It rewrites the generated Profile in place — stage 2
// regenerates it on the next run, so a hand edit would not stick anyway.
// Returns how many Conditions were repaired.
func repairProfileForDevBinder(profilePath string) (int, error) {
	data, err := os.ReadFile(profilePath)
	if err != nil {
		return 0, err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return 0, err
	}
	repaired := 0
	conditions, _ := doc["conditions"].([]any)
	for _, c := range conditions {
		cond, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if existing, ok := cond["configuration"].(map[string]any); ok && len(existing) > 0 {
			continue
		}
		kind, _ := cond["kind"].(string)
		iface, _ := cond["interface"].(map[string]any)
		ifaceType, _ := iface["type"].(string)
		def := defaultEnvConfiguration(kind, ifaceType)
		if def == nil {
			continue
		}
		cond["configuration"] = def
		repaired++
	}
	if repaired == 0 {
		return 0, nil
	}
	extensions, _ := doc["extensions"].([]any)
	hasEnv := false
	for _, e := range extensions {
		if s, ok := e.(string); ok && s == envConfigurationExtensionID {
			hasEnv = true
		}
	}
	if !hasEnv {
		doc["extensions"] = append(extensions, envConfigurationExtensionID)
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return 0, err
	}
	if err := os.WriteFile(profilePath, out, 0o644); err != nil {
		return 0, err
	}
	return repaired, nil
}

// localAction is what stage 4 does for the local option.
type localAction int

const (
	// localSkip prints the command block plus the not-running note; never runs.
	localSkip localAction = iota
	// localPrompt shows the pre-filled run prompt on a terminal.
	localPrompt
	// localRun executes the command directly (non-interactive).
	localRun
)

// decideLocalAction picks the stage-4 local behavior. An unfulfillable
// Profile is always skipped, in every mode: the wizard never offers to run
// the dev binder into a failure it already predicted (rc-demos#14).
func decideLocalAction(interactive bool, unconfigured int) localAction {
	if unconfigured > 0 {
		return localSkip
	}
	if interactive {
		return localPrompt
	}
	return localRun
}

// devBinderRunner runs one shell command. It is a parameter of the wizard
// command so tests can replace it.
type devBinderRunner func(command string, stdout, stderr io.Writer) error

// buildDevBinderCommand returns the exact shell command that fulfills a
// Profile locally: clone rc-demos if missing, enter it, run the dev binder
// with PROFILE set to the absolute profile path. workDir is resolved to an
// absolute path first so the command works from any cwd.
func buildDevBinderCommand(workDir, profilePath string) (string, error) {
	absWork, err := filepath.Abs(workDir)
	if err != nil {
		return "", err
	}
	profileAbs, err := filepath.Abs(profilePath)
	if err != nil {
		return "", err
	}
	demoDir := absWork
	if _, err := os.Stat(filepath.Join(demoDir, "portable-profile", "scripts", "run-dev.sh")); err != nil {
		demoDir = filepath.Join(absWork, "rc-demos")
	}
	return fmt.Sprintf("[ -d %s ] || git clone https://github.com/runtimeconditions/rc-demos.git %s; cd %s; PROFILE=%s portable-profile/scripts/run-dev.sh",
		demoDir, demoDir, demoDir, profileAbs), nil
}

// runDevBinderCommand runs one shell command, propagating a child's nonzero
// exit code without wrapping it in a generic "rc: exit status N" line.
func runDevBinderCommand(command string, stdout, stderr io.Writer) error {
	fmt.Fprintf(stdout, "running: %s\n", command)
	cmd := exec.Command("sh", "-c", command)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return processExit{code: exitErr.ExitCode()}
		}
		return err
	}
	return nil
}

// isTerminal reports whether the command's stdin is a terminal.
func isTerminal(cmd *cobra.Command) bool {
	f, ok := cmd.InOrStdin().(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// runWizardCommandPrompt shows a huh text input pre-filled with command so the
// user can press enter to run it as-is or edit it first. The pre-filled command
// renders dimmed, like a default, so it reads as "just hit enter".
func runWizardCommandPrompt(cmd *cobra.Command, title, command string) (string, error) {
	value := command
	input := huh.NewInput().
		Title(title).
		Value(&value)
	theme := huh.ThemeCharm()
	dim := lipgloss.AdaptiveColor{Light: "248", Dark: "238"}
	theme.Focused.TextInput.Text = theme.Focused.TextInput.Text.Foreground(dim)
	theme.Focused.TextInput.Placeholder = theme.Focused.TextInput.Placeholder.Foreground(dim)
	theme.Blurred.TextInput.Text = theme.Blurred.TextInput.Text.Foreground(dim)
	if err := runWizardForm(cmd, inputWithFooter{input}, theme); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return "", ErrWizardCancelled
		}
		return "", err
	}
	return strings.TrimSpace(value), nil
}

// printWizardNextCommands prints the concrete commands or links for one option.
// profilePath must be absolute: the local option changes directory first.
func printWizardNextCommands(stdout io.Writer, id, profilePath string) {
	switch id {
	case "local":
		fmt.Fprintf(stdout, "    [ -d rc-demos ] || git clone https://github.com/runtimeconditions/rc-demos.git\n")
		fmt.Fprintf(stdout, "    cd rc-demos\n")
		fmt.Fprintf(stdout, "    PROFILE=%s portable-profile/scripts/run-dev.sh\n", profilePath)
	case "kratix":
		fmt.Fprintf(stdout, "  # in a clone of rc-demos, on a KinD cluster:\n")
		fmt.Fprintf(stdout, "  kratix/scripts/00-check-prereqs.sh && kratix/scripts/01-install-kratix.sh\n")
		fmt.Fprintf(stdout, "  kratix/scripts/02-install-promises.sh && kratix/scripts/03-deploy-catalog-and-provider.sh\n")
		fmt.Fprintf(stdout, "  kratix/scripts/04-deploy-application-release.sh && kratix/scripts/05-smoke-test.sh\n")
		fmt.Fprintln(stdout, "  # full walkthrough: docs/running-the-kratix-demo.md in rc-demos")
	case "docs":
		fmt.Fprintln(stdout, "  https://runtimeconditions.io")
	}
}

func newWizardCommand(deps Dependencies, goAPI goProfilerAPI, validateAPI profileValidateAPI, runner devBinderRunner, bindingsExecute bindingExecution) *cobra.Command {
	var task, language, dir, out, next, namespace, name, version, bindingsLanguage, bindingsOut string
	var catalogs, interfaceTypes []string
	cmd := &cobra.Command{
		Use:   "wizard",
		Short: "Guided Runtime Conditions workflow",
		Long: "Walk a Runtime Conditions workflow as stages. Two tracks: profile (choose a " +
			"language, generate a Profile from the workload's declarations, validate it, then pick a " +
			"fulfillment) or extension (scaffold a new extension definition and validate it). " +
			"Interactive when stdin is a terminal; otherwise all choices come from flags.",
		Args:              usageArgs(cobra.NoArgs),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			stdout := cmd.OutOrStdout()
			palette := newWizardPalette(stdout)
			chosenTask, err := chooseWizardTask(cmd, task)
			if err != nil {
				return err
			}
			stages := wizardStages()
			if chosenTask.id == "extension" {
				stages = extensionStages()
			}
			printWizardHeader(stdout, palette, chosenTask, stages)
			if chosenTask.id == "extension" {
				return runWizardExtension(cmd, dir, namespace, name, version, interfaceTypes, bindingsLanguage, bindingsOut, bindingsExecute, palette)
			}
			dir, err = chooseWizardDir(cmd, dir)
			if err != nil {
				return err
			}
			lang, err := chooseWizardLanguage(cmd, language)
			if err != nil {
				return err
			}
			profilePath, err := filepath.Abs(out)
			if err != nil {
				return err
			}
			fmt.Fprintf(stdout, "\n%s %s\n", palette.name.Render("Stage 1 (language):"), lang.display)
			if lang.id == "go" {
				if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
					return fmt.Errorf("--dir must be the app's Go module root (a directory containing go.mod); %q has no go.mod; enter the app's path at the prompt or pass --dir <path>", dir)
				}
			}
			fmt.Fprintf(stdout, "%s profiling %s in %s\n", palette.name.Render("Stage 2 (generate):"), lang.id, dir)
			if err := runWizardGenerate(cmd, deps, goAPI, lang.id, dir, out); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "%s Profile written to %s\n", palette.done.Render("Stage 2 done:"), profilePath)
			fmt.Fprintf(stdout, "%s validating %s\n", palette.name.Render("Stage 3 (validate):"), profilePath)
			if err := validateProfileFile(cmd.Context(), validateAPI, out, catalogs, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
				return err
			}
			fmt.Fprintln(stdout, palette.done.Render("Stage 3 done"))
			fmt.Fprintf(stdout, "\n%s\n", palette.name.Render("Stage 4 (next steps):"))
			unconfigured := countUnconfiguredConditions(profilePath)
			warning := localStepWarning(unconfigured)
			printOption := func(o wizardNext) {
				detail := o.detail
				if o.id == "local" {
					detail += warning
				}
				fmt.Fprintf(stdout, "  %s %s %s\n", palette.label.Render("-"), palette.name.Render(o.id+":"), palette.detail.Render(detail))
				printWizardNextCommands(stdout, o.id, profilePath)
			}
			chosen, err := chooseWizardNext(cmd, next)
			if err != nil {
				return err
			}
			if chosen == nil {
				for _, o := range wizardNextSteps() {
					printOption(o)
				}
				fmt.Fprintf(stdout, "  %s\n", palette.detail.Render("rerun with --next <local|kratix|docs> to run one option"))
				fmt.Fprintf(stdout, "\n%s\n", palette.done.Render("Wizard complete: Profile at "+profilePath+" (generated and validated); pick a fulfillment above."))
				return nil
			}
			if chosen.id == "local" {
				if unconfigured > 0 {
					// The dev binder only fulfills env-configured Conditions
					// (rc-demos#14). Repair the generated Profile in place —
					// stage 2 regenerates it, so a hand edit would not stick —
					// then re-validate and recount before deciding whether to run.
					if repaired, rerr := repairProfileForDevBinder(profilePath); rerr == nil && repaired > 0 {
						fmt.Fprintf(stdout, "  %s\n", palette.detail.Render(fmt.Sprintf("added default env configuration to %d condition(s) plus the env-configuration extension; re-validating", repaired)))
						if verr := validateProfileFile(cmd.Context(), validateAPI, out, catalogs, cmd.InOrStdin(), cmd.ErrOrStderr()); verr != nil {
							return verr
						}
						unconfigured = countUnconfiguredConditions(profilePath)
						warning = localStepWarning(unconfigured)
					}
				}
				detail := chosen.detail + warning
				fmt.Fprintf(stdout, "  %s %s %s\n", palette.label.Render("-"), palette.name.Render(chosen.id+":"), palette.detail.Render(detail))
				command, err := buildDevBinderCommand(dir, profilePath)
				if err != nil {
					return err
				}
				switch decideLocalAction(isTerminal(cmd), unconfigured) {
				case localSkip:
					// Known-unfulfillable: never offer to run it. Show the command
					// block once, then say plainly why it is not run.
					printWizardNextCommands(stdout, chosen.id, profilePath)
					fmt.Fprintf(stdout, "  %s\n", palette.detail.Render(fmt.Sprintf("not running it: %d condition(s) declare no configuration, which the dev binder rejects (rc-demos#14); declare env configuration in the workload's declarations (e.g. env.KeyValueConfiguration, see rc-demos/apps/request-logger-http/conditions.go) and re-run: stage 2 regenerates the Profile, so editing it directly won't stick; env bindings are blocked by rc-cli#23 until extensions#83 ships", unconfigured)))
					fmt.Fprintf(stdout, "\n%s\n", palette.done.Render("Wizard complete: Profile at "+profilePath+" (generated and validated); local fulfillment skipped (rc-demos#14)."))
					return nil
				case localPrompt:
					// Interactive: the command appears once, ready in the
					// prompt. Enter runs it as-is, editing changes it, esc skips.
					edited, err := runWizardCommandPrompt(cmd, "Run this command? (enter runs it, esc skips)", command)
					if errors.Is(err, ErrWizardCancelled) {
						fmt.Fprintf(stdout, "  %s\n", palette.detail.Render("skipped (esc)."))
						fmt.Fprintf(stdout, "\n%s\n", palette.done.Render("Wizard complete: Profile at "+profilePath+" (generated and validated); local fulfillment skipped."))
						return nil
					}
					if err != nil {
						return err
					}
					command = edited
				}
				if err := runner(command, stdout, cmd.ErrOrStderr()); err != nil {
					return err
				}
				fmt.Fprintf(stdout, "\n%s\n", palette.done.Render("Wizard complete: your Profile at "+profilePath+" was generated, validated, and bound locally."))
				return nil
			}
			printOption(*chosen)
			fmt.Fprintf(stdout, "\n%s\n", palette.done.Render("Wizard complete: your Profile at "+profilePath+" is generated and validated; run the commands above to fulfill it."))
			return nil
		},
	}
	cmd.Flags().StringVar(&task, "task", "", "workflow track: profile or extension (default profile when not interactive)")
	cmd.Flags().StringVar(&language, "language", "", "workload language: "+wizardLanguageIDs(wizardLanguages())+" (required when not interactive)")
	cmd.Flags().StringVar(&dir, "dir", ".", "app directory to profile (prompted when interactive and not passed), or parent directory to scaffold the extension in")
	cmd.Flags().StringVar(&out, "out", "profile.yaml", "where to write the generated Profile")
	cmd.Flags().StringArrayVar(&catalogs, "catalog", nil, "directory of extension definitions to validate against instead of downloading them (repeatable)")
	cmd.Flags().StringVar(&next, "next", "", "fulfillment to run or print: local runs the dev binder, kratix and docs print commands (default prints all options)")
	cmd.Flags().StringVar(&namespace, "namespace", "", "extension namespace for the extension task (required when not interactive)")
	cmd.Flags().StringVar(&name, "name", "", "extension name for the extension task (required when not interactive)")
	cmd.Flags().StringVar(&version, "version", "0.1.0", "version of the first extension release to scaffold")
	cmd.Flags().StringSliceVar(&interfaceTypes, "interface-types", nil, "interface types to declare in the scaffolded extension, comma-separated (extension task only; default \"service\", at most 3)")
	cmd.Flags().StringVar(&bindingsLanguage, "bindings-language", "", "generate local bindings for this language in the extension task (only go; skipped when not interactive)")
	cmd.Flags().StringVar(&bindingsOut, "bindings-out", "", "output directory for generated bindings (extension task; default <extension dir>/bindings/<language>)")
	return cmd
}
