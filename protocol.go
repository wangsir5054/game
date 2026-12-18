package main

import "encoding/json"

// ---------- 客户端 → 服务端 ----------

// clientMsg 客户端发来的消息
//
//	{"type":"move","dx":1,"dy":0}             移动（dx/dy 取值 -1、0、1）
//	{"type":"chat","text":"hi"}               大厅聊天
//	{"type":"whisper","to":"bob","text":"hi"} 私聊
//	{"type":"ping"}                           应用层心跳（浏览器用），服务端回 pong
type clientMsg struct {
	Type string `json:"type"`
	DX   int    `json:"dx,omitempty"`
	DY   int    `json:"dy,omitempty"`
	To   string `json:"to,omitempty"`
	Text string `json:"text,omitempty"`
}

// ---------- 服务端 → 客户端 ----------

type player struct {
	ID string `json:"id"`
	X  int    `json:"x"`
	Y  int    `json:"y"`
}

// serverMsg 服务端发出的消息
//
//	welcome  player=自己, players=当前在线玩家（含自己）
//	join     player        有玩家上线
//	leave    id            有玩家下线
//	move     player        玩家移动后的坐标
//	chat     from, text    大厅聊天
//	whisper  from, to, text 私聊（发给双方）
//	error    text          错误提示（只发给出错的玩家）
//	pong                   回应应用层心跳
type serverMsg struct {
	Type    string   `json:"type"`
	Player  *player  `json:"player,omitempty"`
	Players []player `json:"players,omitempty"`
	ID      string   `json:"id,omitempty"`
	From    string   `json:"from,omitempty"`
	To      string   `json:"to,omitempty"`
	Text    string   `json:"text,omitempty"`
}

func encode(m serverMsg) []byte {
	b, _ := json.Marshal(m)
	return b
}

func errorMsg(text string) []byte {
	return encode(serverMsg{Type: "error", Text: text})
}

// ---------- 实例之间（经 Redis 频道） ----------

// envelope 在 Redis 频道里传递的事件
type envelope struct {
	// 投递目标玩家；为空表示发给所有在线玩家
	To []string `json:"to,omitempty"`
	// 要投递的 serverMsg（已编码）
	Msg json.RawMessage `json:"msg,omitempty"`
	// 踢下线指令：持有该玩家、且会话不是 Keep 的实例断开它
	Kick *kickCmd `json:"kick,omitempty"`
}

type kickCmd struct {
	ID   string `json:"id"`
	Keep string `json:"keep"` // 新会话 ID，保留它
}

// 自定义关闭码：被顶号踢下线。客户端收到后不应自动重连，否则两端会互相踢
const closeKicked = 4001
