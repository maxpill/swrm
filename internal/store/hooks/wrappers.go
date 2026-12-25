// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package hooks

import (
	"regexp"
	"slices"
	"strings"
	"sync"
)

// prefixWord describes a command that runs the command after it: which short
// flags and long options take a separate argument, and how many positional
// arguments come before the command (`timeout 5 rm …`). script/scriptLong are
// the options whose argument is a shell script; shell: the rest is run by a shell.
// argWords are single-dash whole-word options taking the next word (`arch -arch x`);
// named: a first word followed by `{` is a name, not the command (`function f {`).
type prefixWord struct {
	short      string
	long       []string
	argWords   []string
	positional int
	script     string
	scriptLong []string
	shell      bool
	named      bool
	sub        []string // runs a command only after one of these subcommands (`uv run`, `uv tool run`)
	dashed     bool     // the command comes after a `--`, whatever is before it (`mise exec node@20 -- CMD`)
	noPosIf    string   // short flags that drop the positional (`runuser -u USER CMD`)
}

// prefixWords run or shape the command that follows them. Their flags are
// skipped getopt-style, so an option's argument is not mistaken for the command.
var prefixWords = map[string]prefixWord{
	"sudo":       {short: "ughCDRTUprt", long: []string{"user", "group", "host", "chdir", "close-from", "role", "type", "other-user", "prompt", "command-timeout"}},
	"doas":       {short: "uC"},
	"env":        {short: "uCSP", long: []string{"unset", "chdir", "split-string"}, script: "S", scriptLong: []string{"split-string"}},
	"command":    {},
	"builtin":    {},
	"time":       {short: "fo", long: []string{"format", "output"}},
	"nohup":      {},
	"exec":       {short: "a"},
	"xargs":      {short: "nILPsdEaJRS", long: []string{"max-args", "max-procs", "max-chars", "delimiter", "arg-file", "process-slot-var"}},
	"nice":       {short: "n", long: []string{"adjustment"}},
	"timeout":    {short: "sk", long: []string{"signal", "kill-after"}, positional: 1},
	"gtimeout":   {short: "sk", long: []string{"signal", "kill-after"}, positional: 1},
	"setsid":     {},
	"stdbuf":     {short: "ioe", long: []string{"input", "output", "error"}},
	"ionice":     {short: "cnp", long: []string{"class", "classdata", "pid"}},
	"chrt":       {positional: 1},
	"flock":      {short: "wEc", long: []string{"timeout", "conflict-exit-code", "command"}, positional: 1, script: "c", scriptLong: []string{"command"}},
	"caffeinate": {short: "tw"},
	"busybox":    {},
	"unbuffer":   {},
	"fakeroot":   {short: "lsib", long: []string{"lib", "faked"}},
	"taskset":    {positional: 1},
	"chroot":     {long: []string{"userspec", "groups"}, positional: 1},
	"arch":       {argWords: []string{"-arch", "-d", "-e"}},
	"watch":      {short: "nq", long: []string{"interval", "equexit"}, shell: true},
	"script":     {short: "tEIOBTmoc", long: []string{"command"}, positional: 1, script: "c", scriptLong: []string{"command"}, shell: true},
	"su":         {short: "gGswc", long: []string{"group", "supp-group", "shell", "whitelist-environment", "command"}, positional: 2, script: "c", scriptLong: []string{"command"}},
	"noglob":     {}, "nocorrect": {}, "-": {},
	"repeat": {positional: 1},
	"coproc": {named: true}, "function": {named: true},
	"then": {}, "do": {}, "else": {}, "elif": {}, "if": {}, "while": {}, "until": {},
	"{": {}, "!": {},

	"nsenter":          {short: "tSGW", long: []string{"target", "setuid", "setgid", "wdns"}},
	"unshare":          {short: "RwSG", long: []string{"root", "wd", "setuid", "setgid", "monotonic", "boottime", "setgroups", "propagation", "map-user", "map-group", "map-users", "map-groups", "load-interp"}},
	"runuser":          {short: "ugGswc", long: []string{"user", "group", "supp-group", "shell", "whitelist-environment", "command", "session-command"}, positional: 2, noPosIf: "u", script: "c", scriptLong: []string{"command", "session-command"}},
	"systemd-run":      {short: "pEuMHC", long: []string{"property", "setenv", "unit", "machine", "host", "capsule", "description", "slice", "uid", "gid", "nice", "working-directory", "service-type", "on-active", "on-boot", "on-startup", "on-unit-active", "on-unit-inactive", "on-calendar", "timer-property", "path-property", "socket-property", "json", "background", "expand-environment"}},
	"run0":             {short: "ugD", long: []string{"user", "group", "nice", "chdir", "setenv", "background", "property", "description", "slice", "unit", "machine", "area", "shell-prompt-prefix"}},
	"pkexec":           {long: []string{"user"}},
	"setpriv":          {long: []string{"reuid", "regid", "ruid", "euid", "rgid", "egid", "groups", "inh-caps", "ambient-caps", "bounding-set", "securebits", "pdeathsig", "selinux-label", "apparmor-profile", "landlock-access", "landlock-rule"}},
	"sandbox-exec":     {short: "fnpD"},
	"strace":           {short: "oepsuEPaIOSbXU", long: []string{"output", "trace", "attach", "string-limit", "user", "env", "trace-path", "columns", "detach-on", "summary-sort-by", "inject", "fault", "signal", "status", "abbrev", "verbose", "raw", "read", "write", "decode-pids"}},
	"parallel":         {short: "jPaSnNLldIECs", long: []string{"jobs", "arg-file", "sshlogin", "max-args", "max-replace-args", "max-lines", "delimiter", "colsep", "results", "res", "joblog", "delay", "timeout", "retries", "load", "memfree", "block", "header", "sshloginfile", "slf", "workdir", "wd", "env", "basefile", "transferfile", "return", "tmpdir", "tagstring", "replace", "eof"}, shell: true},
	"proxychains":      {short: "f"},
	"proxychains4":     {short: "f"},
	"torsocks":         {short: "aPup"},
	"eatmydata":        {},
	"xvfb-run":         {short: "efnpsw", long: []string{"error-file", "auth-file", "server-num", "xauth-protocol", "server-args", "wait"}},
	"dbus-run-session": {long: []string{"config-file", "dbus-daemon"}},
	"ssh-agent":        {short: "aEPtO"},
	"ssh":              {short: "BbcDEeFIiJLlmOoPpQRSWw", positional: 1, shell: true},

	// Runners that execute a tool by name: `uv run pip install` runs pip.
	"uv":      {sub: []string{"run", "tool run"}, short: "pP", long: []string{"with", "with-editable", "with-requirements", "python", "project", "directory", "env-file", "extra", "group", "only-group", "package", "index", "default-index", "index-url", "extra-index-url", "find-links", "config-file", "cache-dir", "exclude-newer", "from"}},
	"uvx":     {short: "p", long: []string{"from", "with", "with-editable", "with-requirements", "python", "index", "index-url", "extra-index-url", "env-file", "directory", "project"}},
	"poetry":  {sub: []string{"run"}, short: "CP", long: []string{"directory", "project"}},
	"pdm":     {sub: []string{"run"}, short: "p", long: []string{"project"}},
	"hatch":   {sub: []string{"run"}, short: "e", long: []string{"env"}},
	"pipx":    {sub: []string{"run"}, long: []string{"spec", "python", "index-url", "pip-args"}},
	"npx":     {short: "pcw", long: []string{"package", "call", "workspace"}, script: "c", scriptLong: []string{"call"}},
	"npm":     {sub: []string{"exec"}, short: "pcw", long: []string{"package", "call", "workspace", "prefix"}, script: "c", scriptLong: []string{"call"}},
	"pnpm":    {sub: []string{"dlx", "exec"}, short: "C", long: []string{"filter", "dir", "package"}},
	"yarn":    {sub: []string{"dlx", "exec"}, short: "p", long: []string{"package", "cwd"}},
	"bunx":    {short: "p", long: []string{"package"}},
	"op":      {sub: []string{"run"}, long: []string{"env-file", "account", "config", "encoding", "session"}},
	"dotenv":  {short: "ecv"},
	"dotenvx": {sub: []string{"run"}, short: "f", long: []string{"env-file", "env", "convention"}},
	"mise":    {sub: []string{"exec", "x"}, short: "cjCEP", long: []string{"command", "jobs", "cd", "env", "profile"}, dashed: true, script: "c", scriptLong: []string{"command"}},
	"direnv":  {sub: []string{"exec"}, positional: 1},
}

