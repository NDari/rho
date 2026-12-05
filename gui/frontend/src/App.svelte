<script lang="ts">
  import { onMount, tick } from "svelte";
  import { Application, Browser, Events } from "@wailsio/runtime";
  import { Bridge } from "../bindings/github.com/NDari/rho/gui/bridge";
  import type { Command, DocsView, StartupInfo, Themes } from "../bindings/github.com/NDari/rho/gui/bridge";
  import { store } from "./lib/store.svelte";
  import type { CoreEvent } from "./lib/types";
  import { humanBytes, humanTokens, oneLine, setHome, shortenHome, time } from "./lib/format";
  import ItemView from "./components/ItemView.svelte";
  import Composer, { type CommandInfo } from "./components/Composer.svelte";
  import StatusBar from "./components/StatusBar.svelte";
  import Picker, { type PickAction, type PickItem } from "./components/Picker.svelte";
  import Dialog, { type ApprovalRequest, type DialogSpec } from "./components/Dialog.svelte";
  import SearchBar from "./components/SearchBar.svelte";
  import Setup from "./components/Setup.svelte";
  import Settings from "./components/Settings.svelte";
  import Docs from "./components/Docs.svelte";
  import Sidebar from "./components/Sidebar.svelte";
  import UpdatePrompt from "./components/UpdatePrompt.svelte";

  interface UIRequest {
    id: number;
    kind: "confirm" | "select" | "input" | "approve";
    title: string;
    message?: string;
    placeholder?: string;
    options?: string[];
    session?: string;
    approval?: ApprovalRequest;
  }

  interface PickerSpec {
    title: string;
    items: PickItem[];
    hint?: string;
    actions?: PickAction[];
    onpick: (it: PickItem) => void;
    onclose?: () => void;
    onmove?: (it: PickItem) => void;
  }

  const builtin: CommandInfo[] = [
    { name: "model", description: "switch model" },
    { name: "new", description: "start a new session" },
    { name: "clear", description: "empty the conversation, keeping it in /tree" },
    { name: "open", description: "open another project folder [path]" },
    { name: "resume", description: "resume a previous session" },
    { name: "rewind", description: "go back to an earlier message (conversation only)" },
    { name: "fork", description: "copy the conversation up to a message into a new session" },
    { name: "tree", description: "browse all branches of this session" },
    { name: "aside", description: "start a read-only side conversation" },
    { name: "back", description: "return from a side conversation [note | --summarize]" },
    { name: "compact", description: "summarize older messages to free context" },
    { name: "context", description: "show what is sent to the model" },
    { name: "label", description: "label the current position" },
    { name: "copy", description: "copy the last answer to the clipboard [all]" },
    { name: "export", description: "save the conversation as an HTML page [file]" },
    { name: "theme", description: "choose the color theme, previewed as you move [name]" },
    { name: "config", description: "open the settings, or set one [key value]" },
    { name: "extensions", description: "list extensions and turn them on or off" },
    { name: "reload", description: "restart extensions and reload context files" },
    { name: "docs", description: "browse and search the docs [topic]" },
    { name: "quit", description: "exit Rho" },
  ];

  let extraCommands: Command[] = $state([]);
  // The commands of tui.commands (:name), listed but run only in the TUI.
  let colonCommands: Command[] = $state([]);
  const commands = $derived(
    [...builtin, ...extraCommands.map((c) => ({ name: c.name, description: c.description }))].sort((a, b) =>
      a.name.localeCompare(b.name),
    ),
  );

  let picker: PickerSpec | null = $state(null);
  let dialog: DialogSpec | null = $state(null);
  let uiQueue: UIRequest[] = $state([]);
  // The id of the extension prompt on screen, if any.
  let shownUI: number | null = null;
  let composer: ReturnType<typeof Composer> | undefined = $state();
  let scroller: HTMLDivElement | undefined = $state();
  let content: HTMLDivElement | undefined = $state();
  let follow = true;
  // startup is set when the project could not be opened.
  let startup: StartupInfo | null = $state(null);
  let search: { initial: string } | null = $state(null);
  // update is a newer version that can be installed ("" for none).
  let update = $state("");
  let searchBar: ReturnType<typeof SearchBar> | undefined = $state();
  let settingsOpen = $state(false);
  let docsView: DocsView | null = $state(null);

  // The sidebar's visibility is remembered in this browser profile only.
  function stored(key: string): string | null {
    try {
      return localStorage.getItem(key);
    } catch {
      return null;
    }
  }
  let sidebar = $state(stored("rho.sidebar") !== "hidden");
  function toggleSidebar() {
    sidebar = !sidebar;
    try {
      localStorage.setItem("rho.sidebar", sidebar ? "shown" : "hidden");
    } catch {
      // not remembered
    }
  }

  // closeSettings closes the settings; on the start-up screen it tries to
  // start Rho again with what was saved.
  async function closeSettings() {
    settingsOpen = false;
    if (startup) {
      const err = await retry();
      if (err) startup = { ...startup, error: err };
      return;
    }
    refocus();
  }

  // settingsSaved picks up a change saved in the settings.
  async function settingsSaved(keys: string[]) {
    if (startup) return;
    await store.refreshState();
    if (keys.some((k) => k.startsWith("theme"))) await loadThemes();
    if (keys.includes("tui.show_thinking")) store.showThinking = !!store.state?.show_thinking;
  }

  // Themes and the theme settings come from Rho and are shared with the
  // TUI; "system" follows the system between theme_dark and theme_light.
  // Until they load, app.css has the default light and dark themes.
  let themes: Themes | null = null;
  const dark = window.matchMedia("(prefers-color-scheme: dark)");
  function showTheme(name: string) {
    if (!themes) return;
    if (name === "system") name = dark.matches ? themes.dark : themes.light;
    const t = (themes.themes ?? []).find((x) => x.name === name);
    if (!t) return;
    const root = document.documentElement;
    for (const [k, v] of Object.entries(t.vars ?? {})) if (v) root.style.setProperty("--" + k, v);
    root.style.colorScheme = t.dark ? "dark" : "light";
  }
  async function loadThemes() {
    themes = (await call(Bridge.Themes())) ?? null;
    for (const w of themes?.warnings ?? []) store.notice("warn", w);
    if (themes) showTheme(themes.theme);
  }
  dark.addEventListener("change", () => themes && showTheme(themes.theme));

  function errText(err: unknown): string {
    if (err && typeof err === "object" && "message" in err) return String((err as Error).message);
    return String(err);
  }

  async function call<T>(p: Promise<T>): Promise<T | undefined> {
    try {
      return await p;
    } catch (err) {
      store.notice("error", errText(err));
      return undefined;
    }
  }

  // refocus returns focus to the composer unless the last action opened
  // another list or dialog (such as a setting's choices from /config).
  function refocus() {
    void tick().then(() => {
      if (!picker && !dialog) composer?.focus();
    });
  }

  function closePicker() {
    const p = picker;
    picker = null;
    p?.onclose?.();
    refocus();
  }

  function pick(spec: PickerSpec) {
    picker = {
      ...spec,
      onpick: (it) => {
        picker = null;
        spec.onpick(it);
        refocus();
      },
    };
  }

  function prompt(title: string, placeholder: string, initial: string, done: (v: string) => void) {
    dialog = {
      kind: "input",
      title,
      placeholder,
      initial,
      respond: (v, ok) => {
        dialog = null;
        if (ok) done(v);
        void tick().then(() => composer?.focus());
      },
    };
  }

  // Extension prompts arrive one at a time.
  $effect(() => {
    const r = uiQueue[0];
    if (!r || dialog || picker) return;
    shownUI = r.id;
    const answer = (value: string, ok: boolean) => {
      shownUI = null;
      uiQueue = uiQueue.slice(1);
      void Bridge.Respond(r.id, value, ok);
      // Back to the message box, so the next message can be typed at once
      // (after No, often a correction). Another prompt may come first.
      void tick().then(() => {
        if (!dialog && !picker) composer?.focus();
      });
    };
    if (r.kind === "select") {
      picker = {
        title: r.title,
        items: (r.options ?? []).map((o) => ({ title: o, value: o })),
        onpick: (it) => {
          picker = null;
          answer(it.value, true);
        },
        onclose: () => answer("", false),
      };
    } else {
      dialog = {
        kind: r.kind,
        title: r.title,
        message: r.message,
        placeholder: r.placeholder,
        session: r.session,
        approval: r.approval,
        respond: (v, ok) => {
          dialog = null;
          answer(v, ok);
        },
      };
    }
  });

  function idle(name: string): boolean {
    if (store.busy) {
      store.notice("warn", `/${name} is not available while the agent is working (Esc to cancel)`);
      return false;
    }
    return true;
  }

  async function submit(text: string, followUp: boolean, literal: boolean) {
    follow = true;
    if (text.startsWith("/") && !text.startsWith("//")) {
      await runCommand(text);
      return;
    }
    if (text.startsWith("//")) text = text.slice(1);
    if (!literal && /^:\p{L}/u.test(text)) {
      const name = text.slice(1).split(/\s/, 1)[0];
      store.notice(
        "error",
        colonCommands.some((c) => c.name === name)
          ? `:${name} runs in a terminal, which the GUI does not have; use it in the TUI (start with :: to send a message that begins with a colon)`
          : `No colon command :${name} in tui.commands (start with :: to send a message that begins with a colon)`,
      );
      return;
    }
    if (text.startsWith("::")) text = text.slice(1);
    await call(store.send(text, followUp));
  }

  async function runCommand(line: string) {
    const sp = line.indexOf(" ");
    const name = (sp < 0 ? line.slice(1) : line.slice(1, sp)).trim();
    const args = sp < 0 ? "" : line.slice(sp + 1).trim();
    switch (name) {
      case "quit":
      case "exit":
      case "q":
        void Application.Quit();
        return;
      case "docs":
      case "help":
        await openDocs(args);
        return;
      case "model":
        if (!idle(name)) return;
        if (args) await call(Bridge.SetModel(args));
        else await modelPicker();
        return;
      case "new":
        if (!idle(name)) return;
        store.noticeAfterReload("info", "New session");
        await call(Bridge.NewSession());
        return;
      case "clear":
        if (!idle(name)) return;
        await clearConversation();
        return;
      case "resume":
        if (!idle(name)) return;
        await resumePicker();
        return;
      case "open":
        if (!idle(name)) return;
        await openFolder(args);
        return;
      case "rewind":
        if (!idle(name)) return;
        await rewindPicker();
        return;
      case "fork":
        if (!idle(name)) return;
        await forkPicker();
        return;
      case "tree":
        if (!idle(name)) return;
        await treePicker();
        return;
      case "aside":
        if (!idle(name)) return;
        await call(Bridge.StartAside());
        return;
      case "back":
        if (!idle(name)) return;
        if (args === "--summarize" || args === "-s") {
          store.notice("info", "Summarizing the side conversation…");
          const note = await call(Bridge.SummarizeAside());
          if (note) prompt("Note for the main conversation", "edit the note", note, (v) => void call(Bridge.EndAside(v)));
          return;
        }
        await call(Bridge.EndAside(args));
        return;
      case "compact":
        if (!idle(name)) return;
        store.busy = true;
        await call(Bridge.Compact());
        store.busy = false;
        return;
      case "context":
        await contextReport();
        return;
      case "label":
        if (await call(Bridge.Label("", args)) !== undefined) {
          store.notice("info", args ? "Labeled: " + args : "Label removed");
        }
        return;
      case "copy": {
        const ok = await call(Bridge.Copy(args === "all"));
        if (ok === false) store.notice("warn", "Nothing to copy");
        else if (ok) store.notice("info", "Copied to the clipboard");
        return;
      }
      case "export": {
        const path = await call(Bridge.Export(args));
        if (path) store.notice("info", "Exported to " + path);
        return;
      }
      case "theme":
        if (args) await setTheme("theme", args);
        else themePicker("theme");
        return;
      case "config":
        if (!idle(name)) return;
        if (args) await configCommand(args);
        else settingsOpen = true;
        return;
      case "extensions":
        if (!store.state?.extensions) {
          store.notice("info", "Extensions are turned off for this run");
          return;
        }
        if (!idle(name)) return;
        await extensionsPicker();
        return;
      case "reload":
        if (!idle(name)) return;
        await call(Bridge.Reload());
        await loadCommands();
        return;
    }
    // A template is a message like a typed one: attached output goes with it.
    const [text, isTemplate] = (await call(Bridge.ExpandTemplate(name, args))) ?? ["", false];
    if (isTemplate) {
      await call(store.send(text, false));
      return;
    }
    const found = await call(Bridge.RunCommand(name, args, false));
    if (found === false) store.notice("error", `Unknown command /${name} (see /docs)`);
  }

  // openFolder switches to another project, asking for the folder when
  // dir is empty, and reloads the window. It returns an error message.
  async function openFolder(dir: string): Promise<string> {
    try {
      if (!dir) dir = await Bridge.ChooseFolder();
      if (!dir) return "";
      await Bridge.Open(dir);
      location.reload();
      return "";
    } catch (err) {
      if (!startup) store.notice("error", errText(err));
      return errText(err);
    }
  }

  async function retry(): Promise<string> {
    try {
      await Bridge.Retry();
      location.reload();
      return "";
    } catch (err) {
      return errText(err);
    }
  }

  // createConfig writes the example configuration and opens the project.
  async function createConfig(): Promise<string> {
    try {
      await Bridge.CreateConfig();
      location.reload();
      return "";
    } catch (err) {
      startup = await Bridge.Startup();
      return errText(err);
    }
  }

  async function openConfig(): Promise<string> {
    try {
      await Bridge.OpenConfig();
      return "";
    } catch (err) {
      return errText(err);
    }
  }

  function openSearch() {
    const sel = window.getSelection()?.toString() ?? "";
    const initial = sel && !sel.includes("\n") ? sel : "";
    if (search) {
      searchBar?.focus();
      return;
    }
    follow = false;
    search = { initial };
  }

  function closeSearch() {
    search = null;
    void tick().then(() => composer?.focus());
  }

  // The keys of the GUI, for the docs' Overview and Keys pages.
  const guiKeys = `- Enter: send · Shift+Enter or Alt+Enter: new line
- While working: Enter steers (interrupts after the current tool), Alt+Enter queues a follow-up, Esc cancels
- Ctrl+O: expand all tool output and diffs · Ctrl+T: show thinking · Ctrl+F: find in the conversation
- ↑/↓ on the first/last line: prompt history · Tab: accept a completion · Esc: hide completions
- @path attaches a file · start a message with // to send a literal slash
- \`! \` (with a space) at the start: run the line in your shell; its output goes to the model with your next message. Esc stops it or leaves the mode, Ctrl+X removes the last output
- \`:name\` runs a colon command (a shell line saved in tui.commands) in the TUI; the GUI has no terminal for them. Start with :: to send a message that begins with a colon
- Click a tool card's header to expand or collapse it`;

  const docsKeys = `**Docs (/docs)**

- Ctrl+F or the search field: search every page; Enter and Shift+Enter move to the next and previous match, across pages
- Click a page or a heading on the left to open it; links between guides open here
- Esc: clear the search, then close the docs`;

  // openDocs opens the docs at a topic, if given.
  async function openDocs(topic: string) {
    const intro =
      "These pages describe Rho as it runs here: its commands, settings, models, tools and extensions, then the guides. " +
      "Pick a page on the left, search every page with the field at the top (Enter for the next match), and press Esc to return. " +
      "`/docs TOPIC` opens a page or the section about a command or setting, such as `/docs tree` or `/docs bash.timeout`.";
    const view = await call(
      Bridge.Docs(
        {
          intro,
          quick: guiKeys,
          keys: "**Conversation**\n\n" + guiKeys + "\n\n" + docsKeys,
          commands: builtin.map((c) => ({ name: c.name, description: c.description, source: "" })),
        },
        topic,
      ),
    );
    if (view) docsView = view;
  }

  async function modelPicker() {
    const models = (await call(Bridge.Models())) ?? [];
    if (models.length === 0) {
      store.notice("warn", "No models configured; use /model provider/name");
      return;
    }
    const cur = store.state?.model;
    pick({
      title: "Model",
      items: models.map((m) => ({
        title: m.id,
        detail: m.provider + (m.context_window ? ` · ${humanTokens(m.context_window)} ctx` : "") + (m.id === cur ? " · current" : ""),
        value: m.id,
        current: m.id === cur,
      })),
      onpick: (it) => void call(Bridge.SetModel(it.value)),
    });
  }

  // clearConversation empties the conversation in the same session file
  // and drops the output attached for the next message.
  async function clearConversation() {
    const n = store.attached.length;
    store.noticeAfterReload("info", "Conversation cleared (/tree shows the earlier messages)");
    if (n > 0) store.noticeAfterReload("info", n === 1 ? "Cleared: the attached output was dropped" : `Cleared: ${n} attached outputs were dropped`);
    const cleared = await call(Bridge.Clear());
    if (cleared) {
      store.dropAttached();
      return;
    }
    store.dropNoticesAfterReload();
    if (cleared === false) store.notice("info", "The conversation is already empty");
  }

  async function resumePicker() {
    const list = ((await call(Bridge.Sessions())) ?? []).filter((s) => !s.current);
    if (list.length === 0) {
      store.notice("info", "No other sessions in this directory");
      return;
    }
    pick({
      title: "Resume session",
      items: list.map((s) => ({
        title: s.title || "(untitled)",
        detail: `${time(s.modified, true)} · ${s.messages} msgs · ${humanBytes(s.size)}${s.model ? " · " + s.model : ""}`,
        value: s.path,
      })),
      onpick: (it) => void call(Bridge.Resume(it.value)),
    });
  }

  function refItems(refs: { id: string; role: string; text?: string; tool_name?: string; ts: string; label?: string }[]): PickItem[] {
    return refs.map((r) => {
      let title = oneLine(r.text ?? "");
      if (!title) title = r.tool_name ? `[tool calls: ${r.tool_name}…]` : "(empty)";
      let detail = r.role ? `${r.role} · ${time(r.ts)}` : "latest";
      if (r.label) detail = `🏷 ${r.label} · ${detail}`;
      return { title, detail, value: r.id };
    });
  }

  async function rewindPicker() {
    const refs = (await call(Bridge.RewindTargets())) ?? [];
    if (refs.length === 0) {
      store.notice("info", "Nothing to rewind");
      return;
    }
    pick({
      title: "Rewind to before…",
      hint: "The selected message goes back into the editor · Esc close",
      items: refItems(refs),
      onpick: async (it) => {
        store.noticeAfterReload("banner", "Rewound the conversation. Files on disk were NOT reverted.");
        const text = await call(Bridge.Rewind(it.value));
        if (text !== undefined) store.draft = text;
      },
    });
  }

  async function forkPicker() {
    const refs = (await call(Bridge.ForkTargets())) ?? [];
    if (refs.length === 0) {
      store.notice("info", "Nothing to fork");
      return;
    }
    pick({
      title: "Fork from (inclusive)…",
      items: refItems(refs),
      onpick: async (it) => {
        const path = await call(Bridge.Fork(it.value));
        if (path) store.notice("info", "Forked into a new session: " + shortenHome(path));
      },
    });
  }

  function treeTitle(kind: string, text: string): string {
    switch (kind) {
      case "user":
        return "› " + oneLine(text);
      case "assistant":
        return "  " + oneLine(text);
      case "compaction":
        return "⇣ compaction";
      case "aside_start":
        return "↪ side conversation";
      case "aside_note":
        return "↩ note: " + oneLine(text);
      case "model_change":
        return "⚙ model: " + text;
    }
    return text;
  }

  async function treePicker() {
    const nodes = (await call(Bridge.Tree())) ?? [];
    if (nodes.length === 0) {
      store.notice("info", "The session is empty");
      return;
    }
    const labels = new Map(nodes.map((n) => [n.id, n.label ?? ""]));
    pick({
      title: "Session tree",
      hint: "Enter check out · Esc close",
      items: nodes.map((n) => {
        let detail = time(n.ts, true);
        if (n.current) detail = "● current · " + detail;
        else if (n.on_path) detail = "│ " + detail;
        if (n.label) detail = `🏷 ${n.label} · ${detail}`;
        return { title: treeTitle(n.kind, n.text ?? ""), detail, value: n.id, depth: Math.min(n.depth, 12), current: n.current };
      }),
      actions: [
        {
          key: "ctrl+l",
          label: "label",
          run: (it) => {
            picker = null;
            prompt("Label", "label for this entry (empty to clear)", labels.get(it.value) ?? "", (v) => void call(Bridge.Label(it.value, v)));
          },
        },
      ],
      onpick: async (it) => {
        store.noticeAfterReload("banner", "Moved to another point in the conversation. Files on disk were NOT changed.");
        await call(Bridge.Checkout(it.value));
      },
    });
  }

  async function contextReport() {
    const r = await call(Bridge.Context());
    if (!r) return;
    let b = "| Part | Source | Tokens |\n|---|---|---|\n";
    for (const p of r.parts ?? []) b += `| ${p.name} | ${p.path ? shortenHome(p.path) : "built-in"} | ${humanTokens(p.tokens)} |\n`;
    b += `| Tool definitions | ${r.tools} tools | ${humanTokens(r.tool_tokens)} |\n`;
    b += `| Conversation | ${r.messages} messages${r.compacted ? " (after compaction)" : ""} | ${humanTokens(r.message_tokens)} |\n`;
    b += `| **Total (estimate)** | | **${humanTokens(r.total)}** |\n`;
    if (r.window > 0) {
      b += `\nContext window: ${humanTokens(r.window)} tokens (${Math.round((r.total * 100) / r.window)}% used). Estimates use about 4 characters per token.\n`;
    }
    if (r.skills?.length) b += `\nSkills: ${r.skills.join(", ")}\n`;
    store.add({ kind: "text", title: "Context", body: b });
  }

  async function setTheme(key: string, name: string) {
    if (await setSetting(key, name)) await loadThemes();
  }

  // themePicker lists the themes for key (theme, theme_dark or
  // theme_light) and shows each one as the cursor reaches it. Enter saves
  // it; Esc puts back the theme in use. then runs after either.
  function themePicker(key: string, then?: () => void) {
    if (!themes) return;
    const t = themes;
    const cur = key === "theme" ? t.theme : key === "theme_dark" ? t.dark : t.light;
    const names = (t.themes ?? []).map((x) => x.name);
    if (key === "theme") names.unshift("system");
    pick({
      title: key === "theme" ? "Theme" : key,
      hint: "↑/↓ preview · Enter save · Esc put back",
      items: names.map((n) => ({
        title: n,
        value: n,
        detail: n === cur ? "current" : n === "system" ? `${t.dark} or ${t.light}, to match the system` : "",
        current: n === cur,
      })),
      onmove: (it) => showTheme(it.value),
      onclose: () => {
        showTheme(t.theme);
        then?.();
      },
      onpick: (it) => void setTheme(key, it.value).then(() => then?.()),
    });
  }

  function shown(v: string) {
    return v === "" ? "default" : v;
  }

  async function setSetting(key: string, value: string): Promise<boolean> {
    const r = await call(Bridge.SetSetting(key, value));
    if (!r) return false;
    store.notice("info", `${key} = ${shown(r.value)}${r.saved ? " (saved)" : " (this session)"}${r.note ? "\n" + r.note : ""}`);
    if (key === "tui.show_thinking") store.showThinking = r.value === "true";
    await store.refreshState();
    return true;
  }

  // configCommand sets one setting: /config KEY VALUE.
  async function configCommand(args: string) {
    const sp = args.indexOf(" ");
    if (sp < 0) {
      store.notice("error", "Usage: /config KEY VALUE, or /config alone for the settings");
      return;
    }
    await setSetting(args.slice(0, sp), args.slice(sp + 1).trim());
  }

  async function extensionsPicker() {
    const list = (await call(Bridge.Extensions())) ?? [];
    if (list.length === 0) {
      store.notice("info", "No extensions found");
      return;
    }
    pick({
      title: "Extensions",
      hint: "Enter turns the extension on or off · Esc close",
      items: list.map((x) => ({
        title: `${x.disabled ? "○" : "●"} ${x.name || x.id}`,
        detail: `${x.kind}${x.project ? " · project" : ""} · ${x.status}${x.error ? ": " + x.error : ""} · ${x.tools} tools${x.tools_off ? ` (${x.tools_off} disabled)` : ""}, ${x.commands} commands, ${x.hooks} hooks`,
        value: x.id,
      })),
      onpick: async (it) => {
        const x = list.find((e) => e.id === it.value)!;
        const note = await call(Bridge.SetExtensionEnabled(x.id, !!x.disabled));
        if (note !== undefined) {
          store.notice("info", `${x.id} turned ${x.disabled ? "on" : "off"}${note ? "\n" + note : ""}`);
          await loadCommands();
        }
        await extensionsPicker();
      },
    });
  }

  async function loadCommands() {
    extraCommands = (await call(Bridge.Commands())) ?? [];
    colonCommands = (await call(Bridge.ColonCommands())) ?? [];
  }

  function globalKey(e: KeyboardEvent) {
    if (picker || dialog || startup || settingsOpen || docsView) return;
    if ((e.ctrlKey || e.metaKey) && e.key === "f") {
      openSearch();
      e.preventDefault();
    } else if (e.ctrlKey && e.key === "o") {
      store.expandAll = !store.expandAll;
      e.preventDefault();
    } else if (e.ctrlKey && e.key === "t") {
      store.showThinking = !store.showThinking;
      e.preventDefault();
    } else if (e.key === "Escape" && store.busy) {
      void Bridge.Cancel();
      e.preventDefault();
    }
  }

  // Links open in the system browser, never inside the window.
  function linkClick(e: MouseEvent) {
    const a = (e.target as HTMLElement).closest("a");
    if (!a || !a.href) return;
    e.preventDefault();
    if (/^https?:|^mailto:/.test(a.href)) void Browser.OpenURL(a.href);
  }

  function onScroll() {
    if (!scroller) return;
    follow = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 40;
  }

  onMount(() => {
    const offEvents = Events.On("rho:events", (ev: { data: CoreEvent[] }) => {
      for (const e of ev.data ?? []) store.handle(e);
    });
    const offUI = Events.On("rho:ui", (ev: { data: UIRequest }) => {
      uiQueue = [...uiQueue, ev.data];
    });
    // A withdrawn prompt leaves the screen (or the queue) without an answer.
    const offUIClose = Events.On("rho:ui-close", (ev: { data: { id: number; reason: string } }) => {
      const r = uiQueue.find((q) => q.id === ev.data.id);
      if (!r) return;
      uiQueue = uiQueue.filter((q) => q !== r);
      if (shownUI === r.id) {
        shownUI = null;
        dialog = null;
        picker = null;
        store.notice("warn", `Prompt "${r.title}" closed: ${ev.data.reason}`);
      }
    });
    const offUpdate = Events.On("rho:update", (ev: { data: string }) => {
      update = ev.data;
    });
    const ro = new ResizeObserver(() => {
      if (follow && scroller) scroller.scrollTop = scroller.scrollHeight;
    });
    if (content) ro.observe(content);

    void (async () => {
      setHome(await Bridge.HomeDir());
      update = await Bridge.UpdateAvailable();
      const info = await Bridge.Startup();
      if (info.error) {
        startup = info;
        return;
      }
      await store.refreshState();
      await loadThemes();
      store.showThinking = !!store.state?.show_thinking;
      for (const w of store.state?.warnings ?? []) store.notice("warn", w);
      await store.loadTranscript();
      await loadCommands();
      await Bridge.Ready();
      composer?.focus();
    })();

    return () => {
      offEvents();
      offUI();
      offUIClose();
      offUpdate();
      ro.disconnect();
    };
  });
