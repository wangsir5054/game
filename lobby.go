package main

// 大厅玩法：玩家在 mapSize×mapSize 的地图上移动、大厅聊天、私聊。
//
// 游戏状态全部在 Redis：
//
//	lobby:online          HASH 玩家ID → "实例ID|会话ID"（在线表）
//	lobby:pos             HASH 玩家ID → "x,y"（坐标，下线后保留，重新上线回到原位）
//	lobby:instance:<id>   STRING 带 TTL 的实例存活标记
//
// 因此任何实例都能处理任何玩家，网关不需要粘性路由。

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"
)

const (
	mapSize         = 20
	maxTextLen      = 200
	minMoveInterval = 50 * time.Millisecond // 移动限频，防止刷包

	keyOnline      = "lobby:online"
	keyPos         = "lobby:pos"
	instanceTTL    = 10 * time.Second
	instanceBeat   = 3 * time.Second
	janitorPeriod  = 5 * time.Second
	keyInstancePfx = "lobby:instance:"
)

var instanceID = randomHex(4)

// 仅当字段值仍等于期望值时才删除：防止旧会话下线时删掉新会话的在线记录
var compareAndDelete = redis.NewScript(`
if redis.call('HGET', KEYS[1], ARGV[1]) == ARGV[2] then
	return redis.call('HDEL', KEYS[1], ARGV[1])
end
return 0`)

func randomHex(n int) string {
	b := make([]byte, n)
	crand.Read(b)
	return hex.EncodeToString(b)
}

func onlineValue(c *client) string { return instanceID + "|" + c.session }

// ---------- 发布到 Redis 频道 ----------

func publish(ctx context.Context, env envelope) {
	b, _ := json.Marshal(env)
	if err := rdb.Publish(ctx, *channel, b).Err(); err != nil {
		log.Println("发布到 Redis 失败:", err)
	}
}

func broadcast(ctx context.Context, m serverMsg) {
	publish(ctx, envelope{Msg: encode(m)})
}

func sendTo(ctx context.Context, ids []string, m serverMsg) {
	publish(ctx, envelope{To: ids, Msg: encode(m)})
}

// ---------- 上线 / 下线 ----------

func join(ctx context.Context, c *client) error {
	hub.Add(c)
	// 让其他实例踢掉该玩家的旧连接
	publish(ctx, envelope{Kick: &kickCmd{ID: c.id, Keep: c.session}})

	if err := rdb.HSet(ctx, keyOnline, c.id, onlineValue(c)).Err(); err != nil {
		return err
	}
	if err := rdb.HSetNX(ctx, keyPos, c.id, formatPos(rand.IntN(mapSize), rand.IntN(mapSize))).Err(); err != nil {
		return err
	}
	self, err := getPos(ctx, c.id)
	if err != nil {
		return err
	}
	players, err := onlinePlayers(ctx)
	if err != nil {
		return err
	}
	c.push(encode(serverMsg{Type: "welcome", Player: &self, Players: players}))
	broadcast(ctx, serverMsg{Type: "join", Player: &self})
	return nil
}

func leave(ctx context.Context, c *client) {
	n, err := compareAndDelete.Run(ctx, rdb, []string{keyOnline}, c.id, onlineValue(c)).Int()
	if err != nil {
		log.Println("删除在线记录失败:", err)
		return
	}
	if n == 1 { // 被顶号时在线记录已属于新会话，不广播下线
		broadcast(ctx, serverMsg{Type: "leave", ID: c.id})
	}
}

// ---------- 处理客户端消息 ----------

func handle(ctx context.Context, c *client, raw []byte) {
	var m clientMsg
	if err := json.Unmarshal(raw, &m); err != nil {
		c.push(errorMsg("消息格式错误，需要 JSON"))
		return
	}
	switch m.Type {
	case "ping":
		// 应用层心跳：浏览器无法发送 WebSocket Ping 帧，改发这条消息。
		// 收到任何消息都会延长读超时；回 pong 让浏览器也能判断连接是否存活
		c.push(encode(serverMsg{Type: "pong"}))

	case "move":
		if time.Since(c.lastMove) < minMoveInterval {
			return
		}
		c.lastMove = time.Now()
		p, err := getPos(ctx, c.id)
		if err != nil {
			log.Println("读取坐标失败:", err)
			return
		}
		p.X = clamp(p.X+sign(m.DX), 0, mapSize-1)
		p.Y = clamp(p.Y+sign(m.DY), 0, mapSize-1)
		if err := rdb.HSet(ctx, keyPos, c.id, formatPos(p.X, p.Y)).Err(); err != nil {
			log.Println("保存坐标失败:", err)
			return
		}
		broadcast(ctx, serverMsg{Type: "move", Player: &p})

	case "chat":
		text, ok := cleanText(m.Text)
		if !ok {
			c.push(errorMsg(fmt.Sprintf("消息不能为空，且不超过 %d 字", maxTextLen)))
			return
		}
		broadcast(ctx, serverMsg{Type: "chat", From: c.id, Text: text})

	case "whisper":
		text, ok := cleanText(m.Text)
		switch {
		case !ok:
			c.push(errorMsg(fmt.Sprintf("消息不能为空，且不超过 %d 字", maxTextLen)))
		case m.To == "" || m.To == c.id:
			c.push(errorMsg("私聊对象无效"))
		case !isOnline(ctx, m.To):
			c.push(errorMsg("玩家 " + m.To + " 不在线"))
		default:
			sendTo(ctx, []string{m.To, c.id}, serverMsg{Type: "whisper", From: c.id, To: m.To, Text: text})
		}

	default:
		c.push(errorMsg("未知消息类型: " + m.Type))
	}
}

