package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookie = "kcgc_session"
	sessionTTL    = 12 * time.Hour
)

const usage = `kubeconfig-generates-console — kubeconfig 生成控制台

用法:
  %s [flags]

Flags:
`

const usageExtra = `
运行后访问 http://<addr>/ 使用 admin 用户登录（密码在 config.yaml 中配置）。

传递给脚本的环境变量:
  KUBECONFIG            目标集群的 kubeconfig 文件路径
  ClusterID             集群在 config.yaml 中的 cluster_id
  TYPE                  kubeconfig 类型: "token" 或 "cert"
  ValidTime             有效天数；无期限限制时为空
  Cluster               集群名称
  Level                 权限级别: "cluster" 或 "namespace"
  Namespace             namespace 级别权限时的命名空间
  TaskUUID              本次创建的唯一 ID
  CustomClusterRole     自定义集群级别权限文件路径（可能为空）
  CustomNamespacedRole  自定义 namespace 级别权限文件路径（可能为空）
  ServiceAccount        自定义 serviceAccount 名称（可能为空）
  KubeconfigOutput      脚本输出 kubeconfig 的目标文件路径
  Privatekey            私钥文件路径（cert 类型时可能不为空）
  sshUser               SSH 用户（cert + 密码认证时）
  sshPass               SSH 密码（cert + 密码认证时）

  此外 config.yaml 中 scripts.vars 配置的变量也会注入（同名覆盖上述）。
`

// AppConfig 运行时配置。
type AppConfig struct {
	ConfigPath    string
	DataDir       string
	Addr          string
	DBPath        string
	CustomRoleDir string
	KubeconfigDir string
	PrivateKeyDir string
}

func (a *AppConfig) resolvePaths() {
	if a.DBPath == "" {
		a.DBPath = filepath.Join(a.DataDir, "history.db")
	}
	if a.CustomRoleDir == "" {
		a.CustomRoleDir = filepath.Join(a.DataDir, "customroles")
	}
	if a.KubeconfigDir == "" {
		a.KubeconfigDir = filepath.Join(a.DataDir, "kubeconfigs")
	}
	if a.PrivateKeyDir == "" {
		a.PrivateKeyDir = filepath.Join(a.DataDir, "privatekeys")
	}
}

// Server 持有所有运行时依赖。
type Server struct {
	cfg    *Config
	db     *DB
	appCfg *AppConfig

	mu       sync.Mutex
	sessions map[string]time.Time
	tmpl     *template.Template
}

func main() {
	prog := filepath.Base(os.Args[0])

	appCfg := &AppConfig{}

	fs := flag.NewFlagSet(prog, flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, usage, prog)
		fs.PrintDefaults()
		fmt.Fprint(os.Stderr, usageExtra)
	}
	fs.StringVar(&appCfg.ConfigPath, "config", "config.yaml",
		"配置文件路径 (yaml)")
	fs.StringVar(&appCfg.DataDir, "data-dir", "data",
		"数据目录，其下存放 history.db、customroles/、kubeconfigs/、privatekeys/")
	fs.StringVar(&appCfg.Addr, "addr", ":8080",
		"HTTP 监听地址")
	_ = fs.Parse(os.Args[1:])

	appCfg.resolvePaths()

	cfg, err := LoadConfig(appCfg.ConfigPath)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	if len(cfg.Users) == 0 {
		log.Fatalf("config.yaml 中未配置任何用户")
	}

	// 确保私钥目录存在
	if err := os.MkdirAll(appCfg.PrivateKeyDir, 0o700); err != nil {
		log.Fatalf("创建私钥目录失败: %v", err)
	}

	db, err := OpenDB(appCfg.DBPath)
	if err != nil {
		log.Fatalf("初始化数据库失败: %v", err)
	}
	defer db.db.Close()

	// 清理上次运行残留的未完成占位记录
	if n, err := db.PurgeStaleReservations(); err == nil && n > 0 {
		log.Printf("清理了 %d 条未完成的残留记录", n)
	}

	srv := &Server{
		cfg:      cfg,
		db:       db,
		appCfg:   appCfg,
		sessions: make(map[string]time.Time),
	}
	srv.loadTemplates()

	mux := http.NewServeMux()
	mux.HandleFunc("/", srv.requireAuth(srv.handleIndex))
	mux.HandleFunc("/login", srv.handleLogin)
	mux.HandleFunc("/logout", srv.handleLogout)
	mux.HandleFunc("/generate", srv.requireAuth(srv.handleGenerate))
	mux.HandleFunc("/generate/create", srv.requireAuth(srv.handleCreate))
	mux.HandleFunc("/history", srv.requireAuth(srv.handleHistory))
	mux.HandleFunc("/history/view", srv.requireAuth(srv.handleHistoryView))
	mux.HandleFunc("/history/delete", srv.requireAuth(srv.handleHistoryDelete))
	mux.HandleFunc("/history/renew", srv.requireAuth(srv.handleHistoryRenew))
	// 私钥管理 API
	mux.HandleFunc("/api/privatekeys", srv.requireAuth(srv.handlePrivateKeys))
	mux.HandleFunc("/api/privatekeys/upload", srv.requireAuth(srv.handlePrivateKeyUpload))

	mux.Handle("/static/", http.StripPrefix("/static/",
		http.FileServer(http.Dir("static"))))

	log.Printf("配置文件=%s 数据目录=%s 监听=%s", appCfg.ConfigPath, appCfg.DataDir, appCfg.Addr)
	if err := http.ListenAndServe(appCfg.Addr, mux); err != nil {
		log.Fatalf("服务退出: %v", err)
	}
}

