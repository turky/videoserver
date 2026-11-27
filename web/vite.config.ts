import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// `npm run dev` で http://localhost:5173 を開くと、API は serve (:8080) に転送される。
export default defineConfig({
  plugins: [react()],
  // 相対パスでビルドする（[server] base_path でサブパスに置けるように）
  base: "./",
  server: {
    proxy: { "/api": "http://127.0.0.1:8080" },
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
  },
});
