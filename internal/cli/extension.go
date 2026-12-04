package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/runtimeconditions/rc-cli/internal/validate"
)

// slugPattern is the shape of an extension namespace or name: lowercase words
// separated by dashes, starting with a letter.
var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// interfaceTypePattern is the shape of an interface type name: lowercase words
// with dashes or underscores, starting with a letter (e.g. service, key_value).
var interfaceTypePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// maxInterfaceTypes caps how many interface types a scaffolded extension
// declares: an extension's vocabulary is meant to stay small (three or less).
const maxInterfaceTypes = 3

// defaultInterfaceType is declared when no interface types are given.
const defaultInterfaceType = "service"

// normalizeInterfaceTypes flattens comma-separated values, trims them, and
// validates the list: names must be interface-type slugs, unique, and at most
// maxInterfaceTypes. Empty input yields the default service type.
func normalizeInterfaceTypes(values []string) ([]string, error) {
	var types []string
	for _, value := range values {
		for _, name := range strings.Split(value, ",") {
			if name = strings.TrimSpace(name); name != "" {
				types = append(types, name)
			}
		}
	}
	if len(types) == 0 {
		return []string{defaultInterfaceType}, nil
	}
	if len(types) > maxInterfaceTypes {
		return nil, usageError{fmt.Errorf("at most %d interface types, got %d (%s)", maxInterfaceTypes, len(types), strings.Join(types, ", "))}
	}
	seen := make(map[string]bool, len(types))
	for _, name := range types {
		if !interfaceTypePattern.MatchString(name) {
			return nil, usageError{fmt.Errorf("interface type %q must be lowercase letters, digits, dashes or underscores, starting with a letter", name)}
		}
		if seen[name] {
			return nil, usageError{fmt.Errorf("duplicate interface type %q", name)}
		}
		seen[name] = true
	}
	return types, nil
}

// chooseWizardInterfaceTypes resolves the interface types from the
// --interface-types flag, prompting interactively when the flag is absent and
// stdin is a terminal; an empty answer defaults to service. Non-interactive
// runs without the flag default to service as well.
func chooseWizardInterfaceTypes(cmd *cobra.Command, flag []string) ([]string, error) {
	if len(flag) > 0 || !isTerminal(cmd) {
		return normalizeInterfaceTypes(flag)
	}
	value, err := runWizardInput(cmd, "Interface types for the kind, comma-separated (enter for "+defaultInterfaceType+")", defaultInterfaceType)
	if err != nil {
		return nil, err
	}
	return normalizeInterfaceTypes(strings.Split(value, ","))
}

const extensionDefinitionTemplate = `apiVersion: runtimeconditions.io/v1alpha1
kind: RuntimeConditionsExtensionDefinition
metadata:
  id: %s
  version: %s
spec:
  kinds:
  - name: %s
%s  conditionFields:
  - name: endpoint
    appliesToKinds:
    - %s
    appliesToInterfaceTypes:
    - %s
  interfaceFields:
  - name: url
    targetKind: %s
    targetType: %s
`

const extensionExampleTemplate = `apiVersion: runtimeconditions.io/v1alpha1
kind: RuntimeConditionsProfile

metadata:
  name: %s-%s-example

workload:
  uri: urn:runtimeconditions:example:%s-%s

extensions:
  - %s:%s

conditions:
  - name: example
    kind: %s
    interface:
      type: %s
      url: https://example.invalid
`

const extensionReadmeTemplate = `# %s/%s

Extension definition scaffolded by ` + "`rc extension scaffold`" + `.

## Layout

- ` + "`releases/<version>/runtimeconditions.extension.yaml`" + `: the extension definition
- ` + "`examples/`" + `: example Profiles that use the extension

## Validate

` + "```console" + `
$ rc extension validate .
` + "```" + `

Kind names must stay namespaced under ` + "`%s.`" + ` (see the extension specification).
`