// skipPrefixArgs drops a prefix word's flags (and their arguments) and its
// positional arguments, returning the words from the wrapped command on and the
// scripts its options carry.
func skipPrefixArgs(pw prefixWord, words []string) (rest, scripts []string) {
	positional := pw.positional
	for len(words) > 0 {
		w := words[0]
		if pw.noPosIf != "" && len(w) > 1 && w[0] == '-' && w[1] != '-' && strings.ContainsAny(w[1:], pw.noPosIf) {
			positional = 0
		}
		switch {
		case slices.Contains(pw.argWords, w):
			words = words[min(2, len(words)):]
		case w == "--":
			words = words[1:]
			return words[min(positional, len(words)):], scripts
		case strings.HasPrefix(w, "--"):
			words = words[1:]
			name, value, hasValue := strings.Cut(w[2:], "=")
			if !hasValue && slices.Contains(pw.long, name) && len(words) > 0 {
				value, words, hasValue = words[0], words[1:], true
			}
			if hasValue && value != "" && slices.Contains(pw.scriptLong, name) {
				scripts = append(scripts, unquoteWord(value))
			}
		case strings.HasPrefix(w, "-") && len(w) > 1:
			words = words[1:]
			for i, c := range w[1:] {
				if !strings.ContainsRune(pw.short, c) {
					continue
				}
				// The rest of the word is the value, or the next word is.
				value := w[2+i:]
				if value == "" && len(words) > 0 {
					value, words = words[0], words[1:]
				}
				if value != "" && strings.ContainsRune(pw.script, c) {
					scripts = append(scripts, unquoteWord(value))
				}
				break
			}
		case pw.dashed:
			words = words[1:]
		case positional > 0:
			words, positional = words[1:], positional-1
		case pw.named && len(words) > 1 && words[1] == "{":
			return words[1:], scripts
		default:
			return words, scripts
		}
	}
	return words, scripts
}