// ---------- 模板 ----------

func (s *Server) loadTemplates() {
	funcMap := template.FuncMap{
		"endDisplay": func(end string) string {
			if end == "" {
				return "∞"
			}
			return end
		},
	}
	t, err := template.New("").Funcs(funcMap).ParseGlob("templates/*.html")
	if err != nil {
		log.Fatalf("解析模板失败: %v", err)
	}
	s.tmpl = t
}

// ---------- 会话 ----------

func (s *Server) newSession(username string) string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	token := hex.EncodeToString(b)
	s.mu.Lock()
	s.sessions[token] = time.Now().Add(sessionTTL)
	s.mu.Unlock()
	return token
}

func (s *Server) validSession(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.sessions[token]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(s.sessions, token)
		return false
	}
	return true
}

func (s *Server) dropSession(token string) {
	s.mu.Lock()
	delete(s.sessions, token)
	s.mu.Unlock()
}

func (s *Server) requireAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil || !s.validSession(c.Value) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		h(w, r)
	}
}

// ---------- 处理器 ----------

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	s.render(w, "index.html", map[string]any{"Active": "home"})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		s.render(w, "login.html", map[string]any{"Error": ""})
		return
	}
	r.ParseForm()
	name := strings.TrimSpace(r.FormValue("username"))
	pass := r.FormValue("password")
	user := s.cfg.FindUser(name)
	if user == nil || subtle.ConstantTimeCompare([]byte(user.Password), []byte(pass)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, "login.html", map[string]any{"Error": "用户名或密码错误"})
		return
	}
	token := s.newSession(user.Name)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		MaxAge:   int(sessionTTL.Seconds()),
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.dropSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) handleGenerate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "方法不允许", http.StatusMethodNotAllowed)
		return
	}
	defaultScript := ""
	if len(s.cfg.Scripts) == 1 {
		defaultScript = s.cfg.Scripts[0].Name
	}
	for _, sc := range s.cfg.Scripts {
		if sc.Name == "default" {
			defaultScript = "default"
			break
		}
	}
	s.render(w, "generate.html", map[string]any{
		"Active":        "generate",
		"Clusters":      s.cfg.Clusters,
		"Scripts":       s.cfg.Scripts,
		"DefaultScript": defaultScript,
	})
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "方法不允许", http.StatusMethodNotAllowed)
		return
	}
	contentType := r.Header.Get("Content-Type")
	if strings.HasPrefix(contentType, "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			log.Printf("解析multipart表单失败: %v", err)
			s.jsonError(w, http.StatusBadRequest, "解析表单失败")
			return
		}
	} else {
		if err := r.ParseForm(); err != nil {
			log.Printf("解析表单失败: %v", err)
			s.jsonError(w, http.StatusBadRequest, "解析表单失败")
			return
		}
	}
	pv := func(key string) string {
		var vals []string
		if r.MultipartForm != nil {
			vals = r.MultipartForm.Value[key]
		}
		if vals == nil {
			vals = r.PostForm[key]
		}
		if vals == nil {
			vals = r.Form[key]
		}
		if len(vals) > 0 {
			return vals[0]
		}
		return ""
	}

	cluster := strings.TrimSpace(pv("cluster"))
	scriptName := strings.TrimSpace(pv("script"))
	typ := strings.TrimSpace(pv("type"))
	if typ == "" {
		typ = "token"
	}
	level := strings.TrimSpace(pv("level"))
	if level == "" {
		level = "cluster"
	}
	namespace := strings.TrimSpace(pv("namespace"))
	mode := pv("validMode")
	days := pv("validDays")
	validDays := ParseValidDays(mode, days)
	applicant := strings.TrimSpace(pv("applicant"))
	purpose := strings.TrimSpace(pv("purpose"))
	customClusterRole := strings.TrimSpace(pv("customClusterRole"))
	customNamespacedRole := strings.TrimSpace(pv("customNamespacedRole"))
	serviceAccount := strings.TrimSpace(pv("serviceAccount"))
	sshMethod := strings.TrimSpace(pv("sshMethod"))
	sshUser := strings.TrimSpace(pv("sshUser"))
	sshPass := pv("sshPass")
	privatekey := strings.TrimSpace(pv("privatekey"))

	if cluster == "" {
		s.jsonError(w, http.StatusBadRequest, "请选择集群")
		return
	}
	if scriptName == "" {
		s.jsonError(w, http.StatusBadRequest, "请选择脚本")
		return
	}
	if applicant == "" || purpose == "" {
		s.jsonError(w, http.StatusBadRequest, "申请人和用途必填")
		return
	}
	if level == "namespace" && namespace == "" {
		s.jsonError(w, http.StatusBadRequest, "namespace 级别需指定命名空间")
		return
	}

	result, err := s.cfg.Generate(GenRequest{
		Cluster:              cluster,
		ScriptName:           scriptName,
		Type:                 typ,
		Level:                level,
		Namespace:            namespace,
		ValidDays:            validDays,
		CustomClusterRole:    customClusterRole,
		CustomNamespacedRole: customNamespacedRole,
		ServiceAccount:       serviceAccount,
		SSHMethod:            sshMethod,
		SSHAuthUser:          sshUser,
		SSHAuthPass:          sshPass,
		Privatekey:           privatekey,
		CustomRoleDir:        s.appCfg.CustomRoleDir,
		KubeconfigDir:        s.appCfg.KubeconfigDir,
	}, s.db)
	if err != nil {
		log.Printf("生成 kubeconfig 失败: %v", err)
		s.jsonError(w, http.StatusInternalServerError, "生成失败: "+err.Error())
		return
	}

	createTime := NowStr()
	endTime := EndTimeStr(validDays)
	rec := Record{
		ID:                       result.ID,
		Applicant:                applicant,
		Purpose:                  purpose,
		Cluster:                  cluster,
		Type:                     typ,
		Level:                    level,
		Namespace:                namespace,
		ValidDays:                validDays,
		CreateTime:               createTime,
		EndTime:                  endTime,
		KubeconfigPath:           result.KubeconfigPath,
		CustomClusterRolePath:    result.CustomClusterRolePath,
		CustomNamespacedRolePath: result.CustomNamespacedRolePath,
		ServiceAccount:           serviceAccount,
		SSHAuthUser:              sshUser,
		SSHAuthPass:              sshPass,
		Privatekey:               privatekey,
	}
	if err := s.db.FinalizeRecord(rec); err != nil {
		log.Printf("写入历史记录失败: %v", err)
		s.jsonError(w, http.StatusInternalServerError, "记录保存失败: "+err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"ok":    true,
		"id":    result.ID,
		"end":   endTime,
		"ctime": createTime,
	})
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	recs, err := s.db.ListRecords()
	if err != nil {
		http.Error(w, "查询历史记录失败: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.render(w, "history.html", map[string]any{
		"Active":   "history",
		"Records":  recs,
		"HasRenew": s.cfg.Renew != nil && s.cfg.Renew.Path != "",
	})
}

