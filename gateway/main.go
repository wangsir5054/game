// 网关：客户端的统一入口，把 WebSocket 连接转发到后端服务实例。
//
// - 负载均衡：最少连接数（WebSocket 是长连接，按连接数分配比轮询更均匀）
// - 健康检查：定时请求后端 /healthz，不健康的实例不再分配新连接
// - 转发：使用 httputil.ReverseProxy，它原生支持 WebSocket 升级，
//   升级后按字节透传，Ping/Pong 心跳仍在客户端与后端之间端到端进行
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

var (
	addr          = flag.String("addr", ":8000", "网关监听地址")
	backendsFlag  = flag.String("backends", "http://localhost:8080,http://localhost:8081", "后端实例地址，逗号分隔")
	checkInterval = flag.Duration("check-interval", 3*time.Second, "健康检查间隔")
	staticDir     = flag.String("static", "", "前端构建产物目录（如 web/dist），为空则不提供页面")
)

type backend struct {
	url   *url.URL
	proxy *httputil.ReverseProxy
	alive atomic.Bool
	conns atomic.Int64 // 当前经网关转发到该实例的连接数
}

type pool struct {
	backends []*backend
}

func newPool(addrs []string) (*pool, error) {
	p := &pool{}
	for _, a := range addrs {
		u, err := url.Parse(strings.TrimSpace(a))
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("无效的后端地址 %q", a)
		}
		b := &backend{url: u, proxy: httputil.NewSingleHostReverseProxy(u)}
		b.proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
			// 连不上后端：立即标记为不健康，等下次健康检查恢复
			if b.alive.Swap(false) {
				log.Printf("后端 %s 转发失败，标记为不可用: %v", b.url.Host, err)
			}
			http.Error(w, "后端不可用", http.StatusBadGateway)
		}
		p.backends = append(p.backends, b)
	}
	if len(p.backends) == 0 {
		return nil, fmt.Errorf("至少需要一个后端")
	}
	return p, nil
}

// pick 选择健康且连接数最少的后端；没有可用后端时返回 nil
func (p *pool) pick() *backend {
	var best *backend
	for _, b := range p.backends {
		if !b.alive.Load() {
			continue
		}
		if best == nil || b.conns.Load() < best.conns.Load() {
			best = b
		}
	}
	return best
}

func (p *pool) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b := p.pick()
	if b == nil {
		http.Error(w, "没有可用的后端", http.StatusServiceUnavailable)
		return
	}
	n := b.conns.Add(1)
	defer b.conns.Add(-1)
	// 查询参数（含玩家 id）由 ReverseProxy 原样转发给后端
	log.Printf("玩家 %s (%s) -> %s（该实例连接数 %d）", r.URL.Query().Get("id"), r.RemoteAddr, b.url.Host, n)

	// 对 WebSocket 升级请求，ServeHTTP 会一直阻塞到连接结束，
	// 因此 conns 计数覆盖整个连接生命周期
	b.proxy.ServeHTTP(w, r)
}

// checkAll 对所有后端做一次健康检查，状态变化时打印日志
func (p *pool) checkAll() {
	client := &http.Client{Timeout: 2 * time.Second}
	for _, b := range p.backends {
		ok := false
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, b.url.JoinPath("/healthz").String(), nil)
		if resp, err := client.Do(req); err == nil {
			ok = resp.StatusCode == http.StatusOK
			resp.Body.Close()
		}
		cancel()
		if b.alive.Swap(ok) != ok {
			if ok {
				log.Printf("后端 %s 可用", b.url.Host)
			} else {
				log.Printf("后端 %s 不可用", b.url.Host)
			}
		}
	}
}

func main() {
	flag.Parse()

	p, err := newPool(strings.Split(*backendsFlag, ","))
	if err != nil {
		log.Fatal(err)
	}

	p.checkAll() // 启动时先检查一次，避免刚启动时把连接发给已挂的实例
	go func() {
		for range time.Tick(*checkInterval) {
			p.checkAll()
		}
	}()

	http.Handle("/ws", p)
	// 页面与 /ws 同源，浏览器的 Origin 校验可直接通过
	if *staticDir != "" {
		http.Handle("/", http.FileServer(http.Dir(*staticDir)))
		fmt.Println("前端页面目录:", *staticDir)
	}
	fmt.Println("网关启动", *addr, "后端:", *backendsFlag)
	log.Fatal(http.ListenAndServe(*addr, nil))
}
