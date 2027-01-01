package executor

import (
	"errors"
	"fmt"
	"github.com/valyala/fasthttp"
	"net"
	"sync"
)

type Executor struct {
	AppName               string
	Port                  int
	IgnoreDockerDefaultIP bool // 自动探测 IP 时是否忽略 docker 默认网段（172.16.0.0/12）
	httpServer            *fasthttp.Server
	mu                    sync.Mutex
	closed                bool
	cancel                func() error
}

func NewExecutor(appName string, port int) *Executor {
	return &Executor{
		AppName: appName,
		Port:    port,
	}
}

// SetIgnoreDockerDefaultIP 设置自动探测 IP 时是否忽略 docker 默认网段（172.16.0.0/12）。
func (e *Executor) SetIgnoreDockerDefaultIP(ignore bool) {
	e.IgnoreDockerDefaultIP = ignore
}

func (e *Executor) SetServer(srv *fasthttp.Server) {
	e.httpServer = srv
}

func (e *Executor) GetRegisterAddr() string {
	return fmt.Sprintf("http://%s:%d/", getIp(e.IgnoreDockerDefaultIP), e.Port)
}

func getLocalIP() string {
	ip := getIPFromInterface("eth0")
	if ip == "" {
		ip = getIPFromInterface("en0")
	}
	if ip == "" {
		panic("Unable to determine local IP address (non loopback). Exiting.")
	}
	return ip
}

func getIPFromInterface(interfaceName string) string {
	itf, _ := net.InterfaceByName(interfaceName)
	item, _ := itf.Addrs()
	var ip net.IP
	for _, addr := range item {
		switch v := addr.(type) {
		case *net.IPNet:
			if !v.IP.IsLoopback() {
				if v.IP.To4() != nil {
					ip = v.IP
				}
			}
		}
	}
	if ip != nil {
		return ip.String()
	} else {
		return ""
	}
}

// getIp 返回本机非回环 IPv4。ignoreDockerDefaultIP=false 时返回遍历到的第一个地址（原行为）；
// 为 true 时优先返回非 docker 网段（172.16.0.0/12）的地址，只有全部命中时才兜底返回 docker 网段地址。
func getIp(ignoreDockerDefaultIP bool) string {
	netInterfaces, err := net.Interfaces()
	if err != nil {
		panic(err)
	}

	var fallback string

	for i := 0; i < len(netInterfaces); i++ {
		if (netInterfaces[i].Flags & net.FlagUp) == 0 {
			continue
		}
		addrs, _ := netInterfaces[i].Addrs()

		for _, address := range addrs {
			ipnet, ok := address.(*net.IPNet)
			if !ok || ipnet.IP.IsLoopback() || ipnet.IP.To4() == nil {
				continue
			}
			if !ignoreDockerDefaultIP || !isDockerPrivateIP(ipnet.IP) {
				return ipnet.IP.String()
			}
			if fallback == "" {
				fallback = ipnet.IP.String()
			}
		}
	}

	if fallback != "" {
		return fallback
	}
	panic("Unable to determine local IP address (non loopback). Exiting.")
}

// isDockerPrivateIP 判断是否为 docker 默认/自定义 bridge 网段（RFC 1918 的 172.16.0.0/12）。
// 覆盖 docker 默认 172.17.x 以及自定义 172.18.x / 172.20.x 等。
func isDockerPrivateIP(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31
}

// Run 监听端口并阻塞提供 HTTP 服务；监听失败返回 error（不再 panic）。
func (e *Executor) Run() error {
	return e.RunWithReady(nil)
}

// RunWithReady 在端口监听成功后、开始 Serve 前调用 ready（用于注册执行器，
// 保证端口冲突时不会被注册上线，对齐 Java EmbedServer 先 bind 再启动注册线程）。
func (e *Executor) RunWithReady(ready func()) error {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", e.Port))
	if err != nil {
		return fmt.Errorf("listen :%d: %w", e.Port, err)
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		_ = ln.Close()
		return errors.New("executor already closed")
	}
	e.cancel = func() error {
		return ln.Close()
	}
	e.mu.Unlock()
	if ready != nil {
		ready()
	}
	return e.httpServer.Serve(ln)
}

func (e *Executor) Close() error {
	e.mu.Lock()
	e.closed = true
	cancel := e.cancel
	e.mu.Unlock()
	if cancel == nil {
		return nil
	}
	return cancel()
}
