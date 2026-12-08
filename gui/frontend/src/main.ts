import "@fontsource/inter/400.css";
import "@fontsource/inter/600.css";
import "@fontsource/inter/700.css";
import "@fontsource/jetbrains-mono/400.css";
import "@fontsource/jetbrains-mono/700.css";
import { mount } from "svelte";
import App from "./App.svelte";
import { createBridge } from "./bridge";
import "./theme.css";
import { wails } from "./wails";

// Nothing leaves the app (spec 008, Part 6): no new windows, no navigation by link or by dropping a file or URL.
window.open = () => null;
const stop = (e: Event) => e.preventDefault();
for (const type of ["dragover", "drop"]) window.addEventListener(type, stop);
for (const type of ["click", "auxclick"]) {
  document.addEventListener(type, (e) => (e.target as Element | null)?.closest?.("a[href]") && e.preventDefault(), true);
}

// xterm measures its cells once, when it opens: the mono font must be there first.
await Promise.all(["400", "700"].map((w) => document.fonts.load(`${w} 13px "JetBrains Mono"`)));
mount(App, { target: document.getElementById("app")!, props: { bridge: createBridge(wails) } });
