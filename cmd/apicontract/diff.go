package main

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Endpoint is one endpoint the exporter calls (adapted from opnsense.ContractManifest).
type Endpoint struct {
	Name   string
	Path   string
	Method string
}

// FindingKind distinguishes hard errors from soft warnings.
type FindingKind int

const (
	KindMissing FindingKind = iota // endpoint absent from source -> error
	KindVerb                       // method not advertised by source -> warning
)

// Finding is a single drift observation.
type Finding struct {
	Endpoint  string
	OurPath   string
	OurMethod string
	Kind      FindingKind
	Detail    string
}

type providerMatch struct {
	Endpoint string
	Path     string
	Provider string
	Methods  []string
}

// Report groups findings for one ref.
type Report struct {
	Ref      string
	Shared   []providerMatch
	Errors   []Finding // missing paths
	Warnings []Finding // verb drift
}

// normalize canonicalises a path for comparison. OPNsense's parser snake_cases
// action-method names (searchGateway -> search_gateway, systemDisk -> system_disk),
// while our endpoint map keeps the original camelCase. Lowercasing and removing
// underscores collapses both spellings so they compare equal. Path "/" separators
// are preserved so the prefix logic in match() still respects command boundaries.
func normalize(p string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(p, "api/")), "_", "")
}

// match retains all providers at the longest matching command boundary.
// Positional arguments may follow a command.
func match(ourPath string, ups []UpstreamEndpoint) []UpstreamEndpoint {
	np := normalize(ourPath)
	var matches []UpstreamEndpoint
	longest := 0
	for _, e := range ups {
		ep := normalize(e.Path)
		if len(ep) < longest || (np != ep && !strings.HasPrefix(np, ep+"/")) {
			continue
		}
		if len(ep) > longest {
			longest = len(ep)
			matches = matches[:0]
		}
		matches = append(matches, e)
	}
	slices.SortFunc(matches, func(a, b UpstreamEndpoint) int {
		if c := strings.Compare(a.provider(), b.provider()); c != 0 {
			return c
		}
		return slices.Compare(a.Methods, b.Methods)
	})
	// Repeated identical evidence is one observation. Keep conflicting
	// verbs separate even in old manifests with no provider identity.
	return slices.CompactFunc(matches, func(a, b UpstreamEndpoint) bool {
		return a.provider() == b.provider() && slices.Equal(a.Methods, b.Methods)
	})
}

func methodAllowed(our string, advertised []string) bool {
	for _, m := range advertised {
		if strings.EqualFold(m, our) {
			return true
		}
	}
	return false
}

// Diff compares our endpoints against the upstream list. exempt endpoint names
// are never reported as missing. The CLI passes no exemptions.
func Diff(ours []Endpoint, ups []UpstreamEndpoint, exempt map[string]bool) Report {
	var rep Report
	for _, o := range ours {
		if exempt[o.Name] {
			continue
		}
		matches := match(o.Path, ups)
		if len(matches) == 0 {
			rep.Errors = append(rep.Errors, Finding{
				Endpoint: o.Name, OurPath: o.Path, OurMethod: o.Method,
				Kind: KindMissing, Detail: "no matching controller/command in OPNsense source",
			})
			continue
		}
		for _, e := range matches {
			if len(matches) > 1 {
				rep.Shared = append(rep.Shared, providerMatch{Endpoint: o.Name, Path: o.Path, Provider: e.provider(), Methods: e.Methods})
			}
			// Verb drift is reported in one direction only: we issue a GET but the
			// source no longer advertises GET (the CVE-2026-30868 GET->POST tightening
			// class). The reverse — we POST to an endpoint the parser labels GET — is
			// pervasive noise: OPNsense's parser infers methods heuristically and
			// under-reports POST for model "search" endpoints that in fact accept both,
			// so flagging it would warn on many endpoints we call successfully.
			if strings.EqualFold(o.Method, "GET") && len(e.Methods) > 0 && !methodAllowed("GET", e.Methods) {
				detail := fmt.Sprintf("exporter uses GET; source advertises %v (endpoint may now require POST)", e.Methods)
				if len(matches) > 1 || e.provider() != "unknown" {
					detail = fmt.Sprintf("`%s` - %s", e.provider(), detail)
				}
				rep.Warnings = append(rep.Warnings, Finding{
					Endpoint: o.Name, OurPath: o.Path, OurMethod: o.Method,
					Kind:   KindVerb,
					Detail: detail,
				})
			}
		}
	}
	sort.Slice(rep.Errors, func(i, j int) bool { return rep.Errors[i].Endpoint < rep.Errors[j].Endpoint })
	sort.SliceStable(rep.Warnings, func(i, j int) bool { return rep.Warnings[i].Endpoint < rep.Warnings[j].Endpoint })
	return rep
}
