package configx

import (
	"strings"
	"time"
)

const (
	// DefaultXxlJobAdminAddr 默认 xxl-job admin 地址
	DefaultXxlJobAdminAddr = "http://xxljob-admin-dev:8080/xxl-job-admin"
	// DefaultXxlJobPort 默认执行器内嵌 HTTP 服务端口
	DefaultXxlJobPort = 9998
	// DefaultXxlJobTimeout 默认调用 admin 接口超时时间
	DefaultXxlJobTimeout = 5 * time.Second
	// DefaultXxlJobBeatTime 默认向 admin 心跳续约间隔
	DefaultXxlJobBeatTime = 10 * time.Second
)

// XxlJobConfig 是可直接嵌入 go-zero 服务配置的 xxl-job 执行器配置。
// json tag 与 YAML 字段同名，配合 conf.UseEnv() 支持 ${ENV} 展开。
type XxlJobConfig struct {
	// AppName 执行器名称，需与 xxl-job admin「执行器管理」中的 AppName 一致
	AppName string `json:"AppName"`
	// Port 执行器内嵌 HTTP 服务监听端口（admin 调度/回调使用）
	Port int `json:"Port"`
	// AdminAddr 调度中心地址列表（带 /xxl-job-admin 上下文路径）
	AdminAddr []string `json:"AdminAddr"`
	// AccessToken 与 admin 一致的通信令牌，请求头 XXL-JOB-ACCESS-TOKEN
	AccessToken string `json:"AccessToken"`
	// Timeout 调用 admin 接口超时时间
	Timeout time.Duration `json:"Timeout"`
	// BeatTime 向 admin 心跳续约间隔，需小于 30s
	BeatTime time.Duration `json:"BeatTime"`
}

// ToClientConfig 归一化配置并补齐默认值。
func (c XxlJobConfig) ToClientConfig() ClientConfig {
	addrs := make([]string, 0, len(c.AdminAddr))
	for _, addr := range c.AdminAddr {
		addr = strings.TrimRight(strings.TrimSpace(addr), "/")
		if addr != "" {
			addrs = append(addrs, addr)
		}
	}
	if len(addrs) == 0 {
		addrs = []string{DefaultXxlJobAdminAddr}
	}

	appName := c.AppName
	if appName == "" {
		appName = defaultAppName
	}
	port := c.Port
	if port <= 0 {
		port = DefaultXxlJobPort
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultXxlJobTimeout
	}
	beatTime := c.BeatTime
	if beatTime <= 0 {
		beatTime = DefaultXxlJobBeatTime
	}

	return ClientConfig{
		AdminAddr:   addrs,
		AccessToken: c.AccessToken,
		AppName:     appName,
		Port:        port,
		Timeout:     timeout,
		BeatTime:    beatTime,
	}
}
