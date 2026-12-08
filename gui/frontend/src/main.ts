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

// xterm measures its cells once, when it opens: the mono font must be there first.
await Promise.all(["400", "700"].map((w) => document.fonts.load(`${w} 13px "JetBrains Mono"`)));
mount(App, { target: document.getElementById("app")!, props: { bridge: createBridge(wails) } });
