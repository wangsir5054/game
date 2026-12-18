import { useEffect, useMemo, useRef, useState, type CSSProperties, type FormEvent } from 'react'
import { MAP_SIZE, MAX_TEXT_LEN } from './protocol'
import { useLobby, type Status } from './useLobby'

const STATUS_TEXT: Record<Status, string> = {
  connecting: '连接中',
  online: '在线',
  reconnecting: '重连中',
  kicked: '已被顶号',
}

const KEY_DIRS: Record<string, [number, number]> = {
  w: [0, -1], arrowup: [0, -1],
  s: [0, 1], arrowdown: [0, 1],
  a: [-1, 0], arrowleft: [-1, 0],
  d: [1, 0], arrowright: [1, 0],
}

/** 由玩家名得到稳定的颜色 */
function colorOf(id: string) {
  let h = 0
  for (const ch of id) h = (h * 31 + ch.charCodeAt(0)) % 360
  return `hsl(${h} 65% 55%)`
}

export default function Lobby({ id, onExit }: { id: string; onExit: () => void }) {
  const { status, players, log, send } = useLobby(id)
  const [target, setTarget] = useState('') // '' 表示大厅聊天，否则为私聊对象
  const [text, setText] = useState('')
  const logEnd = useRef<HTMLDivElement>(null)

  const sorted = useMemo(
    () => [...players.values()].sort((a, b) => (a.id === id ? -1 : b.id === id ? 1 : a.id.localeCompare(b.id))),
    [players, id],
  )

  // 私聊对象下线后回到大厅频道
  const whisperTarget = target && players.has(target) ? target : ''

  // 方向键 / WASD 移动（输入框聚焦时不拦截）
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLSelectElement) return
      const dir = KEY_DIRS[e.key.toLowerCase()]
      if (!dir) return
      e.preventDefault()
      send({ type: 'move', dx: dir[0], dy: dir[1] })
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [send])

  // 加花括号：新版浏览器的 scrollIntoView 返回 Promise，effect 不能返回非函数值
  useEffect(() => {
    logEnd.current?.scrollIntoView({ block: 'end' })
  }, [log])

  const submit = (e: FormEvent) => {
    e.preventDefault()
    const t = text.trim()
    if (!t) return
    send(whisperTarget ? { type: 'whisper', to: whisperTarget, text: t } : { type: 'chat', text: t })
    setText('')
  }

  return (
    <div className="lobby">
      <header className="topbar">
        <h1>大厅</h1>
        <span className="me" style={{ '--c': colorOf(id) } as CSSProperties}>
          {id}
        </span>
        <span className={`status status-${status}`}>{STATUS_TEXT[status]}</span>
        <span className="muted">在线 {players.size} 人</span>
        <button className="ghost" onClick={onExit}>
          退出
        </button>
      </header>

      <section className="map-wrap" aria-label="地图">
        <div className="map" style={{ '--n': MAP_SIZE } as CSSProperties}>
          {sorted.map((p) => (
            <div
              key={p.id}
              className={`token ${p.id === id ? 'self' : ''}`}
              style={{ '--x': p.x, '--y': p.y, '--c': colorOf(p.id) } as CSSProperties}
              title={`${p.id} (${p.x}, ${p.y})`}
            >
              <span className="label">{p.id}</span>
            </div>
          ))}
        </div>
        <p className="muted hint-keys">方向键或 WASD 移动</p>
      </section>

      <aside className="side">
        <section className="panel">
          <h2>在线玩家</h2>
          <ul className="players">
            {sorted.map((p) => (
              <li key={p.id}>
                <button
                  className={`player ${whisperTarget === p.id ? 'active' : ''}`}
                  disabled={p.id === id}
                  onClick={() => setTarget(whisperTarget === p.id ? '' : p.id)}
                  title={p.id === id ? '你自己' : '点击私聊'}
                >
                  <i style={{ background: colorOf(p.id) }} />
                  <span className="name">{p.id === id ? `${p.id}（你）` : p.id}</span>
                  <span className="pos">
                    {p.x},{p.y}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        </section>

        <section className="panel chat-panel">
          <h2>聊天</h2>
          <div className="log">
            {log.map((e) => (
              <div key={e.key} className={`entry ${e.kind}`}>
                {e.kind === 'chat' && (
                  <>
                    <b style={{ color: colorOf(e.from) }}>{e.from}</b>：{e.text}
                  </>
                )}
                {e.kind === 'whisper' && (
                  <>
                    <span className="tag">私聊</span>
                    {e.from === id ? `你 → ${e.to}` : `${e.from} → 你`}：{e.text}
                  </>
                )}
                {(e.kind === 'system' || e.kind === 'error') && e.text}
              </div>
            ))}
            <div ref={logEnd} />
          </div>
          <form className="composer" onSubmit={submit}>
            <select value={whisperTarget} onChange={(e) => setTarget(e.target.value)} aria-label="发送到">
              <option value="">大厅</option>
              {sorted
                .filter((p) => p.id !== id)
                .map((p) => (
                  <option key={p.id} value={p.id}>
                    私聊 {p.id}
                  </option>
                ))}
            </select>
            <input
              value={text}
              maxLength={MAX_TEXT_LEN}
              placeholder={whisperTarget ? `对 ${whisperTarget} 说…` : '在大厅说点什么…'}
              onChange={(e) => setText(e.target.value)}
              disabled={status !== 'online'}
            />
            <button type="submit" disabled={status !== 'online' || !text.trim()}>
              发送
            </button>
          </form>
        </section>
      </aside>

      {status === 'kicked' && (
        <div className="overlay" role="alertdialog">
          <div className="dialog">
            <h2>账号在别处登录</h2>
            <p className="muted">同名玩家在另一处进入了大厅，当前连接已断开。</p>
            <button onClick={onExit}>返回</button>
          </div>
        </div>
      )}
    </div>
  )
}