func (s *Server) handleHistoryView(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		http.Error(w, "缺少 id", http.StatusBadRequest)
		return
	}
	rec, err := s.db.GetRecord(id)
	if err != nil {
		http.Error(w, "记录不存在", http.StatusNotFound)
		return
	}
	content, _ := rec.KubeconfigContent()
	s.render(w, "view.html", map[string]any{
		"Active":         "history",
		"Record":         rec,
		"KubeconfigText": content,
	})
}

func (s *Server) handleHistoryDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "方法不允许", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(r.FormValue("id"))
	if id == "" {
		s.jsonError(w, http.StatusBadRequest, "缺少 id")
		return
	}

	// 先查出记录以执行 delete 脚本
	rec, err := s.db.GetRecord(id)
	if err == nil {
		cluster := s.cfg.FindCluster(rec.Cluster)
		if cluster != nil {
			if err := s.cfg.RunDelete(*rec, *cluster); err != nil {
				log.Printf("delete 脚本执行失败 (不阻断删除): %v", err)
			}
		}
	}

	if err := s.db.DeleteRecord(id); err != nil {
		log.Printf("删除记录失败: %v", err)
		s.jsonError(w, http.StatusInternalServerError, "删除失败: "+err.Error())
		return
	}
	log.Printf("已删除记录 %s 及关联文件", id)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *Server) handleHistoryRenew(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "方法不允许", http.StatusMethodNotAllowed)
		return
	}
	r.ParseForm()
	id := strings.TrimSpace(r.FormValue("id"))
	if id == "" {
		s.jsonError(w, http.StatusBadRequest, "缺少 id")
		return
	}
	if s.cfg.Renew == nil || s.cfg.Renew.Path == "" {
		s.jsonError(w, http.StatusBadRequest, "config.yaml 中未配置 renew")
		return
	}

	rec, err := s.db.GetRecord(id)
	if err != nil {
		s.jsonError(w, http.StatusNotFound, "记录不存在")
		return
	}
	cluster := s.cfg.FindCluster(rec.Cluster)
	if cluster == nil {
		s.jsonError(w, http.StatusBadRequest, "记录关联的集群 "+rec.Cluster+" 在 config.yaml 中不存在")
		return
	}

	validDays := strings.TrimSpace(r.FormValue("validDays"))
	mode := r.FormValue("validMode")
	if validDays == "" && mode != "" {
		validDays = ParseValidDays(mode, validDays)
	}
	if validDays == "" {
		validDays = rec.ValidDays
	}

	if err := s.cfg.RunRenew(*rec, *cluster); err != nil {
		log.Printf("续期失败: %v", err)
		s.jsonError(w, http.StatusInternalServerError, "续期失败: "+err.Error())
		return
	}

	createTime := NowStr()
	endTime := EndTimeStr(validDays)

	if err := s.db.UpdateRecordAfterRenew(id, validDays, endTime, createTime); err != nil {
		log.Printf("更新记录失败: %v", err)
		s.jsonError(w, http.StatusInternalServerError, "更新记录失败: "+err.Error())
		return
	}
	log.Printf("已续期记录 %s", id)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"ok":    true,
		"end":   endTime,
		"ctime": createTime,
	})
}

