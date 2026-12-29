import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react-swc';

export default defineConfig({
  base: './',
  build: {
    sourcemap: false,
    outDir: 'build',
    emptyOutDir: true,
  },
  server: {
    proxy: {
      '/api': 'http://localhost:8585',
      '/mcp': 'http://localhost:8585',
      '/metrics': 'http://localhost:8585',
    },
  },
  plugins: [react()],
});
