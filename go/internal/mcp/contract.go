package mcp

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
)

var publicFragments = [...]string{"catalog.json", "identity.json", "oauth.json", "rankings.json", "render.json", "score_query.json", "scores.json"}

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type Contract struct {
	Name    string
	Version string
	Tools   []Tool
}

// LoadPublic reads the versioned contract files rather than deriving schemas
// from handlers. The public surface deliberately excludes main and scoring.
func LoadPublic(fsys fs.FS, dir, version string) (Contract, error) {
	if fsys == nil || version == "" {
		return Contract{}, fmt.Errorf("invalid public contract source")
	}
	c := Contract{Name: "maimai-public", Version: version}
	for _, file := range publicFragments {
		payload, err := fs.ReadFile(fsys, path.Join(dir, file))
		if err != nil {
			return Contract{}, fmt.Errorf("read contract fragment %s: %w", file, err)
		}
		var fragment struct {
			Tools []Tool `json:"tools"`
		}
		if err := json.Unmarshal(payload, &fragment); err != nil {
			return Contract{}, fmt.Errorf("parse contract fragment %s: %w", file, err)
		}
		c.Tools = append(c.Tools, fragment.Tools...)
	}
	if len(c.Tools) != 60 {
		return Contract{}, fmt.Errorf("public contract contains %d tools, expected 60", len(c.Tools))
	}
	if err := validateContract(c); err != nil {
		return Contract{}, err
	}
	return c, nil
}
func validateContract(c Contract) error {
	if c.Name == "" || c.Version == "" || len(c.Tools) == 0 {
		return fmt.Errorf("incomplete server contract")
	}
	seen := map[string]bool{}
	for _, tool := range c.Tools {
		var schema struct {
			Type string `json:"type"`
		}
		if tool.Name == "" || tool.Description == "" || json.Unmarshal(tool.InputSchema, &schema) != nil || schema.Type != "object" {
			return fmt.Errorf("incomplete tool contract %q", tool.Name)
		}
		if seen[tool.Name] {
			return fmt.Errorf("duplicate tool %q", tool.Name)
		}
		seen[tool.Name] = true
	}
	return nil
}
