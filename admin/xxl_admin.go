package admin

import (
	"github.com/gomsr/atom-xxljob/executor"
	"github.com/gomsr/atom-xxljob/transport"
	"log"
	"net/http"
	"sync"
	"time"
)

type XxlAdminServer struct {
	AccessToken map[string]string
	Timeout     time.Duration
	Addresses   sync.Map
	Registry    *transport.RegistryParam
	BeatTime    time.Duration
	executor    *executor.Executor

	callbackCh       chan *transport.HandleCallbackParam
	callbackStop     chan struct{}
	callbackWg       sync.WaitGroup
	callbackOnce     sync.Once
	stopCallbackOnce sync.Once
}

const (
	renewTimeWaring = 30 * time.Second
	requestTime     = 10
)

type Address struct {
	mu          sync.Mutex
	valid       int
	requestTime int64
}

func (a *Address) state() (valid int, requestTime int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.valid, a.requestTime
}

func (a *Address) set(valid int, requestTime int64) {
	a.mu.Lock()
	a.valid = valid
	a.requestTime = requestTime
	a.mu.Unlock()
}

func NewAdminServer(addresses []string, timeout, beatTime time.Duration, executor *executor.Executor) *XxlAdminServer {
	if len(addresses) == 0 {
		panic("xxl admin address is null")
	}

	if beatTime >= renewTimeWaring {
		log.Print("Waring! Risk of your executor can't be renewed")
	}

	s := &XxlAdminServer{
		Timeout:   timeout,
		BeatTime:  beatTime,
		executor:  executor,
		Addresses: sync.Map{},
	}

	for _, add := range addresses {
		address := &Address{
			requestTime: time.Now().Unix(),
		}
		s.Addresses.Store(add, address)
	}

	return s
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
	s.Registry = param

	// Initial registration failure must not kill the executor: admin may still be
	// starting up or temporarily unreachable. AutoRegisterJobGroup keeps retrying.
	if !s.requestAdminApi(s.registerExe, s.Registry) {
		log.Print("[xxl-job] initial register executor failed, will retry by heartbeat")
	}
}

func (s *XxlAdminServer) AutoRegisterJobGroup() {
	s.Registry.RegistryValue = s.executor.GetRegisterAddr()
	t := time.NewTicker(s.BeatTime)
	for {
		select {
		case <-t.C:
			res := s.requestAdminApi(s.registerExe, s.Registry)
			if !res {
				log.Print("register job executor failed")
			}
		}
	}
}

func (s *XxlAdminServer) RemoveRegisterExecutor() {
	log.Print("remove job executor register")
	s.requestAdminApi(s.removerRegister, s.Registry)
}

// 使用有效地址请求，没有有效地址遍历调用
func (s *XxlAdminServer) requestAdminApi(op func(string, interface{}) bool, param interface{}) bool {
	reqTime := time.Now().Unix()
	reqSuccess := false
	s.Addresses.Range(func(key, value interface{}) bool {
		k := key.(string)
		v := value.(*Address)
		valid, lastReq := v.state()
		if valid == 0 || valid == 1 { //admin地址没有请求过或者有效时直接使用该地址
			reqSuccess = op(k, param)
			if reqSuccess {
				if valid == 0 {
					s.setAddressValid(k, 1)
				}
				return false
			} else {
				s.setAddressValid(k, -1)
			}
		} else if reqTime-lastReq > requestTime { //地址无效且上次请求时间少于10秒内暂时跳过
			reqSuccess = op(k, param)
			if reqSuccess {
				s.setAddressValid(k, 1)
				return false
			} else {
				s.setAddressValid(k, -1)
			}
		}
		return true
	})

	if !reqSuccess { //遍历所有有效admin地址仍然没有有效请求时
		s.Addresses.Range(func(key, value interface{}) bool {
			k := key.(string)
			v := value.(*Address)
			reqSuccess = op(k, param)
			if reqSuccess {
				if valid, _ := v.state(); valid == 0 || valid == -1 {
					s.setAddressValid(k, 1)
				}
				return false
			} else {
				s.setAddressValid(k, -1)
			}
			return true
		})
	}
	return reqSuccess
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

func (s *XxlAdminServer) setAddressValid(address string, flag int) {
	add, ok := s.Addresses.Load(address)
	if ok {
		add.(*Address).set(flag, time.Now().Unix())
	}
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
