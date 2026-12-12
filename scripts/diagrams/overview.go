package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	hostGap        = 18.0
	hostsTop       = 102.0
	hostHead       = 38.0
	bandHeight     = 78.0
	bandGap        = 8.0
	nodeHeight     = 36.0
	bandGapText    = 16.0
	bandInset      = 8.0
	bandTextPad    = 12.0
	nodeLabelSize  = 13.0
	nodeLabelPad   = 8.0
	legendTextSize = 12.0
	nodeInset      = 20.0
	nodeGap        = 8.0
	nodeTop        = 32.0
)

// textWidth estimates the width of s at the font size.
func textWidth(s string, size float64) float64 {
	return float64(utf8.RuneCountInString(s)) * size * 0.55
}

// fits reports whether a node label fits a node box of the given width.
func fits(label string, box float64) bool {
	return textWidth(label, nodeLabelSize)+nodeLabelPad <= box
}

var numberWords = []string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"}

func numberWord(n int) string {
	if n < len(numberWords) {
		return numberWords[n]
	}
	return strconv.Itoa(n)
}

// counted is "three hosts" or "one host".
func counted(n int, noun string) string {
	if n == 1 {
		return numberWord(n) + " " + noun
	}
	return numberWord(n) + " " + noun + "s"
}

// describe fills {hosts} and {clusters} in the description with the counts, as words.
func describe(desc string, hosts, clusters int) string {
	return strings.NewReplacer("{hosts}", counted(hosts, "host"), "{clusters}", counted(clusters, "cluster")).Replace(desc)
}

// band is a cluster's run of adjacent hosts: the first and last column, and its nodes per column.
type band struct {
	cluster     int
	first, last int
	nodes       map[int][]string
}

// bandsOf splits a cluster into one band per run of adjacent hosts it has nodes on.
func bandsOf(index int, c Cluster, hosts []string) []band {
	column := map[string]int{}
	for i, h := range hosts {
		column[h] = i
	}
	nodes := map[int][]string{}
	for _, n := range c.Nodes {
		nodes[column[n.Host]] = append(nodes[column[n.Host]], c.label(n))
	}
	var cols []int
	for col := range nodes {
		cols = append(cols, col)
	}
	sort.Ints(cols)
	var bands []band
	for _, col := range cols {
		if last := len(bands) - 1; last >= 0 && bands[last].last == col-1 {
			bands[last].last = col
			bands[last].nodes[col] = nodes[col]
			continue
		}
		bands = append(bands, band{cluster: index, first: col, last: col, nodes: map[int][]string{col: nodes[col]}})
	}
	return bands
}

// nodeBoxWidth is the width of one node box on a host that holds n nodes of a cluster.
func nodeBoxWidth(hostWidth float64, n int) float64 {
	slots := max(2, n)
	return (hostWidth - 2*nodeInset - nodeGap*float64(slots-1)) / float64(slots)
}

// needsShortLabels reports whether a label in the band is wider than its node box.
func (b band) needsShortLabels(hostWidth float64) bool {
	for _, labels := range b.nodes {
		for _, nodeLabel := range labels {
			if !fits(nodeLabel, nodeBoxWidth(hostWidth, len(labels))) {
				return true
			}
		}
	}
	return false
}

// shortLabelClash returns two labels of the band that shorten to the same label.
func (b band) shortLabelClash() ([2]string, bool) {
	seen := map[string]string{}
	for col := b.first; col <= b.last; col++ {
		for _, nodeLabel := range b.nodes[col] {
			short := shortLabel(nodeLabel)
			if other, ok := seen[short]; ok {
				return [2]string{other, nodeLabel}, true
			}
			seen[short] = nodeLabel
		}
	}
	return [2]string{}, false
}

// shortLabel is a numbered label's first letter and its number, "worker-2" as "w2"; any other label stays.
func shortLabel(label string) string {
	i := strings.LastIndex(label, "-")
	if i < 1 {
		return label
	}
	if _, err := strconv.Atoi(label[i+1:]); err != nil {
		return label
	}
	return label[:1] + label[i+1:]
}

