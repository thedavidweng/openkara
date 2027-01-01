import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import { fileURLToPath, URL } from "node:url";

export default defineConfig({
  root: fileURLToPath(new URL(".", import.meta.url)),
  // Served at the domain root (openkara.blahaj.uk). GitHub redirects the
  // project URL here, and Cloudflare redirects openkara.103279.xyz here.
  base: "/",
  plugins: [react()],
  server: {
    host: "0.0.0.0",
    allowedHosts: ["terminal.local"],
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    target: "es2022",
    chunkSizeWarningLimit: 1200,
    rollupOptions: {
      input: {
        home: fileURLToPath(new URL("./index.html", import.meta.url)),
        "zh-home": fileURLToPath(new URL("./zh/index.html", import.meta.url)),
        faq: fileURLToPath(new URL("./faq/index.html", import.meta.url)),
        privacy: fileURLToPath(
          new URL("./privacy/index.html", import.meta.url),
        ),
        support: fileURLToPath(
          new URL("./support/index.html", import.meta.url),
        ),
        terms: fileURLToPath(new URL("./terms/index.html", import.meta.url)),
        "zh-faq": fileURLToPath(
          new URL("./zh/faq/index.html", import.meta.url),
        ),
        "zh-privacy": fileURLToPath(
          new URL("./zh/privacy/index.html", import.meta.url),
        ),
        "zh-support": fileURLToPath(
          new URL("./zh/support/index.html", import.meta.url),
        ),
        "zh-terms": fileURLToPath(
          new URL("./zh/terms/index.html", import.meta.url),
        ),
      },
    },
  },
});
