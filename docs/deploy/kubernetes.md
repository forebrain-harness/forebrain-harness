# Kubernetes 部署

在 Kubernetes 上运行网关多副本：两副本共享一个 RWX 卷和一外部 MySQL/PostgreSQL，
前端由 nginx Ingress 暴露。清单在仓库 `deploy/k8s/manifests/`（kustomize 组织），
`kubectl kustomize deploy/k8s/manifests` 渲染即所见。

- [Linux 主机部署](linux-host.md) / [Docker 单机部署](docker.md) —— 单机形态。

## 适用场景与前提

- Kubernetes ≥ 1.30（`appArmorProfile` 字段；更老版本用注解，见「沙箱」）。
- 一个 **ReadWriteMany** 存储（NFS、CephFS 等）。这是多副本的硬前提；默认存储类
  通常是 RWO，第二个副本会因卷锁定而无法调度。
- 一个**外部** MySQL 或 PostgreSQL——数据库不在本清单里部署（理由：企业内网里
  数据库几乎总有现成的实例与备份策略）。
- nginx Ingress Controller，及一个指向它的内部域名。
- 每节点 ≥ 4GB 可用内存（资源示例按代理在 Pod 里跑构建与测试给的）。

## 获取安装物（离线）

镜像在有网机器构建（完整镜像加速命令见仓库 README「Building the container
image」），然后进内网——私有 registry 或逐节点导入：

```bash
# 私有 registry：推上去后改 deployment.yaml 里的 image:
docker tag forebrain:dev registry.internal/forebrain:v<版本> && docker push registry.internal/forebrain:v<版本>

# 或逐节点导入（在每个节点上）：
docker save forebrain:dev | gzip > forebrain-dev.tar.gz
# 节点上（kubernetes 用 containerd）：
gunzip -c forebrain-dev.tar.gz | ctr -n k8s.io images import -
```

清单本身随仓库分发；`kubectl kustomize deploy/k8s/manifests > bundle.yaml` 可以
先渲染检查。

## 数据库

只建库建账号，建表由网关自动完成：

```sql
-- MySQL 8.x
CREATE DATABASE forebrain CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER 'forebrain'@'%' IDENTIFIED BY '<强口令>';
GRANT ALL PRIVILEGES ON forebrain.* TO 'forebrain'@'%';

-- PostgreSQL 14+
CREATE USER forebrain PASSWORD '<强口令>';
CREATE DATABASE forebrain OWNER forebrain;
```

连接串写进 Secret（下一节）：`mysql://forebrain:<口令>@mysql.internal:3306/forebrain`
或 `postgres://…?sslmode=disable`。

## forebrain.yaml 配置与环境变量

配置在 `deploy/k8s/manifests/secret.yaml`：`forebrain.yaml`（首启内容）加一个取值
`gateway-token`（以 `secretKeyRef` 注入容器环境，`${FOREBRAIN_GATEWAY_TOKEN}` 从这里
解析；home 里不再有 `.env`）。**apply 之前把所有占位值换成真值**：`gateway-token`、
`database.url`。

模型不在清单里：Pod 起来后浏览器打开服务地址 → 用这个 token 登录 → 在「设置 · 模型」
里添加模型（或做订阅登录）。网关没有模型也照常对外服务，正是为了这一步。

Deployment 的 init 容器只在共享卷里**没有** `forebrain.yaml` 时把它们拷进去
（两个副本同时首启不会各写一份 token——全新共享 home 上 token 是后写覆盖）；
之后文件归网页配置编辑器管，改 Secret 不会重新播种，要重来就清掉 PVC 内容。

**项目根目录不在共享 home 里**：网关拒绝把 FOREBRAIN_HOME 内部路径用作项目根。为项目
存储再挂一个卷（PVC 或 hostPath），例如在 Deployment 的 volumes 加一个
`projects` 卷挂到 `/workspace`，网页里新建项目时填 `/workspace/...` 路径；多副本共享
项目时这个卷同样需要 RWX。

内网镜像源与企业证书变量加在 Deployment 的 `env`（示例已注释在清单里）：
`GOPROXY`、`PIP_INDEX_URL`、`NPM_CONFIG_REGISTRY`、`SSL_CERT_FILE` 等，白名单见
源码 `pkg/home/envguard.go`；证书文件挂进共享卷（如 `/data/forebrain/certs/`）。

## 沙箱（可选，推荐）

