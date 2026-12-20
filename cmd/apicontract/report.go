package main

import (
	"fmt"
	"strings"
)

// HasErrors reports whether any ref had an error-class finding.
func HasErrors(reps []Report) bool {
	for _, r := range reps {
		if len(r.Errors) > 0 {
			return true
		}
	}
	return false
}

// HasWarnings reports whether any ref had a warning-class finding (argument or verb drift, e.g.
// the CVE-2026-30868 GET->POST tightening class). This is deliberately independent of
// HasErrors: verb drift does not change the exit code (it must not force a hard CI
// failure), but the workflow needs a distinct signal so a warnings-only run still files
// or updates the api-drift issue instead of finishing silently green (#93).
func HasWarnings(reps []Report) bool {
	for _, r := range reps {
		if len(r.Warnings) > 0 {
			return true
		}
	}
	return false
}

// GitHubOutputs renders the `drift`/`warnings` step outputs consumed by
// api-contract.yml. `drift` gates the hard-fail + close-when-clean steps; `warnings`
// (OR'd with drift) gates issue creation/update and blocks the close-when-clean step
// while verb drift is still live. Written to $GITHUB_OUTPUT by main.
func GitHubOutputs(reps []Report) string {
	return fmt.Sprintf("drift=%t\nwarnings=%t\n", HasErrors(reps), HasWarnings(reps))
}

// RenderMarkdown produces the issue body summarising drift across refs.
func RenderMarkdown(reps []Report) string {
	var b strings.Builder
	b.WriteString("## OPNsense API contract check\n\n")
	clean := true
	for _, r := range reps {
		if len(r.Errors) > 0 || len(r.Warnings) > 0 || len(r.Shared) > 0 || len(r.Unresolved) > 0 {
			clean = false
		}
	}
	if clean {
		b.WriteString("No drift detected across checked refs.\n")
		return b.String()
	}
	for _, r := range reps {
		fmt.Fprintf(&b, "### `%s`\n\n", r.Ref)
		if len(r.Shared) > 0 {
			b.WriteString("**Shared routes by provider**\n\n")
			b.WriteString("| Endpoint | Path | Controller | Advertised methods |\n|---|---|---|---|\n")
			for _, m := range r.Shared {
				fmt.Fprintf(&b, "| `%s` | `%s` | `%s` | %v |\n", m.Endpoint, m.Path, m.Provider, m.Methods)
			}
			b.WriteString("\n")
		}
		if len(r.Unresolved) > 0 {
			b.WriteString("**Positional arguments unverified (signature unavailable)**\n\n")
			for _, m := range r.Unresolved {
				fmt.Fprintf(&b, "- `%s` (`%s`) - `%s`\n", m.Endpoint, m.Path, m.Provider)
			}
			b.WriteString("\n")
		}
		if len(r.Errors) == 0 && len(r.Warnings) == 0 {
			b.WriteString("No drift detected in verified contracts.\n\n")
			continue
		}
		if len(r.Errors) > 0 {
			b.WriteString("**Missing endpoints (breaking — endpoint not found in source):**\n\n")
			b.WriteString("| Endpoint | Path | Detail |\n|---|---|---|\n")
			for _, f := range r.Errors {
				fmt.Fprintf(&b, "| `%s` | `%s` | %s |\n", f.Endpoint, f.OurPath, f.Detail)
			}
			b.WriteString("\n")
		}
		// apidriftenrich reads the section heading to classify each finding.
		for _, section := range []struct {
			kind    FindingKind
			heading string
		}{
			{KindVerb, "**Verb drift (warning — method may have changed):**"},
			{KindArguments, "**Positional argument drift (warning)**"},
		} {
			started := false
			for _, f := range r.Warnings {
				if f.Kind != section.kind {
					continue
				}
				if !started {
					b.WriteString(section.heading + "\n\n| Endpoint | Path | Detail |\n|---|---|---|\n")
					started = true
				}
				fmt.Fprintf(&b, "| `%s` | `%s` | %s |\n", f.Endpoint, f.OurPath, f.Detail)
			}
			if started {
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}
