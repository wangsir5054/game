package main

import (
	"log"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// client 是本实例上的一个玩家连接。
// 所有写操作都经 send 通道交给 writePump，保证同一连接只有一个协程调用 WriteMessage。
type client struct {
	id      string
	session string // 每次登录随机生成，用于区分同一玩家的新旧连接
	conn    *websocket.Conn
	send    chan []byte

	mu        sync.Mutex
	closed    bool
	closeCode int
	closeText string

	lastMove time.Time // 只由该连接的读协程访问
}

func newClient(id, session string, conn *websocket.Conn) *client {
	c := &client{id: id, session: session, conn: conn, send: make(chan []byte, 64)}
	go c.writePump()
	return c
}

// push 把消息放入发送队列；队列满说明客户端太慢，直接断开它，避免拖慢其他玩家
func (c *client) push(msg []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	select {
	case c.send <- msg:
	default:
		log.Printf("玩家 %s 发送队列已满，断开", c.id)
		c.closeLocked(websocket.CloseTryAgainLater, "too slow")
	}
}

// shutdown 关闭发送队列：writePump 发完剩余消息后发送 Close 帧并关闭连接。可重复调用
func (c *client) shutdown(code int, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeLocked(code, text)
}

func (c *client) closeLocked(code int, text string) {
	if c.closed {
		return
	}
	c.closed, c.closeCode, c.closeText = true, code, text
	close(c.send)
}

func (c *client) writePump() {
	defer c.conn.Close() // 关闭连接会让读协程的 ReadMessage 返回错误，进入下线流程
	for msg := range c.send {
		c.conn.SetWriteDeadline(time.Now().Add(writeWait))
		if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
			c.shutdown(websocket.CloseAbnormalClosure, "")
			return
		}
	}
	c.mu.Lock()
	code, text := c.closeCode, c.closeText
	c.mu.Unlock()
	c.conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(code, text), time.Now().Add(writeWait))
}

// Hub 是本实例的玩家连接表（玩家 ID → 连接）。游戏状态不在这里，在 Redis。
type Hub struct {
	mu      sync.RWMutex
	clients map[string]*client
}

var hub = Hub{clients: make(map[string]*client)}

// Add 登记连接；本实例上已有同 ID 的旧连接时把它踢下线
func (h *Hub) Add(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if old := h.clients[c.id]; old != nil {
		kick(old)
	}
	h.clients[c.id] = c
}

// Remove 移除连接；只有表里登记的仍是这个连接时才删，避免误删顶号后的新连接
func (h *Hub) Remove(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clients[c.id] == c {
		delete(h.clients, c.id)
	}
}

// Kick 处理跨实例的踢下线指令
func (h *Hub) Kick(id, keep string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.clients[id]; c != nil && c.session != keep {
		kick(c)
		delete(h.clients, id)
	}
}

func kick(c *client) {
	log.Printf("玩家 %s 在别处登录，踢掉旧连接", c.id)
	c.push(errorMsg("账号在别处登录"))
	c.shutdown(closeKicked, "kicked")
}

// Deliver 把消息投递给本实例上的目标玩家；to 为空表示本实例所有玩家
func (h *Hub) Deliver(to []string, msg []byte) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if len(to) == 0 {
		for _, c := range h.clients {
			c.push(msg)
		}
		return
	}
	for _, id := range to {
		if c := h.clients[id]; c != nil {
			c.push(msg)
		}
	}
}

func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}
