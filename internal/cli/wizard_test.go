package cli

import (
	"strings"
	"testing"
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

func TestWizardLanguageFlag(t *testing.T) {
	for _, lang := range []string{"go", "typescript", "java", "python"} {
		t.Run(lang, func(t *testing.T) {
			code, out, errOut := invoke(t, "wizard", "--language", lang, "--dir", "apps/x", "--out", "p.yaml")
			if code != 0 || errOut != "" {
				t.Fatalf("code=%d out=%q errOut=%q", code, out, errOut)
			}
			for _, want := range []string{"1. language", "2. generate", "3. validate", "4. next", lang, "apps/x", "p.yaml"} {
				if !strings.Contains(out, want) {
					t.Fatalf("output missing %q:\n%s", want, out)
				}
			}
		})
	}
}

func TestWizardUnknownLanguage(t *testing.T) {
	code, _, errOut := invoke(t, "wizard", "--language", "cobol")
	if code != 2 || !strings.Contains(errOut, "cobol") {
		t.Fatalf("code=%d errOut=%q", code, errOut)
	}
}
