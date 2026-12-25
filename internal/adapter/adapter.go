// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package adapter defines the contract every CLI integration implements.
package adapter

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/process"
)

type CLIInfo struct {
	ID          string
	DisplayName string
	Binary      string
}

type Capabilities struct {
	LocalSessionEnumeration bool
	// IndexableTranscript means Transcript returns the whole conversation,
	// so content search can index it.
	IndexableTranscript bool
	// StructuredTranscript means Messages returns the conversation as
	// ordered, speaker-attributed turns — what export and handoff build on.
	StructuredTranscript bool
	// IncrementalScan means ListSessions honors ListOpts.Known and skips
	// re-parsing unchanged files. False for adapters whose whole session list
	// comes from one small metadata file, where there is nothing to skip.
	IncrementalScan bool
	// ResumableScan means ListSessions reads only what was appended to a file
	// whose ListOpts.Sources state still describes its start. The state's Fold
	// is a JSON object whose numbers are counts the session reports.
	ResumableScan bool
	ResumeByID    bool
	ResumeLatest  bool
	Fork          bool
	Delete        bool
}

type Detection struct {
	Installed  bool   `json:"installed"`
	Version    string `json:"version,omitempty"`
	BinaryPath string `json:"binaryPath,omitempty"`
	ConfigHome string `json:"configHome,omitempty"`
}

