package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/runtimeconditions/go-rc-profiler/extractor"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/runtimeconditions/rc-cli/internal/plugins"
)

// ErrWizardCancelled signals the user aborted an interactive wizard step.
var ErrWizardCancelled = errors.New("wizard cancelled")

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
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		chosen := ""
		options := make([]huh.Option[string], 0, len(langs))
		for _, l := range langs {
			label := l.display
			if l.hint != "" {
				label += " (add-on: " + l.hint + ")"
			}
			options = append(options, huh.NewOption(label, l.id))
		}
		select_ := huh.NewSelect[string]().
			Title("Workload language").
			Options(options...).
			Value(&chosen)
		if err := huh.NewForm(huh.NewGroup(select_)).Run(); err != nil {
			if errors.Is(err, huh.ErrUserAborted) {
				return wizardLanguage{}, ErrWizardCancelled
			}
			return wizardLanguage{}, err
		}
		for _, l := range langs {
			if l.id == chosen {
				return l, nil
			}
		}
	}
	return wizardLanguage{}, usageError{fmt.Errorf("--language is required when not running interactively (one of %s)", wizardLanguageIDs(langs))}
}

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

func newWizardCommand(deps Dependencies, goAPI goProfilerAPI, validateAPI profileValidateAPI) *cobra.Command {
	var language, dir, out string
	var catalogs []string
	cmd := &cobra.Command{
		Use:   "wizard",
		Short: "Guided Runtime Conditions workflow",
		Long: "Walk the Runtime Conditions workflow as stages: choose a language, generate a Profile " +
			"from the workload's declarations, validate it, then pick a fulfillment. Interactive when " +
			"stdin is a terminal; otherwise all choices come from flags.",
		Args:              usageArgs(cobra.NoArgs),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			stdout := cmd.OutOrStdout()
			fmt.Fprintln(stdout, "Runtime Conditions workflow:")
			for i, stage := range wizardStages() {
				fmt.Fprintf(stdout, "  %d. %s: %s\n", i+1, stage.name, stage.detail)
			}
			lang, err := chooseWizardLanguage(cmd, language)
			if err != nil {
				return err
			}
			fmt.Fprintf(stdout, "\nStage 1 (language): %s\n", lang.display)
			fmt.Fprintf(stdout, "Stage 2 (generate): profiling %s in %s\n", lang.id, dir)
			if err := runWizardGenerate(cmd, deps, goAPI, lang.id, dir, out); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "Stage 2 done: Profile written to %s\n", out)
			fmt.Fprintf(stdout, "Stage 3 (validate): validating %s\n", out)
			if err := validateProfileFile(cmd.Context(), validateAPI, out, catalogs, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
				return err
			}
			fmt.Fprintln(stdout, "Stage 3 done")
			fmt.Fprintln(stdout, "Stage 4 (next steps): local dev binder, Kratix deploy, or docs")
			return nil
		},
	}
	cmd.Flags().StringVar(&language, "language", "", "workload language: "+wizardLanguageIDs(wizardLanguages())+" (required when not interactive)")
	cmd.Flags().StringVar(&dir, "dir", ".", "workload directory to profile")
	cmd.Flags().StringVar(&out, "out", "profile.yaml", "where to write the generated Profile")
	cmd.Flags().StringArrayVar(&catalogs, "catalog", nil, "directory of extension definitions to validate against instead of downloading them (repeatable)")
	return cmd
}
