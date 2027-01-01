package configx

import "time"

type Option func(*ClientConfig)

func NewClientOptions(opts ...Option) ClientConfig {
	options := ClientConfig{
		AdminAddr:   []string{DefaultAdminAddr},
		AccessToken: "",
		AppName:     DefaultAppName,
		Port:        DefaultPort,
		Timeout:     DefaultTimeout,
		BeatTime:    DefaultBeatTime,
	}
	retention := DefaultLogRetentionDays
	options.LogRetentionDays = &retention
	for _, o := range opts {
		o(&options)
	}
	return options
}

// WithAdminAddress xxl admin address
func WithAdminAddress(addrs ...string) Option {
	return func(o *ClientConfig) {
		o.AdminAddr = addrs
	}
}

// WithAccessToken xxl admin accessToke
func WithAccessToken(token string) Option {
	return func(o *ClientConfig) {
		o.AccessToken = token
	}
}

// WithAppName app name
func WithAppName(appName string) Option {
	return func(o *ClientConfig) {
		o.AppName = appName
	}
}

// WithClientPort xxl client port
func WithClientPort(port int) Option {
	return func(o *ClientConfig) {
		o.Port = port
	}
}

// WithAdminTimeout xxl admin request timeout
func WithAdminTimeout(timeout time.Duration) Option {
	return func(o *ClientConfig) {
		o.Timeout = timeout
	}
}

// WithBeatTime xxl admin renew time
func WithBeatTime(beatTime time.Duration) Option {
	return func(o *ClientConfig) {
		o.BeatTime = beatTime
	}
}

func WithLogLevel(level int) Option {
	return func(o *ClientConfig) {
		o.LogLevel = level
	}
}

// WithGlueEnabled 是否允许执行非 BEAN 的 GLUE 任务（默认 true，安全场景可关闭）
func WithGlueEnabled(enabled bool) Option {
	return func(o *ClientConfig) {
		o.GlueEnabled = &enabled
	}
}

// WithLogRetentionDays 执行器本地日志保留天数（小于 3 不清理，传 0 可关闭）
func WithLogRetentionDays(days int) Option {
	return func(o *ClientConfig) {
		o.LogRetentionDays = &days
	}
}

// WithIgnoreDockerDefaultIP 自动探测本机 IP 时是否忽略 docker 默认网段（172.16.0.0/12）
func WithIgnoreDockerDefaultIP(ignore bool) Option {
	return func(o *ClientConfig) {
		o.IgnoreDockerDefaultIP = ignore
	}
}
