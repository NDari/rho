// Prompt history kept in local storage.

const key = "rho.history";
const max = 500;

function load(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(key) ?? "[]");
    return Array.isArray(v) ? v : [];
  } catch {
    return [];
  }
}

/** The kind of line s is, for browsing: shell lines, commands or messages. */
function prefixOf(s: string): string {
  if (s.startsWith("! ")) return "! ";
  if (s.startsWith(":")) return ":";
  return "";
}

export class History {
  private entries = load();
  private pos = -1;
  private saved = "";
  // Browsing from a shell line ("! ") or a command (":") visits only
  // entries of that kind.
  private prefix = "";

  add(text: string) {
    this.entries = this.entries.filter((e) => e !== text);
    this.entries.unshift(text);
    this.entries = this.entries.slice(0, max);
    localStorage.setItem(key, JSON.stringify(this.entries));
    this.pos = -1;
  }

  /** Moves through history; dir 1 is older. Returns null at the ends. */
  move(dir: 1 | -1, current: string): string | null {
    if (this.pos === -1) {
      this.saved = current;
      this.prefix = prefixOf(current);
    }
    let next = this.pos + dir;
    while (next >= 0 && next < this.entries.length && !this.entries[next].startsWith(this.prefix)) next += dir;
    if (next < -1 || next >= this.entries.length) return null;
    this.pos = next;
    return next === -1 ? this.saved : this.entries[next];
  }

  reset() {
    this.pos = -1;
  }
}
