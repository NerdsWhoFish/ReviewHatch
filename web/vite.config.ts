import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [react()],
  server: {
    host: '127.0.0.1',
    strictPort: true,
    proxy: {
      '/api/': `http://127.0.0.1:${process.env.REVIEWHATCH_PORT ?? '41871'}`,
    },
  },
})