</script>

<svelte:window onkeydown={globalKey} />

{#if startup}
  <Setup
    info={startup}
    onretry={retry}
    onopen={() => openFolder("")}
    onconfig={openConfig}
    oncreate={createConfig}
    onsettings={() => (settingsOpen = true)}
  />
{:else}
<div class="app">
{#if sidebar}
  <Sidebar
    version={store.sessionsVersion}
    busy={store.busy}
    cwd={store.state?.cwd ?? ""}
    onnew={() => void runCommand("/new")}
    onresume={(p) => {
      if (idle("resume")) void call(Bridge.Resume(p));
    }}
    onopen={() => void runCommand("/open")}
    onsettings={() => (settingsOpen = true)}
    oncollapse={toggleSidebar}
  />
{/if}
<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
<main onclick={linkClick}>
  {#if !sidebar}
    <button class="show-sidebar" onclick={toggleSidebar} title="Show the sidebar">›</button>
  {/if}
  {#if search && content && scroller}
    <SearchBar bind:this={searchBar} root={content} {scroller} initial={search.initial} onclose={closeSearch} />
  {/if}
  <div class="scroller" bind:this={scroller} onscroll={onScroll}>
    <div class="transcript" bind:this={content}>
      {#if store.items.length === 0}
        <div class="empty">
          <div class="logo">ρ</div>
          <div>Ask Rho to read, write, edit or run something in <b>{shortenHome(store.state?.cwd ?? "")}</b>.</div>
          <div class="muted">Type / for commands.</div>
          <div><button class="link" onclick={() => void openFolder("")}>Open another folder…</button></div>
        </div>
      {/if}
      {#each store.items as item (item.key)}
        <ItemView {item} cwd={store.state?.cwd ?? ""} showThinking={store.showThinking} expandAll={store.expandAll} />
      {/each}
      {#if store.steering.length || store.followUps.length}
        <div class="queue">
          {#each store.steering as s, i (i)}<div>Steering: {s}</div>{/each}
          {#each store.followUps as s, i (i)}<div>Follow-up: {s}</div>{/each}
        </div>
      {/if}
    </div>
  </div>
  <Composer
    bind:this={composer}
    bind:draft={store.draft}
    busy={store.busy}
    aside={!!store.state?.aside}
    {commands}
    {colonCommands}
    attached={store.attached}
    running={store.runningCommand}
    files={(p) => Bridge.Files(p)}
    onsubmit={submit}
    oncancel={() => void Bridge.Cancel()}
    onshell={(line) => ((follow = true), void store.runCommandLine(line))}
    onstop={() => void Bridge.StopCommand()}
    ondetach={(i) => store.attached.splice(i, 1)}
  />
  <StatusBar
    model={store.state?.model ?? ""}
    cwd={store.state?.cwd ?? ""}
    branch={store.state?.branch ?? ""}
    contextTokens={store.contextTokens}
    contextWindow={store.contextWindow}
    cost={store.cost}
    cache={store.cache}
    aside={!!store.state?.aside}
    busy={store.busy}
    statuses={store.statuses}
    onmodel={() => void runCommand("/model")}
  />
</main>
</div>
{/if}

{#if docsView}
  <Docs view={docsView} onclose={() => (docsView = null)} />
{/if}

{#if settingsOpen}
  <Settings onclose={() => void closeSettings()} onsaved={(k) => void settingsSaved(k)} />
{/if}

{#if picker}
  <!-- A new list (such as a setting's choices opened from /config) gets a
       fresh Picker, so it does not keep the previous list's filter. -->
  {#key picker}
    <Picker
      title={picker.title}
      items={picker.items}
      hint={picker.hint}
      actions={picker.actions}
      onpick={picker.onpick}
      onclose={closePicker}
      onmove={picker.onmove}
    />
  {/key}
{/if}
{#if dialog}
  <Dialog spec={dialog} />
{/if}
{#if update}
  <UpdatePrompt version={update} busy={store.busy} onlater={() => (update = "")} />
{/if}

<style>
  .app {
    height: 100%;
    display: flex;
  }
  main {
    position: relative;
    height: 100%;
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
  }
  .show-sidebar {
    position: absolute;
    top: 8px;
    left: 8px;
    z-index: 2;
    border: none;
    background: none;
    color: var(--fg-muted);
    font-size: 16px;
    padding: 0 6px;
  }
  .scroller {
    flex: 1;
    overflow-y: auto;
  }
  .transcript {
    max-width: 920px;
    margin: 0 auto;
    padding: 18px 18px 24px;
    display: flex;
    flex-direction: column;
    /* one line of space between items */
    gap: 1.5em;
  }
  .empty {
    margin: 18vh auto 0;
    text-align: center;
    color: var(--fg-muted);
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .logo {
    font-size: 54px;
    color: var(--accent);
    line-height: 1;
    margin-bottom: 8px;
  }
  .muted {
    color: var(--fg-faint);
  }
  .link {
    margin-top: 10px;
    border: none;
    background: none;
    color: var(--link);
    padding: 0;
  }
  .link:hover {
    text-decoration: underline;
  }
  .queue {
    color: var(--fg-muted);
    font-size: 12.5px;
    border-left: 3px solid var(--accent);
    padding-left: 10px;
  }
</style>
