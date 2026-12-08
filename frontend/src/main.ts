import { mount } from "svelte";
import Join from "./entry/Join.svelte";
import Host from "./host/Host.svelte";
import Room from "./room/Room.svelte";

const target = document.getElementById("app");
if (target === null) {
  throw new Error("index.html is missing #app");
}

// Go serves this shell only on the canonical routes, so the URL picks the
// screen. Ordinary links and full navigations keep the route table in one place.
const path = window.location.pathname;
const join = /^\/join\/([^/]+)$/.exec(path);
if (join !== null) {
  let invite = join[1] ?? "";
  try {
    invite = decodeURIComponent(invite);
  } catch {
    // Let the invite API render its normal invalid-link error for bad URLs.
  }
  mount(Join, { target, props: { invite } });
} else if (path === "/host") {
  mount(Host, { target });
} else if (path === "/room") {
  mount(Room, { target });
} else if (path === "/stage") {
  // Its own chunk: a guest phone never downloads the stage renderer.
  void import("./stage/Stage.svelte").then(({ default: Stage }) => {
    mount(Stage, { target });
  });
}