与 Docker 形态同源但形式不同：Pod 通过 `securityContext.seccompProfile.type:
Localhost` 挂仓库提供的最小放行配置，加 `appArmorProfile.type: Unconfined`
（Ubuntu 节点）。**Localhost 配置必须先放到每个节点上**，否则 Pod 卡在
ContainerCreating：

```bash
# 每个会调度 forebrain 的节点（或用 DaemonSet 分发）：
sudo mkdir -p /var/lib/kubelet/seccomp/profiles
sudo cp forebrain-bubblewrap.json /var/lib/kubelet/seccomp/profiles/forebrain-bubblewrap.json
# 文件来自仓库 deploy/seccomp/forebrain-bubblewrap.json
```

- 节点内核仍需允许非特权用户命名空间（`kernel.unprivileged_userns_clone=1`、
  `user.max_user_namespaces>0`、Ubuntu 23.10+ 的
  `kernel.apparmor_restrict_unprivileged_userns=0`）。
- K8s 的 containerd 运行时不像 Docker 那样遮蔽 /proc，无需 `systempaths` 对应项。
- 1.30 以下把 `appArmorProfile` 换成注解
  `container.apparmor.security.beta.kubernetes.io/gateway: unconfined`。
- 明确要**无沙箱**运行：`seccompProfile.type: RuntimeDefault`、去掉 `appArmorProfile`
  ——网关照常运行，所有命令完全访问、界面没有审批预设。
- 逐条放行的验证记录：[`deploy/seccomp/README.md`](../../deploy/seccomp/README.md)。

## 启动、停止、自启

```bash
# 先改 secret.yaml 的占位值，再：
kubectl apply -k deploy/k8s/manifests
kubectl -n forebrain get pods,svc,pvc,ingress
kubectl -n forebrain rollout status deployment/forebrain-gateway
kubectl -n forebrain logs deploy/forebrain-gateway --follow
```

浏览器打开 Ingress 的域名（或端口转发 `kubectl -n forebrain port-forward
svc/forebrain 6060` 后访问 `http://127.0.0.1:6060`），用 `FOREBRAIN_GATEWAY_TOKEN`
登录。Deployment 的 `replicas`/自愈/滚动更新即自启机制，无需额外配置。

## 反向代理与 HTTPS

Ingress 清单（nginx）已带关键注解：`proxy-read-timeout`/`proxy-send-timeout`
3600（WebSocket 会话与挂起的审批）、`proxy-body-size` 64m。HTTPS 给 Ingress 加
`tls`（证书来自企业 CA）：

```yaml
spec:
  tls:
    - hosts: [forebrain.example.internal]
      secretName: forebrain-tls     # kubectl create secret tls forebrain-tls --cert=… --key=…
```

内部 DNS 把 `forebrain.example.internal` 指到 Ingress Controller 的 Service。

## 多副本

清单按 2 副本写好，机制（213）都在字段里：

- 每个副本把**自己的 Pod IP**（downward API）注册为 `FOREBRAIN_INTERNAL_ADDR`——
  字面 IP、与浏览器同一个 6060 监听器（内部端点是同一监听器上的路径，没有第二个
  端口）；副本间鉴权=共享 token **加** 源 IP 必须落在已注册副本的 internal_addr
  里（不读 X-Forwarded-For）。
- 浏览器的 WebSocket 由持有该会话的副本处理，跨副本转发；长连接的频道账号通过
  `fb_leases` 每副本恰好一个。
- Service 是 ClusterIP 且**无会话粘滞**：副本可互换，粘滞反而破坏转发。
- 扩缩容：`kubectl -n forebrain scale deployment/forebrain-gateway --replicas=3`；
  共享存储与数据库是前提，SQLite 形态不存在多副本。

## 离线内网要点

- 镜像离线导入见「获取安装物」；模型 `base_url` 指内网端点。
- 镜像源/证书变量与证书挂载见「forebrain.yaml 配置与环境变量」。
- 代理在 Pod 里执行 npm/pip/go，拉包走配置的内网源；`nodes`/`pip` 的缓存目录在
  容器层，Pod 重建即清空，属正常现象。

## 升级与备份

- 升级：新镜像导入/推送后改清单 `image:`，`kubectl apply -k …` 触发滚动更新
  （`maxUnavailable: 0`，升级期间始终有副本在线）；状态库随新版自动迁移。
- 备份：共享卷用快照或在低峰 `kubectl cp`/调试 Pod 打 tar；数据库 `mysqldump`/
  `pg_dump`。Secret 与 Ingress 证书一并归档。
