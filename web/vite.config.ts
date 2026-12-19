import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  plugins: [vue()],
  build: {
    license: { fileName: 'web-licenses.md' },
    target: 'es2022',
    rolldownOptions: {
      output: {
        // go:embed skips files starting with underscores by default.
        chunkFileNames: 'assets/module-[name]-[hash].js',
        codeSplitting: {
          // Cache chart internals separately from the Vue view that consumes them.
          groups: [
            { name: 'renderer', test: /node_modules[\\/]zrender[\\/]/, priority: 2 },
            { name: 'charts', test: /node_modules[\\/]echarts[\\/]/, priority: 1 },
          ],
        },
      },
    },
  },
})
