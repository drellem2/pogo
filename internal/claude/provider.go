package claude

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/drellem2/pogo/internal/agent"
)

// Provider is the Claude Code harness descriptor — pogo's sole registered
// provider today. It captures, in one value, every Claude-specific spawn
// decision that was previously scattered across config, agent, claude, and
// cmd/pogod: the command template, prompt-injection flag, the
// --dangerously-skip-permissions non-interactive flag, the PTY nudge dialect,
// and the two lifecycle hooks.
//
// Phase 3A is a behavior-preserving refactor: this value reproduces today's
// exact behavior. See docs/design/multi-provider-architecture-survey.md §2–3A.
var Provider = agent.Provider{
	ID:     "claude",
	Binary: "claude",

	// --dangerously-skip-permissions is required for autonomous execution in
	// freshly-created worktree directories; --permission-mode bypassPermissions
	// does not work without additional setup. It does NOT suppress the
	// workspace trust dialog — TrustDialogHook handles that separately.
	// BypassWarningSettings pre-accepts the "Bypass Permissions mode" warning
	// a never-accepted profile shows, whose default is "No, exit" (#173).
	CommandTemplate: "claude --dangerously-skip-permissions " + BypassWarningSettings +
		" --append-system-prompt-file {{.PromptFile}}",

	// Claude Code selects a model with `--model <name>`. The template above
	// deliberately pins none, so an agent with no explicit selection inherits
	// ~/.claude/settings.json and stays steerable with /model. That default is
	// the fix for the 2026-07-06 fleet outage; ModelFlag says only HOW to
	// express a selection when someone makes one. See internal/agent/model.go.
	ModelFlag: "--model",

	PromptInjection: agent.PromptInjection{
		Kind: agent.InjectAppendFlag,
		Flag: "--append-system-prompt-file",
	},

	NonInteractiveFlags: []string{"--dangerously-skip-permissions", BypassWarningSettings},

	// A custom [agents] command that merges the key into its own --settings
	// JSON satisfies the requirement without the exact argument above.
	NonInteractiveFlagAliases: map[string][]string{
		BypassWarningSettings: {bypassWarningSettingsKey},
	},

	PermissionNotice: PermissionNotice,

	// Crew auto-start asks `claude auth status` before spawning, and refuses
	// only on a positive loggedIn:false (#173). See AuthStatus.
	AuthPreflight: AuthStatus,

	// A token-only profile (CLAUDE_CODE_OAUTH_TOKEN) passes the preflight
	// above yet has never run the first-run flow, so it opens on the theme
	// picker. Merge hasCompletedOnboarding into .claude.json first (#286).
	ProfileSeedHook: SeedOnboarding,

	// Claude's Ink/React TUI nudge dialect. pogo's DefaultNudgeProfile was
	// tuned against it, so the provider adopts it verbatim — keeping a single
	// source of truth for the {60s, "\r", 50ms, 2s} timings.
	Nudge: agent.DefaultNudgeProfile,

	// PostSpawnHook auto-accepts the workspace trust dialog; SessionHook is the
	// mid-session modal-dismissal watcher (rating dialog + rate-limit modal).
	PostSpawnHook: TrustDialogHook,
	SessionHook:   ModalHook,

	// The screens a blind Enter would answer; asked right before pogo types.
	PreComposerGate: preComposerGate,

	// Composer or dialog? Asked before every Enter pogo presses by itself.
	ReadScreen: readScreen,

	// PTYSize nil — Claude uses pogo's default 200×50 winsize.

	// Claude Code keeps a per-project auto-memory index at
	// ~/.claude/projects/<project-slug>/memory/MEMORY.md. This is a Claude Code
	// product feature, so its path is declared HERE rather than in the shared
	// memcheck package — that literal living in a neutral package made a
	// harness-agnostic check Claude-only in practice.
	MemoryIndexGlobs: []string{
		filepath.Join(".claude", "projects", "*", "memory", "MEMORY.md"),
	},

	// Claude Code writes one JSONL session transcript per session under
	// ~/.claude/projects/<slug-of-cwd>/. internal/synthfail reads it to
	// distinguish a wedged agent from one failing every turn locally.
	SessionTranscriptGlob: SessionTranscriptGlob,

	// The same slug encoding, pointed at the auto-memory store rather than the
	// transcripts. See AgentMemoryStoreIndex for why the workdir->store
	// direction is worth its own function.
	AgentMemoryStoreIndex: AgentMemoryStoreIndex,

	// Claude Code's per-cwd scratch dir under its per-uid temp root, which
	// nothing but gitgc ever reclaims (gh #203).
	SessionTempDir: SessionTempDir,

	// The per-session scratch folders beside it, whose names do not say whose
	// they are.
	SessionScratchDirs: SessionScratchDirs,

	// Claude Code's UserPromptSubmit hook fires once per submitted prompt,
	// which is the receipt a PTY write cannot produce for itself. It is what
	// lets a nudge be confirmed instead of assumed (mg-ebee).
	SubmitReceiptHook: InstallSubmitReceiptHook,

	// Claude Code's PostToolUse hook runs after each tool call with the call's
	// own input, which is where an `mg mail send` to an agent nobody is running
	// can finally be named. mg cannot say it (it does not own liveness) and the
	// send cannot say it (it succeeds identically either way) — mg-d924.
	MailRecipientHook: InstallMailRecipientHook,
}

