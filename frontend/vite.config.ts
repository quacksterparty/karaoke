import { svelte } from "@sveltejs/vite-plugin-svelte";
import { defineConfig } from "vite";

export default defineConfig({
  plugins: [svelte()],
  // Go serves the shell and its hashed assets from one origin: /assets/.
  base: "/",
  build: {
    // The Go binary embeds this directory. emptyOutDir stays off so the
    // committed .gitkeep survives; 'just frontend-clean' clears stale output.
    outDir: "../internal/web/appstatic",
    emptyOutDir: false,
    // No sourcemaps in the embedded build: they would ship sources to a party.
    sourcemap: false,
  },
});