// subcommand returns how many leading words name one of subs (`tool run` is two), else 0.
func subcommand(subs, words []string) int {
	for _, sub := range subs {
		n := strings.Count(sub, " ") + 1
		if len(words) >= n && unquoteAll(words[:n]) == sub {
			return n
		}
	}
	return 0
}

// gitSubcommand drops git's global options so `git -C dir push -f` reads as
// `git push -f`. It stops at `-c`, whose config can change what runs, unless dropConfig.
func gitSubcommand(words []string, dropConfig bool) []string {
	for i := 1; i < len(words); {
		switch w := unquoteWord(words[i]); {
		case w == "-C" || w == "--git-dir" || w == "--work-tree" || w == "--namespace" || dropConfig && w == "-c":
			i += 2
		case w == "-p" || w == "-P" || strings.HasPrefix(w, "--") && w != "--":
			i++
		default:
			if i == 1 {
				return words
			}
			return append([]string{"git"}, words[i:]...)
		}
	}
	return words
}

// gitWithoutConfig is a normalized `git -c K=V … push -f` without its config
// pairs, and that unquoted, for deny and ask rules; nil when it has none.
func gitWithoutConfig(n string) []string {
	if !strings.HasPrefix(n, "git ") {
		return nil
	}
	words := splitWords(n)
	if len(words) < 3 {
		return nil
	}
	g := strings.Join(gitSubcommand(words, true), " ")
	if g == n {
		return nil
	}
	if u := unquoteAll(splitWords(g)); u != g {
		return []string{g, u}
	}
	return []string{g}
}

