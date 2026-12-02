// Command matching for completion: names that start with what was typed
// first, in their order, then names that contain its letters in order,
// closest together first (as the TUI does).

/** Returns how far apart the letters of typed are in name, or -1. */
function spread(typed: string, name: string): number {
  let pos = -1;
  let first = -1;
  for (const ch of typed) {
    pos = name.indexOf(ch, pos + 1);
    if (pos < 0) return -1;
    if (first < 0) first = pos;
  }
  return pos - first;
}

export function matchCommands<T extends { name: string }>(typed: string, cmds: T[]): T[] {
  const t = typed.toLowerCase();
  if (!t) return cmds;
  const prefix = cmds.filter((c) => c.name.toLowerCase().startsWith(t));
  const rest = cmds
    .filter((c) => !prefix.includes(c))
    .map((c) => ({ c, s: spread(t, c.name.toLowerCase()) }))
    .filter((x) => x.s >= 0)
    .sort((a, b) => a.s - b.s);
  return [...prefix, ...rest.map((x) => x.c)];
}