type Session struct {
	CLI          string    `json:"cli"`
	ID           string    `json:"id"`
	Cwd          string    `json:"cwd"`
	Title        string    `json:"title"`
	CreatedAt    time.Time `json:"createdAt"`
	LastActiveAt time.Time `json:"lastActiveAt"`
	MessageCount int       `json:"messageCount"`
	Model        string    `json:"model,omitempty"`
	// Branch is the git branch the transcript itself recorded, blank when the
	// CLI records none. swrm never runs git to fill it: that answers what the
	// repo is checked out to now, not what the session was working on.
	Branch  string   `json:"branch,omitempty"`
	CostUSD *float64 `json:"costUSD,omitempty"`
	// SourcePath is the local file backing this session ("" when storage is
	// remote); Fingerprint is its mtime-unix-nanos + size, used for cache
	// invalidation.
	SourcePath  string `json:"sourcePath,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	// Account is the per-profile account name this session was discovered
	// in, populated when scanning an isolated profile home. Empty for
	// sessions found in the vendor's default home. Resume and handoff
	// use it to reconstruct the profile environment.
	Account string `json:"account,omitempty"`
}

// Message is one turn of a conversation, in order.
type Message struct {
	Speaker string // "You", "Assistant", a model name, or "tool"
	Text    string
	At      time.Time // zero when the format doesn't record per-turn time
	// Anchor identifies the source record this turn came from, in whatever
	// form the adapter's own storage uses — a Claude uuid, a rollout line
	// number, an OpenCode message id. It is opaque to everything except the
	// adapter that produced it, and it exists because a position in this
	// slice is not a position in the file: every adapter drops records it
	// can't render as a turn, so index arithmetic cannot address the source.
	// Callers that need to point back at a specific turn pass an Anchor.
	Anchor string
	// Tools is the tool activity that followed this turn. Records holding only
	// tool calls are folded onto the nearest kept turn, never turned into
	// turns of their own, so anchors and counts are the same with or without.
	Tools []ToolCall
	// Before is how many of Tools ran before this turn was said: the work
	// between a prompt and the first reply to it.
	Before int
	// Note is a short reason this prompt got no reply ("stopped: <error>",
	// "interrupted"). It is for the reader only: handoff, export and search
	// text never carry it.
	Note string
}

// ToolCall is one tool invocation as a single line: the command for a shell,
// the path for a read or edit, the file list for a patch.
type ToolCall struct {
	Name    string
	Summary string
	// Command is a shell command or script as it was written; Summary is it on
	// one line, cut.
	Command string
	// Label is the agent's own words for the call ("Run the tests"), blank when
	// it gave none.
	Label string
	// Files are the paths this call wrote, when it is an edit, write or patch.
	Files []string
	// Diff is what the call changed, its lines led by '+', '-' or ' ', with "@@"
	// between hunks and "*** <path>" between files; long ones are cut. Added and
	// Removed count the whole change.
	Diff           string
	Added, Removed int
	// Plan is the plan the call put to the user, as markdown; Questions is what
	// it asked them.
	Plan      string
	Questions []Question
	// Output is what the call returned, cut by ClipOutput; blank when the
	// format records none.
	Output string
	// Failed marks a call its CLI recorded as an error. Error is the reason, when
	// the format keeps it apart from Output.
	Failed bool
	Error  string
}

// Question is one thing an agent asked the user. Answer is blank when the
// format does not record it.
type Question struct{ Text, Answer string }

type ListOpts struct {
	Limit int // 0 = all
	// Known maps SourcePath to a previously scanned Session. An adapter that
	// finds a file whose Fingerprint still matches reuses the cached entry
	// instead of re-parsing it. Nil means "scan everything".
	Known map[string]Session
	// Sources holds the last scan's SourceStates and takes this scan's. Nil
	// resumes nothing.
	Sources *Sources
}

type RulesStrategy int

const (
	// ManagedBlock inlines canonical rules between marker comments in the
	// CLI's native instructions file.
	ManagedBlock RulesStrategy = iota
)

type MCPFormat int

const (
	MCPJSONServers MCPFormat = iota // {"mcpServers": {...}} JSON
	MCPTOMLTable                    // [mcp_servers.*] TOML (Codex)
	// MCPOpenCodeJSON is OpenCode's own shape, which only looks like
	// MCPJSONServers: command is an argv array rather than a string plus
	// args, secrets are named as "{env:VAR}" under "environment" rather than
	// inlined under "env", and an entry needs "type" and "enabled" to load.
	// Treating it as MCPJSONServers writes entries OpenCode silently ignores.
	MCPOpenCodeJSON
	// MCPClaudeCodeJSON is Claude Code's format in ~/.claude.json:
	// "type": "stdio"|"http", command, args, and "${VAR}" env interpolation.
	MCPClaudeCodeJSON
)

type MCPConfigSpec struct {
	Path          string
	Format        MCPFormat
	EnvVarSupport bool // name-forwarding available (Codex env_vars); else literal + chmod 600
	ServersKey    string
}

type HooksContract int

const (
	HooksNone     HooksContract = iota
	HooksExitCode               // Claude, Codex: exit 0/2 + stderr
	HooksJSON                   // Antigravity: {"decision": "...", "reason": ...} on stdout
	// HooksPermissionMap: no hook runs; the policy's glob deny/ask rules are
	// written as a last-match-wins pattern map (OpenCode's permission.bash).
	HooksPermissionMap
)

// HookPayloadFormat names the on-wire shape of a PreToolUse payload so
// the store can render the right hook block and the runtime can extract
// the right tool input without naming a vendor.
type HookPayloadFormat int

const (
	// HookPayloadPreToolUse is Claude/Codex's flat
	// {"tool_input":{"command":...}} payload.
	HookPayloadPreToolUse HookPayloadFormat = iota
	// HookPayloadAntigravity is Antigravity's
	// {"toolCall":{"args":{"CommandLine":...}}} payload.
	HookPayloadAntigravity
)

// HookBinding is one (event, matcher, command) tuple to materialize into
// a vendor's native hook block; the descriptor, not the store, knows each CLI's keys.
type HookBinding struct {
	// RootKey names the JSON object that owns the event list ("hooks" for
	// Claude/Codex, "swrm" for Antigravity's nested layout).
	RootKey string
	// Event is the hook event ("PreToolUse").
	Event string
	// Matcher is the entry's matcher value — "Bash" for Claude,
	// "run_command" for Antigravity, empty when there is no matcher.
	Matcher string
}

type HooksSpec struct {
	ConfigPath string
	ScriptDir  string
	Contract   HooksContract
	// AskJSON: the CLI honours hookSpecificOutput.permissionDecision "ask" on
	// stdout. Claude does; Codex rejects it as unsupported.
	AskJSON bool
	Payload HookPayloadFormat
	Binding HookBinding
	// PluginEvents are the lifecycle events this CLI's hook file accepts in
	// Claude's schema, with Claude's hookSpecificOutput replies. A Claude
	// plugin's hooks are carried only into a CLI that lists their event.
	PluginEvents []string
	// TrustConfig is a config.toml whose [hooks.state] must hold each hook's
	// trusted hash before the CLI runs it (Codex); a changed hook is skipped.
	TrustConfig string
}

// CommandsFormat is how a CLI stores user slash commands.
type CommandsFormat int

const (
	CommandsNone       CommandsFormat = iota
	CommandsClaudeMD                  // <dir>/<name>.md, Claude frontmatter
	CommandsOpenCodeMD                // <dir>/<name>.md, OpenCode frontmatter
	// CommandsAsSkills: the CLI has no command files, but runs a skill by
	// name the same way, so a command becomes a skill in its skills dir.
	CommandsAsSkills
)

type CommandsSpec struct {
	Dir    string
	Format CommandsFormat
}

// AgentsFormat is how a CLI stores custom subagents.
type AgentsFormat int

const (
	AgentsNone       AgentsFormat = iota
	AgentsClaudeMD                // <dir>/<name>.md
	AgentsOpenCodeMD              // <dir>/<name>.md with mode: subagent
	AgentsCodexTOML               // <dir>/<name>.toml: name, description, developer_instructions
	AgentsAgyDir                  // <dir>/<name>/agent.md
)

type AgentsSpec struct {
	Dir    string
	Format AgentsFormat
	// Reserved names the CLI's built-in agents, which a same-named file would replace.
	Reserved []string
}

func (s AgentsSpec) Reserves(name string) bool { return slices.Contains(s.Reserved, name) }

// Plugin is one enabled plugin in a CLI that has a plugin system of its own.
// Root is its current install directory, in Claude Code's plugin layout.
type Plugin struct {
	Name string
	Root string
}

// PluginSource is implemented by a CLI whose plugins swrm carries into the
// other CLIs. The source CLI loads them natively and is never written to.
type PluginSource interface {
	Plugins() ([]Plugin, error)
}

// PermissionsFormat is how a CLI writes its own command permissions.
type PermissionsFormat int

const (
	PermissionsNone   PermissionsFormat = iota
	PermissionsClaude                   // permissions.deny|ask|allow, Bash(<glob>)
	PermissionsAgy                      // permissions.deny|ask|allow, command(<word prefix>)
	PermissionsCodex                    // a .rules file of its own: prefix_rule(pattern, decision)
)

// PermissionsSpec is where the guard policy also goes as native rules.
type PermissionsSpec struct {
	Path   string
	Format PermissionsFormat
}

// ConfigTargets tells the store's sync engine where and how to materialize
// canonical config for this CLI. Empty fields mean "unsupported — skip".
type ConfigTargets struct {
	SkillsDir string
	// LegacySkillsDirs are dirs that may still hold swrm's links from an older layout.
	// Sync removes its own links there, so a moved target does not leave the
	// CLI loading every skill twice.
	LegacySkillsDirs []string
	// BuiltinSkillsDir holds the CLI's own bundled skills; a store skill
	// named like one is not linked into SkillsDir, so it does not load twice.
	BuiltinSkillsDir string
	RulesFile        string
	RulesStrategy    RulesStrategy
	MCP              MCPConfigSpec
	Hooks            HooksSpec
	Permissions      PermissionsSpec
	MemoryDir        string
	LegacyMemoryDirs []string
	Commands         CommandsSpec
	Agents           AgentsSpec
	Models           ModelSpec
}

// ModelFormat is the syntax of the file a CLI keeps its default model in.
type ModelFormat int

const (
	ModelJSON ModelFormat = iota
	ModelTOML
)

// ModelSpec is where a CLI keeps the main session's default model and effort,
// both top-level strings. An empty Path means swrm knows of none.
type ModelSpec struct {
	Path     string
	Format   ModelFormat
	ModelKey string
	// EffortKey is empty for a CLI without a separate effort setting.
	EffortKey string
	// PerModelKey is a table of model → settings whose EffortKey beats the top-level one.
	PerModelKey string
}

// InstallSpec describes how to install or update this CLI via its vendor's
// own channel. A nil InstallSpec means "not supported here — refuse rather
// than guess a command".
type InstallSpec struct {
	// InstallCmd is the shell line used by `swrm install <id>`. Empty when
	// the CLI has no scripted install (user must follow the docs URL).
	InstallCmd string
	// UpdateCmd is the shell line used by `swrm update <id>`. May be empty
	// when the install command is also the update command.
	UpdateCmd string
	// BrewUpdateCmd replaces UpdateCmd when the binary came from Homebrew.
	// Empty when the CLI has no brew recipe.
	BrewUpdateCmd string
	// DocsURL is the install instructions page; surfaced when there is no
	// scripted command.
	DocsURL string
}

// UpdateCmdFor is the update line for the installed binary: the brew recipe
// when its resolved path is under Homebrew's Caskroom or Cellar, else UpdateCmd.
func (s InstallSpec) UpdateCmdFor(binary string) string {
	if s.BrewUpdateCmd == "" {
		return s.UpdateCmd
	}
	p, err := exec.LookPath(binary)
	if err != nil {
		return s.UpdateCmd
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	if strings.Contains(p, "/Caskroom/") || strings.Contains(p, "/Cellar/") {
		return s.BrewUpdateCmd
	}
	return s.UpdateCmd
}

// Descriptor is static integration metadata the adapter owns, so adding a CLI never touches other packages.
type Descriptor struct {
	// LoginArgs is the argv (after the CLI binary) that opens the CLI's own
	// login flow under an isolated profile. Nil/empty means "login is a
	// browser-only flow — no scripted invocation available".
	LoginArgs []string
	// Install is the install/update channel metadata. Nil for adapters
	// (cursor) that have no scripted install path.
	Install *InstallSpec
}

// HasInstall reports whether the descriptor carries install metadata. Used
// by the install command to refuse politely rather than panic.
func (d Descriptor) HasInstall() bool {
	return d.Install != nil && (d.Install.InstallCmd != "" || d.Install.DocsURL != "")
}

// HomeScoped is implemented by adapters whose config targets all derive from
// one home directory (CLAUDE_CONFIG_DIR, CODEX_HOME). ForHome returns the
// same adapter rooted at another home, so a profile's targets come from the
// adapter's own path logic rather than a copy of it.
type HomeScoped interface {
	ForHome(home string) Adapter
}

// EnvHome resolves a CLI home override against its default. The override is
// the primary home unless it is a swrm profile home (under accounts/ or one of
// profiles, inherited from a shell inside a profile session); other is the
// remaining dir to scan for sessions.
func EnvHome(env, def string, profiles ...string) (primary, other string) {
	if env == "" || filepath.Clean(env) == filepath.Clean(def) {
		return def, ""
	}
	env = filepath.Clean(env) // a trailing slash must not make a listed profile a second home
	for _, p := range profiles {
		if filepath.Clean(p) == filepath.Clean(env) {
			return def, env
		}
	}
	rel, err := filepath.Rel(filepath.Join(config.Home(), "accounts"), env)
	if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return def, env
	}
	return env, def
}

type Adapter interface {
	Info() CLIInfo
	Detect(ctx context.Context) (Detection, error)
	Capabilities() Capabilities

	// ListSessions returns ErrNotSupported when
	// !Capabilities().LocalSessionEnumeration.
	ListSessions(ctx context.Context, opts ListOpts) ([]Session, error)
	// Preview returns a plain-text excerpt of the conversation.
	Preview(ctx context.Context, s Session, maxTurns int) (string, error)
	// Transcript returns the session's full conversational text for
	// indexing — no tool payloads, no per-turn truncation. Returns
	// ErrNotSupported unless Capabilities().IndexableTranscript.
	Transcript(ctx context.Context, s Session) (string, error)
	// Messages returns the full conversation as ordered, speaker-attributed
	// turns. Returns ErrNotSupported unless
	// Capabilities().StructuredTranscript.
	Messages(ctx context.Context, s Session) ([]Message, error)

	ResumeCommand(s Session) (process.Spec, error)
	ResumeLatestCommand(cwd string) (process.Spec, error)
	LaunchCommand(cwd string, extraArgs []string) (process.Spec, error)
	// InitialPromptArgs is the argv that opens an interactive session with
	// prompt already submitted — verified against each CLI's installed
	// --help, not its docs. ErrNotSupported when no such syntax exists.
	InitialPromptArgs(prompt string) ([]string, error)

	// Fork writes a new session holding the conversation up to and including
	// the turn at anchor, dropping what follows, and returns it ready to
	// resume. The original's files are never modified — the conformance suite
	// hashes them before and after. Returns ErrNotSupported unless
	// Capabilities().Fork, and a plain error when the anchor is unknown or the
	// format's own invariants can't be satisfied.
	Fork(ctx context.Context, s Session, anchor string) (Session, error)

	// Delete asks the CLI to forget a session: the index rows and caches that
	// moving a transcript out from under it would leave dangling.
	//
	// This is not swrm's delete. internal/trash owns removing a transcript and
	// does it recoverably, and it runs first; Delete only exists for the state
	// a file move cannot reach. Returns ErrNotSupported unless
	// Capabilities().Delete.
	Delete(ctx context.Context, s Session) error

	// SessionFiles lists every file a session owns, so trash can move all of
	// them. One path for a single-file format, several where storage is spread
	// across directories, empty where storage is remote.
	SessionFiles(s Session) []string

	ConfigTargets() ConfigTargets
	// Descriptor returns the static integration metadata (login argv,
	// install recipe, profile support). Empty Descriptor is valid — used
	// when the CLI genuinely has no scripted login/install and no profile
	// story.
	Descriptor() Descriptor
}

// SeedTurn is one turn of a conversation written into a new native session.
type SeedTurn struct {
	User bool
	Text string
}

// SeedRequest describes a native session to create. Turns alternate, starting
// with the user's. Env is the target's launch environment (nil inherits
// swrm's own); an adapter finds the home to write into there, the same way the
// launched CLI will.
type SeedRequest struct {
	Cwd     string
	Branch  string
	Title   string
	Turns   []SeedTurn
	Env     []string
	Version string // the installed CLI's version, "" when unknown
	Now     time.Time
}

// Seeder writes a conversation another CLI had as a new session of this one,
// ready for ResumeCommand. Nothing that already exists is modified. Unseed
// removes a session Seed created, when the handoff abandons it before launch.
// SeedVerifiedThrough is the newest CLI version a seeded session was resumed
// on live.
type Seeder interface {
	Seed(ctx context.Context, r SeedRequest) (Session, error)
	Unseed(ctx context.Context, s Session, env []string) error
	SeedVerifiedThrough() string
}

// Shape is the set of keys each kind of record in a session file carries.
type Shape map[string][]string

// ShapeProber reads the record shape of a session file, so a seeded file can
// be compared with one the CLI wrote itself. ReferenceSession is the newest
// file the CLI wrote under env's home, excluding one path.
type ShapeProber interface {
	ShapeOf(path string) (Shape, error)
	ReferenceSession(env []string, exclude string) (string, bool)
}

// Forker continues a session in a new one through the CLI's own fork. It
// returns ErrNotSupported for a session it cannot fork faithfully.
type Forker interface {
	ForkCommand(s Session) (process.Spec, error)
}

// Headless runs one prompt non-interactively: the prompt goes on stdin, never
// argv, and the reply comes back on stdout.
type Headless interface {
	HeadlessCommand(cwd string) (process.Spec, error)
}

// SubagentEditor reads the edits a session's sub-agents made, which Messages
// leaves out: a sub-agent is no session of its own. Each edit is a message
// holding its write calls and when they ran.
type SubagentEditor interface {
	SubagentFiles(s Session) []string
	SubagentEdits(ctx context.Context, s Session) ([]Message, error)
}

// Auth is who a CLI is signed in as under one launch environment.
type Auth struct {
	SignedIn bool `json:"signedIn"`
	// Account names the login, an e-mail where the CLI has one. Detail is what
	// the CLI says instead when it has none: a method, a list of providers.
	Account string `json:"account,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Org     string `json:"org,omitempty"`
	OrgID   string `json:"orgID,omitempty"`
	Plan    string `json:"plan,omitempty"`
	// Expires is when the CLI says the login runs out.
	Expires time.Time `json:"expires,omitzero"`
}

// AuthProber asks the CLI itself who is signed in under env. An error means
// the CLI did not say, which is not the same as signed out; ErrNotSupported
// means this build has no way to ask.
type AuthProber interface {
	AuthStatus(ctx context.Context, env []string) (Auth, error)
}

// ExtraDirs is implemented by adapters whose CLI can be granted access to a
// directory outside its workspace — a handoff file lives in swrm's own dir.
type ExtraDirs interface {
	AddDirArgs(dir string) []string
}
