// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import "fmt"

var pictures = []picture{
	{"banner", 1280, 340, "swrm: one terminal app for all your coding agents", banner},
	{"how-it-works", 960, 540, "Sessions from each CLI flow into one list, shared config flows both ways", howItWorks},
	{"handoff", 960, 500, "A conversation moves from one CLI to another by fork, as history or as a prompt", handoff},
	{"sync", 960, 420, "A change made in one CLI goes to the store and from there to the others", syncStore},
	{"guard", 960, 470, "The guard unwraps a command layer by layer and checks what is inside", guard},
	{"race", 960, 400, "Several agents work on one task in worktrees of their own, and you pick one result", race},
	{"blame", 960, 372, "Each line of a file leads to the conversation that wrote it", blame},
	{"profiles", 960, 440, "The folder you are in decides which profile a CLI starts with", profiles},
	{"ask", 960, 440, "One agent asks another, at most two levels deep", ask},
}

var socialPreview = picture{"social-preview", 1280, 640, "swrm", social}

// agent is a CLI's name with its colour in front.
func (c *canvas) agent(x, y, size float64, cli, suffix string) {
	c.dot(x+5, y-size*.33, 5.5, c.cli[cli])
	c.text(x+20, y, size, run{c.cli[cli], cli}, run{c.palette.text, suffix})
}

func (c *canvas) step(x, y float64, n, s string) {
	c.text(x, y, 15, run{c.amber, n + "  "}, run{c.palette.text, s})
}

func banner(c *canvas) {
	ys := make([]float64, len(clis))
	for i, cli := range clis {
		ys[i] = 50 + float64(i)*60
		c.write(188, ys[i]+7, 21, "end", run{c.cli[cli], cli})
	}
	c.swarm(204, ys, 668, 112, 192)
	c.logo(684, 104, 11.5)
	c.text(684, 240, 20, run{c.dim, "one terminal app for all your coding agents"})
}

func social(c *canvas) {
	c.add(`<rect width="100%%" height="100%%" fill="%s"/>`, c.bg)
	ys := make([]float64, len(clis))
	for i, cli := range clis {
		ys[i] = 120 + float64(i)*100
		c.write(222, ys[i]+8, 24, "end", run{c.cli[cli], cli})
	}
	c.swarm(240, ys, 640, 230, 334)
	c.logo(656, 226, 11.8)
	c.text(656, 378, 25, run{c.dim, "one terminal app for all your"})
	c.text(656, 412, 25, run{c.dim, "coding agents"})
}

func howItWorks(c *canvas) {
	c.box(40, 36, 880, 176, c.panel, c.line)
	c.text(64, 70, 17, run{c.amber, "every session in one list"}, run{c.dim, "   read from each CLI's own files"})
	for i, s := range []struct{ cli, title, age, cost string }{
		{"claude", "Stream the importer instead of buffering", "now", "$1.84"},
		{"codex", "Add retries with jitter to the client", "2h", "$0.62"},
		{"opencode", "Tidy up the settings page", "1d", "$0.35"},
		{"antigravity", "Why does the nightly job time out?", "3d", "$0.12"},
	} {
		y := 103 + float64(i)*28
		c.agent(64, y, 15, s.cli, "")
		c.text(224, y, 15, run{c.palette.text, s.title})
		c.write(800, y, 15, "end", run{c.dim, s.age})
		c.write(896, y, 15, "end", run{c.dim, s.cost})
	}

	for i, cli := range clis {
		x := 40 + float64(i)*180
		mid := x + 80
		c.box(x, 296, 160, 50, c.panel, c.cli[cli])
		c.center(mid, 327, 17, run{c.cli[cli], cli})
		if cli == "cursor" {
			c.center(mid, 258, 14, run{c.dim, "not listed"})
			c.text(mid+22, 394, 14, run{c.dim, "MCP"})
		} else {
			c.flow(fmt.Sprintf("M%g 288V226", mid), c.cli[cli])
			c.arrow(mid, 218, "up", c.cli[cli])
		}
		c.flow(fmt.Sprintf("M%g 360V416", mid-10), c.cli[cli])
		c.arrow(mid-10, 426, "down", c.cli[cli])
		c.flow(fmt.Sprintf("M%g 420V364", mid+10), c.glow)
		c.arrow(mid+10, 354, "up", c.glow)
	}

	c.box(40, 434, 880, 76, c.panel, c.line)
	c.text(64, 464, 17, run{c.amber, "one shared config"}, run{c.dim, "   synced both ways"})
	c.text(64, 492, 15, run{c.palette.text, "skills · instructions · MCP servers · commands · subagents · guard rules"})
}

