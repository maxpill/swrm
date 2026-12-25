// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import "time"

// step is one thing that happened: a prompt, a reply, a file read, a command
// or an edit. An edit without before is a new file.
type step struct {
	user, agent         string
	read                string
	run, why, output    string
	failed              bool
	edit, before, after string
}

type chat struct {
	cli, project, branch, model string
	ago                         time.Duration
	tokens                      int
	steps                       []step
	id, cwd                     string
	start                       time.Time
}

func (c chat) title() string { return c.steps[0].user }

const (
	opus   = "claude-opus-5-5"
	sonnet = "claude-sonnet-5-5"
	sol    = "gpt-6.2-sol"
	glm    = "glm-5.3"
	argon  = "gemini-4-argon"
)

func allChats() []chat {
	out := append([]chat{}, featured...)
	for _, b := range brief {
		model := map[string]string{"claude": sonnet, "codex": sol, "opencode": glm, "antigravity": argon}[b.cli]
		if b.cli == "claude" && b.kilotokens > 500 {
			model = opus
		}
		out = append(out, chat{cli: b.cli, project: b.project, branch: b.branch, model: model,
			ago: time.Duration(b.daysAgo * 24 * float64(time.Hour)), tokens: b.kilotokens * 1000,
			steps: []step{{user: b.prompt}, {agent: b.reply}}})
	}
	return out
}

var featured = []chat{
	{cli: "claude", project: "importer", branch: "stream-csv", model: opus, ago: 12 * time.Minute, tokens: 62_000, steps: []step{
		{user: "Stream large CSV files instead of loading them"},
		{agent: "I'll look at how the file is read first."},
		{read: "csv.go"},
		{agent: "It loads the whole file with `ReadAll` and only then walks the rows. I'll switch it to a row-by-row reader."},
		{edit: "csv.go",
			before: "\trows, err := csv.NewReader(r).ReadAll()\n\tif err != nil {\n\t\treturn err\n\t}\n\tfor _, row := range rows {",
			after:  "\tcr := csv.NewReader(r)\n\tcr.ReuseRecord = true\n\tfor {\n\t\trow, err := cr.Read()\n\t\tif errors.Is(err, io.EOF) {\n\t\t\treturn nil\n\t\t}"},
		{run: "go test ./...", why: "Run the importer tests", failed: true,
			output: "--- FAIL: TestImportKeepsRowOrder\n    csv_test.go:41: row 2 = [c d], want [a b]\nFAIL"},
		{agent: "`ReuseRecord` overwrites the previous row, and one caller keeps a reference to it. I'll copy the row there."},
		{edit: "batch.go", before: "\tb.rows = append(b.rows, row)", after: "\tb.rows = append(b.rows, slices.Clone(row))"},
		{run: "go test ./...", why: "Run all tests", output: "ok  \texample.com/importer\t0.412s"},
		{agent: "The importer now streams.\n\n| File | Memory before | Memory after |\n| --- | --- | --- |\n| 10 MB | 48 MB | 6 MB |\n| 1 GB | 4.6 GB | 6 MB |\n\nAll tests pass. The row order test caught a reused buffer, which I fixed in `batch.go`."},
	}},
	{cli: "claude", project: "website", branch: "dark-theme", model: sonnet, ago: 25 * time.Minute, tokens: 48_000, steps: []step{
		{user: "Add a dark theme that follows the system"},
		{read: "src/theme.css"},
		{agent: "The colours are hard-coded in 14 places. I'll move them into variables first, then add the dark set."},
		{edit: "src/theme.css", before: "body { background: #fff; color: #111; }", after: "body { background: var(--bg); color: var(--fg); }\n@media (prefers-color-scheme: dark) {\n  :root { --bg: #14110f; --fg: #f5efe6; }\n}"},
		{agent: "Done. The theme uses `prefers-color-scheme`, and the toggle in the footer overrides it."},
	}},
	{cli: "claude", project: "infra", branch: "main", model: opus, ago: 70 * time.Minute, tokens: 130_000, steps: []step{
		{user: "Why does the nightly backup take four hours?"},
		{run: "tail -40 /var/log/backup.log", why: "Read the last backup log", output: "copied 912 GB in 4h 02m"},
		{agent: "It copies every file again each night. An incremental backup would copy about 2 GB instead of 912 GB."},
	}},
	{cli: "codex", project: "importer", branch: "main", model: sol, ago: 2 * time.Hour, tokens: 310_000, steps: []step{
		{user: "Review the retry logic in the uploader"},
		{run: "rg -n retry internal/upload", output: "internal/upload/client.go:88: for retry := 0; retry < 5; retry++ {"},
		{agent: "Two problems:\n\n1. It retries on `400`, which can never succeed.\n2. The delay has no jitter, so all workers retry at the same moment."},
		{user: "Fix both"},
		{edit: "internal/upload/client.go", before: "\t\ttime.Sleep(delay)\n", after: "\t\tif !retryable(status) {\n\t\t\treturn err\n\t\t}\n\t\ttime.Sleep(delay + rand.N(delay/2))\n"},
		{agent: "Client errors now fail at once, and each delay has up to 50% jitter."},
	}},
	{cli: "opencode", project: "mobile", branch: "offline", model: glm, ago: 4 * time.Hour, tokens: 220_000, steps: []step{
		{user: "Queue uploads while the phone is offline"},
		{read: "lib/upload.dart"},
		{agent: "Uploads now go to a queue on disk. It drains when the network is back, oldest first, with jitter between retries."},
	}},
	{cli: "antigravity", project: "website", branch: "main", model: argon, ago: 5 * time.Hour, tokens: 180_000, steps: []step{
		{user: "Check the forms for accessibility problems"},
		{run: "npx axe http://localhost:3000/contact", output: "3 violations"},
		{agent: "Three inputs have no label, and the error text is not announced to a screen reader. I fixed both."},
	}},
	{cli: "claude", project: "slug", branch: "main", model: sonnet, ago: 6 * 24 * time.Hour, tokens: 30_000, steps: []step{
		{user: "Write a slug package"},
		{edit: "slug.go", after: slugBase},
		{agent: "`slug.Make` lowercases a title and joins its words with dashes."},
	}},
}

