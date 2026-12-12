package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// cluster is a topology cluster file with one worker node per host given.
func cluster(name string, id int, hosts ...string) string {
	var b strings.Builder
	b.WriteString("name: " + name + "\nid: " + string(rune('0'+id)) + "\nnode_pools:\n  workers:\n    nodes:\n")
	for i, h := range hosts {
		b.WriteString("      " + name + "-worker-" + string(rune('1'+i)) + ": { host: " + h + " }\n")
	}
	return b.String()
}

// topologyDir writes hosts host-1..host-3 and the clusters given, as file name to content.
func topologyDir(t *testing.T, clusters map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for _, h := range []string{"host-1", "host-2", "host-3"} {
		write(t, filepath.Join(dir, "hosts", h+".yaml"), "name: "+h+"\n")
	}
	for name, content := range clusters {
		write(t, filepath.Join(dir, "clusters", name+".yaml"), content)
	}
	return dir
}

func overviewConfig(captions ...string) OverviewConfig {
	cfg := OverviewConfig{Title: "T", Description: "D", HostCaption: "libvirt", Captions: map[string]string{}}
	for _, c := range captions {
		cfg.Captions[c] = "caption of " + c
	}
	return cfg
}

func mustOverview(t *testing.T, dir string, cfg OverviewConfig) string {
	t.Helper()
	topo, err := loadTopology(dir)
	if err != nil {
		t.Fatal(err)
	}
	out, err := renderOverview(cfg, topo)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestNodeLabelDropsTheClusterPrefix(t *testing.T) {
	dir := topologyDir(t, map[string]string{"ci": cluster("ci", 1, "host-1")})
	out := mustOverview(t, dir, overviewConfig("ci"))
	if !strings.Contains(out, ">worker-1</text>") || strings.Contains(out, "ci-worker-1") {
		t.Fatalf("node label not shortened:\n%s", out)
	}
}

func TestClustersTakeColoursByIDInOrderAndCycle(t *testing.T) {
	dir := topologyDir(t, map[string]string{
		"a": cluster("a", 4, "host-1"), "b": cluster("b", 1, "host-1"),
		"c": cluster("c", 3, "host-1"), "d": cluster("d", 2, "host-1"),
	})
	out := mustOverview(t, dir, overviewConfig("a", "b", "c", "d"))
	order := []string{">b</text>", ">d</text>", ">c</text>", ">a</text>"}
	last := -1
	for _, o := range order {
		i := strings.Index(out, o)
		if i < last {
			t.Fatalf("clusters not in id order, %s came early", o)
		}
		last = i
	}
	// The fourth cluster, by id, takes the first colour again.
	band := strings.LastIndex(out[:strings.Index(out, ">a</text>")], "<rect")
	if !strings.Contains(out[band:], `class="f-c-a s-c-a"`) {
		t.Fatalf("fourth cluster does not cycle to c-a:\n%s", out[band:])
	}
}

func TestAClusterOnNonAdjacentHostsDrawsOneBandPerRun(t *testing.T) {
	dir := topologyDir(t, map[string]string{"x": cluster("x", 1, "host-1", "host-3")})
	out := mustOverview(t, dir, overviewConfig("x"))
	if n := strings.Count(out, ">x</text>"); n != 2 {
		t.Fatalf("want two bands named x, got %d", n)
	}
}

func TestAClusterOnAdjacentHostsDrawsOneBandAcrossThem(t *testing.T) {
	dir := topologyDir(t, map[string]string{"x": cluster("x", 1, "host-1", "host-2")})
	out := mustOverview(t, dir, overviewConfig("x"))
	if n := strings.Count(out, ">x</text>"); n != 1 {
		t.Fatalf("want one band named x, got %d", n)
	}
	if !strings.Contains(out, `x="28" y="140" width="538"`) {
		t.Fatalf("band does not span two hosts:\n%s", out)
	}
}

func TestTheRunsOfASplitClusterShareARow(t *testing.T) {
	dir := topologyDir(t, map[string]string{"x": cluster("x", 1, "host-1", "host-3")})
	out := mustOverview(t, dir, overviewConfig("x"))
	if n := strings.Count(out, `y="140" width="252"`); n != 2 {
		t.Fatalf("want both bands at y=140, got %d:\n%s", n, out)
	}
}

func TestATooLongCaptionFailsAndNamesTheCluster(t *testing.T) {
	dir := topologyDir(t, map[string]string{"x": cluster("x", 1, "host-1")})
	topo, err := loadTopology(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := overviewConfig("x")
	cfg.Captions["x"] = strings.Repeat("long ", 20)
	_, err = renderOverview(cfg, topo)
	if err == nil || !strings.Contains(err.Error(), "cluster x: name and caption need") {
		t.Fatalf("want a too-long error, got %v", err)
	}
}

func TestATooWideLegendFails(t *testing.T) {
	dir := topologyDir(t, map[string]string{"x": cluster("x", 1, "host-1")})
	topo, err := loadTopology(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := overviewConfig("x")
	cfg.Legend = Legend{Host: strings.Repeat("h", 60), Node: strings.Repeat("n", 60), Cluster: strings.Repeat("c", 60)}
	_, err = renderOverview(cfg, topo)
	if err == nil || !strings.Contains(err.Error(), "the legend needs") {
		t.Fatalf("want a legend too wide error, got %v", err)
	}
}

func TestATooLongClusterNameFailsWithAHintAboutTheName(t *testing.T) {
	name := strings.Repeat("n", 40)
	dir := topologyDir(t, map[string]string{"x": cluster(name, 1, "host-1")})
	topo, err := loadTopology(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = renderOverview(overviewConfig(name), topo)
	if err == nil || !strings.Contains(err.Error(), "shorten the cluster name") || strings.Contains(err.Error(), "caption") {
		t.Fatalf("want a cluster-name error, got %v", err)
	}
}

func TestATooLongNodeLabelFails(t *testing.T) {
	dir := topologyDir(t, map[string]string{"x": "name: x\nid: 1\nnode_pools:\n  p:\n    nodes:\n      x-" + strings.Repeat("n", 30) + ": { host: host-1 }\n"})
	topo, err := loadTopology(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = renderOverview(overviewConfig("x"), topo)
	if err == nil || !strings.Contains(err.Error(), "node label") {
		t.Fatalf("want a node-label error, got %v", err)
	}
}

func TestTheDescriptionTakesItsCountsFromTheTopology(t *testing.T) {
	dir := topologyDir(t, map[string]string{"x": cluster("x", 1, "host-1")})
	cfg := overviewConfig("x")
	cfg.Description = "{hosts} and {clusters}"
	if out := mustOverview(t, dir, cfg); !strings.Contains(out, "three hosts and one cluster") {
		t.Fatalf("counts not filled in:\n%s", out)
	}
}

func TestTheOutputFolderIsCreated(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "scripts", "diagrams", "diagrams.yaml"), "overview: {title: T, captions: {x: c}}\nlayers: {title: T}\n")
	writeCatalogueTree(t, root)
	topo := filepath.Join(root, "examples", "reference", "topology")
	write(t, filepath.Join(topo, "hosts", "host-1.yaml"), "name: host-1\n")
	write(t, filepath.Join(topo, "clusters", "x.yaml"), cluster("x", 1, "host-1"))
	out := filepath.Join(t.TempDir(), "new", "dir")
	if err := runDiagrams(root, out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "architecture-overview.svg")); err != nil {
		t.Fatal(err)
	}
}

func TestEachClusterHasItsOwnRow(t *testing.T) {
	dir := topologyDir(t, map[string]string{
		"a": cluster("a", 1, "host-1"), "b": cluster("b", 2, "host-2"),
	})
	out := mustOverview(t, dir, overviewConfig("a", "b"))
	if !strings.Contains(out, `y="140" width="252"`) || !strings.Contains(out, `y="226" width="252"`) {
		t.Fatalf("clusters on different hosts share a row:\n%s", out)
	}
}

func TestAClusterWithoutACaptionFails(t *testing.T) {
	dir := topologyDir(t, map[string]string{"x": cluster("x", 1, "host-1")})
	topo, err := loadTopology(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = renderOverview(overviewConfig(), topo)
	if err == nil || !strings.Contains(err.Error(), "cluster x has no caption") {
		t.Fatalf("want a missing-caption error, got %v", err)
	}
}

func TestANodeOnAnUnknownHostFails(t *testing.T) {
	dir := topologyDir(t, map[string]string{"x": cluster("x", 1, "host-9")})
	if _, err := loadTopology(dir); err == nil || !strings.Contains(err.Error(), "host-9") {
		t.Fatalf("want an unknown-host error, got %v", err)
	}
}

func layersConfig(logo string) LayersView {
	return LayersView{Title: "T", Description: "D", AppliedBy: "by", Layers: []Layer{{
		Title: "One\ntwo",
		Tool:  Component{Label: "Tool", Logo: logo},
		Components: []Component{
			{Label: "a"}, {Label: "b"}, {Label: "c"}, {Label: "d"}, {Label: "e"}, {Label: "f", Logo: logo},
			{Label: "yours", Slot: true},
		},
	}}}
}

func TestLayersWrapChipsToASecondRowAndGrowTheLayer(t *testing.T) {
	assets := t.TempDir()
	write(t, filepath.Join(assets, "l.svg"), "<svg/>")
	out, err := renderLayers(layersConfig("l.svg"), testLogos(t, assets, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `height="104"`) {
		t.Fatalf("a two-row layer is not 104 high:\n%s", out)
	}
}

func TestALayerWithNoComponentsIsAsTallAsItsToolChip(t *testing.T) {
	cfg := layersConfig("l.svg")
	cfg.Layers = []Layer{{Title: "Empty", Tool: Component{Label: "tool"}}}
	out, err := renderLayers(cfg, logoSource{})
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`<rect x="20" y="42" width="840" height="([0-9.]+)"`).FindStringSubmatch(string(out))
	if m == nil {
		t.Fatalf("no layer rect in %s", out)
	}
	if h, _ := strconv.ParseFloat(m[1], 64); h < chipHeight {
		t.Fatalf("layer height %v is shorter than its tool chip %v", h, chipHeight)
	}
}

// testLogos loads the logo l.svg from assets.
func testLogos(t *testing.T, assets string, styles map[string]LogoStyle) logoSource {
	t.Helper()
	logos, err := loadLogos(assets, []string{"l.svg"}, styles)
	if err != nil {
		t.Fatal(err)
	}
	return logos
}

func TestMissingLogoFilesAreAllReportedTogether(t *testing.T) {
	_, err := loadLogos(t.TempDir(), []string{"gone.svg", "also/gone.png"}, nil)
	if err == nil || !strings.Contains(err.Error(), "gone.svg") || !strings.Contains(err.Error(), "also/gone.png") {
		t.Fatalf("want one error naming both files, got %v", err)
	}
}

func TestLogoStylesCropAndBackALogo(t *testing.T) {
	assets := t.TempDir()
	write(t, filepath.Join(assets, "l.svg"), "<svg/>")
	styles := map[string]LogoStyle{"l.svg": {Backing: "light", Crop: &Crop{X: 1, Y: 2, W: 3, H: 4, ImageWidth: 5, ImageHeight: 6}}}
	out, err := renderLayers(layersConfig("l.svg"), testLogos(t, assets, styles))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`viewBox="1 2 3 4"`, `class="f-tile"`} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("missing %s", want)
		}
	}
}

