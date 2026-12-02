import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import { readFileSync } from "fs";
import { resolve } from "path";

// index.html takes the product name from the shared brand config, so a
// rename stays a one-file change (ui/data/brand.json).
function brandHtml(): Plugin {
  return {
    name: "brand-html",
    transformIndexHtml(html) {
      const brand = JSON.parse(readFileSync(resolve(__dirname, "../data/brand.json"), "utf8"));
      return html.replaceAll("%HIRE_NAME%", brand.hireName).replaceAll("%BRAND_MARK%", brand.markSvg);
    },
  };
}

export default defineConfig(({ command }) => ({
  plugins: [react(), brandHtml()],
  // Production: Hugo copies ui/static/ats → public/ats, served at /ats/.
  base: command === "build" ? "/ats/" : "/",
  resolve: {
    alias: {
      // Shared design system + brand config (ui/design, ui/data).
      "@design": resolve(__dirname, "../design"),
    },
  },
  build: {
    outDir: resolve(__dirname, "../static/ats"),
    emptyOutDir: true,
    // New file names (hire- prefix): a preview build once served the HTML
    // shell under the old hashed names with a one-year immutable header, so
    // any browser that cached those keeps them; these names are fresh.
    rollupOptions: {
      output: {
        entryFileNames: "assets/hire-[name]-[hash].js",
        chunkFileNames: "assets/hire-[name]-[hash].js",
        assetFileNames: "assets/hire-[name]-[hash][extname]",
      },
    },
    sourcemap: false,
  },
  server: {
    port: 5175,
    fs: { allow: [".."] },
    proxy: {
      // Connect procedures: /ats.v1.AtsService/*
      "/ats.v1.AtsService": "http://127.0.0.1:8095",
      "/healthz": "http://127.0.0.1:8095",
    },
  },
}));
