// The sidebar's rows from a catalog.get response: the group tree, or the hosts a search finds.
// Paths, env and errors come resolved from app/; nothing here decides settings.
import { Env, type GetCatalogResponse, type Group, type Host, type Resolution } from "./gen/tazsh/v1/catalog_pb";

export type Row =
  | { kind: "group"; group: Group; depth: number; count: number; open: boolean }
  | { kind: "host"; host: Host; depth: number; res: Resolution | undefined };

/** "dev", "staging", "prod", or "" for no environment. */
export function envName(e: Env | undefined): string {
  return e ? Env[e].toLowerCase() : "";
}

/** The rows to show: the tree with closed groups folded, or, for a query, every matching host flat. */
export function rows(resp: GetCatalogResponse, open: ReadonlySet<string>, query = ""): Row[] {
  const c = resp.catalog;
  if (!c) return [];
  const res = new Map(resp.resolutions.map((r) => [r.hostId, r]));
  const terms = query.toLowerCase().split(/\s+/).filter(Boolean);
  if (terms.length) {
    // shortcut: every term a substring of path, address or a tag, not the TUI's fuzzy ranking; move search into app/ when both need the same order.
    const hay = (h: Host) => [h.path, h.address, ...h.tags].map((s) => s.toLowerCase());
    return c.hosts
      .filter((h) => terms.every((t) => hay(h).some((s) => s.includes(t))))
      .map((h) => ({ kind: "host", host: h, depth: 0, res: res.get(h.id) }));
  }
  const groups = new Map<string, Group[]>();
  const hosts = new Map<string, Host[]>();
  for (const g of c.groups) push(groups, g.parentId ?? "", g);
  for (const h of c.hosts) push(hosts, h.groupId ?? "", h);
  const count = (id: string): number =>
    (hosts.get(id)?.length ?? 0) + (groups.get(id) ?? []).reduce((n, g) => n + count(g.id), 0);
  const out: Row[] = [];
  const walk = (parent: string, depth: number) => {
    for (const g of groups.get(parent) ?? []) {
      const isOpen = open.has(g.id);
      out.push({ kind: "group", group: g, depth, count: count(g.id), open: isOpen });
      if (isOpen) walk(g.id, depth + 1);
    }
    for (const h of hosts.get(parent) ?? []) out.push({ kind: "host", host: h, depth, res: res.get(h.id) });
  };
  walk("", 0);
  return out;
}

function push<T>(m: Map<string, T[]>, k: string, v: T) {
  const list = m.get(k);
  if (list) list.push(v);
  else m.set(k, [v]);
}
