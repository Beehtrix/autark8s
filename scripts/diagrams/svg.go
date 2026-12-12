package main

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	canvasWidth  = 880
	margin       = 20
	contentWidth = canvasWidth - 2*margin
)

const fontStack = "Inter, system-ui, -apple-system, 'Segoe UI', Helvetica, Arial, sans-serif"

// num formats a coordinate with six significant digits, so output is stable.
func num(v float64) string { return strconv.FormatFloat(v, 'g', 6, 64) }

func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// tint is a cluster's colour as a translucent fill with a solid stroke.
func tint(hue colour) paint { return paint{fill: hue, stroke: hue, opacity: "0.12"} }

type canvas struct{ b strings.Builder }

func newCanvas(height float64, title, desc string) *canvas {
	c := &canvas{}
	h := num(height)
	fmt.Fprintf(&c.b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %s" width="%d" height="%s" role="img" aria-labelledby="t d" font-family="%s">`+"\n",
		canvasWidth, h, canvasWidth, h, fontStack)
	fmt.Fprintf(&c.b, "  <title id=\"t\">%s</title>\n  <desc id=\"d\">%s</desc>\n", escape(title), escape(desc))
	c.b.WriteString(styleBlock())
	fmt.Fprintf(&c.b, `  <defs><marker id="a" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto"><path d="M0 0L10 5L0 10z"%s/></marker></defs>`+"\n", paint{fill: roleText3}.attrs())
	c.rect(0.5, 0.5, canvasWidth-1, height-1, 10, 1, "", paint{fill: roleCanvas, stroke: roleBorderSubtle})
	return c
}

func (c *canvas) rect(x, y, w, h, r, sw float64, dash string, st paint) {
	d := ""
	if dash != "" {
		d = ` stroke-dasharray="` + dash + `"`
	}
	fmt.Fprintf(&c.b, `  <rect x="%s" y="%s" width="%s" height="%s" rx="%s" stroke-width="%s"%s%s/>`+"\n",
		num(x), num(y), num(w), num(h), num(r), num(sw), d, st.attrs())
}

type textOpts struct {
	size   float64
	weight int
	anchor string
	fill   colour
}

func (c *canvas) text(x, y float64, s string, o textOpts) {
	attrs := ""
	if o.weight != 0 {
		attrs += fmt.Sprintf(` font-weight="%d"`, o.weight)
	}
	if o.anchor != "" {
		attrs += ` text-anchor="` + o.anchor + `"`
	}
	fmt.Fprintf(&c.b, `  <text x="%s" y="%s" font-size="%s"%s%s>%s</text>`+"\n",
		num(x), num(y), strconv.FormatFloat(o.size, 'g', 4, 64), attrs, paint{fill: o.fill}.attrs(), escape(s))
}

func (c *canvas) raw(s string) { c.b.WriteString(s + "\n") }

func (c *canvas) bytes() []byte { return []byte(c.b.String() + "</svg>\n") }