func TestRunWritesTheSameBytesTwice(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "design", "assets", "l.svg"), "<svg/>")
	write(t, filepath.Join(root, "scripts", "diagrams", "diagrams.yaml"), "overview: {title: T, description: D, captions: {x: cap}}\nlayers: {title: T}\n")
	writeCatalogueTree(t, root)
	topo := filepath.Join(root, "examples", "reference", "topology")
	write(t, filepath.Join(topo, "hosts", "host-1.yaml"), "name: host-1\n")
	write(t, filepath.Join(topo, "clusters", "x.yaml"), cluster("x", 1, "host-1"))
	var first [2][]byte
	for run := 0; run < 2; run++ {
		out := t.TempDir()
		if err := runDiagrams(root, out); err != nil {
			t.Fatal(err)
		}
		for i, name := range []string{"architecture-overview.svg", "architecture-layers.svg"} {
			data, err := os.ReadFile(filepath.Join(out, name))
			if err != nil {
				t.Fatal(err)
			}
			if run == 0 {
				first[i] = data
			} else if !bytes.Equal(first[i], data) {
				t.Fatalf("%s differs between runs", name)
			}
		}
	}
}

// bothDiagrams renders the overview of a small topology and a layers diagram with a logo on a tile.
func bothDiagrams(t *testing.T) []string {
	t.Helper()
	dir := topologyDir(t, map[string]string{"a": cluster("a", 1, "host-1", "host-2"), "b": cluster("b", 2, "host-3")})
	assets := t.TempDir()
	write(t, filepath.Join(assets, "l.svg"), "<svg/>")
	styles := map[string]LogoStyle{"l.svg": {Backing: "light"}}
	layers, err := renderLayers(layersConfig("l.svg"), testLogos(t, assets, styles))
	if err != nil {
		t.Fatal(err)
	}
	return []string{mustOverview(t, dir, overviewConfig("a", "b")), string(layers)}
}

