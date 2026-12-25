// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package claude

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// lightMeta is what one streaming pass over a transcript yields.
type lightMeta struct {
	cwd      string
	title    string
	explicit bool
	created  time.Time
	last     time.Time
	messages int
}

type line struct {
	Type              string          `json:"type"`
	Cwd               string          `json:"cwd"`
	Timestamp         string          `json:"timestamp"`
	Message           json.RawMessage `json:"message"`
	AiTitle           string          `json:"aiTitle"`
	CustomTitle       string          `json:"customTitle"`
	Title             string          `json:"title"`
	AgentName         string          `json:"agentName"`
	UUID              string          `json:"uuid"`
	GitBranch         string          `json:"gitBranch"`
	IsMeta            bool            `json:"isMeta"`
	IsCompactSummary  bool            `json:"isCompactSummary"`
	IsSidechain       bool            `json:"isSidechain"`
	ParentUUID        string          `json:"parentUuid"`
	LogicalParentUUID string          `json:"logicalParentUuid"`
	IsAPIError        bool            `json:"isApiErrorMessage"`
	Attachment        json.RawMessage `json:"attachment"`
}

// branches finds prompts nothing continues from: sent again or replaced before
// any reply. Claude keeps them in the file, so they would read as turns twice.
type branches struct {
	parents map[string]bool
	prompts []prompt
	replies int
}

type prompt struct {
	uuid, text string
	queued     bool
	replies    int // replies and tool runs before it
}

// add notes a record and the text of its turn, "" when it is none.
func (b *branches) add(l *line, raw []byte, text string) {
	for _, p := range []string{l.ParentUUID, l.LogicalParentUUID} {
		if p != "" {
			if b.parents == nil {
				b.parents = map[string]bool{}
			}
			b.parents[p] = true
		}
	}
	switch {
	case l.Type == "assistant":
		if text != "" || l.callsTools(raw) {
			b.replies++
		}
	case text != "":
		b.prompts = append(b.prompts, prompt{l.UUID, text, l.Type == "attachment", b.replies})
	}
}

// abandoned marks each prompt, in order. The last prompt is never abandoned,
// and a file without parent links has none. A queued prompt delivered again
// before Claude did anything counts once, as its last delivery.
func (b *branches) abandoned() []bool {
	dead := make([]bool, len(b.prompts))
	if len(b.parents) == 0 {
		return dead
	}
	for i, p := range b.prompts[:max(len(b.prompts)-1, 0)] {
		dead[i] = p.uuid != "" && !b.parents[p.uuid]
	}
	for i, p := range b.prompts {
		for j := i + 1; j < len(b.prompts) && b.prompts[j].replies == p.replies; j++ {
			if q := b.prompts[j]; !dead[j] && q.text == p.text && (p.queued || q.queued) {
				dead[i] = true
			}
		}
	}
	return dead
}

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	Model   string          `json:"model"`
}

type contentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Name string `json:"name"`
}

var objectStart = []byte("{")

var toolUseMarker = []byte(`"tool_use"`)

// toolPart is a content block decoded only by Messages, so the listing path
// never copies tool inputs.
type toolPart struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// toolOutcome is what a tool_result says about its call.
type toolOutcome struct {
	text    string
	failed  bool
	answers map[string]string // by question
}

var (
	toolResultMarker = []byte(`"tool_result"`)
	answersMarker    = []byte(`"answers"`)
)

// tools returns the tool calls of a record that turn() would consider for a
// turn, with their tool_use ids: meta, compaction and sidechain records
// contribute none.
func (l *line) tools(raw []byte) ([]adapter.ToolCall, []string) {
	if !l.callsTools(raw) {
		return nil, nil
	}
	var out []adapter.ToolCall
	var ids []string
	for _, p := range l.parts() {
		if p.Type == "tool_use" && p.Name != "" {
			out = append(out, adapter.NewToolCall(p.Name, p.Input))
			ids = append(ids, p.ID)
		}
	}
	return out, ids
}

func (l *line) callsTools(raw []byte) bool {
	return l.Type == "assistant" && !l.IsMeta && !l.IsCompactSummary && !l.IsSidechain && bytes.Contains(raw, toolUseMarker)
}

// results maps each tool_use id a user record answers to its outcome.
func (l *line) results(raw []byte, into map[string]toolOutcome) {
	if l.Type != "user" || !bytes.Contains(raw, toolResultMarker) {
		return
	}
	// The answers to an AskUserQuestion, beside the message. Other tools put
	// something else there, strings included, which leaves this empty.
	var rec struct {
		Result struct {
			Answers map[string]string `json:"answers"`
		} `json:"toolUseResult"`
	}
	if bytes.Contains(raw, answersMarker) {
		_ = json.Unmarshal(raw, &rec)
	}
	for _, p := range l.parts() {
		if p.Type == "tool_result" && p.ToolUseID != "" {
			into[p.ToolUseID] = toolOutcome{text: resultText(p.Content), failed: p.IsError, answers: rec.Result.Answers}
		}
	}
}