func handoff(c *canvas) {
	lines := []struct {
		you bool
		s   string
	}{
		{true, "the import dies on big files"},
		{false, "It reads the whole file."},
		{false, "I'll stream it instead."},
		{true, "keep the header check"},
		{false, "Kept. Two tests still fail."},
	}
	for _, side := range []struct {
		x   float64
		cli string
	}{{40, "claude"}, {600, "codex"}} {
		c.box(side.x, 36, 320, 244, c.panel, c.cli[side.cli])
		c.agent(side.x+22, 68, 16, side.cli, "")
		for i, l := range lines {
			y := 104 + float64(i)*28
			if l.you {
				c.text(side.x+22, y, 15, run{c.amber, "› "}, run{c.palette.text, l.s})
			} else {
				c.text(side.x+22, y, 15, run{c.dim, "  " + l.s})
			}
		}
	}
	c.text(622, 250, 15, run{c.amber, "› "}, run{c.palette.text, "finish the tests first"})
	c.add(`<rect class="blink" x="848" y="236" width="9" height="18" fill="%s"/>`, c.glow)
	c.center(480, 132, 15, run{c.amber, "swrm handoff"})
	for i := range 3 {
		y := 154 + float64(i)*16
		c.blend(fmt.Sprintf("M376 %gH%g", y, 570+float64(i%2)*6), 376, 580, c.cli["claude"], c.cli["codex"])
	}
	c.arrow(590, 170, "right", c.cli["codex"])

	c.text(40, 326, 15, run{c.dim, "the best way that works:"})
	for i, way := range []struct {
		name, who, how string
	}{
		{"fork", "same CLI, same account", "by the CLI itself"},
		{"history", "claude, codex, opencode", "in its own session format"},
		{"prompt", "antigravity, cursor", "in one message"},
	} {
		x := 40 + float64(i)*304
		c.box(x, 346, 272, 118, c.panel, c.line)
		c.text(x+20, 380, 17, run{c.amber, fmt.Sprint(i+1, "  ")}, run{c.palette.text, way.name})
		c.text(x+20, 412, 15, run{c.palette.text, way.who})
		c.text(x+20, 440, 15, run{c.dim, way.how})
		if i > 0 {
			c.arrow(x-10, 405, "right", c.dim)
		}
	}
}

