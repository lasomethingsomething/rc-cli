package validate

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// ExtensionResult is the validation status of one extension definition file.
// An empty Problems list means the definition is valid.
type ExtensionResult struct {
	Path     string   `json:"path"`
	Name     string   `json:"name"`
	ID       string   `json:"id,omitempty"`
	Version  string   `json:"version,omitempty"`
	Problems []string `json:"problems,omitempty"`
}

// Valid reports whether the definition passed validation.
func (r ExtensionResult) Valid() bool { return len(r.Problems) == 0 }

// extensionName is the short <namespace>/<name>@<version> form of an extension
// id, or the raw id when it does not follow the catalog URL layout.
func extensionName(id, version string) string {
	const prefix = "https://runtimeconditions.io/extensions/"
	if !strings.HasPrefix(id, prefix) {
		if version != "" {
			return id + "@" + version
		}
		return id
	}
	parts := strings.Split(strings.TrimPrefix(id, prefix), "/")
	if len(parts) >= 3 {
		return parts[0] + "/" + parts[1] + "@" + version
	}
	return id
}

// ValidateExtensions validates every extension definition found at or beneath
// each path (a single file or a directory tree) against the extension
// specification, including the definitions they depend on when those are found
// in the same paths. Each definition is reported once, keyed by its file.
func ValidateExtensions(paths []string) ([]ExtensionResult, error) {
	issues := &report{}
	loaded, err := loadCatalog(paths, issues)
	if err != nil {
		return nil, err
	}
	checker := newChecker(loaded, issues)
	ids := make([]Reference, 0, len(loaded.nodes))
	for id := range loaded.nodes {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].compare(ids[j]) < 0 })
	for _, id := range ids {
		checker.validateNode(id)
	}

	absRoots := make([]string, 0, len(paths))
	for _, path := range paths {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		absRoots = append(absRoots, absolute)
	}
	results := make([]ExtensionResult, 0, len(loaded.nodes))
	byPath := map[string]int{}
	byID := map[string]int{}
	for _, id := range ids {
		n := loaded.nodes[id]
		byPath[n.path] = len(results)
		byID[id.String()] = len(results)
		results = append(results, ExtensionResult{Path: n.path, Name: extensionName(n.def.Metadata.ID, n.def.Metadata.Version), ID: n.def.Metadata.ID, Version: n.def.Metadata.Version})
	}
	for _, id := range ids {
		n := loaded.nodes[id]
		if problems := namespaceProblems(n.def, n.path, absRoots); len(problems) > 0 {
			results[byPath[n.path]].Problems = append(results[byPath[n.path]].Problems, problems...)
		}
	}
	// Attribute each message to the definition file it is about; messages that
	// name an extension id instead of a file attach to that extension, and
	// anything else is reported against the catalog as a whole.
	catalog := -1
	for _, message := range issues.messages {
		attached := false
		for path, index := range byPath {
			if strings.HasPrefix(message, path+": ") {
				results[index].Problems = append(results[index].Problems, strings.TrimPrefix(message, path+": "))
				attached = true
				break
			}
		}
		if attached {
			continue
		}
		for id, index := range byID {
			if strings.HasPrefix(message, id) {
				results[index].Problems = append(results[index].Problems, message)
				attached = true
				break
			}
		}
		if !attached {
			if catalog < 0 {
				catalog = len(results)
				results = append(results, ExtensionResult{Path: "(catalog)"})
			}
			results[catalog].Problems = append(results[catalog].Problems, message)
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].Path < results[j].Path })
	return results, nil
}

// namespaceProblems enforces the spec's namespacing rule for release
// definitions: a definition stored under a releases/ directory (the
// catalog/<namespace>/<name>/releases/<version>/ layout) must name every kind
// <namespace>.*, where the namespace comes from the extension id. Definitions
// stored outside releases/ (such as the shared common vocabulary directly under
// catalog/<namespace>/<name>/) are exempt, matching the catalog namespacing
// check in the extensions repo.
func namespaceProblems(def Definition, path string, roots []string) []string {
	relative := ""
	for _, root := range roots {
		if rest, ok := strings.CutPrefix(path, root+string(filepath.Separator)); ok {
			relative = rest
			break
		}
	}
	segments := strings.Split(relative, string(filepath.Separator))
	underReleases := false
	for _, segment := range segments[:len(segments)-1] {
		if segment == "releases" {
			underReleases = true
			break
		}
	}
	if !underReleases {
		return nil
	}
	const prefix = "https://runtimeconditions.io/extensions/"
	id := def.Metadata.ID
	if !strings.HasPrefix(id, prefix) {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(id, prefix), "/")
	if len(parts) < 2 || parts[0] == "" {
		return nil
	}
	namespace := parts[0]
	var problems []string
	for _, kind := range def.Spec.Kinds {
		if !strings.HasPrefix(kind.Name, namespace+".") {
			problems = append(problems, fmt.Sprintf("kind %s is not namespaced under %s.", kind.Name, namespace))
		}
	}
	return problems
}

// ExtensionIDURL builds the canonical definition id for a namespace, name, and version.
func ExtensionIDURL(namespace, name, version string) string {
	return "https://runtimeconditions.io/extensions/" + namespace + "/" + name + "/" + version + "/" + DefinitionFile
}
