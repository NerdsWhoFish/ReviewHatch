import { createRequire } from 'node:module'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

const brokerPort = process.env.REVIEWRABBIT_PORT ?? process.env.REVIEWHATCH_PORT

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
        target: `http://127.0.0.1:${brokerPort || '41871'}`,
        // Keep the browser Host paired with Origin for mutating requests.
        changeOrigin: false,
      },
    },
  },
})