func TestOutputUsesNoCSSVariables(t *testing.T) {
	for _, out := range bothDiagrams(t) {
		if strings.Contains(out, "var(") {
			t.Fatal("output has a var(")
		}
	}
}

func TestEveryShapeAndTextHasAFillOrAStrokeAttribute(t *testing.T) {
	shape := regexp.MustCompile(`<(rect|text|path)[ >][^>]*>`)
	paintAttr := regexp.MustCompile(` (fill|stroke)="`)
	for _, out := range bothDiagrams(t) {
		for _, m := range shape.FindAllString(out, -1) {
			if !paintAttr.MatchString(m) {
				t.Fatalf("shape draws in the default black: %s", m)
			}
		}
	}
}

func TestEveryColourClassUsedHasADarkRule(t *testing.T) {
	class := regexp.MustCompile(`class="([^"]+)"`)
	for _, out := range bothDiagrams(t) {
		style := out[strings.Index(out, "<style>"):strings.Index(out, "</style>")]
		for _, m := range class.FindAllStringSubmatch(out, -1) {
			for _, c := range strings.Fields(m[1]) {
				if !strings.Contains(style, "."+c+" {") {
					t.Fatalf("class %s has no dark rule", c)
				}
			}
		}
	}
}

func TestASplitClusterCaptionsOnlyItsFirstBand(t *testing.T) {
	dir := topologyDir(t, map[string]string{"x": cluster("x", 1, "host-1", "host-3")})
	topo, err := loadTopology(dir)
	if err != nil {
		t.Fatal(err)
	}
	out, err := renderOverview(overviewConfig("x"), topo)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(out), ">x</text>"); got != 2 {
		t.Fatalf("want the name on both bands, got %d", got)
	}
	if got := strings.Count(string(out), ">caption of x</text>"); got != 1 {
		t.Fatalf("want one caption, got %d", got)
	}
}

