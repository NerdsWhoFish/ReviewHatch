import { createRequire } from 'node:module'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: {
      // The browser export uses document, which the syntax worker lacks.
      'decode-named-character-reference': createRequire(import.meta.url).resolve('decode-named-character-reference'),
    },
  },
  server: {
    host: '127.0.0.1',
    strictPort: true,
    proxy: {
      '/api/': {
        target: `http://127.0.0.1:${process.env.REVIEWRABBIT_PORT ?? '41871'}`,
        // Keep the browser Host paired with Origin for mutating requests.
        changeOrigin: false,
      },
    },
  },
})
