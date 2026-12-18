import { useCallback, useEffect, useRef, useState } from 'react'
import { CLOSE_KICKED, type ClientMsg, type Player, type ServerMsg } from './protocol'

/** 应用层心跳间隔：须小于服务端 readWait（60s） */
const PING_INTERVAL = 25_000
/** 这么久没收到任何消息（含 pong）就认为连接已死 */
const DEAD_AFTER = 45_000
const MIN_BACKOFF = 1_000
const MAX_BACKOFF = 10_000
const MAX_LOG = 200

export type Status = 'connecting' | 'online' | 'reconnecting' | 'kicked'

export type LogEntry =
  | { kind: 'chat'; from: string; text: string }
  | { kind: 'whisper'; from: string; to: string; text: string }
  | { kind: 'system'; text: string }
  | { kind: 'error'; text: string }

type Keyed<T> = T & { key: number }

/** 页面与网关同源（生产由网关托管页面，开发由 Vite 代理 /ws） */
function lobbyURL(id: string) {
  const proto = location.protocol === 'https:' ? 'wss' : 'ws'
  return `${proto}://${location.host}/ws?id=${encodeURIComponent(id)}`
}

/**
 * 管理与大厅的连接：断线指数退避重连、应用层心跳、被顶号时停止重连。
 * 浏览器的 WebSocket API 无法发送 Ping 帧，所以用 {"type":"ping"} 消息代替。
 */
export function useLobby(id: string) {
  const [status, setStatus] = useState<Status>('connecting')
  const [players, setPlayers] = useState<Map<string, Player>>(new Map())
  const [log, setLog] = useState<Keyed<LogEntry>[]>([])
  const wsRef = useRef<WebSocket | null>(null)

  useEffect(() => {
    let disposed = false // 组件卸载（或 StrictMode 重复执行）后不再重连
    let backoff = MIN_BACKOFF
    let retryTimer: number | undefined
    let pingTimer: number | undefined
    let watchdog: number | undefined
    let nextKey = 0

    const addLog = (e: LogEntry) =>
      setLog((l) => [...l.slice(-(MAX_LOG - 1)), { ...e, key: nextKey++ }])

    const upsert = (p: Player) => setPlayers((m) => new Map(m).set(p.id, p))

    const onMessage = (m: ServerMsg) => {
      switch (m.type) {
        case 'welcome':
          setPlayers(new Map((m.players ?? []).map((p) => [p.id, p])))
          addLog({ kind: 'system', text: `进入大厅，位于 (${m.player.x}, ${m.player.y})` })
          break
        case 'join':
          upsert(m.player)
          if (m.player.id !== id) addLog({ kind: 'system', text: `${m.player.id} 上线` })
          break
        case 'leave':
          setPlayers((prev) => {
            const next = new Map(prev)
            next.delete(m.id)
            return next
          })
          addLog({ kind: 'system', text: `${m.id} 下线` })
          break
        case 'move':
          upsert(m.player)
          break
        case 'chat':
          addLog({ kind: 'chat', from: m.from, text: m.text })
          break
        case 'whisper':
          addLog({ kind: 'whisper', from: m.from, to: m.to, text: m.text })
          break
        case 'error':
          addLog({ kind: 'error', text: m.text })
          break
        case 'pong':
          break
      }
    }

    const connect = () => {
      const ws = new WebSocket(lobbyURL(id))
      wsRef.current = ws

      // 看门狗：每收到一条消息就重置；超时说明连接已死（如网络中断但未触发 close）
      const resetWatchdog = () => {
        clearTimeout(watchdog)
        watchdog = setTimeout(() => ws.close(), DEAD_AFTER)
      }

      ws.onopen = () => {
        backoff = MIN_BACKOFF
        setStatus('online')
        resetWatchdog()
        const ping: ClientMsg = { type: 'ping' }
        pingTimer = setInterval(() => ws.send(JSON.stringify(ping)), PING_INTERVAL)
      }
      ws.onmessage = (ev) => {
        resetWatchdog()
        try {
          onMessage(JSON.parse(ev.data) as ServerMsg)
        } catch {
          console.warn('无法解析的服务端消息', ev.data)
        }
      }
      ws.onclose = (ev) => {
        clearInterval(pingTimer)
        clearTimeout(watchdog)
        if (wsRef.current === ws) wsRef.current = null
        if (disposed) return
        if (ev.code === CLOSE_KICKED) {
          setStatus('kicked')
          return
        }
        setStatus('reconnecting')
        addLog({ kind: 'system', text: `连接断开，${backoff / 1000} 秒后重连…` })
        retryTimer = setTimeout(connect, backoff)
        backoff = Math.min(backoff * 2, MAX_BACKOFF)
      }
    }

    // 延后一个 tick 再连接：StrictMode 会同步执行「挂载→卸载→挂载」，
    // 第一次的定时器在触发前就被清除，避免多建一个连接——那个多余连接经代理晚到时
    // 会被服务端当成同名登录，把真正的连接顶掉
    retryTimer = setTimeout(connect, 0)
    return () => {
      disposed = true
      clearTimeout(retryTimer)
      clearInterval(pingTimer)
      clearTimeout(watchdog)
      wsRef.current?.close(1000)
    }
  }, [id])

  const send = useCallback((m: ClientMsg) => {
    const ws = wsRef.current
    if (ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify(m))
  }, [])

  return { status, players, log, send }
}