func TestLabelsThatDoNotFitAreAllShortenedByOneRule(t *testing.T) {
	nodes := ""
	for _, n := range []string{"cp-1", "worker-1", "worker-2", "worker-3"} {
		nodes += "      x-" + n + ": { host: host-1 }\n"
	}
	nodes += "      x-worker-4: { host: host-2 }\n"
	dir := topologyDir(t, map[string]string{"x": "name: x\nid: 1\nnode_pools:\n  p:\n    nodes:\n" + nodes})
	out := mustOverview(t, dir, overviewConfig("x"))
	for _, want := range []string{">c1</text>", ">w1</text>", ">w2</text>", ">w3</text>", ">w4</text>"} {
		if !strings.Contains(out, want) {
			t.Fatalf("want %s in the band:\n%s", want, out)
		}
	}
	if strings.Contains(out, ">worker-") {
		t.Fatalf("a band mixes short and full labels:\n%s", out)
	}
}

func TestLabelsThatFitAreKept(t *testing.T) {
	dir := topologyDir(t, map[string]string{"x": cluster("x", 1, "host-1", "host-2")})
	out := mustOverview(t, dir, overviewConfig("x"))
	if !strings.Contains(out, ">worker-1</text>") || !strings.Contains(out, ">worker-2</text>") {
		t.Fatalf("labels that fit were shortened:\n%s", out)
	}
}

