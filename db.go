package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Record 历史记录。
type Record struct {
	ID                       string
	Applicant                string
	Purpose                  string
	Cluster                  string
	Type                     string
	Level                    string
	Namespace                string
	ValidDays                string
	CreateTime               string
	EndTime                  string
	KubeconfigPath           string
	CustomClusterRolePath    string
	CustomNamespacedRolePath string
	ServiceAccount           string
	SSHAuthUser              string
	SSHAuthPass              string
	Privatekey               string
}

// KubeconfigContent 按需从文件读取 kubeconfig 内容。
func (r *Record) KubeconfigContent() (string, error) {
	if r.KubeconfigPath == "" {
		return "", nil
	}
	b, err := os.ReadFile(r.KubeconfigPath)
	if err != nil {
		return "", fmt.Errorf("读取 kubeconfig 文件失败: %w", err)
	}
	return string(b), nil
}

// DB 封装 sqlite 数据库。
type DB struct {
	db *sql.DB
}

// OpenDB 打开/创建 sqlite 数据库并初始化表。
func OpenDB(path string) (*DB, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("创建数据库目录失败: %w", err)
		}
	}
	d, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	d.SetMaxOpenConns(1)
	schema := `
CREATE TABLE IF NOT EXISTS history (
    id                        TEXT PRIMARY KEY,
    applicant                 TEXT,
    purpose                   TEXT,
    cluster                   TEXT,
    type                      TEXT,
    level                     TEXT,
    namespace                 TEXT,
    valid_days                TEXT,
    create_time               TEXT,
    end_time                  TEXT,
    kubeconfig_path           TEXT,
    custom_cluster_role_path  TEXT,
    custom_namespaced_role_path TEXT,
    service_account           TEXT,
    ssh_auth_user             TEXT,
    ssh_auth_pass             TEXT,
    privatekey                TEXT
);
`
	if _, err := d.Exec(schema); err != nil {
		return nil, fmt.Errorf("初始化数据库失败: %w", err)
	}
	for _, col := range []string{"kubeconfig_path", "custom_cluster_role_path", "custom_namespaced_role_path", "service_account", "ssh_auth_user", "ssh_auth_pass", "privatekey"} {
		_, _ = d.Exec(`ALTER TABLE history ADD COLUMN ` + col + ` TEXT`)
	}
	return &DB{db: d}, nil
}

// ReserveID 生成唯一 ID 并原子占位，确保并发安全。
func (d *DB) ReserveID() string {
	for {
		id := randStr(16)
		_, err := d.db.Exec(`INSERT INTO history (id) VALUES (?)`, id)
		if err == nil {
			return id
		}
	}
}

// FinalizeRecord 用完整数据更新占位记录。
func (d *DB) FinalizeRecord(r Record) error {
	_, err := d.db.Exec(
		`UPDATE history SET applicant=?, purpose=?, cluster=?, type=?, level=?, namespace=?,
		 valid_days=?, create_time=?, end_time=?, kubeconfig_path=?,
		 custom_cluster_role_path=?, custom_namespaced_role_path=?, service_account=?,
		 ssh_auth_user=?, ssh_auth_pass=?, privatekey=? WHERE id=?`,
		r.Applicant, r.Purpose, r.Cluster, r.Type, r.Level, r.Namespace,
		r.ValidDays, r.CreateTime, r.EndTime, r.KubeconfigPath,
		r.CustomClusterRolePath, r.CustomNamespacedRolePath, r.ServiceAccount,
		r.SSHAuthUser, r.SSHAuthPass, r.Privatekey, r.ID,
	)
	if err != nil {
		return fmt.Errorf("写入历史记录失败: %w", err)
	}
	return nil
}

const fullSelect = `id, applicant, purpose, cluster, type, level, namespace, valid_days, create_time, end_time, kubeconfig_path, custom_cluster_role_path, custom_namespaced_role_path, service_account, ssh_auth_user, ssh_auth_pass, privatekey`

func nullStr(ns *sql.NullString) string {
	if ns.Valid {
		return ns.String
	}
	return ""
}

