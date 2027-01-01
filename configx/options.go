package configx

import "time"

type Option func(*ClientConfig)

func NewClientOptions(opts ...Option) ClientConfig {
	options := ClientConfig{
		AdminAddr:        []string{DefaultAdminAddr},
		AccessToken:      "",
		AppName:          DefaultAppName,
		Port:             DefaultPort,
		Timeout:          DefaultTimeout,
		BeatTime:         DefaultBeatTime,
		LogRetentionDays: DefaultLogRetentionDays,
		GlueEnabled:      DefaultGlueEnabled,
		IgnoreDockerIP:   DefaultIgnoreDockerIP,
	}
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

// WithGlueEnabled 是否允许执行非 BEAN 的 GLUE 任务（默认 false，需显式开启）
func WithGlueEnabled(enabled bool) Option {
	return func(o *ClientConfig) {
		o.GlueEnabled = enabled
	}
}

// WithLogRetentionDays 执行器本地日志保留天数（0 使用默认 30，负数表示永不清理，正数按配置天数清理）
func WithLogRetentionDays(days int) Option {
	return func(o *ClientConfig) {
		o.LogRetentionDays = days
	}
}

// WithIgnoreDockerIP 自动探测本机 IP 时是否忽略 docker 网段（172.*）
func WithIgnoreDockerIP(ignore bool) Option {
	return func(o *ClientConfig) {
		o.IgnoreDockerIP = ignore
	}
}
