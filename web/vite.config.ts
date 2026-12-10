import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [react()],
  server: {
    host: '127.0.0.1',
    strictPort: true,
    proxy: {
      '/api/': {
        target: `http://127.0.0.1:${process.env.REVIEWHATCH_PORT ?? '41871'}`,
        // Keep the browser Host paired with Origin for mutating requests.
        changeOrigin: false,
      },
    },
  },
})
