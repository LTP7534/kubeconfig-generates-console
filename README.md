# kubeconfig 生成控制台

通过 Web 界面生成 kubeconfig，支持 token/证书两种类型，自定义有效期、权限级别、serviceAccount、SSH 认证等。生成记录存入 SQLite，支持历史查看/删除/续期。

## 快速开始

```bash
# 1. 编译
go build -o kubeconfig-generates-console .

# 2. 配置 config.yaml
cp config.example.yaml config.yaml
vim config.yaml

# 3. 运行
./kubeconfig-generates-console

# 启动后访问 http://localhost:8080
# 使用 config.yaml 中配置的 admin 账号登录
```

## 命令行参数

```
kubeconfig-generates-console [flags]

Flags:
  -addr string      HTTP 监听地址 (default ":8080")
  -config string    配置文件路径 (yaml) (default "config.yaml")
  -data-dir string  数据目录 (default "data")
```

### 数据目录结构

```
<data-dir>/
├── history.db          # SQLite 历史记录
├── kubeconfigs/        # 生成的 kubeconfig 文件
├── customroles/        # 自定义权限 YAML 文件
└── privatekeys/        # 上传的私钥文件
```

## config.yaml 配置

```yaml
clusters:
  - name: prod-cluster          # 集群显示名称
    cluster_id: cxziounb        # 集群唯一标识
    kubeconfig: /path/to/kubeconfig  # 集群的 kubeconfig 文件路径

users:
  - name: admin                 # 登录用户名
    password: changeme          # 登录密码

scripts:
  - name: default               # 脚本名称，页面选择用
    path: ./scripts/gen-kubeconfig.sh  # 脚本路径
    vars:                       # 自定义变量（同名覆盖基础变量）
      - name: EXTRA_VAR
        value: hello

# renew 可选：配置后历史记录出现"更新"按钮
renew:
  path: ./scripts/renew.sh
  vars:
    - name: RENEW_FLAG
      value: "1"

# delete 可选：删除记录时先执行此清理脚本
delete:
  path: ./scripts/cleanup.sh
  vars:
    - name: CLEANUP_FLAG
      value: "1"
```

## 页面功能

### 生成 kubeconfig

- **集群** — 从 config.yaml 的 `clusters` 列表选择
- **脚本** — 从 config.yaml 的 `scripts` 列表选择；名为 `default` 或仅有一个时自动预选
- **类型** — `token` / `cert`（证书）
  - 选择 `cert` 时额外展示 SSH 认证区域：
    - 红色提示：需远程获取 master 节点根证书
    - 选择 `私钥` 或 `账号密码` 认证方式
    - **私钥模式**：SSH 账号 + 私钥文件选择/上传
    - **账号密码模式**：SSH 账号 + SSH 密码
- **权限级别** — 集群级别 (`cluster`) / namespace 级别 (`namespace`)
  - namespace 级别时需填写命名空间（多个以逗号隔开，如 `ns1,ns2,ns3`）
- **有效时间** — 自定义天数（默认 365）/ 无限期
- **申请人 / 用途** — 必填
- **自定义集群级别权限** — 展开后可粘贴 ClusterRole YAML
- **自定义 namespace 级别权限** — 展开后可粘贴 Role YAML
- **自定义 serviceAccount** — 展开后可填名称（留空自动生成 `sa+随机ID`，小写字母开头+字母数字和 `-`）

### 历史记录

- 列表展示 ID、申请人、用途、集群、类型、创建时间、结束时间（∞ 表示无限期）
- 点击 ID 查看 kubeconfig 内容（支持复制）
- **更新**（配置 `renew` 时出现）— 执行续期脚本，刷新时间和有效天数
- **删除** — 删除记录 + 关联文件，同时执行 `delete` 脚本（如配置）

## 脚本环境变量

生成、续期、删除脚本都会收到以下环境变量：

| 变量 | 说明 |
|------|------|
| `KUBECONFIG` | 目标集群的 kubeconfig 文件路径 |
| `ClusterID` | config.yaml 中的 `cluster_id` |
| `TYPE` | kubeconfig 类型：`token` 或 `cert` |
| `ValidTime` | 有效天数，无限期时为空 |
| `Cluster` | 集群名称 |
| `Level` | 权限级别：`cluster` 或 `namespace` |
| `Namespace` | namespace 级别时的命名空间（逗号分隔） |
| `TaskUUID` | 本次创建的 16 位唯一 ID |
| `KubeconfigOutput` | 脚本必须写入 kubeconfig 的目标文件路径 |
| `CustomClusterRole` | 自定义集群级别权限文件路径（可能为空） |
| `CustomNamespacedRole` | 自定义 namespace 级别权限文件路径（可能为空） |
| `ServiceAccount` | serviceAccount 名称（可能为空） |
| `Privatekey` | 私钥文件路径（cert + 私钥模式） |
| `sshUser` | SSH 用户（cert + 账号密码模式） |
| `sshPass` | SSH 密码（cert + 账号密码模式） |

此外 `config.yaml` 中 `scripts.vars`、`renew.vars`、`delete.vars` 配置的变量也会注入，**同名变量会覆盖上述基础变量**。

### 脚本约定

- 生成脚本：将生成的 kubeconfig 写入 `$KubeconfigOutput` 文件
- 续期脚本：与生成脚本相同，复用同一套变量
- 删除脚本：在删除记录和文件之前执行，用于清理集群资源

## 数据库

使用 SQLite (`<data-dir>/history.db`)，表结构：

```sql
CREATE TABLE history (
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
    privatekey                TEXT,
    ...
);
```

ID 通过原子 INSERT 占位 + PRIMARY KEY 约束确保并发唯一性。

## 文件命名规则

| 文件 | 命名格式 |
|------|---------|
| kubeconfig | `<id>_<cluster_id>.kubeconfig` |
| 自定义集群权限 | `<id>_<cluster_id>_cluster.role` |
| 自定义 namespace 权限 | `<id>_<cluster_id>_namespaced.role` |
| 上传私钥 | 保持原文件名 |

## API 端点

| 路由 | 方法 | 说明 |
|------|------|------|
| `/login` | GET/POST | 登录 |
| `/logout` | GET | 退出 |
| `/generate` | GET | 生成页面 |
| `/generate/create` | POST | 创建 kubeconfig |
| `/history` | GET | 历史记录列表 |
| `/history/view?id=` | GET | 查看单条记录详情 |
| `/history/delete` | POST | 删除记录 |
| `/history/renew` | POST | 续期 |
| `/api/privatekeys` | GET | 列出私钥文件 |
| `/api/privatekeys/upload` | POST | 上传私钥 |
