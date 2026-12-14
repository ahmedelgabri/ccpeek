# CCPeek

Search conversations, commands and file edits across coding agents. CCPeek indexes your history in one local SQLite archive.

Works with **Claude Code, Pi, Codex CLI, OpenCode and Antigravity**. [Cursor support is experimental](docs/guide.md#supported-agents).

![CCPeek’s web dashboard shows a year of coding activity alongside a terminal trace of a failed test.](docs/ccpeek.png)

## Quick start

```sh
brew install ahmedelgabri/tap/ccpeek
ccpeek --open
```

CCPeek finds your sessions and opens [localhost:3000](http://localhost:3000). It watches for new activity while you work.

Other options: [Download a binary](https://github.com/ahmedelgabri/ccpeek/releases/latest) · [mise](docs/cli.md#mise) · [Nix](docs/cli.md#nix-flakes) · [Build from source](docs/cli.md#build-from-source) (Go 1.26+).

## Explore your history

- **Find a session.** Press **⌘K** or **Ctrl+K** and choose **Search history** to search messages, commands, file paths and artifacts.
- **Follow a change.** Open a session in **Projects**. Use **Replay** to step through prompts and tool calls, then open **Files** to inspect the diff.
- **Check usage.** Compare tokens and costs by agent, model, project or day.

Prefer the terminal? Run `ccpeek tui` (experimental). For JSON output, try `ccpeek query projects`.

## Privacy

Your history stays on your machine. The archive and backups are plaintext and can contain secrets. Run `ccpeek scan` to check stored content. To skip the daily download of LiteLLM’s public prices, start with `ccpeek --no-pricing-refresh`.

[User guide](docs/guide.md) · [Terminal shortcuts](docs/guide.md#terminal-shortcuts) · [CLI reference](docs/cli.md) · [API and MCP](docs/cli.md#api-and-mcp) · [Backups and recovery](docs/archive-maintenance.md) · [Development](docs/cli.md#development)