// ---------- 私钥管理 ----------

func (s *Server) handlePrivateKeys(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir(s.appCfg.PrivateKeyDir)
	if err != nil {
		s.jsonError(w, http.StatusInternalServerError, "读取私钥目录失败")
		return
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"keys": names})
}

func (s *Server) handlePrivateKeyUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "方法不允许", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		s.jsonError(w, http.StatusBadRequest, "解析上传表单失败")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		s.jsonError(w, http.StatusBadRequest, "未收到文件")
		return
	}
	defer file.Close()

	// 安全检查：不允许路径穿越
	safeName := filepath.Base(header.Filename)
	if safeName == "." || safeName == ".." || safeName == "" {
		s.jsonError(w, http.StatusBadRequest, "无效文件名")
		return
	}

	destPath := filepath.Join(s.appCfg.PrivateKeyDir, safeName)
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		s.jsonError(w, http.StatusInternalServerError, "创建文件失败: "+err.Error())
		return
	}
	defer f.Close()
	if _, err := io.Copy(f, file); err != nil {
		s.jsonError(w, http.StatusInternalServerError, "写入文件失败: "+err.Error())
		return
	}
	log.Printf("私钥已上传: %s", safeName)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "name": safeName})
}

// ---------- 辅助 ----------

func (s *Server) render(w http.ResponseWriter, name string, data map[string]any) {
	t := s.tmpl.Lookup(name)
	if t == nil {
		http.Error(w, "模板不存在: "+name, http.StatusInternalServerError)
		return
	}
	if data == nil {
		data = map[string]any{}
	}
	if err := t.Execute(w, data); err != nil {
		log.Printf("渲染模板 %s 失败: %v", name, err)
	}
}

func (s *Server) jsonError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
}
