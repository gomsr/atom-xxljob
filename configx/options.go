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