- 回滚：`kubectl -n forebrain rollout undo deployment/forebrain-gateway`。

## 排障表

| 现象 | 原因与处理 |
| --- | --- |
| Pod 卡 `ContainerCreating`，事件报 seccomp profile 不存在 | 节点上没有 `/var/lib/kubelet/seccomp/profiles/forebrain-bubblewrap.json`：按「沙箱」分发；不想要沙箱就改 `RuntimeDefault`。 |
| init 容器 `seed-home` 失败 | 看 `kubectl logs <pod> -c seed-home`；通常是 Secret key 缺失或卷未绑好。 |
| 起动报 `startup config incomplete` | 旧卷里已有残缺 `forebrain.yaml`（清掉该文件让它重播种）；也可以登录网页在「设置 · 模型」里添加一个模型。 |
| 第二个副本 Pending | PVC 不是 RWX（默认存储类是 RWO）：换支持 RWX 的 `storageClassName`。 |
| 网页登录 401 | 浏览器里的 token 与 Secret 的 `gateway-token`（`FOREBRAIN_GATEWAY_TOKEN`）不一致；改过 Secret 要重启 Pod 才生效。 |
| 副本互相注册不上 / 转发失败 | `FOREBRAIN_INTERNAL_ADDR` 必须是 Pod IP（清单已用 downward API）；别改成 Service 名。源 IP 鉴权不读 X-Forwarded-For。 |
| 文件写入报错 / rename 失败 | NFS 服务端或挂载选项破坏原子 rename（配置与状态文件整写后改名）：修 NFS（`nfsvers=4`、不锁死写入语义）。 |
| Ingress 上一小时后断线 | `proxy-read-timeout` 注解被移除；必须保持 3600。 |

## 外部 Agent WS 端点与两种存储形态（形态 A / 形态 B）

外部 Agent WS 端点供外部业务服务以「每登录用户一个专属主代理」接入（`agentId` ↔ forebrain
主代理 id；`sessionKey` ↔ forebrain session id）。它默认关闭，在 `gateway` 段开启：

```yaml
gateway:
  http_addr: "0.0.0.0:6060"
  auth:
    token: "${FOREBRAIN_GATEWAY_TOKEN}"
  agent_ws_enabled: true
  agent_ws_path: "/agentws/"     # 默认 /ws/agent；保留配置的末尾斜杠
```

### 协议与边界速查

- **挂载与前缀推导**：WS 升级在 `agent_ws_path` **精确匹配**（含尾斜杠形态，如 `/agentws/`）。
  HTTP 文件端点为 `POST|GET` `{前缀}/api/workspace/fs/upload|download`，其中**前缀 = 整个
  `agent_ws_path` 去掉末尾一个斜杠**（`strings.TrimSuffix(agent_ws_path, "/")`），不是去掉最后一段。
  配 `/agentws/` 时前缀为 `/agentws`；配默认 `/ws/agent` 时前缀为 `/ws/agent`。
  Ingress 前缀路由（`pathType: Prefix`）配 `/agentws` 即可同时覆盖 WS 升级路径与 HTTP 文件端点；
  `agent_ws_path` 若换成 `/agentws`（无尾斜杠），其本身也是 `/agentws` 前缀下的路径，二者仍兼容。
  客户端 URL 带挂载前缀（如 `ws://host/chatibsharness2/`）时把 `agent_ws_path` 配成 `/chatibsharness2/`
  并让 Ingress 前缀与该前缀一致即可，无需改客户端代码。
- **鉴权与信任边界**：复用 `gateway.auth.token`。WS 的 token 只认 `connect` 帧 `params.auth.token`
  （常量时间比较，不读 header/query；错 token 回 `NOT_PAIRED`），HTTP 文件端点认 `Authorization: Bearer`
  常量时间比较；开关关闭时路径返回 404 不升级。token 持有者即全量 operator——租户归属门（已存在
  会话/run 的 `agent_id` 必须等于 `sessionKey` 的 agent 段）是**路由隔离**，不是对抗恶意持 token 者的安全边界。
- **限流豁免取舍**：`agent_ws_path` 的 WS 升级路径豁免陌生 IP 速率限制（40 r/s 桶）。因为客户端
  每次 run 建一条不带 header 凭据的短连接、token 在 connect 帧里，且上万用户从同一后端出口 IP
  升级，豁免可避免升级风暴被 429；**鉴权本身仍在 connect 帧强制**。HTTP 文件请求带 Bearer
  本就已豁免陌生限流。若未来要防未认证连接洪水，应另加「未认证连接预算」（如每 IP 未认证并发上限），
  不要恢复对这条路径的 IP 速率限制。
