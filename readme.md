# go_test4

多实例大厅游戏服示例：玩家在 20×20 地图上移动、大厅聊天、私聊。基于 [gorilla/websocket](https://github.com/gorilla/websocket) 和 Redis，前端为 React。

```
                                ┌─ 游戏服 :8080 ─┐
浏览器 (React) ⇄ 网关 :8000 ────┤                ├──── Redis（游戏状态 + 事件频道）
                                └─ 游戏服 :8081 ─┘
```

## 目录结构

```
.
├── main.go          # 游戏服：启动、HTTP 入口、连接生命周期、心跳
├── hub.go           # 游戏服：本实例的玩家连接表与写协程
├── lobby.go         # 游戏服：大厅玩法，游戏状态读写 Redis
├── protocol.go      # 游戏服：客户端协议与实例间事件格式
├── gateway/main.go  # 网关：统一入口，负载均衡 + 健康检查，可托管前端页面
└── web/             # React 前端（Vite + TypeScript）
```

## 运行

需要 Go 1.27+、Node 20+ 和一个可访问的 Redis（默认 `localhost:6379`）。

**开发**（前端热更新）：

```bash
go run . -addr :8080          # 游戏服实例 1
go run . -addr :8081          # 游戏服实例 2
go run ./gateway              # 网关 :8000
cd web && npm install && npm run dev   # 打开 http://localhost:5173
```

Vite 把 `/ws` 代理到网关，页面与 WebSocket 同源。多开几个浏览器标签页、用不同玩家名进入即可互相看到。

**生产**（网关直接托管前端）：

```bash
cd web && npm run build && cd ..
go run . -addr :8080
go run . -addr :8081
go run ./gateway -static web/dist      # 打开 http://localhost:8000
```

### 参数

| 程序   | 参数              | 默认值                                        | 说明                         |
| ------ | ----------------- | --------------------------------------------- | ---------------------------- |
| 游戏服 | `-addr`           | `:8080`                                       | 监听地址                     |
|        | `-redis`          | `localhost:6379`                              | Redis 地址                   |
|        | `-redis-db`       | `0`                                           | Redis 数据库编号             |
|        | `-channel`        | `lobby:events`                                | 实例间事件频道               |
| 网关   | `-addr`           | `:8000`                                       | 监听地址                     |
|        | `-backends`       | `http://localhost:8080,http://localhost:8081` | 游戏服地址，逗号分隔         |
|        | `-check-interval` | `3s`                                          | 健康检查间隔                 |
|        | `-static`         | 空                                            | 前端构建目录，为空不托管页面 |

## 协议

握手：`/ws?id=玩家名`（1–32 位字母、数字、`_`、`-`；示例未做鉴权）。之后双方收发 JSON：

| 方向        | 消息                                                   |
| ----------- | ------------------------------------------------------ |
| 客户端 → 服 | `move {dx,dy}`（取值 -1/0/1）、`chat {text}`、`whisper {to,text}`、`ping` |
| 服 → 客户端 | `welcome {player,players}`、`join {player}`、`leave {id}`、`move {player}`、`chat {from,text}`、`whisper {from,to,text}`、`error {text}`、`pong` |

同名玩家再次登录会顶掉旧连接，旧连接以关闭码 **4001** 关闭，客户端收到后不应自动重连。

## 架构要点

### 游戏状态在 Redis，实例无状态

| Key                   | 类型   | 内容                                     |
| --------------------- | ------ | ---------------------------------------- |
| `lobby:online`        | HASH   | 玩家 → `实例ID\|会话ID`（在线表）         |
| `lobby:pos`           | HASH   | 玩家 → `x,y`（下线后保留，再上线回原位） |
| `lobby:instance:<id>` | STRING | 实例存活标记，TTL 10s，每 3s 续期        |

实例内存只有「玩家 → 连接」表，所以任何实例都能服务任何玩家，网关按最少连接数分配即可，不需要粘性路由。

### 跨实例投递

事件以 `envelope {to, msg, kick}` 发布到 Redis 频道，所有实例订阅：`to` 为空则投给本实例所有玩家，否则只投给本实例上的目标玩家（私聊只有持有目标的实例会投递）；`kick` 让持有旧会话的实例断开它。Pub/Sub 不持久化，Redis 断线期间的事件会丢失。

### 顶号与宕机清理

- 下线时用 Lua 脚本「值仍是自己的 `实例|会话` 才删除」，被顶号的旧会话不会误删新会话的在线记录，也不会广播 leave。
- 实例宕机后存活标记过期，其他实例的清理任务（每 5s）用同一脚本删除其残留玩家并广播 leave，保证每个玩家只广播一次。

### 网关

基于 `httputil.ReverseProxy` 透传 WebSocket（不解析帧），最少连接数负载均衡，定时请求游戏服 `/healthz`（Redis 不通返回 503），连不上的实例立即摘除。游戏服挂掉时，其上的玩家自动重连到其他实例。

### 心跳

- **浏览器**：WebSocket API 无法发送 Ping 帧，改为每 25s 发 `{"type":"ping"}`，服务端回 `pong`；45s 未收到任何消息判定断线。
- **游戏服**：60s 未收到任何数据（Ping 帧或任意消息）断开连接；也会自动回应其他客户端发来的 WebSocket Ping 帧。

### 并发写

每个连接一个写协程（`writePump`），所有消息经发送队列交给它，保证同一连接只有一个协程调用 `WriteMessage`；队列满（客户端太慢）直接断开。Pong 用 `WriteControl`，可与写协程并发。

### 浏览器同源

gorilla 默认拒绝跨源握手。开发时由 Vite 代理 `/ws`，生产时由网关托管页面，两种方式都同源，无需放开 Origin 校验。