func syncStore(c *canvas) {
	c.step(40, 58, "1", "you add it in one CLI")
	c.box(40, 84, 252, 196, c.panel, c.cli["codex"])
	c.agent(60, 116, 16, "codex", "")
	c.text(60, 144, 14, run{c.dim, "config.toml"})
	c.add(`<rect x="52" y="164" width="228" height="96" rx="6" fill="%s" fill-opacity=".13"/>`, c.green)
	c.text(60, 190, 14, run{c.green, "+ "}, run{c.palette.text, "[mcp_servers.search]"})
	c.text(60, 216, 14, run{c.green, "+ "}, run{c.palette.text, `command = "npx"`})
	c.text(60, 242, 14, run{c.green, "+ "}, run{c.palette.text, `args = ["-y", …]`})

	c.blend("M304 182H354", 304, 362, c.cli["codex"], c.glow)
	c.arrow(366, 182, "right", c.glow)

	c.step(376, 58, "2", "the store takes it in")
	c.box(376, 84, 232, 296, c.panel, c.glow)
	c.text(396, 116, 15, run{c.amber, "~/.config/swrm/store"})
	c.add(`<rect x="388" y="192" width="208" height="30" rx="6" fill="%s" fill-opacity=".16"/>`, c.glow)
	for i, file := range []string{"skills/", "rules/global.md", "mcp/servers.toml", "commands/", "agents/", "hooks/policy.toml", "models.toml"} {
		color := c.dim
		if file == "mcp/servers.toml" {
			color = c.palette.text
		}
		c.text(396, 148+float64(i)*32, 15, run{color, file})
	}

	c.step(690, 58, "3", "the others get it")
	for i, target := range []struct{ cli, file, entry string }{
		{"claude", ".claude.json", "mcpServers.search"},
		{"opencode", "opencode.json", "mcp.search"},
		{"antigravity", "mcp_config.json", "mcpServers.search"},
		{"cursor", "mcp.json", "mcpServers.search"},
	} {
		y := 84 + float64(i)*76
		c.box(690, y, 230, 68, c.panel, c.cli[target.cli])
		c.agent(706, y+27, 15, target.cli, "")
		c.text(706, y+52, 14, run{c.green, "+ "}, run{c.palette.text, target.entry})
		c.blend(fmt.Sprintf("M620 207C660 207 630 %g 672 %g", y+34, y+34), 620, 684, c.glow, c.cli[target.cli])
		c.arrow(684, y+34, "right", c.cli[target.cli])
	}
}

func guard(c *canvas) {
	c.text(40, 58, 15, run{c.dim, "an agent wants to run"})
	c.box(40, 76, 880, 48, c.panel, c.line)
	c.text(62, 106, 16, run{c.amber, "$ "}, run{c.palette.text, "cd /srv && ssh ops 'sudo kubectl delete pod web --context prod-eu'"})

	c.box(40, 160, 170, 160, c.panel, c.line)
	c.text(62, 192, 15, run{c.dim, "part 1"})
	c.text(62, 246, 16, run{c.palette.text, "cd /srv"})
	c.check(62, 280, c.green)
	c.text(84, 285, 15, run{c.green, "allow"})

	c.text(222, 246, 16, run{c.amber, "&&"})

	c.box(256, 160, 664, 160, c.panel, c.line)
	c.text(278, 192, 15, run{c.dim, "part 2: ssh ops '…'"})
	c.box(278, 206, 620, 94, c.bg, c.line)
	c.text(300, 236, 15, run{c.dim, "sudo"})
	c.box(362, 222, 514, 62, c.panel, c.glow)
	c.text(384, 259, 16, run{c.palette.text, "kubectl delete pod web --context prod-eu"})

	c.flow("M448 296V352", c.glow)
	c.arrow(448, 362, "down", c.glow)

	c.box(40, 370, 480, 64, c.panel, c.line)
	c.text(62, 409, 15, run{c.dim, "rule "}, run{c.palette.text, "no-prod  "}, run{c.amber, "kubectl * --context prod*"})
	c.flow("M532 402H560", c.glow)
	c.arrow(574, 402, "right", c.glow)
	for i, v := range []struct{ name, color string }{{"deny", c.red}, {"ask", c.amber}, {"allow", c.green}} {
		x := 584 + float64(i)*114
		fill, stroke, ink := c.bg, c.line, c.dim
		if v.name == "ask" {
			fill, stroke, ink = v.color, v.color, c.bg
		}
		c.box(x, 370, 108, 64, fill, stroke)
		c.center(x+54, 409, 17, run{ink, v.name})
	}
}