// scaffoldExtension writes a base extension template under dir/<namespace>/<name>
// and returns the created directory. It refuses to overwrite an existing one.
// interfaceTypes are declared for the kind (default service); the condition and
// interface fields stay placeholders scoped to the first interface type.
func scaffoldExtension(stdout io.Writer, dir, namespace, name, version string, interfaceTypes []string) (string, error) {
	for _, slug := range []struct{ label, value string }{{"namespace", namespace}, {"name", name}} {
		if !slugPattern.MatchString(slug.value) {
			return "", usageError{fmt.Errorf("%s %q must be lowercase letters, digits and dashes, starting with a letter", slug.label, slug.value)}
		}
	}
	if version == "" {
		version = "0.1.0"
	}
	target := filepath.Join(dir, namespace, name)
	if _, err := os.Stat(target); err == nil {
		return "", fmt.Errorf("%s already exists: refusing to overwrite it", target)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	interfaceTypes, err := normalizeInterfaceTypes(interfaceTypes)
	if err != nil {
		return "", err
	}
	kind := namespace + "." + name
	id := validate.ExtensionIDURL(namespace, name, version)
	var types strings.Builder
	types.WriteString("  interfaceTypes:\n")
	for _, interfaceType := range interfaceTypes {
		fmt.Fprintf(&types, "  - name: %s\n    targetKind: %s\n", interfaceType, kind)
	}
	first := interfaceTypes[0]
	files := map[string]string{
		filepath.Join("releases", version, validate.DefinitionFile): fmt.Sprintf(extensionDefinitionTemplate, id, version, kind, types.String(), kind, first, kind, first),
		filepath.Join("examples", "example-profile.yaml"):           fmt.Sprintf(extensionExampleTemplate, namespace, name, namespace, name, id, version, kind, first),
		"README.md": fmt.Sprintf(extensionReadmeTemplate, namespace, name, namespace),
	}
	relative := make([]string, 0, len(files))
	for rel := range files {
		relative = append(relative, rel)
	}
	sort.Strings(relative)
	for _, rel := range relative {
		path := filepath.Join(target, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte(files[rel]), 0o644); err != nil {
			return "", err
		}
		fmt.Fprintf(stdout, "  created %s\n", path)
	}
	return target, nil
}

func newExtensionScaffoldCommand() *cobra.Command {
	var namespace, name, dir, version string
	var interfaceTypes []string
	cmd := &cobra.Command{
		Use:   "scaffold",
		Short: "Scaffold a new extension definition",
		Long: "Scaffold a base extension template under <dir>/<namespace>/<name>: a first release " +
			"definition, an example Profile, and a README. The definition declares the kind and its " +
			"interface types (default service, at most three), with placeholder condition and interface " +
			"fields. The namespace and name are prompted for when not passed as flags and stdin is a " +
			"terminal. Kind names are generated namespaced under <namespace>. as the specification requires.",
		Example:           "  rc extension scaffold --namespace acme --name widgets\n  rc extension scaffold --namespace acme --name widgets --interface-types service,http\n  rc extension scaffold --dir ~/extensions/catalog",
		Args:              usageArgs(cobra.NoArgs),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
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
			fmt.Fprintln(cmd.OutOrStdout(), "Scaffolding extension:")
			target, err := scaffoldExtension(cmd.OutOrStdout(), dir, namespace, name, version, interfaceTypes)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Scaffolded %s/%s at %s\n", namespace, name, target)
			fmt.Fprintln(cmd.OutOrStdout(), "Next: edit the definition, run `rc extension validate "+target+"`, then open a PR.")
			return nil
		},
	}
	cmd.Flags().StringVar(&namespace, "namespace", "", "extension namespace, e.g. azure, stripe, slack, rc (required when not interactive)")
	cmd.Flags().StringVar(&name, "name", "", "extension or service name, e.g. eventgrid, api, bot, sqlite (required when not interactive)")
	cmd.Flags().StringVar(&dir, "dir", ".", "parent directory to create <namespace>/<name> in (in the extensions repo, use --dir catalog)")
	cmd.Flags().StringVar(&version, "version", "0.1.0", "version of the first release to scaffold")
	cmd.Flags().StringSliceVar(&interfaceTypes, "interface-types", nil, "interface types to declare for the kind, comma-separated (default \"service\", at most 3; prompted when interactive)")
	return cmd
}

// extensionReport is the JSON shape of `rc extension validate --output json`.
type extensionReport struct {
	Extensions []validate.ExtensionResult `json:"extensions"`
	Valid      int                        `json:"valid"`
	Invalid    int                        `json:"invalid"`
}

// printExtensionResults writes the per-extension status map and the cumulative
// total. It returns an error when any extension is invalid.
func printExtensionResults(stdout io.Writer, results []validate.ExtensionResult, format string) error {
	valid, invalid := 0, 0
	for _, result := range results {
		if result.Valid() {
			valid++
		} else {
			invalid++
		}
	}
	switch format {
	case "text":
		for _, result := range results {
			status := "valid"
			if !result.Valid() {
				status = "invalid"
			}
			fmt.Fprintf(stdout, "%s: %s\n", result.Name, status)
			fmt.Fprintf(stdout, "  %s\n", result.Path)
			for _, problem := range result.Problems {
				fmt.Fprintf(stdout, "  - %s\n", problem)
			}
		}
		fmt.Fprintf(stdout, "%d valid, %d invalid (%d extensions)\n", valid, invalid, len(results))
	case "json":
		encoded, err := json.MarshalIndent(extensionReport{Extensions: results, Valid: valid, Invalid: invalid}, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, string(encoded))
	default:
		return usageError{fmt.Errorf("unknown output format %q: want text or json", format)}
	}
	if invalid > 0 {
		return fmt.Errorf("%d of %d extensions are invalid", invalid, len(results))
	}
	return nil
}

func newExtensionValidateCommand() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "validate <path>...",
		Short: "Validate extension definitions against the extension specification",
		Long: "Validate a single extension definition file, one extension directory, or a whole catalog " +
			"tree. Each extension is reported by name and version with its status: valid, or the list of " +
			"validation errors, followed by a cumulative total. Exits non-zero when any extension is invalid.",
		Example:           "  rc extension validate catalog/aws/s3\n  rc extension validate catalog --output json",
		Args:              usageArgs(cobra.MinimumNArgs(1)),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			results, err := validate.ValidateExtensions(args)
			if err != nil {
				return err
			}
			return printExtensionResults(cmd.OutOrStdout(), results, output)
		},
	}
	cmd.Flags().StringVar(&output, "output", "text", "output format: text or json")
	return cmd
}

func newExtensionCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "extension",
		Short:             "Scaffold and validate extension definitions",
		Long:              "Commands for extension contributors: scaffold a new extension definition and validate definitions against the extension specification.",
		Args:              usageArgs(cobra.NoArgs),
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	cmd.AddCommand(newExtensionScaffoldCommand(), newExtensionValidateCommand())
	return cmd
}
