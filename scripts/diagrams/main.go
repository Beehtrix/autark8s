// Command diagrams writes the README's two architecture diagrams.
//
// Usage: go run . [--root DIR] [--out DIR]
//
// --root is the repository root (default "../.."); --out the folder the SVGs go to (default design/assets under it).
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	root := flag.String("root", "../..", "repository root")
	out := flag.String("out", "", "folder to write the SVGs to (default design/assets under the root)")
	flag.Parse()
	if err := runDiagrams(*root, *out); err != nil {
		fmt.Fprintln(os.Stderr, "diagrams:", err)
		os.Exit(1)
	}
}

// runDiagrams writes the SVGs to out, or to design/assets under root when out is empty.
func runDiagrams(root, out string) error {
	configPath := filepath.Join(root, "scripts", "diagrams", "diagrams.yaml")
	topologyPath := filepath.Join(root, "examples", "reference", "topology")
	cataloguePath := filepath.Join(root, "web-docs", "components.yaml")
	clustersPath := filepath.Join(root, "examples", "reference", "kubernetes")
	assets := filepath.Join(root, "design", "assets")
	if out == "" {
		out = assets
	}

	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	topo, err := loadTopology(topologyPath)
	if err != nil {
		return err
	}
	overview, err := renderOverview(cfg.Overview, topo)
	if err != nil {
		return fmt.Errorf("overview from %s and %s: %w", configPath, topologyPath, err)
	}
	cat, err := loadCatalogue(cataloguePath)
	if err != nil {
		return err
	}
	logos, err := loadLogos(assets, cat.logoFiles(), cat.Logos)
	if err != nil {
		return fmt.Errorf("%s: %w", cataloguePath, err)
	}
	deployed, err := deployedIDs(clustersPath)
	if err != nil {
		return err
	}
	view, err := layersView(cat, cfg.Layers, deployed)
	if err != nil {
		return fmt.Errorf("layers from %s, %s and %s: %w", cataloguePath, configPath, clustersPath, err)
	}
	layers, err := renderLayers(view, logos)
	if err != nil {
		return fmt.Errorf("layers from %s: %w", cataloguePath, err)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	for name, data := range map[string][]byte{"architecture-overview.svg": overview, "architecture-layers.svg": layers} {
		if err := os.WriteFile(filepath.Join(out, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}