// ---------- 在线表 ----------

// onlinePlayers 返回在线玩家及坐标（过滤掉已宕机实例上的残留记录）
func onlinePlayers(ctx context.Context) ([]player, error) {
	online, err := rdb.HGetAll(ctx, keyOnline).Result()
	if err != nil {
		return nil, err
	}
	alive := map[string]bool{}
	var ids []string
	for id, v := range online {
		iid, _, _ := strings.Cut(v, "|")
		if _, ok := alive[iid]; !ok {
			alive[iid] = instanceAlive(ctx, iid)
		}
		if alive[iid] {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	slices.Sort(ids)
	vals, err := rdb.HMGet(ctx, keyPos, ids...).Result()
	if err != nil {
		return nil, err
	}
	players := make([]player, 0, len(ids))
	for i, id := range ids {
		s, _ := vals[i].(string)
		players = append(players, parsePos(id, s))
	}
	return players, nil
}

func isOnline(ctx context.Context, id string) bool {
	v, err := rdb.HGet(ctx, keyOnline, id).Result()
	if err != nil {
		return false
	}
	iid, _, _ := strings.Cut(v, "|")
	return instanceAlive(ctx, iid)
}

// ---------- 实例存活与清理 ----------

func instanceAlive(ctx context.Context, iid string) bool {
	if iid == instanceID {
		return true
	}
	n, err := rdb.Exists(ctx, keyInstancePfx+iid).Result()
	return err != nil || n == 1 // Redis 出错时保守地视为存活，不误删
}

// startInstanceKeepalive 写入本实例的存活标记并定时续期
func startInstanceKeepalive(ctx context.Context) error {
	beat := func() error { return rdb.Set(ctx, keyInstancePfx+instanceID, 1, instanceTTL).Err() }
	if err := beat(); err != nil {
		return err
	}
	go func() {
		for range time.Tick(instanceBeat) {
			if err := beat(); err != nil {
				log.Println("实例存活标记续期失败:", err)
			}
		}
	}()
	return nil
}

// startJanitor 定时清理已宕机实例留下的在线记录，并广播这些玩家下线。
// 多个实例同时清理时，compareAndDelete 保证每个玩家只有一个实例广播 leave。
func startJanitor(ctx context.Context) {
	go func() {
		for range time.Tick(janitorPeriod) {
			online, err := rdb.HGetAll(ctx, keyOnline).Result()
			if err != nil {
				continue
			}
			alive := map[string]bool{}
			for id, v := range online {
				iid, _, _ := strings.Cut(v, "|")
				if _, ok := alive[iid]; !ok {
					alive[iid] = instanceAlive(ctx, iid)
				}
				if alive[iid] {
					continue
				}
				n, err := compareAndDelete.Run(ctx, rdb, []string{keyOnline}, id, v).Int()
				if err == nil && n == 1 {
					log.Printf("实例 %s 已失联，玩家 %s 下线", iid, id)
					broadcast(ctx, serverMsg{Type: "leave", ID: id})
				}
			}
		}
	}()
}

// ---------- 工具函数 ----------

func getPos(ctx context.Context, id string) (player, error) {
	s, err := rdb.HGet(ctx, keyPos, id).Result()
	if errors.Is(err, redis.Nil) {
		return player{ID: id}, nil
	}
	if err != nil {
		return player{}, err
	}
	return parsePos(id, s), nil
}

func formatPos(x, y int) string { return fmt.Sprintf("%d,%d", x, y) }

func parsePos(id, s string) player {
	p := player{ID: id}
	fmt.Sscanf(s, "%d,%d", &p.X, &p.Y)
	return p
}

func cleanText(s string) (string, bool) {
	s = strings.TrimSpace(s)
	return s, s != "" && utf8.RuneCountInString(s) <= maxTextLen
}

func sign(v int) int {
	switch {
	case v > 0:
		return 1
	case v < 0:
		return -1
	}
	return 0
}

func clamp(v, lo, hi int) int { return max(lo, min(v, hi)) }