- **会话与执行语义**：`runId = idempotencyKey` 落 `fb_runs.id`，去重/replay（`finished_at_ms` 后 5 分钟窗口）
  与排队判活全部以共享 DB 真相为准；同会话串行用 DB live-run + owner 租约判活与每会话共享 DB poller
  （250ms 起、上限 2s 退避），跨副本 `chat.abort` 与按会话 `sessions.compact` 经副本间内部 op 转发。
  断连不取消在途 run；会话审批预设为 `full_access`（不 park 审批），`extraSystemPrompt` 每轮覆盖、
  经 ctx 注入请求不写入会话历史。每租户不可变 stores 与按租户池代际失效让 A 租户在途 run 不受 B 租户
  切换/配置变更影响。
- **多活跃下仍保留单前台绑定的部分（本期取舍）**：频道（`channel.Registry.BindProjects`）与
  cron/心跳调度（`Cron.Bind`）本期仍是**单前台绑定**：Web 界面切换主代理前台会把频道入站和定时任务
  切到新主代理（旧主代理的频道入站/cron 暂停）；Java WS 通道与多活跃会话路径不消费这两块，它们的
  per-tenant 绑定改造另立计划。Web 多租户视图、VS Code 多租户 surface 同样不在本期范围。
- **沙箱前提**：跨主代理的**文件工具**隔离由每 runner 的 `SetPrimaryWorkspaceBoundary` 与 deny 快照
  强制；**shell 命令的 OS 沙箱隔离**依赖部署侧沙箱可用（Linux 为 bubblewrap，配合
  `deploy/seccomp/forebrain-bubblewrap.json` seccomp 与 AppArmor `Unconfined`，同上文「沙箱」节）。
  主机/容器无可用 OS 沙箱时 shell 走 full-access 无 OS 级跨目录隔离——形态 A/B 要求跨租户 shell
  隔离时必须保证 bubblewrap 可用。另注意 `full_access` 预设本身意味着会话命令不在沙箱内受限，
  依赖的是路径边界与归属隔离而非 bubblewrap 沙箱拦截。
- **容量口径**：多副本（形态 B）**不提升单库写吞吐**（`dbx` 全局写锁与每 turn 多写事务仍在），只提升
  连接与并发运行容量。文件上传/落盘全部走同目录临时文件后同目录原子 rename（1 GiB 上限），不依赖
  进程内锁做跨副本互斥。

### 形态 A：SQLite + NAS + 单副本（`single_process: true`）

SQLite WAL 要求同一时刻同一主机同一个进程写库（SQLite 官方 `wal.html`：所有进程必须在同一台主机，
WAL 不经网络文件系统跨主机工作；`howtocorrupt.html`/`whentouse.html` 对 NFS 锁不可靠有专门警告）。
形态 A 的硬约束是 **SQLite + NAS + 单进程**，三层保证：

1. **部署纪律 `replicas: 1`**：使用 kustomize overlay
   `deploy/k8s/overlays/agentws-form-a-sqlite`（`replicas: 1`、NAS RWX `home` PVC、
   `database.single_process: true`、**不设** `database.url`、带 `agent_ws_enabled`/`agent_ws_path`
   与 Ingress `/agentws` 前缀路由）。部署前可用 `kubectl kustomize deploy/k8s/overlays/agentws-form-a-sqlite`
   检查渲染结果。overlay 目录放在 `deploy/k8s/overlays/`（base 的兄弟目录）是 kustomize 标准布局，
   避免 overlay 嵌套在 base 目录内造成 kustomize 根目录循环检测。
2. **WAL/shm/文件锁启动探针**：SQLite 可写打开在迁移后检查 `PRAGMA journal_mode` 必须为 `wal`，在
   钉住的连接上获取写锁验证 VFS 文件锁能力，并确认 `-shm` 共享内存文件已建立；任一失败即拒绝启动，
   报错明确指出「当前文件系统/VFS 无法建立 WAL 共享内存或文件锁」并指向形态 B。**DSN 一字不改**
   （WAL + `synchronous=NORMAL` + `_busy_timeout=5000`），**不使用 `locking_mode=EXCLUSIVE`**（实测
   与 database/sql 多连接池不兼容，同进程第二连接即 `database is locked`）。