// SessionTranscriptGlob returns the home-relative glob matching the Claude Code
// session transcripts for an agent whose working directory is workdir, or ""
// when workdir is unknown.
//
// The slug encoding is Claude Code's, verified against this machine's project
// dirs on 2026-07-23: every byte outside [A-Za-z0-9] becomes '-', with no
// collapsing of runs, so /Users/daniel/.pogo/agents/pm-pogo becomes
// -Users-daniel--pogo-agents-pm-pogo (the doubled '-' is the '/' plus the '.').
//
// This is harness-internal and pogo does not own it. It is declared here, not
// in synthfail, precisely so that when Claude Code changes it the blast radius
// is this function — and the failure mode is synthfail finding no files, which
// is StateUnavailable and degrades to pogo's pre-detector behaviour rather than
// reporting a false all-clear.
func SessionTranscriptGlob(workdir string) string {
	if workdir == "" {
		return ""
	}
	return filepath.Join(".claude", "projects", projectSlug(workdir), "*.jsonl")
}

// AgentMemoryStoreIndex returns the home-relative path of the Claude Code
// auto-memory index for an agent whose working directory is workdir, or "" when
// workdir is unknown.
//
// It shares projectSlug with SessionTranscriptGlob deliberately: both are the
// same harness-internal encoding, and pinning them to one function means a
// change to Claude Code's slugging moves both together instead of leaving one
// silently pointing at nothing.
//
// The path is CONSTRUCTED, never discovered, so a wrong model here yields a
// path that does not exist rather than a wrong finding. That is the safe
// direction for a detector, and it is why the caller must distinguish "no store
// matched" from "no store had a problem".
func AgentMemoryStoreIndex(workdir string) string {
	if workdir == "" {
		return ""
	}
	return filepath.Join(".claude", "projects", projectSlug(workdir), "memory", "MEMORY.md")
}

// SessionTempDir returns the absolute path of the scratch directory Claude Code
// keeps for sessions whose working directory is workdir, or "" when workdir is
// unknown.
//
// Claude Code's temp root is $CLAUDE_CODE_TMPDIR (trailing separators trimmed)
// when set, else /tmp — deliberately NOT $TMPDIR, which on macOS is a
// /var/folders path the harness does not use — and under it a per-uid
// "claude-<uid>" directory, then the same slug projectSlug builds for
// ~/.claude/projects. Read from Claude Code 2.1.x's bundle and checked against
// this machine on 2026-09-28: /private/tmp/claude-501/-Users-daniel--pogo-
// polecats-p8c8a1 (/tmp is a symlink to /private/tmp on macOS).
//
// The environment read is pogo's own, which is the one a spawned agent
// inherits. Like the other slug functions, a wrong model here constructs a
// path that matches nothing, so the reclaiming sweep misses rather than
// over-deletes.
func SessionTempDir(workdir string) string {
	if workdir == "" {
		return ""
	}
	return filepath.Join(sessionTempRoot(os.Getenv("CLAUDE_CODE_TMPDIR"), os.Getuid()), projectSlug(workdir))
}

// sessionTempRoot is Claude Code's per-uid temp root for an override value
// (CLAUDE_CODE_TMPDIR, possibly empty) and uid.
func sessionTempRoot(override string, uid int) string {
	base := override
	switch {
	case base == "":
		base = "/tmp"
	case len(base) > 1:
		base = strings.TrimRight(base, `/\`)
	}
	if uid < 0 {
		// os.Getuid is -1 on Windows; Claude Code falls back to 0.
		uid = 0
	}
	return filepath.Join(base, "claude-"+strconv.Itoa(uid))
}

// projectSlug applies Claude Code's path-to-directory-name encoding.
func projectSlug(path string) string {
	var b strings.Builder
	b.Grow(len(path))
	for _, r := range path {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}
