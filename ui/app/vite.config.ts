import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { resolve } from 'path';
import { writeFileSync, mkdirSync } from 'fs';

// Writes a tiny manifest consumed by Hugo's head.html so the layout can
// reference the hashed bundle filenames emitted by rollup.
function hugoManifestPlugin() {
  return {
    name: 'hugo-manifest',
    writeBundle(
      _options: unknown,
      bundle: Record<
        string,
        {
          type: string;
          isEntry?: boolean;
          fileName: string;
          facadeModuleId?: string | null;
          name?: string;
          imports?: string[];
        }
      >
    ) {
      const manifest: Record<string, string | string[]> = {};
      // Islands whose chunks a page can preload (modulepreload) so the
      // browser fetches them alongside main.js instead of after it.
      const PRELOAD: Record<string, string> = {
        OpportunityDetail: '/src/components/OpportunityDetail.tsx',
        ListingBrowser: '/src/components/listing/ListingBrowser.tsx',
      };
      const entry = Object.values(bundle).find((c) => c.type === 'chunk' && c.isEntry);
      const deps = (file: string, seen = new Set<string>()): string[] => {
        if (seen.has(file) || file === entry?.fileName) return [];
        seen.add(file);
        const c = bundle[file];
        return [file, ...(c?.imports ?? []).flatMap((i) => deps(i, seen))];
      };
      for (const [name, src] of Object.entries(PRELOAD)) {
        const chunk = Object.values(bundle).find(
          (c) => c.type === 'chunk' && (c.facadeModuleId?.endsWith(src) || c.name === name)
        );
        if (chunk) manifest[`island:${name}`] = deps(chunk.fileName).map((f) => 'app/' + f);
      }
      // Vite emits to ui/static/app/assets/<file>, which Hugo then copies
      // into ui/public/app/assets/<file> and serves at /app/assets/<file>.
      // We record the /app/-prefixed path so head.html can drop it directly
      // into a <script src="/ΓÇª"> tag without extra logic.
      for (const [fileName, chunk] of Object.entries(bundle)) {
        if (chunk.type === 'chunk' && chunk.isEntry) {
          manifest['main.js'] = 'app/' + fileName;
        }
        if (fileName.endsWith('.css')) {
          manifest['main.css'] = 'app/' + fileName;
        }
      }
      const outDir = resolve(__dirname, '../data');
      mkdirSync(outDir, { recursive: true });
      writeFileSync(resolve(outDir, 'app_manifest.json'), JSON.stringify(manifest, null, 2) + '\n');
    },
  };
}

export default defineConfig(({ command }) => ({
  plugins: [react(), hugoManifestPlugin()],
  // Production builds emit under /app/ because Hugo copies static/app/
  // to public/app/. In dev mode the Hugo template loads directly from
  // the Vite dev server origin, so no base prefix is needed ΓÇö keeping
  // base at "/" avoids the mismatch where head.html requests
  // /src/main.tsx but Vite serves /app/src/main.tsx.
  base: command === 'build' ? '/app/' : '/',
  resolve: {
    alias: {
      '@': resolve(__dirname, 'src'),
      // Shared design system + brand config (ui/design, ui/data).
      '@design': resolve(__dirname, '../design'),
    },
  },
  build: {
    // Emit into Hugo's static/ tree so the build output is served verbatim.
    outDir: resolve(__dirname, '../static/app'),
    emptyOutDir: true,
    manifest: false,
    sourcemap: false,
    rollupOptions: {
      input: resolve(__dirname, 'src/main.tsx'),
      output: {
        entryFileNames: 'assets/[name]-[hash].js',
        chunkFileNames: 'assets/[name]-[hash].js',
        assetFileNames: 'assets/[name]-[hash][extname]',
      },
    },
  },
  server: {
    // Hugo dev server lives on 5170; Vite on 5173. head.html detects
    // hugo.IsServer and points <script> at the Vite dev server directly.
    port: 5173,
    strictPort: true,
    cors: true,
    origin: 'http://localhost:5173',
    fs: { allow: ['..'] },
    // Proxy API requests to the production backend so the browser never
    // makes a cross-origin fetch ΓÇö CORS is bypassed entirely in dev.
    // Start Hugo with HUGO_PARAMS_apiURL=http://localhost:5173/jobs-api
    // and HUGO_PARAMS_candidatesAPIURL=http://localhost:5173/candidates-api.
    proxy: {
      '/jobs-api': {
        target: 'https://api.stawi.org',
        changeOrigin: true,
        secure: true,
        rewrite: (path: string) => path.replace(/^\/jobs-api/, '/jobs'),
      },
      '/candidates-api': {
        target: 'https://api.stawi.org',
        changeOrigin: true,
        secure: true,
        // Onboarding chat may hit inference (30–90s).
        timeout: 120_000,
        proxyTimeout: 120_000,
        rewrite: (path: string) => path.replace(/^\/candidates-api/, ''),
      },
    },
  },
}));
