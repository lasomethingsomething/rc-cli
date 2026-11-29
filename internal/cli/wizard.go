package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/runtimeconditions/go-rc-profiler/extractor"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/runtimeconditions/rc-cli/internal/plugins"
)

// ErrWizardCancelled signals the user aborted an interactive wizard step.
var ErrWizardCancelled = errors.New("wizard cancelled")

// errNotInteractive means stdin is not a terminal, so no huh form can run.
var errNotInteractive = errors.New("not interactive")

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
	if err := huh.NewForm(huh.NewGroup(picker)).Run(); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return "", ErrWizardCancelled
		}
		return "", err
	}
	return chosen, nil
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
		{"local", "Fulfill locally with the dev binder", "binds the Profile to local resources and smoke-tests the app (rc-demos portable-profile)"},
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

// printWizardNextCommands prints the concrete commands or links for one option.
// profilePath must be absolute: the local option changes directory first.
func printWizardNextCommands(stdout io.Writer, id, profilePath string) {
	switch id {
	case "local":
		fmt.Fprintf(stdout, "  git clone https://github.com/runtimeconditions/rc-demos.git && cd rc-demos\n")
		fmt.Fprintf(stdout, "  PROFILE=%s portable-profile/scripts/run-dev.sh\n", profilePath)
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

func newWizardCommand(deps Dependencies, goAPI goProfilerAPI, validateAPI profileValidateAPI) *cobra.Command {
	var language, dir, out, next string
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
			profilePath, err := filepath.Abs(out)
			if err != nil {
				return err
			}
			fmt.Fprintf(stdout, "\nStage 1 (language): %s\n", lang.display)
			fmt.Fprintf(stdout, "Stage 2 (generate): profiling %s in %s\n", lang.id, dir)
			if err := runWizardGenerate(cmd, deps, goAPI, lang.id, dir, out); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "Stage 2 done: Profile written to %s\n", profilePath)
			fmt.Fprintf(stdout, "Stage 3 (validate): validating %s\n", profilePath)
			if err := validateProfileFile(cmd.Context(), validateAPI, out, catalogs, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
				return err
			}
			fmt.Fprintln(stdout, "Stage 3 done")
			fmt.Fprintln(stdout, "\nStage 4 (next steps):")
			chosen, err := chooseWizardNext(cmd, next)
			if err != nil {
				return err
			}
			if chosen == nil {
				for _, o := range wizardNextSteps() {
					fmt.Fprintf(stdout, "  - %s: %s\n", o.id, o.detail)
				}
				fmt.Fprintln(stdout, "rerun with --next <local|kratix|docs> to print the commands for one option")
				return nil
			}
			fmt.Fprintf(stdout, "  %s: %s\n", chosen.id, chosen.detail)
			printWizardNextCommands(stdout, chosen.id, profilePath)
			return nil
		},
	}
	cmd.Flags().StringVar(&language, "language", "", "workload language: "+wizardLanguageIDs(wizardLanguages())+" (required when not interactive)")
	cmd.Flags().StringVar(&dir, "dir", ".", "workload directory to profile")
	cmd.Flags().StringVar(&out, "out", "profile.yaml", "where to write the generated Profile")
	cmd.Flags().StringArrayVar(&catalogs, "catalog", nil, "directory of extension definitions to validate against instead of downloading them (repeatable)")
	cmd.Flags().StringVar(&next, "next", "", "fulfillment to show commands for: local, kratix or docs (default prints all options)")
	return cmd
}
