// @vitest-environment jsdom
import { create } from "@bufbuild/protobuf";
import { flushSync, mount, unmount } from "svelte";
import { afterEach, expect, test, vi } from "vitest";
import { fixture } from "./fixture";
import { GetCatalogResponseSchema, type GetCatalogResponse, type Host } from "./gen/tazsh/v1/catalog_pb";
import Sidebar from "./Sidebar.svelte";

let app: ReturnType<typeof mount> | undefined;
afterEach(() => {
  if (app) unmount(app);
  document.body.replaceChildren();
});

function render(catalog: GetCatalogResponse) {
  const onconnect = vi.fn<(h: Host) => void>();
  app = mount(Sidebar, { target: document.body, props: { catalog, onconnect } });
  flushSync();
  const tree = document.querySelector<HTMLElement>("[role=tree]")!;
  const items = () => [...tree.querySelectorAll("[role=treeitem]")].map((li) => li.textContent!.replace(/\s+/g, " ").trim());
  const press = (key: string, on: HTMLElement = document.activeElement as HTMLElement) => {
    on.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
    flushSync();
  };
  return { tree, items, press, onconnect };
}

test("groups show their host count, nested hosts included, and their env in text", () => {
  const { items } = render(fixture);
  expect(items()).toEqual(["▸ acme 3", "▸ homelab dev 1", "broken !"]);
});

test("arrows open groups; hosts show their env as a badge, PROD in capitals", () => {
  const { tree, items, press } = render(fixture);
  tree.focus();
  press("ArrowRight"); // open acme
  press("ArrowRight"); // into it: acme / prod
  press("ArrowRight"); // open it
  expect(items()).toEqual(["▾ acme 3", "▾ prod prod 1", "db-1 PROD", "▸ staging staging 1", "bastion", "▸ homelab dev 1", "broken !"]);
  expect(tree.querySelector(".badge.prod")?.textContent).toBe("PROD");
  press("ArrowLeft"); // close acme / prod
  press("ArrowLeft"); // up to acme
  expect(tree.getAttribute("aria-activedescendant")).toBe("g-g1");
});

test("typing searches name, address and tags; Enter connects the selected host", () => {
  const { tree, items, press, onconnect } = render(fixture);
  tree.focus();
  press("p");
  const search = document.activeElement as HTMLInputElement;
  expect(search.type).toBe("search");
  search.value = "postgres";
  search.dispatchEvent(new Event("input", { bubbles: true }));
  flushSync();
  expect(items()).toEqual(["acme / prod / db-1 PROD"]);
  press("Enter");
  expect(onconnect).toHaveBeenCalledWith(expect.objectContaining({ id: "h2" }));

  search.value = "10.0.0";
  search.dispatchEvent(new Event("input", { bubbles: true }));
  flushSync();
  expect(items()).toEqual(["acme / prod / db-1 PROD", "acme / staging / web-1 staging"]);
  press("Escape");
  expect(document.activeElement).toBe(tree);
  expect(items()[0]).toBe("▸ acme 3");
});

test("an empty catalog says how to add or import hosts", () => {
  render(create(GetCatalogResponseSchema, { catalog: {} }));
  expect(document.body.textContent).toContain("tazsh import ~/.ssh/config");
  expect(document.body.textContent).toContain("tazsh host add");
});
