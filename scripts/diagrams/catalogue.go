package main

import (
	"fmt"
	"sort"
)

// Catalogue is web-docs/components.yaml: what the reference clusters run and where the diagram places it.
type Catalogue struct {
	Layers     []CatLayer            `yaml:"layers"`
	Fixed      map[string][]Part     `yaml:"fixed"`
	Logos      map[string]LogoStyle  `yaml:"logos"`
	Components ordered[CatComponent] `yaml:"components"`
}

type CatLayer struct {
	ID    string `yaml:"id"`
	Title string `yaml:"title"`
	Tool  Part   `yaml:"tool"`
}

// Part is a labelled box with an optional logo file under design/assets/.
type Part struct {
	Label string `yaml:"label"`
	Logo  string `yaml:"logo"`
}

// CatComponent is one id: shown in a layer, listed as plumbing, or hidden.
type CatComponent struct {
	Label    string `yaml:"label"`
	Layer    string `yaml:"layer"`
	Logo     string `yaml:"logo"`
	Plumbing bool   `yaml:"plumbing"`
	Hidden   bool   `yaml:"hidden"`
}

func loadCatalogue(path string) (Catalogue, error) {
	var c Catalogue
	if err := readYAML(path, &c); err != nil {
		return c, err
	}
	for file, s := range c.Logos {
		if s.Backing != "" && s.Backing != "light" {
			return c, fmt.Errorf("%s: logo %s: backing %q is not light", path, file, s.Backing)
		}
	}
	return c, nil
}

// layersView places the deployed components: each layer draws its fixed parts, the slot if it holds it, then the shown components whose layer it is, in catalogue order and once per label, and the plumbing of its layer under them.
func layersView(cat Catalogue, cfg LayersConfig, deployed map[string][]string) (LayersView, error) {
	known := map[string]CatComponent{}
	for _, e := range cat.Components {
		known[e.Key] = e.Val
	}
	used := map[string]bool{}
	for cluster, ids := range deployed {
		for _, id := range ids {
			if _, ok := known[id]; !ok {
				return LayersView{}, fmt.Errorf("component %s (cluster %s) has no entry in the catalogue", id, cluster)
			}
			used[id] = true
		}
	}
	shown := map[string][]Component{}
	plumbing := map[string][]string{}
	seen := map[string]bool{}
	for _, e := range cat.Components {
		c := e.Val
		if !used[e.Key] || c.Hidden || seen[c.Layer+"/"+c.Label] {
			continue
		}
		seen[c.Layer+"/"+c.Label] = true
		if c.Plumbing {
			plumbing[c.Layer] = append(plumbing[c.Layer], c.Label)
		} else {
			shown[c.Layer] = append(shown[c.Layer], Component{Label: c.Label, Logo: c.Logo})
		}
	}
	view := LayersView{Title: cfg.Title, Description: cfg.Description, AppliedBy: cfg.AppliedBy, PlumbingPrefix: cfg.PlumbingPrefix}
	slotPlaced := cfg.Slot.Label == ""
	for _, l := range cat.Layers {
		layer := Layer{Title: l.Title, Tool: Component{Label: l.Tool.Label, Logo: l.Tool.Logo}, Plumbing: plumbing[l.ID]}
		for _, p := range cat.Fixed[l.ID] {
			layer.Components = append(layer.Components, Component{Label: p.Label, Logo: p.Logo})
		}
		if cfg.Slot.Label != "" && cfg.Slot.Layer == l.ID {
			layer.Components = append(layer.Components, Component{Label: cfg.Slot.Label, Slot: true})
			slotPlaced = true
		}
		layer.Components = append(layer.Components, shown[l.ID]...)
		view.Layers = append(view.Layers, layer)
	}
	if !slotPlaced {
		return LayersView{}, fmt.Errorf("slot layer %q is not a layer of the catalogue", cfg.Slot.Layer)
	}
	return view, nil
}

// logoFiles lists the logo files the catalogue uses, sorted.
func (cat Catalogue) logoFiles() []string {
	files := map[string]bool{}
	add := func(f string) {
		if f != "" {
			files[f] = true
		}
	}
	for _, l := range cat.Layers {
		add(l.Tool.Logo)
	}
	for _, ps := range cat.Fixed {
		for _, p := range ps {
			add(p.Logo)
		}
	}
	for _, e := range cat.Components {
		add(e.Val.Logo)
	}
	list := make([]string, 0, len(files))
	for f := range files {
		list = append(list, f)
	}
	sort.Strings(list)
	return list
}
