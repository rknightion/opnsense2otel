// Command apicontract diffs the exporter's endpoint manifest against OPNsense
// source endpoint lists (one JSON file per ref, produced by extract.py).
//
// Usage:
//
//	apicontract --ref master=upstream-master.json --ref stable/26.1=upstream-stable.json [--out report.md]
//
// Exit code 0 = no missing endpoints; 1 = drift (missing endpoints) found;
// 2 = usage/IO error. Verb or argument drift is reported but does not change the exit code; it is
// surfaced to CI via the `warnings` step output (see GitHubOutputs) so a warnings-only
// run still files/updates the api-drift issue instead of finishing silently green.
package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/rknightion/opnsense2otel/v6/opnsense"
)

type refFlag struct {
	pairs []struct{ name, path string }
}

func (r *refFlag) String() string { return "" }
func (r *refFlag) Set(v string) error {
	name, path, ok := strings.Cut(v, "=")
	if !ok {
		return fmt.Errorf("expected name=path, got %q", v)
	}
	r.pairs = append(r.pairs, struct{ name, path string }{name, path})
	return nil
}

// Counts reflect path components appended after defaultEndpoints() by
// backup.go, captiveportal.go, pftop.go and zerotier.go. Traffic identifiers
// share one comma-separated component. Query strings supply no path arguments.
var runtimeArguments = map[opnsense.EndpointName]int{
	"backupDiff":                 3,
	"captivePortalVoucherGroups": 1,
	"captivePortalVouchers":      2,
	"trafficTop":                 1,
	"zerotierNetworkInfo":        1,
}

func manifestEndpoints() []Endpoint {
	manifest := opnsense.ContractManifest()
	out := make([]Endpoint, 0, len(manifest))
	for name, ec := range manifest {
		out = append(out, Endpoint{Name: string(name), Path: string(ec.Path), Method: ec.Method, RuntimeArguments: runtimeArguments[name]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "history" {
		if err := history(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	var refs refFlag
	out := flag.String("out", "", "write the markdown report to this file as well as stdout")
	flag.Var(&refs, "ref", "name=path-to-upstream.json (repeatable)")
	flag.Parse()

	if len(refs.pairs) == 0 {
		fmt.Fprintln(os.Stderr, "at least one --ref name=path is required")
		os.Exit(2)
	}

	ours := manifestEndpoints()
	var reports []Report
	for _, p := range refs.pairs {
		ups, err := loadUpstream(p.path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ref %s: %v\n", p.name, err)
			os.Exit(2)
		}
		// Check every manifest path against source. The on-demand live
		// contract suite separately checks requests and response schemas
		// on the configured lab profiles.
		rep := Diff(ours, ups, nil)
		rep.Ref = p.name
		reports = append(reports, rep)
	}

	md := RenderMarkdown(reports)
	fmt.Print(md)
	if *out != "" {
		if err := os.WriteFile(*out, []byte(md), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write report: %v\n", err)
			os.Exit(2)
		}
	}

	// Emit drift/warnings step outputs so the workflow can act on verb-drift warnings
	// (file/update the api-drift issue) without them forcing a hard CI failure — the
	// exit code below is still gated on errors only (#93). GITHUB_OUTPUT is a file the
	// runner reads back as this step's outputs; appending is how Actions sets them.
	if gho := os.Getenv("GITHUB_OUTPUT"); gho != "" {
		f, err := os.OpenFile(gho, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "open GITHUB_OUTPUT: %v\n", err)
			os.Exit(2)
		}
		if _, err := f.WriteString(GitHubOutputs(reports)); err != nil {
			_ = f.Close()
			fmt.Fprintf(os.Stderr, "write GITHUB_OUTPUT: %v\n", err)
			os.Exit(2)
		}
		if err := f.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "close GITHUB_OUTPUT: %v\n", err)
			os.Exit(2)
		}
	}

	if HasErrors(reports) {
		os.Exit(1)
	}
}