// renderOverview draws the hosts, and each cluster as bands across the hosts it runs on.
func renderOverview(cfg OverviewConfig, t Topology) ([]byte, error) {
	if len(t.Hosts) == 0 || len(t.Clusters) == 0 {
		return nil, fmt.Errorf("the topology has no hosts or no clusters")
	}
	for _, c := range t.Clusters {
		if cfg.Captions[c.Name] == "" {
			return nil, fmt.Errorf("cluster %s has no caption", c.Name)
		}
		if len(c.Nodes) == 0 {
			return nil, fmt.Errorf("cluster %s has no nodes", c.Name)
		}
	}
	nHosts := float64(len(t.Hosts))
	hostWidth := (contentWidth - hostGap*(nHosts-1)) / nHosts
	hostX := func(i int) float64 { return margin + float64(i)*(hostWidth+hostGap) }

	bottom := hostsTop + hostHead + float64(len(t.Clusters))*(bandHeight+bandGap) + 2
	c := newCanvas(bottom+100, cfg.Title, describe(cfg.Description, len(t.Hosts), len(t.Clusters)))

	c.rect(margin, margin, contentWidth, 66, 8, 1, "", paint{fill: roleElevated, stroke: roleAccent})
	c.text(40, 48, cfg.Repository.Title, textOpts{size: 17, weight: 600, fill: roleText})
	c.text(40, 70, cfg.Repository.Text, textOpts{size: 13.5, fill: roleText2})

	for i, h := range t.Hosts {
		x := hostX(i)
		c.rect(x, hostsTop, hostWidth, bottom-hostsTop, 8, 1, "", paint{fill: roleSurface, stroke: roleBorderStrong})
		c.text(x+14, hostsTop+25, h, textOpts{size: 15, weight: 600, fill: roleText})
		c.text(x+hostWidth-14, hostsTop+25, cfg.HostCaption, textOpts{size: 13, anchor: "end", fill: roleText3})
	}

	y := hostsTop + hostHead
	for i, cl := range t.Clusters {
		hue := clusterVars[i%len(clusterVars)]
		for n, b := range bandsOf(i, cl, t.Hosts) {
			bx := hostX(b.first) + bandInset
			bw := hostX(b.last) + hostWidth - hostX(b.first) - 2*bandInset
			nameWidth := textWidth(cl.Name, 14.5)
			if need := 2*bandTextPad + nameWidth; need > bw {
				return nil, fmt.Errorf("cluster %s: its name needs %.0fpx, its band is %.0fpx; the name does not fit its host span, shorten the cluster name", cl.Name, need, bw)
			}
			captioned := n == 0
			if need := 2*bandTextPad + bandGapText + nameWidth + textWidth(cfg.Captions[cl.Name], 13); captioned && need > bw {
				return nil, fmt.Errorf("cluster %s: name and caption need %.0fpx, its band is %.0fpx; shorten its caption", cl.Name, need, bw)
			}
			c.rect(bx, y, bw, bandHeight, 8, 1.5, "", tint(hue))
			c.text(bx+bandTextPad, y+21, cl.Name, textOpts{size: 14.5, weight: 600, fill: roleText})
			if captioned {
				c.text(bx+bw-bandTextPad, y+21, cfg.Captions[cl.Name], textOpts{size: 13, anchor: "end", fill: roleText2})
			}
			short := b.needsShortLabels(hostWidth)
			if short {
				if full, ok := b.shortLabelClash(); ok {
					return nil, fmt.Errorf("cluster %s: the labels %q and %q both shorten to %q; rename a node", cl.Name, full[0], full[1], shortLabel(full[0]))
				}
			}
			for col := b.first; col <= b.last; col++ {
				nodeWidth := nodeBoxWidth(hostWidth, len(b.nodes[col]))
				for k, nodeLabel := range b.nodes[col] {
					if short {
						nodeLabel = shortLabel(nodeLabel)
					}
					if !fits(nodeLabel, nodeWidth) {
						return nil, fmt.Errorf("cluster %s: node label %q needs %.0fpx, a node box is %.0fpx", cl.Name, nodeLabel, textWidth(nodeLabel, nodeLabelSize)+nodeLabelPad, nodeWidth)
					}
					nx := hostX(col) + nodeInset + float64(k)*(nodeWidth+nodeGap)
					c.rect(nx, y+nodeTop, nodeWidth, nodeHeight, 5, 1, "", paint{fill: roleSurface, stroke: hue})
					c.text(nx+nodeWidth/2, y+nodeTop+nodeHeight/2+4.5, nodeLabel, textOpts{size: nodeLabelSize, anchor: "middle", fill: roleText})
				}
			}
		}
		y += bandHeight + bandGap
	}

	if err := legend(c, cfg.Legend, min(len(t.Clusters), len(clusterVars)), bottom+22); err != nil {
		return nil, err
	}
	c.text(canvasWidth/2, bottom+22+56, cfg.Footer, textOpts{size: 14, anchor: "middle", fill: roleText3})
	return c.bytes(), nil
}

// legend draws the three swatches and their labels, centred, with the top of the swatches at y.
func legend(c *canvas, l Legend, clusters int, y float64) error {
	const textSize, gap = legendTextSize, 30.0
	width := func(label string, lead float64) float64 {
		return lead + textWidth(label, textSize)
	}
	clusterLead := 20*float64(clusters-1) + 26
	widths := []float64{width(l.Host, 36), width(l.Node, 36), width(l.Cluster, clusterLead)}
	total := widths[0] + widths[1] + widths[2] + 2*gap
	if total > contentWidth {
		return fmt.Errorf("the legend needs %.0fpx, the diagram is %.0fpx wide; shorten its texts", total, float64(contentWidth))
	}
	x := (canvasWidth - total) / 2

	c.rect(x, y, 26, 18, 4, 1, "", paint{fill: roleSurface, stroke: roleBorderStrong})
	c.text(x+36, y+14, l.Host, textOpts{size: textSize, fill: roleText})
	x += widths[0] + gap
	c.rect(x, y, 26, 18, 4, 1, "", paint{fill: roleSurface, stroke: roleBorderControl})
	c.text(x+36, y+14, l.Node, textOpts{size: textSize, fill: roleText})
	x += widths[1] + gap
	for i := 0; i < clusters; i++ {
		hue := clusterVars[i]
		c.rect(x+float64(i)*20, y, 16, 18, 4, 1.5, "", tint(hue))
	}
	c.text(x+clusterLead, y+14, l.Cluster, textOpts{size: textSize, fill: roleText})
	return nil
}