func scanRecord(s scanner) (Record, error) {
	var r Record
	var a, p, cl, t, lv, ns, vd, ct, et, kp, crp, nrp, sa, su, sp, pk sql.NullString
	err := s.Scan(&r.ID, &a, &p, &cl, &t, &lv, &ns, &vd, &ct, &et, &kp, &crp, &nrp, &sa, &su, &sp, &pk)
	r.Applicant = nullStr(&a)
	r.Purpose = nullStr(&p)
	r.Cluster = nullStr(&cl)
	r.Type = nullStr(&t)
	r.Level = nullStr(&lv)
	r.Namespace = nullStr(&ns)
	r.ValidDays = nullStr(&vd)
	r.CreateTime = nullStr(&ct)
	r.EndTime = nullStr(&et)
	r.KubeconfigPath = nullStr(&kp)
	r.CustomClusterRolePath = nullStr(&crp)
	r.CustomNamespacedRolePath = nullStr(&nrp)
	r.ServiceAccount = nullStr(&sa)
	r.SSHAuthUser = nullStr(&su)
	r.SSHAuthPass = nullStr(&sp)
	r.Privatekey = nullStr(&pk)
	return r, err
}

type scanner interface {
	Scan(dest ...any) error
}

// ListRecords 返回所有已完成的记录（applicant 非 NULL），按创建时间倒序。
func (d *DB) ListRecords() ([]Record, error) {
	rows, err := d.db.Query(`SELECT ` + fullSelect + ` FROM history WHERE applicant IS NOT NULL ORDER BY create_time DESC`)
	if err != nil {
		return nil, fmt.Errorf("查询历史记录失败: %w", err)
	}
	defer rows.Close()
	var recs []Record
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("扫描历史记录失败: %w", err)
		}
		recs = append(recs, r)
	}
	return recs, rows.Err()
}

// GetRecord 根据 id 获取单条记录。
func (d *DB) GetRecord(id string) (*Record, error) {
	r, err := scanRecord(d.db.QueryRow(`SELECT `+fullSelect+` FROM history WHERE id = ? AND applicant IS NOT NULL`, id))
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// DeleteOrphan 删除单条未完成的占位记录。
func (d *DB) DeleteOrphan(id string) error {
	_, err := d.db.Exec(`DELETE FROM history WHERE id = ? AND applicant IS NULL`, id)
	return err
}

// PurgeStaleReservations 清理未完成的占位行（applicant IS NULL）。
func (d *DB) PurgeStaleReservations() (int64, error) {
	res, err := d.db.Exec(`DELETE FROM history WHERE applicant IS NULL`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DeleteRecord 删除记录，同时删除关联文件。
func (d *DB) DeleteRecord(id string) error {
	rec, err := d.GetRecord(id)
	if err != nil {
		return err
	}
	if _, err := d.db.Exec(`DELETE FROM history WHERE id = ?`, id); err != nil {
		return fmt.Errorf("删除历史记录失败: %w", err)
	}
	removeFile(rec.KubeconfigPath)
	removeFile(rec.CustomClusterRolePath)
	removeFile(rec.CustomNamespacedRolePath)
	return nil
}

func removeFile(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}

// UpdateRecordAfterRenew 续期后更新记录的时间和有效期。
func (d *DB) UpdateRecordAfterRenew(id, validDays, newEnd, newCreate string) error {
	_, err := d.db.Exec(`UPDATE history SET valid_days=?, create_time=?, end_time=? WHERE id=?`,
		validDays, newCreate, newEnd, id)
	if err != nil {
		return fmt.Errorf("更新历史记录失败: %w", err)
	}
	return nil
}

// NowStr 当前时间的可读字符串。
func NowStr() string {
	return time.Now().Format("2006-01-02 15:04:05")
}

// EndTimeStr 根据有效天数计算结束时间；无限期返回空字符串。
func EndTimeStr(validDays string) string {
	if validDays == "" {
		return ""
	}
	var days int
	if _, err := fmt.Sscanf(validDays, "%d", &days); err != nil || days <= 0 {
		return ""
	}
	return time.Now().AddDate(0, 0, days).Format("2006-01-02 15:04:05")
}
