import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// 开发时把 /ws 代理到网关，页面与 WebSocket 同源（游戏服默认的 Origin 校验要求同源）
export default defineConfig({
  plugins: [react()],
  server: {
    proxy: {
      '/ws': { target: 'ws://localhost:8000', ws: true },
    },
  },
})