func (l *line) parts() []toolPart {
	var msg message
	if json.Unmarshal(l.Message, &msg) != nil {
		return nil
	}
	var parts []toolPart
	if json.Unmarshal(msg.Content, &parts) != nil {
		return nil
	}
	return parts
}

// resultText is a tool_result's content: a string, or text blocks.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return adapter.ClipOutput(s)
	}
	var blocks []contentPart
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var out []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			out = append(out, b.Text)
		}
	}
	return adapter.ClipOutput(strings.Join(out, "\n"))
}

var queuedMarker = []byte(`"queued_command"`)

// queuedPrompt is a prompt sent while Claude was working, which reaches it as
// an attachment. Notes from other agents and task notifications arrive the
// same way and are not the user's.
func (l *line) queuedPrompt() string {
	var a struct {
		Type        string          `json:"type"`
		CommandMode string          `json:"commandMode"`
		Prompt      json.RawMessage `json:"prompt"`
		Origin      struct {
			Kind string `json:"kind"`
		} `json:"origin"`
	}
	if !bytes.Contains(l.Attachment, queuedMarker) || json.Unmarshal(l.Attachment, &a) != nil ||
		a.Type != "queued_command" || a.CommandMode != "prompt" || a.Origin.Kind != "human" {
		return ""
	}
	return contentText(a.Prompt)
}

// noResponse is the placeholder Claude Code itself records, as a <synthetic>
// message, when it has nothing to say. swrm's seeds use the same model name,
// so the text and the model are judged together.
const noResponse = "No response requested."

func (l *line) synthetic() bool {
	var m message
	return json.Unmarshal(l.Message, &m) == nil && m.Model == "<synthetic>"
}

// turn returns the speaker and text of a record that is a real conversational
// turn: a prompt a person typed or text Claude wrote. Meta and compaction
// records, sidechains, tool-only messages, injected context and API errors
// (a quota notice is no reply) are not turns.
func (l *line) turn() (speaker, text string, ok bool) {
	if l.IsMeta || l.IsCompactSummary || l.IsSidechain || l.IsAPIError {
		return "", "", false
	}
	switch l.Type {
	case "assistant":
		text = messageRich(l.Message)
		if text == noResponse && l.synthetic() {
			return "", "", false
		}
		return "Claude", text, text != ""
	case "user":
		text = messageRich(l.Message)
	case "attachment":
		text = l.queuedPrompt()
	}
	if text == "" || adapter.IsNoisePrompt(text) {
		return "", "", false
	}
	return "You", text, true
}

