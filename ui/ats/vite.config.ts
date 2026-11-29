import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import { resolve } from "path";

export default defineConfig(({ command }) => ({
  plugins: [react()],
  // Production: Hugo copies ui/static/ats → public/ats, served at /ats/.
  base: command === "build" ? "/ats/" : "/",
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
  },
  server: {
    port: 5175,
    proxy: {
      // Connect procedures: /ats.v1.AtsService/*
      "/ats.v1.AtsService": "http://127.0.0.1:8095",
      "/healthz": "http://127.0.0.1:8095",
    },
  },
}));
