package main

import (
	"encoding/json"
	"fmt"
	"os"
)

type Parameter struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
}

// UpstreamEndpoint is one API endpoint as extracted from OPNsense source by
// tools/opnsense_api_contract/extract.py.
type UpstreamEndpoint struct {
	Repository     string      `json:"repository,omitempty"`
	Plugin         string      `json:"plugin,omitempty"`
	ControllerPath string      `json:"controller_path,omitempty"`
	Module         string      `json:"module"`
	Controller     string      `json:"controller"`
	Command        string      `json:"command"`
	Methods        []string    `json:"methods"`
	Path           string      `json:"path"`
	Parameters     []Parameter `json:"parameters"` // nil means unknown, [] means declared without arguments
}

// Older manifests have no provenance. Keep their verb evidence without
// guessing which plugin supplied it.
func (e UpstreamEndpoint) provider() string {
	source := e.ControllerPath
	if source == "" {
		source = e.Plugin
	}
	if source == "" && e.Repository == "" {
		return "unknown"
	}
	if e.Repository == "" || source == "" {
		return e.Repository + source
	}
	return e.Repository + "/" + source
}

// loadUpstream reads a JSON array produced by extract.py.
func loadUpstream(path string) ([]UpstreamEndpoint, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read upstream file: %w", err)
	}
	var out []UpstreamEndpoint
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse upstream JSON: %w", err)
	}
	return out, nil
}
