// 与服务端 protocol.go 对应

export const MAP_SIZE = 20
export const MAX_TEXT_LEN = 200
export const VALID_ID = /^[A-Za-z0-9_-]{1,32}$/

/** 服务端约定的关闭码：被顶号踢下线，不应自动重连 */
export const CLOSE_KICKED = 4001

export type ClientMsg =
  | { type: 'move'; dx: number; dy: number }
  | { type: 'chat'; text: string }
  | { type: 'whisper'; to: string; text: string }
  | { type: 'ping' }

export interface Player {
  id: string
  x: number
  y: number
}

export type ServerMsg =
  | { type: 'welcome'; player: Player; players?: Player[] }
  | { type: 'join'; player: Player }
  | { type: 'leave'; id: string }
  | { type: 'move'; player: Player }
  | { type: 'chat'; from: string; text: string }
  | { type: 'whisper'; from: string; to: string; text: string }
  | { type: 'error'; text: string }
  | { type: 'pong' }