3. **同主机活 owner 拒绝守卫**：`database.single_process: true` 时 gateway 启动在原有跨主机守卫
   （`CheckSQLiteSingleHost`）基础上扩展为**拒绝任何其它存活 owner**（含同主机其它网关进程、含
   `kind` 为终端的租约行），说明单进程形态前提；`single_process: false`（默认）时行为与基线逐字一致。
   该守卫**只在 gateway 启动时执行**（终端和其它 CLI 工具不调它），也不做后台周期复查（避免 NAS
   心跳抖动误伤在途长任务）——因此**形态 A 下任何终端或运维工具都不得打开同一个 NAS 上的 SQLite 库**，
   这是运维纪律，必须向现场人员明确传达。启动日志会明写这条纪律。

- **NAS 真机验收为必跑项**：并发读写混合负载与 turn 中途 `kill -9` 后的重开恢复（transcript/事件完整、
  `integrity_check` 无 `database disk image is malformed`）、同主机第二个 gateway 被守卫拒绝、探针
  确认 `-shm` 与锁能力。本机无 NFS mount 时这些项列 **BLOCKED 待客户 NAS 环境**，绝不用本地盘结果冒充。
- **形态 A 升形态 B 时**：先把 `database.single_process` 关回 `false`（或直接删掉该项）并配置外部
  `database.url`（PostgreSQL 14+），否则第二个副本会被单进程守卫拒绝。

### 形态 B：外部 PostgreSQL 14+ + NAS + 多副本多活

- **硬前提**：外部 **PostgreSQL 14 或更高**（`postgres://`/`postgresql://`，`database.url`），`PG < 14`
  启动直接 fail-fast 拒绝（包括只读打开）。NAS 只承载共享 home（工作区、技能目录、日志、上传暂存），
  状态库在 PG。`single_process` 保持默认 `false`。使用 kustomize overlay
  `deploy/k8s/overlays/agentws-form-b-pg`（`replicas: 2`（≥2 可调更大）、`single_process: false`、
  `database.url` Secret 占位、POD_IP 注入 `FOREBRAIN_INTERNAL_ADDR` 沿用 base、带 `agent_ws_enabled`/
  `agent_ws_path` 与 Ingress `/agentws` 前缀路由；base `ingress.yaml` 已带 WS 长连接
  `proxy-read-timeout`/`proxy-send-timeout: "3600"` 注解，overlay 另把 `proxy-body-size` 调到 `1024m`
  以容纳 1 GiB 文件上传，现场如需收紧上限自行调整）。
- **部署前检查**：把 `secret.yaml`/overlay 里的占位口令与 `gateway-token` 换成现场真实值后再
  `kubectl apply -k deploy/k8s/overlays/agentws-form-b-pg`（种子 init 容器只在 NAS 上还没有
  `forebrain.yaml` 时写入一次；改 Secret 后不会覆盖已有文件，换配置需清理 NAS 上的旧种子文件或按上文
  升级流程处理）。
- **SQLite 跨主机多写者拒绝**：原有跨主机 SQLite 守卫（`ErrSQLiteMultiHost` / `CheckSQLiteSingleHost`，
  见 `pkg/state/runrt.go` 注释「SQLite on shared storage is not safe for two writers」）保持不变；
  多副本跨主机请直接用形态 B 外部 PG，不要在 NFS 上跨主机共享 SQLite。
- **Docker 本机/内网验收形态 B**：复用 `deploy/compose/multi-replica.yaml` +
  `deploy/compose/multi-replica-agentws.yaml`（PG 14 两副本，宿主 6061/6062），具体命令、`--wait`
  健康检查、PG 版本与重跑 `down -v` 卫生见 [docker.md 外部 Agent WS 端点与 Docker 多副本形态 B](docker.md#外部-agent-ws-端点与-docker-多副本形态-bpostgresql-14)。
- **MySQL defer**：MySQL 部署 override、版本守卫（`VERSION()` 主版本 ≥8 且拒 MariaDB）与 MySQL 验收臂
  本期均不做（owner 2026-12-31「优先做 PG，MySQL 先不做」）；MySQL 条目回收时另立计划。**不 defer** 的是
  仓库三方言 SQL 契约：本期新增 SQL 仍写 SQLite/MySQL/PostgreSQL 三臂（`dbx.SQL` 守卫强制）；方言单测仍只跑 SQLite。

