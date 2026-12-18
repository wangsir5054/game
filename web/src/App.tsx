import { useState, type FormEvent } from 'react'
import Lobby from './Lobby'
import { VALID_ID } from './protocol'
import './App.css'

const STORAGE_KEY = 'lobby.playerId'

export default function App() {
  const [playerId, setPlayerId] = useState<string | null>(null)
  const [input, setInput] = useState(() => localStorage.getItem(STORAGE_KEY) ?? '')
  const valid = VALID_ID.test(input)

  const enter = (e: FormEvent) => {
    e.preventDefault()
    if (!valid) return
    localStorage.setItem(STORAGE_KEY, input)
    setPlayerId(input)
  }

  if (playerId) return <Lobby id={playerId} onExit={() => setPlayerId(null)} />

  return (
    <main className="login">
      <form className="login-card" onSubmit={enter}>
        <h1>大厅</h1>
        <p className="muted">输入玩家名进入。同名玩家再次登录会顶掉旧连接。</p>
        <label htmlFor="player-id">玩家名</label>
        <input
          id="player-id"
          autoFocus
          value={input}
          maxLength={32}
          placeholder="例如 alice"
          onChange={(e) => setInput(e.target.value.trim())}
        />
        <p className={`hint ${input && !valid ? 'bad' : ''}`}>1–32 位字母、数字、_ 或 -</p>
        <button type="submit" disabled={!valid}>
          进入大厅
        </button>
      </form>
    </main>
  )
}
