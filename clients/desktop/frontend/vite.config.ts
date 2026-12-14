import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// The Go backend embeds clients/desktop/dist via //go:embed, so the build
// output lands one level up from this package.
export default defineConfig({
  plugins: [vue()],
  // Strip Vue's dev-only code paths (options API mixins, devtools hook,
  // hydration mismatch details) to keep the embedded bundle small.
  define: {
    __VUE_OPTIONS_API__: false,
    __VUE_PROD_DEVTOOLS__: false,
    __VUE_PROD_HYDRATION_MISMATCH_DETAILS__: false,
  },
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  server: {
    port: 5183,
    proxy: {
      '/api': {
        target: process.env.JBOX_API_TARGET || 'http://127.0.0.1:17779',
        changeOrigin: true,
      },
    },
  },
  build: {
    outDir: '../dist',
    emptyOutDir: true,
    target: 'es2020',
    cssCodeSplit: false,
    reportCompressedSize: true,
  },
})
