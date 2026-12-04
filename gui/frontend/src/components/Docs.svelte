<script lang="ts">
  import { onMount, tick } from "svelte";
  import { Browser } from "@wailsio/runtime";
  import type { DocsView } from "../../bindings/github.com/NDari/rho/gui/bridge";
  import { renderMarkdown } from "../lib/markdown";

  // The docs view (/docs): the manual's pages with a sidebar, search over
  // every page and links between pages. Esc closes it.
  let { view, onclose }: { view: DocsView; onclose: () => void } = $props();

  const pages = $derived(view.pages ?? []);
  // svelte-ignore state_referenced_locally
  let page = $state(view.page ?? 0);
  let query = $state("");
  let hit = $state(0);
  let content: HTMLElement | undefined = $state();
  let input: HTMLInputElement | undefined = $state();

  const highlights = "highlights" in CSS && typeof Highlight !== "undefined";

  // Each page's text as rendered, for search, built on first use.
  const texts = new Map<number, string>();
  function textOf(i: number): string {
    let t = texts.get(i);
    if (t === undefined) {
      const doc = new DOMParser().parseFromString(renderMarkdown(pages[i].body ?? ""), "text/html");
      t = doc.body.textContent ?? "";
      texts.set(i, t);
    }
    return t;
  }

  type Hit = { page: number; occ: number; before: string; match: string; after: string };
  const hits = $derived.by((): Hit[] => {
    const q = query.trim().toLowerCase();
    if (!q) return [];
    const out: Hit[] = [];
    for (let p = 0; p < pages.length; p++) {
      const text = textOf(p);
      const lower = text.toLowerCase();
      let occ = 0;
      for (let i = lower.indexOf(q); i >= 0; i = lower.indexOf(q, i + q.length)) {
        out.push({
          page: p,
          occ: occ++,
          before: text.slice(Math.max(0, i - 40), i).replace(/\s+/g, " "),
          match: text.slice(i, i + q.length),
          after: text.slice(i + q.length, i + q.length + 60).replace(/\s+/g, " "),
        });
      }
    }
    return out;
  });
  const counts = $derived.by(() => {
    const c = new Map<number, number>();
    for (const h of hits) c.set(h.page, (c.get(h.page) ?? 0) + 1);
    return c;
  });

  function headingsOf(i: number): { level: number; text: string }[] {
    const out: { level: number; text: string }[] = [];
    let fence = "";
    for (const line of (pages[i]?.body ?? "").split("\n")) {
      const t = line.trim();
      const f = /^(`{3,}|~{3,})/.exec(t);
      if (f) {
        if (!fence) fence = f[1];
        else if (t.startsWith(fence) && t.replace(/[`~]/g, "") === "") fence = "";
        continue;
      }
      const h = !fence && /^(#{2,3}) (.+)$/.exec(line);
      if (h) out.push({ level: h[1].length, text: h[2].replace(/`/g, "").trim() });
    }
    return out;
  }

  // ranges finds the query in the shown page, in document order.
  function ranges(): Range[] {
    const q = query.trim().toLowerCase();
    if (!q || !content) return [];
    const out: Range[] = [];
    const walker = document.createTreeWalker(content, NodeFilter.SHOW_TEXT);
    for (let n = walker.nextNode(); n; n = walker.nextNode()) {
      const text = (n.nodeValue ?? "").toLowerCase();
      for (let i = text.indexOf(q); i >= 0; i = text.indexOf(q, i + q.length)) {
        const r = document.createRange();
        r.setStart(n, i);
        r.setEnd(n, i + q.length);
        out.push(r);
      }
    }
    return out;
  }

  function scrollTo(el: Element | Range) {
    if (!content) return;
    const r = el.getBoundingClientRect();
    const s = content.getBoundingClientRect();
    content.scrollTop += r.top - s.top - (el instanceof Range ? s.height / 3 : 8);
  }

  // paint highlights the matches on the shown page and scrolls to the
  // current one when it is on this page.
  async function paint(scroll: boolean) {
    await tick();
    if (!highlights) return;
    CSS.highlights.delete("rho-search");
    CSS.highlights.delete("rho-search-current");
    const rs = ranges();
    if (rs.length === 0) return;
    CSS.highlights.set("rho-search", new Highlight(...rs));
    const h = hits[hit];
    if (h && h.page === page) {
      const cur = rs[Math.min(h.occ, rs.length - 1)];
      CSS.highlights.set("rho-search-current", new Highlight(cur));
      if (scroll) scrollTo(cur);
    }
  }

  async function goPage(i: number, heading = "") {
    page = (i + pages.length) % pages.length;
    await tick();
    if (content) content.scrollTop = 0;
    if (heading) {
      const want = heading.replace(/`/g, "").trim().toLowerCase();
      const el = Array.from(content?.querySelectorAll("h1, h2, h3, h4, h5, h6") ?? []).find(
        (e) => (e.textContent ?? "").trim().toLowerCase() === want,
      );
      if (el) scrollTo(el);
    }
    void paint(false);
  }

  async function goHit(i: number) {
    if (hits.length === 0) return;
    hit = (i + hits.length) % hits.length;
    if (hits[hit].page !== page) {
      page = hits[hit].page;
      await tick();
    }
    void paint(true);
  }

  function searchKey(e: KeyboardEvent) {
    if (e.key === "Enter") {
      void goHit(hit + (e.shiftKey ? -1 : 1));
      e.preventDefault();
    } else if (e.key === "Escape" && query) {
      query = "";
      void paint(false);
      e.preventDefault();
      e.stopPropagation();
    }
  }

  function onSearch() {
    // Start from the first match on or after the page shown.
    const first = hits.findIndex((h) => h.page >= page);
    void goHit(first < 0 ? 0 : first);
  }

  function key(e: KeyboardEvent) {
    if ((e.ctrlKey || e.metaKey) && e.key === "f") {
      input?.focus();
      input?.select();
      e.preventDefault();
    } else if (e.key === "Escape") {
      onclose();
      e.preventDefault();
    }
  }

  const slug = (s: string) =>
    s
      .toLowerCase()
      .replace(/`/g, "")
      .replace(/[^\p{L}\p{N}\s-]/gu, "")
      .trim()
      .replace(/\s+/g, "-");

  // Links to other guides open them here; web links open in the browser.
  function linkClick(e: MouseEvent) {
    const a = (e.target as HTMLElement).closest("a");
    if (!a) return;
    e.preventDefault();
    const href = a.getAttribute("href") ?? "";
    if (/^(https?:|mailto:)/.test(href)) {
      void Browser.OpenURL(href);
      return;
    }
    const [file, anchor = ""] = href.split("#");
    const name = (file.split("/").pop() ?? "").replace(/\.md$/, "").replace(/^rho-spec$/, "spec");
    const target = file ? pages.findIndex((p) => p.name === name) : page;
    if (target < 0) return;
    const heading = anchor ? (headingsOf(target).find((h) => slug(h.text) === anchor)?.text ?? "") : "";
    void goPage(target, heading);
  }

  onMount(() => {
    void goPage(page, view.heading ?? "");
    return () => {
      if (highlights) {
        CSS.highlights.delete("rho-search");
        CSS.highlights.delete("rho-search-current");
      }
    };
  });
</script>

<svelte:window onkeydown={key} />

<div class="docs">
  <header>
    <h1>Docs</h1>
    <input
      bind:this={input}
      value={query}
      oninput={(e) => {
        query = e.currentTarget.value;
        onSearch();
      }}
      onkeydown={searchKey}
      placeholder="Search every page (Ctrl+F)"
      spellcheck="false"
    />
    <span class="count">{query.trim() ? (hits.length ? `${hit + 1} of ${hits.length}` : "No matches") : ""}</span>
    <button onclick={() => void goHit(hit - 1)} disabled={!hits.length} title="Previous (Shift+Enter)">↑</button>
    <button onclick={() => void goHit(hit + 1)} disabled={!hits.length} title="Next (Enter)">↓</button>
    <span class="spacer"></span>
    <button class="close" onclick={onclose} title="Close (Esc)">×</button>
  </header>
  <div class="body">
    <nav>
      {#if query.trim()}
        {#each hits.slice(0, 300) as h, i (i)}
          {#if i === 0 || hits[i - 1].page !== h.page}
            <div class="group">{pages[h.page].title} <span class="badge">{counts.get(h.page)}</span></div>
          {/if}
          <button class="hit" class:on={i === hit} onclick={() => void goHit(i)}>
            …{h.before}<mark>{h.match}</mark>{h.after}…
          </button>
        {/each}
        {#if hits.length > 300}<div class="muted">{hits.length - 300} more; refine the search</div>{/if}
      {:else}
        {#each pages as p, i (p.name)}
          <button class:on={i === page} onclick={() => void goPage(i)} title={p.summary}>{p.title}</button>
          {#if i === page}
            {#each headingsOf(i).filter((h) => h.level === 2) as h, j (j)}
              <button class="sub" onclick={() => void goPage(i, h.text)}>{h.text}</button>
            {/each}
          {/if}
        {/each}
      {/if}
    </nav>
    <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
    <div class="content" bind:this={content} onclick={linkClick}>
      {#key page}
        <div class="markdown">{@html renderMarkdown(pages[page]?.body ?? "")}</div>
      {/key}
    </div>
  </div>
</div>

<style>
  .docs {
    position: fixed;
    inset: 0;
    z-index: 20;
    background: var(--bg);
    display: flex;
    flex-direction: column;
  }
  header {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 10px 16px;
    border-bottom: 1px solid var(--border);
    background: var(--bg-soft);
  }
  h1 {
    margin: 0 8px 0 0;
    font-size: 1.1em;
  }
  header input {
    width: 280px;
    padding: 4px 8px;
  }
  .count {
    min-width: 70px;
    color: var(--fg-muted);
    font-size: 12.5px;
  }
  header button {
    padding: 2px 8px;
  }
  header button:disabled {
    opacity: 0.5;
  }
  .spacer {
    flex: 1;
  }
  .close {
    border: none;
    background: none;
    font-size: 20px;
    line-height: 1;
    padding: 0 4px;
    color: var(--fg-muted);
  }
  .body {
    flex: 1;
    display: flex;
    min-height: 0;
  }
  nav {
    width: 250px;
    flex-shrink: 0;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    gap: 1px;
    padding: 12px 8px;
    border-right: 1px solid var(--border);
  }
  nav button {
    text-align: left;
    border: none;
    background: none;
    padding: 4px 10px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  nav button.on {
    background: var(--bg-raised);
    font-weight: 600;
  }
  nav button.sub {
    padding-left: 22px;
    color: var(--fg-muted);
    font-size: 0.92em;
  }
  nav .group {
    margin-top: 8px;
    padding: 2px 10px;
    font-weight: 600;
  }
  nav .hit {
    white-space: normal;
    font-size: 0.9em;
    color: var(--fg-muted);
  }
  nav mark {
    background: var(--search-bg);
    color: var(--search-fg);
  }
  .badge {
    color: var(--fg-muted);
    font-weight: normal;
    font-size: 0.85em;
  }
  .muted {
    color: var(--fg-muted);
    padding: 4px 10px;
  }
  .content {
    flex: 1;
    overflow-y: auto;
    padding: 16px 28px 60px;
  }
  .content .markdown {
    max-width: 900px;
  }
</style>
