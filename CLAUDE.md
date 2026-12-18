# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

```bash
go build ./... && go vet ./...                                   # 后端（游戏服、gateway）
go run . -addr :8080 [-redis localhost:6379] [-redis-db 0] [-channel lobby:events]   # 游戏服实例
go run ./gateway [-backends http://localhost:8080,http://localhost:8081] [-static web/dist]   # 网关 :8000
cd web && npm run dev      # 前端开发 :5173（/ws 代理到 :8000）
cd web && npm run build    # tsc -b 类型检查 + 构建到 web/dist
cd web && npm run lint     # oxlint
```

暂无自动化测试。端到端验证：起两个游戏服 + 网关，用 Node 内置 `WebSocket` 写脚本模拟多个玩家，覆盖移动/聊天/私聊/顶号/实例宕机；页面本身用无头 Edge + CDP（`--remote-debugging-port`）驱动并收集 console 错误。注意事项：

- **隔离测试数据**：Redis key 名（`lobby:*`）是固定的，测试时用 `-redis-db 15` 和单独的 `-channel`，用前确认 DB 15 为空，用后 FLUSHDB。本机 6379 有 Redis，无 redis-cli，可用 bash `/dev/tcp` 发 RESP 命令。
- **不要动用户的进程**：用户常在默认端口（8000/8080/8081/5173）开着服务，先 `netstat` 检查；只停自己启动的进程（按 PID 或按自己占用的端口），不要按映像名批量 kill（例如 node.exe）。
- 脚本里 `wait` 会等后台的服务进程，它们不会自己退出；要先 kill 服务再 wait。
- Origin 校验用 curl 带 `Origin` 头做握手验证。
- 无头 Edge 用单独的 `--user-data-dir`，结束后按命令行里的该目录筛选并停止这些进程。

Go 源文件为 CRLF 换行，`gofmt -l` 会因此列出它们，不是格式问题。

## Architecture

浏览器 → 网关 → 多个游戏服实例 → Redis。入口：根目录游戏服（`main.go` + `hub.go` + `lobby.go` + `protocol.go`）、`gateway/`、`web/`（React）。

### 游戏服：状态在 Redis，实例无状态

- `lobby:online`（玩家 → `实例ID|会话ID`）、`lobby:pos`（玩家 → `x,y`）、`lobby:instance:<id>`（TTL 存活标记）。实例内存只有 `Hub`（玩家 ID → `*client`），所以网关不需要粘性路由。
- 所有跨玩家的消息都发布 `envelope {to, msg, kick}` 到 Redis 频道，由订阅协程 `hub.Deliver` 投递给**本实例**上的目标；发布者自己也走这条路径。不要在 handler 里直接写给其他玩家，否则跨实例收不到、本实例收两次。只发给自己的消息（welcome、error、pong）直接 `c.push`。
- **顶号**：`join` 先 `hub.Add`（踢本实例旧连接）再发布 `kick`（踢其他实例），然后覆盖在线表。`leave` 和宕机清理（`startJanitor`）都用 `compareAndDelete` Lua 脚本——只有值仍是自己的 `实例|会话` 才删并广播 leave。修改上下线逻辑时须保持这个不变量。被踢连接用关闭码 `closeKicked`(4001) 关闭，客户端据此不重连，否则两端互相踢。
- **并发写**：每个 `client` 一个 `writePump`，所有写经 `send` 通道（满了就断开）。`push`/`shutdown` 由 `client.mu` 保护；锁顺序为 `hub.mu` → `client.mu`。Pong 用 `WriteControl`（可与 writePump 并发）。

### 网关

`httputil.ReverseProxy` 透传 WebSocket（不解析帧，查询参数里的 `id` 原样转发），按最少连接数选健康后端；连接计数依赖 `ReverseProxy.ServeHTTP` 对升级请求会阻塞到连接结束。健康检查依赖游戏服 `/healthz`。`-static` 托管前端，使页面与 `/ws` 同源。

### 心跳（跨文件约定）

- 游戏服：`readWait`(60s) 内收到任何数据（Ping 帧或任意消息）就延长读超时。
- 浏览器（`web/src/useLobby.ts`）：WebSocket API 无法发 Ping 帧，改发 `{"type":"ping"}`（25s），服务端回 `pong`；看门狗 45s 无消息即关闭重连。须 ping 间隔 < 看门狗 < `readWait`。
- 服务端仍保留 `PingHandler`，非浏览器客户端可以用 WebSocket Ping 帧做心跳。

### 前端（web/）

`protocol.ts` 手工镜像 `protocol.go`，改协议时两边一起改。`useLobby` 管理连接、指数退避重连、被顶号停止重连；React StrictMode 下 effect 会执行两次，靠 `disposed` 标志和延后一个 tick 再连接，避免多建一个连接（多余连接经代理晚到会把真连接顶号）。effect 回调不要隐式返回值（如 `() => el.scrollIntoView()`，新版浏览器返回 Promise 会让 React 崩溃）。gorilla 默认拒绝跨源握手：开发用 Vite 代理 `/ws`（`vite.config.ts`），生产用网关托管，均为同源——不要改成浏览器直连 `:8000`。
