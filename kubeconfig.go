package main

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

const idAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

// GenRequest 生成 kubeconfig 的请求参数。
type GenRequest struct {
	Cluster              string // 集群名称
	ScriptName           string // 脚本名称
	Type                 string // token / cert
	Level                string // namespace / cluster
	Namespace            string // namespace 级别时的命名空间
	ValidDays            string // 有效天数；无限期为空
	CustomClusterRole    string // 自定义集群级别权限 yaml 内容
	CustomNamespacedRole string // 自定义 namespace 级别权限 yaml 内容
	ServiceAccount       string // 自定义 serviceAccount 名称
	SSHMethod            string // SSH 认证方式: "key" / "password"
	SSHAuthUser          string // SSH 用户（账号密码模式时使用）
	SSHAuthPass          string // SSH 密码（账号密码模式时使用）
	Privatekey           string // 私钥文件路径（私钥模式时使用）
	CustomRoleDir        string // 自定义权限文件保存目录
	KubeconfigDir        string // 生成的 kubeconfig 文件保存目录
}

// GenResult 生成结果。
type GenResult struct {
	ID                       string // 随机 ID
	KubeconfigPath           string // 保存到文件系统的路径
	CustomClusterRolePath    string // 自定义集群级别权限文件路径
	CustomNamespacedRolePath string // 自定义 namespace 级别权限文件路径
}

// Generate 调用脚本生成 kubeconfig。脚本通过 KubeconfigOutput 环境变量获知输出文件路径。
func (cfg *Config) Generate(req GenRequest, db *DB) (*GenResult, error) {
	cluster := cfg.FindCluster(req.Cluster)
	if cluster == nil {
		return nil, fmt.Errorf("未找到集群: %s", req.Cluster)
	}
	script := cfg.FindScript(req.ScriptName)
	if script == nil {
		return nil, fmt.Errorf("未找到脚本: %s", req.ScriptName)
	}

	id := db.ReserveID()

	// 若后续任一步骤失败，清理占位行避免残留。
	var ok bool
	defer func() {
		if !ok {
			_ = db.DeleteOrphan(id)
		}
	}()

	clusterRoleFile, err := SaveCustomRole(req.CustomRoleDir, id, cluster.ClusterID, "cluster", req.CustomClusterRole)
	if err != nil {
		return nil, err
	}
	nsRoleFile, err := SaveCustomRole(req.CustomRoleDir, id, cluster.ClusterID, "namespaced", req.CustomNamespacedRole)
	if err != nil {
		return nil, err
	}

	// kubeconfig 输出文件路径
	if err := os.MkdirAll(req.KubeconfigDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建 kubeconfig 目录失败: %w", err)
	}
	kcPath := filepath.Join(req.KubeconfigDir, fmt.Sprintf("%s_%s.kubeconfig", id, cluster.ClusterID))

	env := map[string]string{
		"KUBECONFIG":           cluster.Kubeconfig,
		"ClusterID":            cluster.ClusterID,
		"TYPE":                 req.Type,
		"ValidTime":            req.ValidDays,
		"Cluster":              req.Cluster,
		"Namespace":            req.Namespace,
		"Level":                req.Level,
		"TaskUUID":             id,
		"CustomClusterRole":    clusterRoleFile,
		"CustomNamespacedRole": nsRoleFile,
		"ServiceAccount":       req.ServiceAccount,
		"KubeconfigOutput":     kcPath,
		"sshUser":              req.SSHAuthUser,
		"sshPass":              req.SSHAuthPass,
		"Privatekey":           req.Privatekey,
	}
	for _, v := range script.Vars {
		env[v.Name] = v.Value
	}

	cmdEnv := buildEnv(env)
	cmd := exec.Command("bash", script.Path)
	cmd.Env = cmdEnv
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("脚本执行失败: %w\nstderr: %s", err, stderr.String())
	}

	ok = true
	return &GenResult{
		ID:                       id,
		KubeconfigPath:           kcPath,
		CustomClusterRolePath:    clusterRoleFile,
		CustomNamespacedRolePath: nsRoleFile,
	}, nil
}

// envFromRecord 从记录+集群构建公共环境变量，供 renew / delete 脚本使用。
func envFromRecord(rec Record, cluster Cluster) map[string]string {
	return map[string]string{
		"KUBECONFIG":           cluster.Kubeconfig,
		"ClusterID":            cluster.ClusterID,
		"Cluster":              rec.Cluster,
		"TYPE":                 rec.Type,
		"Level":                rec.Level,
		"Namespace":            rec.Namespace,
		"TaskUUID":             rec.ID,
		"ValidTime":            rec.ValidDays,
		"CustomClusterRole":    rec.CustomClusterRolePath,
		"CustomNamespacedRole": rec.CustomNamespacedRolePath,
		"ServiceAccount":       rec.ServiceAccount,
		"KubeconfigOutput":     rec.KubeconfigPath,
		"sshUser":              rec.SSHAuthUser,
		"sshPass":              rec.SSHAuthPass,
		"Privatekey":           rec.Privatekey,
	}
}

// RunRenew 执行 config.yaml 中 renew 配置的脚本。
func (cfg *Config) RunRenew(rec Record, cluster Cluster) error {
	if cfg.Renew == nil || cfg.Renew.Path == "" {
		return fmt.Errorf("config.yaml 中未配置 renew.path")
	}
	env := envFromRecord(rec, cluster)
	for _, v := range cfg.Renew.Vars {
		env[v.Name] = v.Value
	}

	cmdEnv := buildEnv(env)
	cmd := exec.Command("bash", cfg.Renew.Path)
	cmd.Env = cmdEnv
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("续期脚本执行失败: %w\nstderr: %s", err, stderr.String())
	}
	return nil
}

// RunDelete 执行 config.yaml 中 delete 配置的清理脚本。
func (cfg *Config) RunDelete(rec Record, cluster Cluster) error {
	if cfg.Delete == nil || cfg.Delete.Path == "" {
		return nil
	}
	env := envFromRecord(rec, cluster)
	for _, v := range cfg.Delete.Vars {
		env[v.Name] = v.Value
	}

	cmdEnv := buildEnv(env)
	cmd := exec.Command("bash", cfg.Delete.Path)
	cmd.Env = cmdEnv
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("删除脚本执行失败: %w\nstderr: %s", err, stderr.String())
	}
	return nil
}

// buildEnv 将 map 合并到当前环境变量。
func buildEnv(m map[string]string) []string {
	e := os.Environ()
	for k, v := range m {
		e = append(e, fmt.Sprintf("%s=%s", k, v))
	}
	return e
}

// SaveCustomRole 将自定义权限 yaml 写入文件，文件名为 <id>_<clusterID>_<suffix>.role。
// content 为空时不写入，返回空字符串。
func SaveCustomRole(dir, id, clusterID, suffix, content string) (string, error) {
	if content == "" {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建自定义权限目录失败: %w", err)
	}
	name := fmt.Sprintf("%s_%s_%s.role", id, clusterID, suffix)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("写入自定义权限文件失败: %w", err)
	}
	return path, nil
}

// randStr 生成指定长度的随机字符串。
func randStr(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	for i := range b {
		b[i] = idAlphabet[int(b[i])%len(idAlphabet)]
	}
	return string(b)
}

// ParseValidDays 把表单的 "unlimited" 或天数文本转换为 ValidTime。
func ParseValidDays(mode, days string) string {
	if mode == "unlimited" {
		return ""
	}
	if n, err := strconv.Atoi(days); err == nil && n > 0 {
		return strconv.Itoa(n)
	}
	return "365"
}