func TestLabelsThatShortenToTheSameLabelFail(t *testing.T) {
	nodes := ""
	for _, n := range []string{"cp-1", "compute-1", "worker-1", "worker-2"} {
		nodes += "      x-" + n + ": { host: host-1 }\n"
	}
	dir := topologyDir(t, map[string]string{"x": "name: x\nid: 1\nnode_pools:\n  p:\n    nodes:\n" + nodes})
	topo, err := loadTopology(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = renderOverview(overviewConfig("x"), topo)
	if err == nil || !strings.Contains(err.Error(), "cp-1") || !strings.Contains(err.Error(), "compute-1") {
		t.Fatalf("want an error naming the clashing labels, got %v", err)
	}
}

func TestIDOfTakesTheSegmentAfterThePlatformKindFolder(t *testing.T) {
	cases := map[string]string{
		"../../autark8s/controllers/cilium":                        "cilium",
		"../../autark8s/controllers/external-dns/provider/route53": "external-dns",
		"../../autark8s/controllers/alloy/signals/metrics":         "alloy",
		"../../autark8s/configs/oidc-rbac":                         "oidc-rbac",
		"../../../autark8s/apps/radar":                             "radar",
		"gateway":                                                  "gateway",
		"./zot":                                                    "zot",
		"my-autark8s/controllers/cilium":                           "my-autark8s",
		"platform-monitoring/extra":                                "platform-monitoring",
		"alloy-metrics-drop":                                       "alloy-metrics-drop",
		"topolvm/storage-classes.yaml":                             "",
		"alloy/alloy-ingest.sops.yaml":                             "",
		"patch.yml":                                                "",
	}
	for entry, want := range cases {
		if got, err := idOf(entry); err != nil || got != want {
			t.Errorf("idOf(%q) = %q, %v, want %q", entry, got, err, want)
		}
	}
}

// clusterDir writes a cluster folder with the given resources and components in each kustomization, and Flux components in its Kustomization.
func clusterDir(t *testing.T, resources, components, flux []string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "x")
	list := func(key string, items []string) string {
		out := key + ":\n"
		for _, i := range items {
			out += "  - " + i + "\n"
		}
		return out
	}
	write(t, filepath.Join(dir, "controllers", "kustomization.yaml"), list("resources", resources)+list("components", components))
	write(t, filepath.Join(dir, "configs", "kustomization.yaml"), "resources: []\n")
	write(t, filepath.Join(dir, "apps", "kustomization.yaml"), "resources: [zot]\n")
	write(t, filepath.Join(dir, "x.autark8s.yaml"), "kind: OCIRepository\nspec: {components: [ignored/one]}\n---\n"+list("kind: Kustomization\nspec:\n  components", flux))
	return dir
}

func TestClusterIDsReadResourcesComponentsAndTheFluxKustomization(t *testing.T) {
	dir := clusterDir(t,
		[]string{"../../autark8s/controllers/cilium", "topolvm/storage-classes.yaml"},
		[]string{"../../autark8s/controllers/alloy/signals/logs", "local-glue"},
		[]string{"flux-system/image-automation"})
	got, err := clusterIDs(dir, "x")
	if err != nil {
		t.Fatal(err)
	}
	if want := "alloy,cilium,image-automation,local-glue,zot"; strings.Join(got, ",") != want {
		t.Fatalf("got %v, want %s", got, want)
	}
}

func testCatalogue() Catalogue {
	return Catalogue{
		Layers: []CatLayer{{ID: "apps", Title: "Apps"}, {ID: "services", Title: "Cluster services"}, {ID: "host", Title: "Host"}},
		Fixed:  map[string][]Part{"host": {{Label: "AlmaLinux"}}},
		Components: ordered[CatComponent]{
			{Key: "a", Val: CatComponent{Label: "A", Layer: "apps"}},
			{Key: "b", Val: CatComponent{Label: "B", Layer: "services"}},
			{Key: "b2", Val: CatComponent{Label: "B", Layer: "services"}},
			{Key: "p", Val: CatComponent{Label: "P", Layer: "services", Plumbing: true}},
			{Key: "h", Val: CatComponent{Hidden: true}},
			{Key: "unused", Val: CatComponent{Label: "U", Layer: "apps"}},
		},
	}
}

func TestTheViewUnitesClustersAndSplitsOutPlumbingAndHidden(t *testing.T) {
	view, err := layersView(testCatalogue(), LayersConfig{}, map[string][]string{"one": {"b", "a", "h"}, "two": {"b2", "p", "a"}})
	if err != nil {
		t.Fatal(err)
	}
	names := func(cs []Component) string {
		var n []string
		for _, c := range cs {
			n = append(n, c.Label)
		}
		return strings.Join(n, ",")
	}
	if got := names(view.Layers[0].Components); got != "A" {
		t.Errorf("apps: %s", got)
	}
	if got := names(view.Layers[1].Components); got != "B" {
		t.Errorf("services: %s", got)
	}
	if got := strings.Join(view.Layers[1].Plumbing, ","); got != "P" {
		t.Errorf("also: %s", got)
	}
	if got := names(view.Layers[2].Components); got != "AlmaLinux" {
		t.Errorf("host: %s", got)
	}
}