// lookupOnly: `command -v NAME` prints how NAME resolves and runs nothing.
func lookupOnly(name string, args []string) bool {
	if name != "command" {
		return false
	}
	for _, a := range args {
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			return false
		}
		if strings.ContainsAny(a[1:], "vV") {
			return true
		}
	}
	return false
}

// findExecs are the commands `find … -exec CMD … ;` and `fd … -x CMD` run.
func findExecs(command string) []string {
	words := splitWords(command)
	if len(words) == 0 {
		return nil
	}
	var execs []string
	switch words[0] {
	case "find":
		execs = []string{"-exec", "-execdir", "-ok", "-okdir"}
	case "fd", "fdfind":
		execs = []string{"-x", "-X", "--exec", "--exec-batch"}
	default:
		return nil
	}
	var out []string
	for i := 1; i < len(words); i++ {
		if !slices.Contains(execs, unquoteWord(words[i])) {
			continue
		}
		var cmd []string
		for i++; i < len(words); i++ {
			// A trailing `\` is a `\;` the separator split cut off.
			if w := unquoteWord(words[i]); w == ";" || w == "+" || w == "" {
				break
			}
			cmd = append(cmd, words[i])
		}
		if len(cmd) > 0 {
			out = append(out, strings.Join(cmd, " "))
		}
	}
	return out
}

var echoFlags = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^-[neE]+$`) })

// printedScripts are what an echo or printf writes: what a shell reading it would run.
func printedScripts(command string) []string {
	n, _ := normalizeWords(command)
	words := splitWords(n)
	if len(words) == 0 || words[0] != "echo" && words[0] != "printf" {
		return nil
	}
	var args []string
	for _, w := range words[1:] {
		if len(args) == 0 && words[0] == "echo" && echoFlags().MatchString(w) {
			continue
		}
		args = append(args, unquoteWord(w))
	}
	out := append([]string{strings.Join(args, " ")}, args...)
	for _, s := range slices.Clone(out) {
		if strings.Contains(s, `\`) {
			out = append(out, ansiDecode(s))
		}
	}
	return out
}

// bareShell reports whether a command is a shell reading its script from stdin (`sh`, `sudo bash -s`).
func bareShell(command string) bool {
	n, _ := normalizeWords(command)
	words := splitWords(n)
	if len(words) == 0 || !slices.Contains(shellNames, words[0]) {
		return false
	}
	stdin := false
	for i := 1; i < len(words); i++ {
		w := unquoteWord(words[i])
		switch {
		case w == "-o" || w == "+o" || w == "-O" || w == "+O":
			i++
		case w == "-" || strings.HasPrefix(w, "--"):
		case strings.HasPrefix(w, "-") && strings.Contains(w, "c") && i == len(words)-1:
			return true // `xargs sh -c`: the script is the line xargs appends
		case len(w) > 1 && (w[0] == '-' || w[0] == '+') && !strings.Contains(w, "c"):
			stdin = stdin || strings.Contains(w, "s")
		default:
			return stdin
		}
	}
	return true
}

// wrappedScripts are the scripts another command runs: `bash -c '…'` (extra
// arguments after the script tolerated), `eval …`, `trap '…'` and `bash <<< '…'` (or `source`).
func wrappedScripts(command string) []string {
	var out []string
	if m := shellWrapper.FindStringSubmatch(command); m != nil {
		rest := strings.TrimSpace(m[1])
		out = append(out, unquote(rest))
		if rest != "" && (rest[0] == '\'' || rest[0] == '"') {
			if i := strings.IndexByte(rest[1:], rest[0]); i >= 0 {
				out = append(out, rest[1:1+i])
			}
		}
	}
	if m := evalCommand.FindStringSubmatch(command); m != nil {
		out = append(out, unquote(strings.TrimSpace(m[1])))
	}
	if words := splitWords(command); len(words) > 1 && words[0] == "trap" {
		script := words[1]
		if script == "--" && len(words) > 2 {
			script = words[2]
		}
		out = append(out, unquoteWord(script))
	}
	if m := hereString.FindStringSubmatch(command); m != nil {
		out = append(out, unquote(strings.TrimSpace(m[1])))
	}
	return out
}
