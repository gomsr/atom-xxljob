package admin

import (
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gomsr/atom-xxljob/executor"
	"github.com/gomsr/atom-xxljob/transport"
)

type XxlAdminServer struct {
	AccessToken map[string]string
	Timeout     time.Duration
	Registry    *transport.RegistryParam
	BeatTime    time.Duration
	addresses   []string
	executor    *executor.Executor

	registryMu      sync.Mutex
	registryStarted bool
	registryStopped bool
	registryClosed  bool
	registryStop    chan struct{}
	registryWg      sync.WaitGroup

	callbackMu      sync.RWMutex
	callbackCh      chan *transport.HandleCallbackParam
	callbackStop    chan struct{}
	callbackStopped bool
	callbackWg      sync.WaitGroup
	callbackOnce    sync.Once
}

const renewTimeWaring = 30 * time.Second

func NewAdminServer(addresses []string, timeout, beatTime time.Duration, executor *executor.Executor) *XxlAdminServer {
	if len(addresses) == 0 {
		panic("xxl admin address is null")
	}

	if beatTime >= renewTimeWaring {
		log.Print("Waring! Risk of your executor can't be renewed")
	}

	return &XxlAdminServer{
		Timeout:      timeout,
		BeatTime:     beatTime,
		executor:     executor,
		addresses:    append([]string(nil), addresses...),
		registryStop: make(chan struct{}),
	}
}

func (s *XxlAdminServer) RegisterExecutor() {
	if s.executor.AppName == "" {
		panic("appName is executor name, it can't be null")
	}

	param := &transport.RegistryParam{
		RegistryGroup: "EXECUTOR",
		RegistryKey:   s.executor.AppName,
		RegistryValue: s.executor.GetRegisterAddr(),
	}
	s.registryMu.Lock()
	s.Registry = param
	s.registryMu.Unlock()

	// Initial registration failure must not kill the executor: admin may still be
	// starting up or temporarily unreachable. AutoRegisterJobGroup keeps retrying.
	if !s.requestAdminApi(s.registerExe, param) {
		log.Print("[xxl-job] initial register executor failed, will retry by heartbeat")
	}
}

func (s *XxlAdminServer) registryParam() *transport.RegistryParam {
	s.registryMu.Lock()
	defer s.registryMu.Unlock()
	if s.Registry == nil {
		return nil
	}
	cp := *s.Registry
	return &cp
}

// AutoRegisterJobGroup 启动心跳续约 goroutine（重复调用只启动一次，StopRegistry/Remove 后不再重启）。
func (s *XxlAdminServer) AutoRegisterJobGroup() {
	s.registryMu.Lock()
	if s.registryStopped || s.registryStarted {
		s.registryMu.Unlock()
		return
	}
	s.registryStarted = true
	s.registryWg.Add(1)
	s.registryMu.Unlock()
	go s.registryLoop()
}

func (s *XxlAdminServer) registryLoop() {
	defer s.registryWg.Done()
	ticker := time.NewTicker(s.BeatTime)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			param := s.registryParam()
			if param != nil && !s.requestAdminApi(s.registerExe, param) {
				log.Print("register job executor failed")
			}
		case <-s.registryStop:
			return
		}
	}
}

// StopRegistry 停止心跳续约 goroutine，之后不会再重新注册（对齐 Java ExecutorRegistryThreadHelper.stop）。
func (s *XxlAdminServer) StopRegistry() {
	s.registryMu.Lock()
	s.registryStopped = true
	if s.registryStarted && !s.registryClosed {
		s.registryClosed = true
		close(s.registryStop)
	}
	s.registryMu.Unlock()
	s.registryWg.Wait()
}

func (s *XxlAdminServer) RemoveRegisterExecutor() {
	log.Print("remove job executor register")
	s.StopRegistry()
	if param := s.registryParam(); param != nil {
		s.requestAdminApi(s.removerRegister, param)
	}
}

// 依次尝试所有 admin 地址，任一成功即返回（对齐 Java AdminBiz 列表遍历）
func (s *XxlAdminServer) requestAdminApi(op func(string, interface{}) bool, param interface{}) bool {
	for _, addr := range s.addresses {
		if op(addr, param) {
			return true
		}
	}
	return false
}

func isSuccessResp(address string, resMap map[string]interface{}, err error) bool {
	if err != nil {
		log.Printf("[xxl-job] admin request failed, addr=%s err=%v", address, err)
		return false
	}
	code, ok := resMap["code"].(float64)
	if !ok || code != http.StatusOK {
		log.Printf("[xxl-job] admin request returned error, addr=%s resp=%v", address, resMap)
		return false
	}
	return true
}

func (s *XxlAdminServer) registerExe(address string, param interface{}) bool {
	resMap, err := RegisterJobExecutor(address, s.AccessToken, s.Appname(), param.(*transport.RegistryParam), s.Timeout)
	return isSuccessResp(address, resMap, err)
}

func (s *XxlAdminServer) removerRegister(address string, param interface{}) bool {
	resMap, err := RemoveJobExecutor(address, s.AccessToken, s.Appname(), param.(*transport.RegistryParam), s.Timeout)
	return isSuccessResp(address, resMap, err)
}

func (s *XxlAdminServer) apiCallback(address string, param interface{}) bool {
	resMap, err := ApiCallback(address, s.AccessToken, s.Appname(), param.([]*transport.HandleCallbackParam), s.Timeout)
	return isSuccessResp(address, resMap, err)
}

// Appname returns the configured executor appname (XXL-JOB-APPNAME header).
func (s *XxlAdminServer) Appname() string { return s.executor.AppName }

func (s *XxlAdminServer) GetToken() string {
	if len(s.AccessToken) > 0 {
		for _, v := range s.AccessToken {
			return v
		}
	}
	return ""
}