func TestTheSlotAndTheFixedPartsComeBeforeTheDeployedComponentsOfTheirLayer(t *testing.T) {
	cat := testCatalogue()
	cat.Fixed["apps"] = []Part{{Label: "F"}}
	view, err := layersView(cat, LayersConfig{Slot: Slot{Layer: "apps", Label: "Yours"}}, map[string][]string{"one": {"a"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range view.Layers[0].Components {
		got = append(got, c.Label)
	}
	if want := "F,Yours,A"; strings.Join(got, ",") != want {
		t.Fatalf("got %v, want %s", got, want)
	}
	if !view.Layers[0].Components[1].Slot {
		t.Error("the slot is not marked")
	}
}

func TestPlumbingIsListedUnderTheLayerItNames(t *testing.T) {
	cat := testCatalogue()
	cat.Components = append(cat.Components, entry[CatComponent]{Key: "q", Val: CatComponent{Label: "Q", Layer: "apps", Plumbing: true}})
	view, err := layersView(cat, LayersConfig{}, map[string][]string{"one": {"p", "q"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(view.Layers[0].Plumbing, ",") + "|" + strings.Join(view.Layers[1].Plumbing, ","); got != "Q|P" {
		t.Fatalf("got %s", got)
	}
}

func TestASlotOnALayerThatDoesNotExistFails(t *testing.T) {
	_, err := layersView(testCatalogue(), LayersConfig{Slot: Slot{Layer: "nowhere", Label: "Yours"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "nowhere") {
		t.Fatalf("got %v", err)
	}
}

func TestADeployedIDWithoutAnEntryFailsAndNamesItAndTheCluster(t *testing.T) {
	_, err := layersView(testCatalogue(), LayersConfig{}, map[string][]string{"ci": {"a", "mystery"}})
	if err == nil || !strings.Contains(err.Error(), "mystery") || !strings.Contains(err.Error(), "ci") {
		t.Fatalf("got %v", err)
	}
}

func TestRunFailsOnAMissingLogoFileAndNamesIt(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "scripts", "diagrams", "diagrams.yaml"), "overview: {title: T, description: D, captions: {x: cap}}\nlayers: {title: T}\n")
	writeCatalogueTree(t, root)
	topo := filepath.Join(root, "examples", "reference", "topology")
	write(t, filepath.Join(topo, "hosts", "host-1.yaml"), "name: host-1\n")
	write(t, filepath.Join(topo, "clusters", "x.yaml"), cluster("x", 1, "host-1"))
	if err := os.Remove(filepath.Join(root, "design", "assets", "l.svg")); err != nil {
		t.Fatal(err)
	}
	err := runDiagrams(root, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "l.svg") {
		t.Fatalf("got %v", err)
	}
}

func TestPlumbingLinesWrapAndAFlowTooWideFails(t *testing.T) {
	lines, err := wrapPlumbing("Also:", []string{"aaaa", "bbbb", "cccc"}, 60)
	if err != nil || len(lines) < 2 {
		t.Fatalf("got %v, %v", lines, err)
	}
	if _, err := wrapPlumbing("Also:", []string{strings.Repeat("x", 80)}, 60); err == nil {
		t.Fatal("want a width error")
	}
}

// writeCatalogueTree writes a catalogue with one app, the logo it names, and a cluster that deploys it.
func writeCatalogueTree(t *testing.T, root string) {
	t.Helper()
	write(t, filepath.Join(root, "design", "assets", "l.svg"), "<svg/>")
	write(t, filepath.Join(root, "web-docs", "components.yaml"), "layers: [{id: apps, title: Apps, tool: {label: Tool, logo: l.svg}}]\nfixed: {host: [], node: []}\ncomponents: {a: {label: A, layer: apps}}\n")
	k := filepath.Join(root, "examples", "reference", "kubernetes", "x")
	write(t, filepath.Join(k, "controllers", "kustomization.yaml"), "resources: []\n")
	write(t, filepath.Join(k, "configs", "kustomization.yaml"), "resources: []\n")
	write(t, filepath.Join(k, "apps", "kustomization.yaml"), "resources: [a]\n")
	write(t, filepath.Join(k, "x.autark8s.yaml"), "kind: Kustomization\n")
}

func TestAnEntryWithNoUsableIDFailsAndNamesIt(t *testing.T) {
	for _, entry := range []string{"..", "../..", ".", "./", "git::https://x/y", "a?ref=v1", "../../autark8s/controllers/.."} {
		if _, err := idOf(entry); err == nil || !strings.Contains(err.Error(), "cannot derive a component id from "+entry) {
			t.Errorf("idOf(%q): got %v", entry, err)
		}
	}
	dir := clusterDir(t, []string{".."}, nil, nil)
	if _, err := clusterIDs(dir, "x"); err == nil || !strings.Contains(err.Error(), "cannot derive a component id from ..") {
		t.Errorf("clusterIDs: got %v", err)
	}
}

func TestACatalogueEntryWithAnUnknownKeyFailsAndNamesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "components.yaml")
	write(t, path, "layers: []\n# a comment\ncomponents:\n  a: {label: A, layer: apps, plumbng: true}\n")
	if _, err := loadCatalogue(path); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "plumbng") || !strings.Contains(err.Error(), "a (line 4)") {
		t.Fatalf("got %v", err)
	}
}

func TestAConfigWithAnUnknownKeyFailsAndNamesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "diagrams.yaml")
	write(t, path, "overview:\n  legend: {hots: a host}\n")
	if _, err := loadConfig(path); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "hots") {
		t.Fatalf("got %v", err)
	}
}

