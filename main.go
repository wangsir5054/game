// 游戏服（大厅）：可多实例部署，经网关接入。
//
//	main.go      启动、HTTP 入口、连接生命周期、心跳
//	hub.go       本实例的玩家连接表与写协程
//	lobby.go     大厅玩法与 Redis 中的游戏状态
//	protocol.go  客户端协议与实例间事件格式
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"regexp"
	"time"

	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
)

const (
	// 多久没收到客户端的任何数据（含 Ping）就视为连接已死；
	// 必须大于客户端的 Ping 间隔
	readWait = 60 * time.Second
	// 写消息 / 控制帧的超时
	writeWait = 10 * time.Second
)

var (
	addr      = flag.String("addr", ":8080", "WebSocket 监听地址")
	redisAddr = flag.String("redis", "localhost:6379", "Redis 地址")
	redisDB   = flag.Int("redis-db", 0, "Redis 数据库编号")
	channel   = flag.String("channel", "lobby:events", "实例间传递事件的 Redis 频道")

	rdb *redis.Client

	validID  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	upgrader = websocket.Upgrader{ReadBufferSize: 1024, WriteBufferSize: 1024}
)

func wsHandler(w http.ResponseWriter, r *http.Request) {
	// 玩家身份：握手时带 ?id=xxx（示例未做鉴权，正式环境应校验 token）
	id := r.URL.Query().Get("id")
	if !validID.MatchString(id) {
		http.Error(w, "需要 id 参数：1-32 位字母、数字、_ 或 -", http.StatusBadRequest)
		return
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Println("升级失败:", err)
		return
	}
	ctx := context.Background()
	c := newClient(id, randomHex(8), conn)

	// 心跳：服务端不主动 Ping，只响应客户端的 Ping。
	// 收到 Ping 时延长读超时并回复 Pong；WriteControl 可与 writePump 的写操作并发调用
	conn.SetReadDeadline(time.Now().Add(readWait))
	conn.SetPingHandler(func(appData string) error {
		conn.SetReadDeadline(time.Now().Add(readWait))
		err := conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(writeWait))
		if err == websocket.ErrCloseSent {
			return nil
		}
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			return nil
		}
		return err
	})

	if err := join(ctx, c); err != nil {
		log.Printf("玩家 %s 上线失败: %v", id, err)
		hub.Remove(c)
		c.shutdown(websocket.CloseTryAgainLater, "server error")
		return
	}
	log.Printf("玩家 %s 上线（本实例在线 %d）", id, hub.Count())
	defer func() {
		hub.Remove(c)
		c.shutdown(websocket.CloseNormalClosure, "")
		leave(ctx, c)
		log.Printf("玩家 %s 下线（本实例在线 %d）", id, hub.Count())
	}()

	for {
		// 超过 readWait 没收到任何数据会返回超时错误
		_, message, err := conn.ReadMessage()
		if err != nil {
			// 被踢或服务端主动关闭时连接已由 writePump 关掉（net.ErrClosed），不算异常
			if !websocket.IsCloseError(err, websocket.CloseNormalClosure) && !errors.Is(err, net.ErrClosed) {
				log.Printf("玩家 %s 连接断开: %v", id, err)
			}
			return
		}
		// 普通消息也说明连接存活
		conn.SetReadDeadline(time.Now().Add(readWait))
		handle(ctx, c, message)
	}
}

// subscribe 订阅 Redis 频道，把事件投递给本实例上的目标玩家。
// 返回前确认订阅已生效，避免启动后、订阅前的事件丢失。
func subscribe(ctx context.Context) error {
	sub := rdb.Subscribe(ctx, *channel)
	if _, err := sub.Receive(ctx); err != nil {
		sub.Close()
		return err
	}
	go func() {
		defer sub.Close()
		// go-redis 断线后会自动重连并重新订阅
		for msg := range sub.Channel() {
			var env envelope
			if err := json.Unmarshal([]byte(msg.Payload), &env); err != nil {
				log.Println("无法解析的频道事件:", err)
				continue
			}
			switch {
			case env.Kick != nil:
				hub.Kick(env.Kick.ID, env.Kick.Keep)
			case len(env.Msg) > 0:
				hub.Deliver(env.To, env.Msg)
			}
		}
	}()
	return nil
}

func main() {
	flag.Parse()

	ctx := context.Background()
	rdb = redis.NewClient(&redis.Options{Addr: *redisAddr, DB: *redisDB})
	if err := rdb.Ping(ctx).Err(); err != nil {
		log.Fatalf("连接 Redis %s 失败: %v", *redisAddr, err)
	}
	if err := subscribe(ctx); err != nil {
		log.Fatalf("订阅频道 %s 失败: %v", *channel, err)
	}
	if err := startInstanceKeepalive(ctx); err != nil {
		log.Fatalf("写入实例存活标记失败: %v", err)
	}
	startJanitor(ctx)
	fmt.Printf("游戏服实例 %s 已连接 Redis %s，频道 %s\n", instanceID, *redisAddr, *channel)

	http.HandleFunc("/ws", wsHandler)
	// 供网关做健康检查：Redis 不通时本实例无法工作，视为不健康
	http.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := rdb.Ping(r.Context()).Err(); err != nil {
			http.Error(w, "redis unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})
	fmt.Println("游戏服启动", *addr)
	log.Fatal(http.ListenAndServe(*addr, nil))
}
