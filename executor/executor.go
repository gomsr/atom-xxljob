package executor

import (
	"errors"
	"fmt"
	"github.com/valyala/fasthttp"
	"net"
	"sync"
)

type Executor struct {
	AppName    string
	Port       int
	httpServer *fasthttp.Server
	mu         sync.Mutex
	closed     bool
	cancel     func() error
}

func NewExecutor(appName string, port int) *Executor {
	return &Executor{
		AppName: appName,
		Port:    port,
	}
}
func (e *Executor) SetServer(srv *fasthttp.Server) {
	e.httpServer = srv
}

func (e *Executor) GetRegisterAddr() string {
	return fmt.Sprintf("http://%s:%d/", getIp(), e.Port)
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

func getIp() string {
	netInterfaces, err := net.Interfaces()
	if err != nil {
		panic(err)
	}

	for i := 0; i < len(netInterfaces); i++ {
		if (netInterfaces[i].Flags & net.FlagUp) != 0 {
			addrs, _ := netInterfaces[i].Addrs()

			for _, address := range addrs {
				if ipnet, ok := address.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
					if ipnet.IP.To4() != nil {
						return ipnet.IP.String()
					}
				}
			}
		}
	}
	panic("Unable to determine local IP address (non loopback). Exiting.")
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