func TestATopologyFileKeepsItsKeysTheGeneratorDoesNotRead(t *testing.T) {
	dir := topologyDir(t, map[string]string{"a": cluster("a", 1, "host-1")})
	write(t, filepath.Join(dir, "clusters", "a.yaml"), cluster("a", 1, "host-1")+"extensions: [x]\n")
	if _, err := loadTopology(dir); err != nil {
		t.Fatal(err)
	}
}

// runTree writes a tree that runDiagrams accepts, for a test to break one file of.
func runTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write(t, filepath.Join(root, "scripts", "diagrams", "diagrams.yaml"), "overview: {title: T, captions: {x: c}}\nlayers: {title: T}\n")
	writeCatalogueTree(t, root)
	topo := filepath.Join(root, "examples", "reference", "topology")
	write(t, filepath.Join(topo, "hosts", "host-1.yaml"), "name: host-1\n")
	write(t, filepath.Join(topo, "clusters", "x.yaml"), cluster("x", 1, "host-1"))
	return root
}

func TestRunNamesTheFileBehindAnError(t *testing.T) {
	cases := map[string]struct{ file, content, want string }{
		"a cluster without a caption": {"scripts/diagrams/diagrams.yaml", "overview: {title: T, captions: {y: c}}\nlayers: {title: T}\n", "diagrams.yaml"},
		"a backing that is not light": {"web-docs/components.yaml", "layers: []\nlogos: {l.svg: {backing: dark}}\n", "components.yaml: logo l.svg"},
		"a deployed id with no entry": {"web-docs/components.yaml", "layers: [{id: apps, title: Apps, tool: {label: Tool}}]\ncomponents: {}\n", "components.yaml"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := runTree(t)
			write(t, filepath.Join(root, tc.file), tc.content)
			err := runDiagrams(root, t.TempDir())
			if err == nil || !strings.Contains(err.Error(), filepath.Join(root, tc.file)) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestRunWritesToTheAssetsFolderByDefault(t *testing.T) {
	root := runTree(t)
	if err := runDiagrams(root, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "design", "assets", "architecture-layers.svg")); err != nil {
		t.Fatal(err)
	}
}

func TestALabelThatDoesNotFitItsChipFailsAndNamesTheComponent(t *testing.T) {
	assets := t.TempDir()
	write(t, filepath.Join(assets, "l.svg"), "<svg/>")
	long := strings.Repeat("x", 40)
	for _, logo := range []string{"", "l.svg"} {
		cfg := layersConfig("l.svg")
		cfg.Layers[0].Components[0] = Component{Label: long, Logo: logo}
		_, err := renderLayers(cfg, testLogos(t, assets, nil))
		if err == nil || !strings.Contains(err.Error(), long) {
			t.Fatalf("logo %q: want an error naming the component, got %v", logo, err)
		}
	}
}