func race(c *canvas) {
	c.box(40, 150, 208, 120, c.panel, c.glow)
	c.text(60, 184, 16, run{c.amber, "swrm race"})
	c.text(60, 214, 15, run{c.palette.text, `"make slugs work`})
	c.text(60, 238, 15, run{c.palette.text, ` with accents"`})

	c.text(330, 48, 15, run{c.dim, "a worktree and a branch each"})
	c.text(642, 48, 15, run{c.dim, "--test"})
	for i, lane := range []struct {
		cli, change string
		pass        bool
	}{{"claude", "+9 −1   $0.81", false}, {"codex", "+11 −1  $0.34", true}, {"opencode", "+23 −1  $0.79", true}} {
		y := 66 + float64(i)*104
		mid, color := y+44, c.cli[lane.cli]
		stroke := c.line
		if lane.cli == "codex" {
			stroke = color
		}
		c.blend(fmt.Sprintf("M260 210C300 210 270 %g 316 %g", mid, mid), 260, 330, c.glow, color)
		c.box(330, y, 390, 88, c.panel, stroke)
		c.agent(350, y+34, 16, lane.cli, "")
		c.text(350, y+64, 14, run{c.dim, lane.change})
		c.flow(fmt.Sprintf("M496 %gH%d", mid, 596), color)
		if lane.pass {
			c.check(618, mid, c.green)
			c.text(642, mid+5, 15, run{c.green, "pass"})
		} else {
			c.cross(618, mid, c.red)
			c.text(642, mid+5, 15, run{c.red, "fail"})
		}
	}

	c.blend("M732 214H772", 732, 780, c.cli["codex"], c.glow)
	c.arrow(784, 214, "right", c.glow)
	c.box(794, 150, 126, 120, c.panel, c.glow)
	c.text(812, 184, 16, run{c.amber, "pick"})
	c.text(812, 214, 14, run{c.palette.text, "staged for"})
	c.text(812, 238, 14, run{c.palette.text, "your commit"})
}

func blame(c *canvas) {
	c.box(40, 36, 480, 300, c.panel, c.line)
	c.text(62, 70, 15, run{c.dim, "slug.go"})
	cards := map[string]float64{"claude": 104, "codex": 208}
	for i, l := range []struct {
		n                int
		code, cli, match string
	}{
		{8, "func Make(s string) string {", "claude", "exact"},
		{9, "  return dash(fold(s))", "claude", "exact"},
		{10, "}", "claude", "near"},
		{12, "func fold(s string) string {", "codex", "exact"},
		{13, "  return accents.Replace(s)", "codex", "likely"},
		{14, "}", "codex", "near"},
		{16, "// TODO: keep emoji", "", ""},
	} {
		y := 106 + float64(i)*34
		c.text(62, y, 15, run{c.dim, fmt.Sprintf("%-4d", l.n)}, run{c.palette.text, l.code})
		if l.cli == "" {
			c.add(`<path d="M532 %gH600" stroke="%s" stroke-width="2"/>`, y-5, c.line)
			c.text(616, y, 15, run{c.dim, "no conversation: its commit"})
			continue
		}
		c.write(504, y, 14, "end", run{c.cli[l.cli], l.match})
		end := cards[l.cli] + float64(i%3-1)*14
		c.flow(fmt.Sprintf("M532 %gC570 %g 562 %g 600 %g", y-5, y-5, end, end), c.cli[l.cli])
	}
	for _, card := range []struct{ cli, title, when string }{
		{"claude", "Write a slug package", "last Friday"},
		{"codex", "make slugs work with accents", "today"},
	} {
		y := cards[card.cli] - 42
		c.box(612, y, 308, 84, c.panel, c.cli[card.cli])
		c.agent(632, y+33, 16, card.cli, "")
		c.write(900, y+33, 14, "end", run{c.dim, card.when})
		c.text(632, y+61, 15, run{c.palette.text, card.title})
	}
}

