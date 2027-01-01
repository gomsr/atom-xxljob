package configx

import (
	"strings"
	"time"
)

const (
	// DefaultAdminAddr 默认 xxl-job admin 地址
	DefaultAdminAddr = "http://xxljob-admin-dev:8080/xxl-job-admin"
	// DefaultAppName 默认执行器名称
	DefaultAppName = "go-default-executor"
	// DefaultPort 默认执行器内嵌 HTTP 服务端口
	DefaultPort = 9998
	// DefaultTimeout 默认调用 admin 接口超时时间
	DefaultTimeout = 5 * time.Second
	// DefaultBeatTime 默认向 admin 心跳续约间隔
	DefaultBeatTime = 10 * time.Second
	// DefaultLogRetentionDays 默认执行器本地日志保留天数
	DefaultLogRetentionDays = 30
)

// ClientConfig 是 xxl-job 执行器配置，既用于 NewXxlClient/NewXxlClientOps，
// 也可直接嵌入 go-zero 服务配置（tag 统一为 kebab-case，配合 conf.UseEnv() 支持 ${ENV} 展开）。
type ClientConfig struct {
	// AdminAddr 调度中心地址列表（带 /xxl-job-admin 上下文路径）
	AdminAddr []string `mapstructure:"admin-addr" json:"admin-addr,optional" yaml:"admin-addr"`
	// AccessToken 与 admin 一致的通信令牌，请求头 XXL-JOB-ACCESS-TOKEN
	AccessToken string `mapstructure:"access-token" json:"access-token,optional" yaml:"access-token"`
	// AppName 执行器名称，需与 xxl-job admin「执行器管理」中的 App Name 一致
	AppName string `mapstructure:"app-name" json:"app-name,optional" yaml:"app-name"`
	// Port 执行器内嵌 HTTP 服务监听端口（admin 调度/回调使用）
	Port int `mapstructure:"port" json:"port,optional" yaml:"port"`
	// Timeout 调用 admin 接口超时时间
	Timeout time.Duration `mapstructure:"timeout" json:"timeout,optional" yaml:"timeout"`
	// BeatTime 向 admin 心跳续约间隔，需小于 30s
	BeatTime time.Duration `mapstructure:"beat-time" json:"beat-time,optional" yaml:"beat-time"`
	// LogLevel 日志级别
	LogLevel int `mapstructure:"log-level" json:"log-level,optional" yaml:"log-level"`
	// GlueEnabled 是否允许执行非 BEAN 的 GLUE 任务（对应 3.5.0 xxl.job.executor.glueenabled，默认 true）。
	// 关闭后 admin 下发的 GLUE 脚本/Groovy 任务会在 trigger 响应中直接失败，不落执行器。
	GlueEnabled *bool `mapstructure:"glue-enabled" json:"glue-enabled,optional" yaml:"glue-enabled"`
	// LogRetentionDays 执行器本地日志保留天数（对应 3.5.0 xxl.job.executor.log-retention-days，小于 3 不清理）。
	// nil 时使用默认值 30；显式配置 0 或负数可关闭清理。
	LogRetentionDays *int `mapstructure:"log-retention-days" json:"log-retention-days,optional" yaml:"log-retention-days"`
	// IgnoreDockerDefaultIP 自动探测本机 IP 时是否忽略 docker 默认网段（172.16.0.0/12）。
	// 容器同时挂 docker bridge（172.x）与 weave/overlay（10.x）两张网卡时，
	// 开启后会优先上报非 docker 网段的地址（如 weave 的 10.x）；全部命中时才兜底返回 172.x。
	// 默认 false，行为与原逻辑一致（返回遍历到的第一个非回环 IPv4）。
	IgnoreDockerDefaultIP bool `mapstructure:"ignore-docker-default-ip" json:"ignore-docker-default-ip,optional" yaml:"ignore-docker-default-ip"`
}

// WithDefaults 归一化配置并补齐默认值。
func (c ClientConfig) WithDefaults() ClientConfig {
	addrs := make([]string, 0, len(c.AdminAddr))
	for _, addr := range c.AdminAddr {
		addr = strings.TrimRight(strings.TrimSpace(addr), "/")
		if addr != "" {
			addrs = append(addrs, addr)
		}
	}
	if len(addrs) == 0 {
		addrs = []string{DefaultAdminAddr}
	}
	c.AdminAddr = addrs

	if c.AppName == "" {
		c.AppName = DefaultAppName
	}
	if c.Port <= 0 {
		c.Port = DefaultPort
	}
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}
	if c.BeatTime <= 0 {
		c.BeatTime = DefaultBeatTime
	}
	if c.GlueEnabled == nil {
		enabled := true
		c.GlueEnabled = &enabled
	}
	if c.LogRetentionDays == nil {
		days := DefaultLogRetentionDays
		c.LogRetentionDays = &days
	}
	return c
}