// brief is the history behind the featured chats: one question, one answer.
var brief = []struct {
	cli, project, branch string
	daysAgo              float64
	kilotokens           int
	prompt, reply        string
}{
	{"codex", "importer", "main", 1.1, 420, "Write the changelog entry for 2.4", "Added to `CHANGELOG.md` under 2.4.0."},
	{"claude", "website", "main", 1.2, 640, "Speed up the image pipeline", "Images are now resized in parallel. The build went from 74 to 19 seconds."},
	{"opencode", "mobile", "main", 1.3, 380, "Rename the settings screen", "Renamed in 6 files, with a redirect for the old route."},
	{"claude", "api", "rate-limit", 1.4, 910, "Add a rate limit per API key", "Each key gets a token bucket: 100 requests a minute, bursts of 20."},
	{"claude", "infra", "main", 2.2, 720, "Move the cron jobs to systemd timers", "Seven timers replace the crontab. Each one logs to the journal."},
	{"codex", "api", "main", 2.3, 560, "Find the slow query on the orders page", "It scanned the whole table. An index on `(customer_id, created_at)` cuts it from 1.8 s to 4 ms."},
	{"antigravity", "docs-site", "main", 2.5, 240, "Draw the request flow for the docs", "The diagram is in `docs/flow.svg`."},
	{"claude", "importer", "main", 3.1, 380, "Explain the batch size setting", "It is the number of rows per transaction. 500 is a good start for this schema."},
	{"codex", "mobile", "main", 3.4, 300, "Why does the build fail on CI only?", "CI has no emoji font, so the golden images differ. I pinned the font."},
	{"claude", "api", "main", 4.2, 830, "Split the handlers by resource", "Five files now, one per resource. No behaviour changed and all tests pass."},
	{"opencode", "docs-site", "main", 4.4, 190, "Fix the broken links in the guide", "Nine links fixed. Two pages were gone, so I linked the archive."},
	{"claude", "website", "main", 5.3, 460, "Translate the pricing page to German", "Done, with the prices formatted for `de-DE`."},
	{"codex", "infra", "tls", 5.6, 350, "Renew the certificates automatically", "A timer renews them 30 days early and reloads the proxy."},
	{"claude", "mobile", "main", 7.2, 990, "Make the sync survive a killed app", "The queue is written before the first request, so nothing is lost."},
	{"codex", "api", "main", 8.1, 520, "Add request ids to the logs", "Every line now carries the id, and errors return it to the caller."},
	{"claude", "importer", "main", 9.3, 610, "Support semicolon separated files", "The separator is detected from the first line."},
	{"antigravity", "website", "main", 10.2, 330, "Suggest a layout for the blog", "Two columns on wide screens, one on phones. A draft is in `src/blog`."},
	{"claude", "docs-site", "main", 11.4, 280, "Write a quick start page", "It takes a reader from install to the first request in four steps."},
	{"codex", "importer", "main", 12.2, 740, "Import dates in local formats", "The format is read from the header or guessed from the first 50 rows."},
	{"claude", "api", "main", 13.1, 880, "Retry webhooks with backoff and jitter", "Failed webhooks are retried for a day, with jitter so they do not arrive together."},
	{"opencode", "infra", "main", 14.5, 260, "Clean up the old Terraform state", "Eleven resources were gone already. The state matches the cloud again."},
	{"claude", "website", "main", 16.2, 570, "Cache the product list", "Cached for a minute and refreshed in the background."},
	{"codex", "mobile", "main", 17.3, 410, "Upgrade to the new navigation library", "All 23 screens use the new router."},
	{"claude", "importer", "main", 18.4, 1200, "Resume an import that was cut off", "Progress is stored per batch, so it continues after the last full one."},
	{"claude", "api", "main", 20.1, 690, "Document every error code", "The table is generated from the code, so it cannot go stale."},
	{"antigravity", "mobile", "main", 21.2, 210, "Review the onboarding texts", "Shorter by half, and every button now says what it does."},
	{"codex", "api", "main", 22.4, 480, "Check the login for timing leaks", "The comparison is constant time now, also for unknown users."},
	{"claude", "infra", "main", 24.1, 540, "Alert when a disk is almost full", "It warns at 80% and pages at 95%."},
	{"opencode", "website", "main", 25.6, 170, "Compress the fonts", "From 410 kB to 96 kB."},
	{"claude", "docs-site", "main", 27.2, 320, "Add a search box to the docs", "It searches an index built at compile time, so there is no server."},
	{"codex", "importer", "main", 28.3, 390, "Set up the first benchmark", "`go test -bench .` reads a 100 MB file."},
}