func profiles(c *canvas) {
	c.text(40, 58, 15, run{c.dim, "you type "}, run{c.amber, "swrm claude"}, run{c.dim, " in"})
	c.text(500, 58, 15, run{c.dim, "and get"})
	for i, p := range []struct{ folder, why, profile, what, how string }{
		{"~/notes", "the default", "", "your own login", "its usual folder, ~/.claude"},
		{"~/work", "bound", "@work", "a second account", "a config folder of its own"},
		{"~/work/lab", "bound", "@glm", "another provider", "a URL and a key's name"},
	} {
		y, color := 80+float64(i)*104, c.cli["claude"]
		c.box(40, y, 320, 84, c.panel, c.line)
		c.text(62, y+48, 17, run{c.palette.text, p.folder})
		c.write(340, y+48, 14, "end", run{c.dim, p.why})
		c.flow(fmt.Sprintf("M376 %gH472", y+42), color)
		c.arrow(486, y+42, "right", color)
		c.box(500, y, 420, 84, c.panel, color)
		c.text(522, y+35, 17, run{color, "claude" + p.profile})
		c.text(522, y+62, 14, run{c.palette.text, p.what + ": "}, run{c.dim, p.how})
	}
	c.text(40, 412, 15, run{c.dim, "the deepest bound folder wins"})
}

func ask(c *canvas) {
	c.text(40, 58, 15, run{c.dim, "at most two levels deep"})
	c.box(40, 80, 262, 190, c.panel, c.cli["claude"])
	c.agent(60, 112, 16, "claude", "")
	c.text(60, 146, 14, run{c.amber, "swrm ask codex"})
	c.text(60, 168, 14, run{c.palette.text, `"is this migration`})
	c.text(60, 190, 14, run{c.palette.text, ` safe to run twice?"`})
	c.text(60, 224, 14, run{c.cli["codex"], "No: step 2 adds the"})
	c.text(60, 246, 14, run{c.cli["codex"], "column again."})

	c.box(386, 80, 238, 190, c.panel, c.cli["codex"])
	c.agent(406, 112, 16, "codex", "")
	c.text(406, 146, 14, run{c.amber, "swrm ask antigravity"})
	c.text(406, 168, 14, run{c.palette.text, `"does a test`})
	c.text(406, 190, 14, run{c.palette.text, ` cover this?"`})
	c.text(406, 224, 14, run{c.cli["antigravity"], "Only the first run."})

	c.box(708, 80, 162, 190, c.panel, c.cli["antigravity"])
	c.agent(724, 112, 15, "antigravity", "")
	c.text(724, 168, 14, run{c.dim, "reads the"})
	c.text(724, 190, 14, run{c.dim, "tests"})

	for _, hop := range []struct {
		x        float64
		from, to string
		level    string
	}{{316, "claude", "codex", "1"}, {638, "codex", "antigravity", "2"}} {
		c.center(hop.x+28, 142, 15, run{c.dim, hop.level})
		c.blend(fmt.Sprintf("M%g 163H%g", hop.x, hop.x+42), hop.x, hop.x+56, c.cli[hop.from], c.cli[hop.to])
		c.arrow(hop.x+56, 163, "right", c.cli[hop.to])
		c.flow(fmt.Sprintf("M%g 219H%g", hop.x+56, hop.x+14), c.cli[hop.to])
		c.arrow(hop.x, 219, "left", c.cli[hop.to])
	}
	c.center(897, 142, 15, run{c.dim, "3"})
	c.cross(892, 163, c.red)

	for i, mode := range []struct{ name, what string }{
		{"by default", "it only reads, and the CLI enforces it"},
		{"--write", "it may change files, one task per folder"},
	} {
		x := 40 + float64(i)*450
		c.box(x, 312, 430, 82, c.panel, c.line)
		c.text(x+22, 345, 16, run{c.amber, mode.name})
		c.text(x+22, 372, 14, run{c.palette.text, mode.what})
	}
}
