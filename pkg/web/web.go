package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cr4n5/HDU-KillCourse/config"
	"github.com/cr4n5/HDU-KillCourse/log"
	"github.com/iancoleman/orderedmap"
)

//go:embed main.html
var htmlFile embed.FS

var (
	webAuth *authenticator
	saveMu  sync.Mutex
)

// 将 OrderedMap 转化为二维数组列表
func orderedMapToArrayList(omap *orderedmap.OrderedMap) [][]string {
	if omap == nil {
		return nil
	}
	var result [][]string
	for _, key := range omap.Keys() {
		value, _ := omap.Get(key)
		if text, ok := value.(string); ok {
			result = append(result, []string{key, text})
		}
	}
	return result
}

// 将二维数组列表转化为 OrderedMap
func arrayListToOrderedMap(arrayList [][]string) *orderedmap.OrderedMap {
	omap := orderedmap.New()
	for _, item := range arrayList {
		if len(item) == 2 {
			omap.Set(item[0], item[1])
		} else {
			log.Error("二维数组列表中的项不是长度为2的数组，跳过: ", item)
		}
	}
	return omap
}

type WebConfig struct {
	CasLogin   config.CasLogin   `json:"cas_login"`
	NewjwLogin config.NewjwLogin `json:"newjw_login"`
	UserAgent  string            `json:"user_agent"`
	Cookies    config.Cookies    `json:"cookies"`
	Time       config.Time       `json:"time"`
	Course     [][]string        `json:"course"` // 使用二维数组列表来存储课程信息
	WaitCourse config.WaitCourse `json:"wait_course"`
	SmtpEmail  config.SmtpEmail  `json:"smtp_email"`
	StartTime  string            `json:"start_time"`
}

func StartWebServer() {
	// 仅监听本机回环地址，避免配置页面暴露到局域网。
	port := 6688
	var listener net.Listener
	for {
		var err error
		listener, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			break
		}
		port++
	}

	var err error
	webAuth, err = newAuthenticator()
	if err != nil {
		listener.Close()
		log.Error("Web服务器启动失败: ", err)
		return
	}

	mux := http.NewServeMux()

	// 提供 HTML 页面
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		// 终端输出的带令牌地址：校验后写入 HttpOnly Cookie 并跳转。
		if token := r.URL.Query().Get("token"); token != "" {
			if !webAuth.verify(token) {
				http.Error(w, "访问令牌无效", http.StatusUnauthorized)
				return
			}
			webAuth.setCookie(w, r)
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if !webAuth.authorized(r) {
			http.Error(w, "未授权：请使用终端输出的带 token 地址访问", http.StatusUnauthorized)
			return
		}
		data, err := htmlFile.ReadFile("main.html")
		if err != nil {
			http.Error(w, "无法加载页面", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(data)
	})

	// 获取配置
	mux.HandleFunc("/getConfig", authRequired(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "方法不允许", http.StatusMethodNotAllowed)
			return
		}
		cfg, err := config.LoadConfig()
		if err != nil {
			http.Error(w, "无法读取配置文件: "+err.Error(), http.StatusInternalServerError)
			return
		}

		webCfg := WebConfig{
			CasLogin:   cfg.CasLogin,
			NewjwLogin: cfg.NewjwLogin,
			UserAgent:  cfg.UserAgent,
			Cookies:    cfg.Cookies,
			Time:       cfg.Time,
			Course:     orderedMapToArrayList(cfg.Course),
			WaitCourse: cfg.WaitCourse,
			SmtpEmail:  cfg.SmtpEmail,
			StartTime:  cfg.StartTime,
		}
		// 不把密码、Cookie 等凭据回传给浏览器。
		webCfg.CasLogin.Password = ""
		webCfg.NewjwLogin.Password = ""
		webCfg.SmtpEmail.Password = ""
		webCfg.Cookies.JSESSIONID = ""
		webCfg.Cookies.Route = ""

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(webCfg)
	}))

	// 保存配置
	mux.HandleFunc("/saveConfig", authRequired(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "方法不允许", http.StatusMethodNotAllowed)
			return
		}
		if !csrfOK(r) {
			http.Error(w, "请求被拒绝（CSRF 校验失败）", http.StatusForbidden)
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var request WebConfig
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "无法解析配置: "+err.Error(), http.StatusBadRequest)
			return
		}

		// 串行化“读取-合并-保存”，避免并发保存互相覆盖。
		saveMu.Lock()
		defer saveMu.Unlock()

		current, err := config.LoadConfig()
		if err != nil {
			http.Error(w, "无法读取配置文件: "+err.Error(), http.StatusInternalServerError)
			return
		}
		applyWebConfig(current, &request)
		if err := current.Validate(); err != nil {
			http.Error(w, "配置验证失败: "+err.Error(), http.StatusBadRequest)
			return
		}
		if err := config.SaveConfig(current); err != nil {
			http.Error(w, "无法保存配置文件: "+err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("配置保存成功，请重启程序使配置生效"))
	}))

	fmt.Printf("\n[HDU-KillCourse] 配置页面: http://127.0.0.1:%d/?token=%s\n", port, webAuth.tokenString())
	log.Info("访问该地址编辑配置（需要访问令牌）: ", fmt.Sprintf("http://127.0.0.1:%d", port))

	srv := &http.Server{
		Handler:           securityHeaders(mux),
		ReadHeaderTimeout: 5 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	if err := srv.Serve(listener); err != nil {
		log.Error("Web服务器启动失败: ", err)
	}
}

func authRequired(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !webAuth.authorized(r) {
			http.Error(w, "未授权：请使用终端输出的带 token 地址访问", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func applyWebConfig(cfg *config.Config, request *WebConfig) {
	cfg.CasLogin.Username = strings.TrimSpace(request.CasLogin.Username)
	cfg.CasLogin.DingDingQrLoginEnabled = request.CasLogin.DingDingQrLoginEnabled
	cfg.CasLogin.Level = request.CasLogin.Level
	if request.CasLogin.Password != "" {
		cfg.CasLogin.Password = request.CasLogin.Password
	}

	cfg.NewjwLogin.Username = strings.TrimSpace(request.NewjwLogin.Username)
	cfg.NewjwLogin.Level = request.NewjwLogin.Level
	if request.NewjwLogin.Password != "" {
		cfg.NewjwLogin.Password = request.NewjwLogin.Password
	}

	cfg.UserAgent = strings.TrimSpace(request.UserAgent)
	cfg.Time = request.Time

	cfg.Cookies.Enabled = request.Cookies.Enabled
	if request.Cookies.JSESSIONID != "" {
		cfg.Cookies.JSESSIONID = request.Cookies.JSESSIONID
	}
	if request.Cookies.Route != "" {
		cfg.Cookies.Route = request.Cookies.Route
	}

	cfg.WaitCourse = request.WaitCourse
	cfg.StartTime = strings.TrimSpace(request.StartTime)

	cfg.SmtpEmail.Host = strings.TrimSpace(request.SmtpEmail.Host)
	cfg.SmtpEmail.Username = strings.TrimSpace(request.SmtpEmail.Username)
	cfg.SmtpEmail.To = strings.TrimSpace(request.SmtpEmail.To)
	cfg.SmtpEmail.Enabled = request.SmtpEmail.Enabled
	if request.SmtpEmail.Password != "" {
		cfg.SmtpEmail.Password = request.SmtpEmail.Password
	}

	cfg.Course = arrayListToOrderedMap(request.Course)
}