// pathKey is how Claude names a project directory: every non-alphanumeric
// UTF-16 unit becomes '-'.
func pathKey(p string) string {
	var b strings.Builder
	for _, r := range p {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// scanLight reads the whole transcript once. It runs only for files whose
// fingerprint changed. Title priority: /rename, latest ai-title, agent name,
// first real prompt. Once a session is named, Claude Code rewrites ai-title to
// the agent name every turn, so slug ai-titles never replace a real one.
func scanLight(path string) (lightMeta, error) {
	var m lightMeta
	f, err := os.Open(path)
	if err != nil {
		return m, err
	}
	defer func() { _ = f.Close() }()

	var custom, agent string
	var prompts []string
	var ais, agents []string
	var cwds []string
	var br branches
	var readErr error
	r := bufio.NewReaderSize(f, 256*1024)
	for {
		lineBytes, err := r.ReadBytes('\n')
		if raw := bytes.TrimSpace(lineBytes); bytes.HasPrefix(raw, objectStart) {
			var l line
			if json.Unmarshal(raw, &l) == nil {
				switch l.Type {
				case "custom-title":
					if t := cmp.Or(l.CustomTitle, l.Title); t != "" {
						custom = t
					}
				case "ai-title":
					if t := unforked(l.AiTitle); t != "" && (len(ais) == 0 || ais[len(ais)-1] != t) {
						ais = append(ais, t)
					}
				case "agent-name":
					if t := unforked(l.AgentName); t != "" {
						agent = t
						if !slices.Contains(agents, agent) {
							agents = append(agents, agent)
						}
					}
				}
				if l.Cwd != "" && !slices.Contains(cwds, l.Cwd) && len(cwds) < 64 {
					cwds = append(cwds, l.Cwd)
				}
				if l.Timestamp != "" {
					if t, terr := time.Parse(time.RFC3339, l.Timestamp); terr == nil {
						if m.created.IsZero() {
							m.created = t
						}
						m.last = t
					}
				}
				speaker, text, ok := l.turn()
				br.add(&l, raw, text)
				if ok {
					m.messages++
					if speaker == "You" && len(prompts) < 6 {
						prompts = append(prompts, text)
					}
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				readErr = err
			}
			break
		}
	}

	for _, d := range br.abandoned() {
		if d {
			m.messages--
		}
	}
	m.cwd = pickCwd(cwds, filepath.Base(filepath.Dir(path)))
	var ai string
	for _, t := range slices.Backward(ais) {
		if !slices.Contains(agents, t) && !adapter.IsSlug(t) {
			ai = t
			break
		}
	}
	for _, t := range []string{custom, ai, agent} {
		if t = adapter.ExplicitTitle(t); t != "" {
			m.title, m.explicit = t, true
			return m, readErr
		}
	}
	m.title = adapter.PickTitle(prompts)
	return m, readErr
}

// unforked drops the " ⑂" a fork appends to the agent name and its ai-title.
func unforked(title string) string { return strings.TrimSuffix(title, " ⑂") }

// pickCwd prefers the directory whose encoding names the project dir the file
// lives in — that is where `claude -r` will look — over the first one seen.
func pickCwd(cwds []string, projectDir string) string {
	for _, c := range cwds {
		if pathKey(c) == projectDir {
			return c
		}
	}
	if len(cwds) > 0 {
		return cwds[0]
	}
	return ""
}

// tailBytes bounds the backwards read for branch and model. Both change
// mid-session — a worktree switch rewrites gitBranch, /model rewrites the model
// — so the head of the file answers what the session started as, not what it
// is. 128KB comfortably covers the last several turns.
const tailBytes = 128 << 10

// scanTail returns the last-recorded git branch and assistant model.
//
// "HEAD" is what a detached checkout records and names no branch; "<synthetic>"
// appears as a model on messages Claude generated itself. Both read as
// unrecorded rather than being shown as fact.
func scanTail(path string, size int64) (branch, model string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = f.Close() }()

	// A final record bigger than the window (a pasted image) leaves nothing
	// parseable in it, so widen until both are found or the whole file is read.
	for window := int64(tailBytes); ; window *= 8 {
		branch, model, err = scanTailWindow(f, size, window)
		if err != nil || (branch != "" && model != "") || window >= size {
			return branch, model, err
		}
	}
}

func scanTailWindow(f *os.File, size, window int64) (branch, model string, err error) {
	if size > window {
		if _, err := f.Seek(size-window, io.SeekStart); err != nil {
			return "", "", err
		}
	} else if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", "", err
	}
	r := bufio.NewReaderSize(f, 64*1024)
	if size > window {
		// The seek lands mid-line; that fragment is not valid JSON.
		if _, err := r.ReadBytes('\n'); err != nil {
			if err == io.EOF {
				return "", "", nil
			}
			return "", "", err
		}
	}
	for {
		lineBytes, err := r.ReadBytes('\n')
		if len(lineBytes) > 0 {
			raw := bytes.TrimSpace(lineBytes)
			if bytes.HasPrefix(raw, objectStart) {
				var l line
				if json.Unmarshal(raw, &l) == nil {
					if b := l.GitBranch; b != "" && b != "HEAD" {
						branch = b
					}
					if l.Type == "assistant" && len(l.Message) > 0 {
						var msg message
						if json.Unmarshal(l.Message, &msg) == nil &&
							msg.Model != "" && msg.Model != "<synthetic>" {
							model = msg.Model
						}
					}
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			return branch, model, err
		}
	}
}

// messageRich is the text parts of a message with their own formatting;
// tool_use and tool_result blocks contribute nothing.
func messageRich(raw json.RawMessage) string {
	var msg message
	if json.Unmarshal(raw, &msg) != nil {
		return ""
	}
	return contentText(msg.Content)
}

func contentText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return strings.TrimSpace(s)
	}
	var parts []contentPart
	if json.Unmarshal(content, &parts) != nil {
		return ""
	}
	var out []string
	for _, p := range parts {
		if p.Type == "text" {
			if t := strings.TrimSpace(p.Text); t != "" {
				out = append(out, t)
			}
		}
	}
	return strings.Join(out, "\n\n")
}

func previewFile(path string, maxTurns int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	var b strings.Builder
	turns := 0
	r := bufio.NewReaderSize(f, 256*1024)
	for turns < maxTurns {
		lineBytes, err := r.ReadBytes('\n')
		if len(lineBytes) == 0 && err != nil {
			break
		}
		raw := bytes.TrimSpace(lineBytes)
		if !bytes.HasPrefix(raw, objectStart) {
			continue
		}
		var l line
		if json.Unmarshal(raw, &l) != nil {
			continue
		}
		speaker, t, ok := l.turn()
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "▸ %s\n%s\n\n", speaker, adapter.Truncate(strings.Join(strings.Fields(t), " "), 300))
		turns++
	}
	return b.String(), nil
}
