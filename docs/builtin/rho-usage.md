---
name: rho-usage
description: How to use and configure Rho (the harness you are running in) - its slash commands, keys, settings, models, tools, skills and extensions as set up here. Read this when the user asks how to do something in Rho, what a command or setting does, or how Rho is configured.
---

# Using Rho

You are running inside Rho, a coding agent harness. Its docs come as pages, and some pages describe Rho as it is set up in the current directory. Print them with the bash tool:

- `rho docs` lists the pages.
- `rho docs PAGE` prints a page: `commands` (every slash command, including prompt templates and extension commands, and the user's colon commands, `:name`), `keys`, `settings` (every config key with its description, default and value in effect), `models`, `tools`, `context` (the `AGENTS.md`, `SYSTEM.md` and skill files in effect), `your-extensions`, the guide `config`, `config-example` (every config key with its default; `rho docs config example` prints the file itself, ready to copy from), and the guides `extensions`, `gui`, `rpc` and `spec`.
- `rho docs TOPIC` prints only the section about a command or setting, such as `rho docs tree`, `rho docs clear` or `rho docs bash.timeout`.

`rho docs` starts no extensions, so for the tools and commands extensions add, point the user to `/docs` inside Rho, which shows the same pages with search. If `rho` is not on the path, the written guides are also in `{{DOCS}}` (`commands.md`, `configuration.md` and the others).

Answer from these pages rather than from memory: they match the version the user runs. When you suggest a command, give it as the user would type it (`/config bash.timeout 300`, `/docs settings`). Changing Rho's behavior with extensions, hooks or prompt files is covered by the `rho-extensions` skill.
