import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { readFileSync } from 'node:fs'
import { resolve } from 'path'

// The sky (theme-sky.css) is chosen before the first paint, so its script has to
// be inline in the shell. The server-rendered pages embed the very same file
// (server/cmd/skin-nexus/sky.go); reading it here keeps the two from drifting.
const skyBoot = () => ({
  name: 'skin-sky-boot',
  transformIndexHtml: {
    order: 'pre',
    handler(html) {
      const anchor = '<!--sky-boot-->'
      if (!html.includes(anchor)) throw new Error('index.html lost its ' + anchor + ' anchor')
      const src = readFileSync(resolve(import.meta.dirname, '../server/cmd/skin-nexus/sky-boot.js'), 'utf8')
      return html.replace(anchor, () => '<script data-cfasync="false">' + src + '</script>')
    },
  },
})

// Dev proxy: Vite serves the SPA and forwards API calls to the Go server.
export default defineConfig({
  plugins: [vue(), skyBoot()],
  server: {
    port: 5173,
    proxy: {
      '/api': { target: 'http://localhost:8080', changeOrigin: true },
      '/textures': { target: 'http://localhost:8080', changeOrigin: true },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    // Themes are loaded as a stylesheet AFTER the app bundle. CSS code
    // splitting injects lazy-page styles later, which then beat theme
    // overrides with equal specificity (azure-glass admin dock regressed to
    // a giant column). One eager CSS file keeps the documented order:
    // app base → theme pack → custom CSS.
    cssCodeSplit: false,
    rollupOptions: {
      input: {
        // import.meta.dirname, not __dirname: vite 8 warns that the native
        // config loader (the future default) does not provide __dirname.
        main: resolve(import.meta.dirname, 'index.html'),
        // Fixed-name entry for the server-rendered texture detail page
        // (texturepage.go references /assets/viewer.js?v=1 — a hashed name
        // would break that contract). skinview3d is code-split into its own
        // chunk so the main SPA bundle doesn't pay for it.
        viewer: resolve(import.meta.dirname, 'viewer-src.js'),
      },
      output: {
        entryFileNames: (chunk) =>
          chunk.name === 'viewer' ? 'assets/viewer.js' : 'assets/[name]-[hash].js',
        chunkFileNames: 'assets/[name]-[hash].js',
        assetFileNames: 'assets/[name]-[hash][extname]',
      },
    },
  },
})
