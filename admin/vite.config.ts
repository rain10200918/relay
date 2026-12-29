import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// Go serves dist and /control on the same origin, including during watch builds.
export default defineConfig({
  base: '/admin/',
  plugins: [vue()],
})
