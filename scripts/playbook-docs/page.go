package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// kindShapes draws each kind in a shape of its own, so the kinds differ where the website's colours are missing; its order is the legend's.
var kindShapes = []struct {
	kind        kind
	open, close string
	legend      string
}{
	{step, `["`, `"]`, "A step"},
	{operator, `[["`, `"]]`, "Runs on your machine"},
	{inform, `[/"`, `"/]`, "Only shows something"},
	{halt, `>"`, `"]`, "Halts here unless the run is told yes (autark8s_yes)"},
	{refuse, `{{"`, `"}}`, "Refuses here: the host's run stops with an error"},
	{stop, `(["`, `"])`, "Stops here: the host's run, or the role, ends without an error"},
}

func shapeOf(k kind) (string, string) {
	for _, s := range kindShapes {
		if s.kind == k {
			return s.open, s.close
		}
	}
	return "", ""
}

// legend is the diagram of the kinds' shapes, in two columns.
func legend() string {
	var b strings.Builder
	b.WriteString("```mermaid\nflowchart TB\n")
	for i, s := range kindShapes {
		fmt.Fprintf(&b, "  k%d%s%s%s:::%s\n", i+1, s.open, s.legend, s.close, s.kind)
	}
	half := len(kindShapes) / 2
	for i := 1; i <= half; i++ {
		fmt.Fprintf(&b, "  k%d ~~~ k%d\n", i, i+half)
	}
	b.WriteString("```\n")
	return b.String()
}

// flow draws a list of items as a flowchart: one path down, through every step and check in the order they run.
type flow struct {
	b     strings.Builder
	edges []string
	n     int
}

// incoming is the edge into the next node, when it says more than the node's own condition.
type incoming struct {
	label  string
	dotted bool // taken only when a task fails
}

func renderFlow(items []item) string {
	f := &flow{}
	f.b.WriteString("flowchart TB\n")
	f.walk(items, "", 1, incoming{})
	for _, e := range f.edges {
		f.b.WriteString("  " + e + "\n")
	}
	return f.b.String()
}

func (f *flow) id(prefix string) string {
	f.n++
	return fmt.Sprintf("%s%d", prefix, f.n)
}

func (f *flow) line(depth int, s string) {
	f.b.WriteString(strings.Repeat("  ", depth) + s + "\n")
}

// walk draws the items after the node last, and returns the last node it drew; in is the edge into the first node.
func (f *flow) walk(items []item, last string, depth int, in incoming) string {
	for _, it := range items {
		if it.phase != nil {
			last = f.phase(it, last, depth, in)
			in = incoming{}
			continue
		}
		id := f.id("n")
		open, closing := shapeOf(it.kind)
		f.line(depth, id+open+escape(it.label)+closing+":::"+string(it.kind))
		label, arrow := it.when, "-->"
		if in.label != "" {
			label = in.label
		}
		if in.dotted {
			arrow = "-.->"
		}
		in = incoming{}
		if last != "" {
			if label != "" {
				arrow += `|"` + escape(label) + `"|`
			}
			f.edges = append(f.edges, last+" "+arrow+" "+id)
		}
		last = id
	}
	return last
}

func (f *flow) phase(it item, last string, depth int, in incoming) string {
	p := it.phase
	if it.when != "" {
		in.label = it.when
	}
	if p.title == "" && p.rescue == nil {
		last = f.walk(p.items, last, depth, in)
	} else {
		f.line(depth, "subgraph "+f.id("p")+` ["`+escape(p.title)+`"]`)
		last = f.walk(p.items, last, depth+1, in)
		f.line(depth, "end")
	}
	if p.rescue != nil {
		f.line(depth, "subgraph "+f.id("p")+` ["If a task fails"]`)
		f.walk(p.rescue, last, depth+1, incoming{"a task fails", true})
		f.line(depth, "end")
	}
	if p.always != nil {
		f.line(depth, "subgraph "+f.id("p")+` ["Always, at the end"]`)
		last = f.walk(p.always, last, depth+1, incoming{})
		f.line(depth, "end")
	}
	return last
}

var jinja = regexp.MustCompile(`\{\{.*?\}\}`)

// escape writes a label's text as Mermaid shows it, not as its syntax.
func escape(s string) string {
	s = jinja.ReplaceAllString(s, "…")
	return strings.NewReplacer(`"`, "#quot;", "<", "#lt;", ">", "#gt;").Replace(s)
}

var option = regexp.MustCompile(`(^|[\s(])(--[A-Za-z][\w-]*)`)

// prose writes a header comment as Markdown: outside code spans, < and > are text, not HTML, and an option is code.
func prose(s string) string {
	parts := strings.Split(s, "`")
	for i := 0; i < len(parts); i += 2 {
		parts[i] = strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(parts[i])
		parts[i] = option.ReplaceAllString(parts[i], "$1`$2`")
	}
	return strings.Join(parts, "`")
}

func mermaid(body string) string {
	return "```mermaid\n" + body + "```\n"
}

// playbookPage is the reference page of the playbook at path, in the collection at dir.
func playbookPage(dir, path string) (string, error) {
	header, units, err := playbookUnits(dir, path)
	if err != nil {
		return "", err
	}
	name := strings.TrimSuffix(filepath.Base(path), ".yml")
	var b strings.Builder
	fmt.Fprintf(&b, "# The %s playbook\n\n", name)
	if header != "" {
		b.WriteString(prose(header) + "\n\n")
	}
	fmt.Fprintf(&b, "This page is generated from `playbooks/%s.yml` in the host collection and the task files it runs: their header comments, task names and modules.\n\n", name)
	b.WriteString("## Reading the diagrams\n\n")
	b.WriteString("Each diagram runs top to bottom, in the order the tasks run. A check ends the host's run where it stands when it fires; otherwise the run goes on down. An arrow's label is when the next step runs, and a dotted arrow is taken only when a task fails. A box is a block or an included task file.\n\n")
	b.WriteString(legend())
	if len(units) > 1 {
		b.WriteString("\n## The roles in order\n\n")
		var lines []string
		for i, u := range units {
			lines = append(lines, fmt.Sprintf(`  r%d["%s"]:::step`, i+1, escape(u.name)))
		}
		var chain []string
		for i := range units {
			chain = append(chain, fmt.Sprintf("r%d", i+1))
		}
		b.WriteString(mermaid("flowchart TB\n" + strings.Join(lines, "\n") + "\n  " + strings.Join(chain, " --> ") + "\n"))
	}
	for _, u := range units {
		fmt.Fprintf(&b, "\n## %s\n\n", u.name)
		if u.source != "" {
			fmt.Fprintf(&b, "From `%s`.\n\n", u.source)
		}
		if u.header != "" {
			b.WriteString(prose(u.header) + "\n\n")
		}
		b.WriteString(mermaid(renderFlow(u.items)))
	}
	return b.String(), nil
}
