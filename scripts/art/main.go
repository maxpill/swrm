// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Command art draws the pictures in docs/assets, each for a dark and a light page.
// Usage: go run ./scripts/art, with rsvg-convert installed for the social preview.
package main

import (
	"fmt"
	"html"
	"log"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type palette struct {
	bg, panel, line, text, dim, red, green string
	amber, glow                            string // for text and for shapes
	cli                                    map[string]string
	logo                                   [4]string
}

// The CLI and logo colours are those of internal/tui.
var palettes = map[string]palette{
	"dark": {
		bg: "#17130f", panel: "#211b15", line: "#43382c", text: "#ede4d6", dim: "#a39687",
		amber: "#fbbf24", glow: "#fbbf24", red: "#f2777a", green: "#99c66d",
		cli:  map[string]string{"claude": "#ffaf5f", "codex": "#5fafff", "opencode": "#5fd787", "antigravity": "#af87ff", "cursor": "#a8a8a8"},
		logo: [4]string{"#fde047", "#fbbf24", "#f59e0b", "#d97706"},
	},
	"light": {
		bg: "#fdf8ee", panel: "#ffffff", line: "#dfd2bc", text: "#2b241c", dim: "#6d6152",
		amber: "#a16207", glow: "#d97706", red: "#c2343a", green: "#3f7d20",
		cli:  map[string]string{"claude": "#c25400", "codex": "#005fd7", "opencode": "#008700", "antigravity": "#8700af", "cursor": "#585858"},
		logo: [4]string{"#d97706", "#d97706", "#b45309", "#92400e"},
	},
}

var clis = []string{"claude", "codex", "opencode", "antigravity", "cursor"}

const (
	font = `ui-monospace,SFMono-Regular,'SF Mono',Menlo,Consolas,'Liberation Mono',monospace`
	// charWidth is the widest of those fonts, in em.
	charWidth = 0.62
	// swarmPeriod is the length after which a swarm path repeats its dots.
	swarmPeriod = 320
)

type canvas struct {
	strings.Builder
	palette
	w, h      float64
	gradients int
}

func (c *canvas) add(format string, args ...any) { _, _ = fmt.Fprintf(c, format+"\n", args...) }

// run is a piece of text in one colour.
type run struct{ color, s string }

func (c *canvas) write(x, y, size float64, anchor string, runs ...run) {
	chars, spans := 0, ""
	for _, r := range runs {
		chars += len([]rune(r.s))
		spans += fmt.Sprintf(`<tspan fill="%s">%s</tspan>`, r.color, html.EscapeString(r.s))
	}
	c.add(`<text x="%g" y="%g" font-size="%g" text-anchor="%s">%s</text>`, x, y, size, anchor, spans)
	width := float64(chars) * size * charWidth
	left := map[string]float64{"start": x, "middle": x - width/2, "end": x - width}[anchor]
	if left < 16 || left+width > c.w-16 {
		log.Fatalf("text leaves the picture: %v", runs)
	}
}

func (c *canvas) text(x, y, size float64, runs ...run)   { c.write(x, y, size, "start", runs...) }
func (c *canvas) center(x, y, size float64, runs ...run) { c.write(x, y, size, "middle", runs...) }

func (c *canvas) box(x, y, w, h float64, fill, stroke string) {
	c.add(`<rect x="%g" y="%g" width="%g" height="%g" rx="10" fill="%s" stroke="%s" stroke-width="1.5"/>`, x, y, w, h, fill, stroke)
}

func (c *canvas) dot(x, y, r float64, fill string) {
	c.add(`<circle cx="%g" cy="%g" r="%g" fill="%s"/>`, x, y, r, fill)
}

// flow is a line of moving dots along the path d.
func (c *canvas) flow(d, color string) {
	c.add(`<path class="flow" d="%s" stroke="%s"/>`, d, color)
}

// blend is flow whose colour turns from one to the other between x1 and x2.
func (c *canvas) blend(d string, x1, x2 float64, from, to string) {
	c.flow(d, c.gradient(x1, x2, from, to, 1))
}

func (c *canvas) gradient(x1, x2 float64, from, to string, startOpacity float64) string {
	c.gradients++
	c.add(`<linearGradient id="g%d" gradientUnits="userSpaceOnUse" x1="%g" x2="%g" y1="0" y2="0"><stop stop-color="%s" stop-opacity="%g"/><stop offset=".25" stop-color="%s"/><stop offset=".9" stop-color="%s"/></linearGradient>`,
		c.gradients, x1, x2, from, startOpacity, from, to)
	return fmt.Sprintf("url(#g%d)", c.gradients)
}

// arrow is a head pointing right, down, left or up, with its tip at x, y.
func (c *canvas) arrow(x, y float64, to, color string) {
	turn := map[string]int{"right": 0, "down": 90, "left": 180, "up": 270}[to]
	c.add(`<path d="M-9-6 0 0-9 6" transform="translate(%g %g) rotate(%d)" fill="none" stroke="%s" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"/>`, x, y, turn, color)
}

func (c *canvas) check(x, y float64, color string) {
	c.add(`<path d="M%g %gl4 5 8-10" fill="none" stroke="%s" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"/>`, x, y, color)
}

func (c *canvas) cross(x, y float64, color string) {
	c.add(`<path d="M%g %gl10 10m0-10-10 10" fill="none" stroke="%s" stroke-width="2.5" stroke-linecap="round"/>`, x, y-5, color)
}

// logoRows are the rows of internal/tui/logo.go.
var logoRows = []string{
	"◢██████◣   ◢█◣     ◢█◣   ◢██████◣   ◢██◣   ◢██◣",
	"███▄▄▄▄▄   ███     ███   ███▄▄▄██   ██▀█◣ ◢█▀██",
	"▀▀▀▀▀███   ███  █  ███   ███▀▀██◣   ██  ███  ██",
	"███████▀    ▀███▀███▀    ███  ▀██◣  ▀▀   ▀   ▀▀",
}

// logo draws the logo as one shape; a cell is u wide and 2u high.
func (c *canvas) logo(x, y, u float64) {
	c.add(`<linearGradient id="logo" x2="0" y2="1">`)
	for i, color := range c.palette.logo {
		c.add(`<stop offset="%g" stop-color="%s"/>`, (float64(i)+.5)/4, color)
	}
	c.add(`</linearGradient><path fill="url(#logo)" d="`)
	for row, cells := range logoRows {
		for col, cell := range []rune(cells) {
			left, top := x+float64(col)*u, y+float64(row)*2*u
			switch cell {
			case '█':
				c.add(`M%g %gh%gv%gh-%gz`, left, top, u, 2*u, u)
			case '▀':
				c.add(`M%g %gh%gv%gh-%gz`, left, top, u, u, u)
			case '▄':
				c.add(`M%g %gh%gv%gh-%gz`, left, top+u, u, u, u)
			case '◢':
				c.add(`M%g %gv%gh-%gz`, left+u, top, 2*u, u)
			case '◣':
				c.add(`M%g %gl%g %gh-%gz`, left, top, u, 2*u, u)
			}
		}
	}
	c.add(`"/>`)
}

// swarm sends loose streams of dots from the points on the left into a short edge on the right.
func (c *canvas) swarm(x1 float64, ys []float64, x2, top, bottom float64) {
	r := rand.New(rand.NewPCG(7, 11))
	jitter := func(n float64) float64 { return (r.Float64()*2 - 1) * n }
	for i, y := range ys {
		color := c.gradient(x1, x2, c.cli[clis[i]], c.glow, 0)
		end := top + (bottom-top)*(float64(i)+.5)/float64(len(ys))
		for size := 2.2; size < 7; size += .6 {
			gaps, sum := []float64{}, 0.0
			for range 8 {
				gap := 14 + 46*r.Float64()
				gaps, sum = append(gaps, gap), sum+gap
			}
			dashes := make([]string, len(gaps))
			for j, gap := range gaps {
				dashes[j] = fmt.Sprintf(".1 %.1f", gap*swarmPeriod/sum-.1)
			}
			reach := x2 - x1
			c.add(`<path class="swarm" d="M%.0f %.0fC%.0f %.0f %.0f %.0f %g %.0f" stroke="%s" stroke-width="%.1f" stroke-dasharray="%s" opacity="%.2f" style="animation-duration:%.1fs"/>`,
				x1+60*r.Float64(), y+jitter(10), x1+reach*(.45+jitter(.1)), y+jitter(46), x2-reach*(.35+jitter(.1)), end+jitter(40), x2, end+jitter(7),
				color, size, strings.Join(dashes, " "), .55+.45*r.Float64(), 9+jitter(3))
		}
	}
}

type picture struct {
	name  string
	w, h  float64
	title string
	draw  func(c *canvas)
}

func (p picture) render(colors palette) string {
	c := &canvas{palette: colors, w: p.w, h: p.h}
	c.add("<!--\nCopyright (c) 2026 Max Pilzys, https://github.com/maxpill\nSPDX-License-Identifier: MIT\n-->")
	c.add(`<svg xmlns="http://www.w3.org/2000/svg" width="%g" height="%g" viewBox="0 0 %g %g" role="img" font-family="%s">`, p.w, p.h, p.w, p.h, font)
	c.add(`<title>%s</title>`, html.EscapeString(p.title))
	c.add(`<style>
text{white-space:pre}
.flow,.swarm{fill:none;stroke-linecap:round}
.flow{stroke-width:5;stroke-dasharray:.1 14.9;animation:flow 1.1s linear infinite}
.swarm{animation:swarm linear infinite}
.blink{animation:blink 1.2s steps(1) infinite}
@keyframes flow{to{stroke-dashoffset:-15}}
@keyframes swarm{to{stroke-dashoffset:-%d}}
@keyframes blink{50%%{opacity:0}}
@media (prefers-reduced-motion:reduce){.flow,.swarm,.blink{animation:none}}
</style>`, swarmPeriod)
	c.add(`<rect width="%g" height="%g" rx="16" fill="%s"/>`, p.w, p.h, c.bg)
	p.draw(c)
	c.add(`</svg>`)
	return c.String()
}

func main() {
	log.SetFlags(0)
	for _, p := range pictures {
		for theme, colors := range palettes {
			path := filepath.Join("docs", "assets", p.name+"-"+theme+".svg")
			if err := os.WriteFile(path, []byte(p.render(colors)), 0o644); err != nil {
				log.Fatal(err)
			}
		}
	}
	png := exec.Command("rsvg-convert", "-o", filepath.Join("docs", "assets", "social-preview.png"))
	png.Stdin = strings.NewReader(socialPreview.render(palettes["dark"]))
	if out, err := png.CombinedOutput(); err != nil {
		log.Fatalf("rsvg-convert: %v %s", err, out)
	}
}
