import path from "node:path"
import { defineConfig } from "vite"
import react from "@vitejs/plugin-react"
import tailwindcss from "@tailwindcss/vite"

// Build output goes into ../static, which Go embeds with go:embed.
// base "/admin/static/" so every asset URL resolves under the console prefix.
export default defineConfig({
  base: "/admin/static/",
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: { "@": path.resolve(import.meta.dirname, "./src") },
  },
  build: {
    outDir: path.resolve(import.meta.dirname, "../static"),
    emptyOutDir: true,
    sourcemap: false,
  },
})
