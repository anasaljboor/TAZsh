import { mount } from "svelte";
import App from "./App.svelte";
import { createBridge } from "./bridge";
import "./theme.css";
import { wails } from "./wails";

mount(App, { target: document.getElementById("app")!, props: { bridge: createBridge(wails) } });
