import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

// In development the dashboard proxies to the locally running services; in
// docker-compose nginx does the same job (see nginx.conf).
export default defineConfig({
  // Relative asset paths so the static demo works under a GitHub Pages sub-path.
  base: './',
  plugins: [react(), tailwindcss()],
  server: {
    port: 5173,
    proxy: {
      '/api': 'http://127.0.0.1:8080',
      '/ws': { target: 'ws://127.0.0.1:8080', ws: true },
      '/assistant': { target: 'http://127.0.0.1:8200', rewrite: (p) => p.replace(/^\/assistant/, '') },
    },
  },
  test: { environment: 'node' },
})
