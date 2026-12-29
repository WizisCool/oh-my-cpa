# 环境变量

OMC 从环境变量读取全部配置，同时也会读取工作目录下的 `.env` 文件（可用 `OMCPA_ENV_FILE` 指定其他路径）；进程环境变量优先于 `.env`。所有字段定义以 `internal/config/config.go` 为准，格式非法会在启动时直接报错退出。

Docker 容器仅能读取其 Compose `environment:` 段显式传入的变量。即便是最新版 Compose 模板，也只声明了最常用的字段（例如 `OMCPA_USAGE_RETENTION_DAYS` 等可选参数未默认透传）；仅写入 `.env` 只对直接运行二进制生效，在容器部署中还需把对应变量补充到所选 Compose 服务的 `environment:` 下才能改变容器内默认值。

## 必填项

| 变量 | 用途 |
| --- | --- |
| `OMCPA_CPA_BASE_URL` | CPA 服务地址，例如 `http://127.0.0.1:8317` |
| `OMCPA_CPA_MANAGEMENT_KEY` | CPA 明文管理密钥，同时作为控制台登录密码 |
| `OMCPA_MASTER_KEY` | 静态加密主密钥：64 位十六进制串（`openssl rand -hex 32`）或至少 32 字节 |

`compose.full.yml` 改用 `CPA_MANAGEMENT_KEY`：它同时设置新 CPA 的 `MANAGEMENT_PASSWORD` 与 OMC 的 `OMCPA_CPA_MANAGEMENT_KEY`，网关地址指向同一编排中的 CPA。

## Compose 模板

以下变量由官方 Compose 模板读取，而非 OMC 本身。

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `OMCPA_BIND` | `127.0.0.1:8080` | 映射到容器 `8080` 端口的宿主机 `[ip:]port`（例如当 `8080` 被占用时设为 `127.0.0.1:18317`） |
| `CPA_BIND` | `127.0.0.1:8317` | 映射到 CPA `8317` 端口的宿主机 `[ip:]port`（仅 `compose.full.yml`） |
| `OMCPA_DATA_PATH` | `oh-my-cpa-data` | 默认使用命名卷，也可填写宿主机目录路径如 `./oh-my-cpa-data` |
| `OMCPA_USER` | `10001:10001` | 运行 `oh-my-cpa` 容器的非 root `uid:gid`（挂载宿主机目录时需保证可写；默认命名卷归 `10001:10001` 所有） |
| `OMCPA_NETWORK_NAME` | `oh-my-cpa` / `oh-my-cpa-standalone` | Docker 网络名称 |
| `OMCPA_NETWORK_EXTERNAL` | `false` | 在 `compose.omc.yml` 中设为 `true` 以加入已有 Docker 网络 |
| `CPA_CONFIG_PATH`、`CPA_AUTH_PATH`、`CPA_LOG_PATH`、`CPA_PLUGIN_PATH` | `./config.yaml`、`./auths`、`./logs`、`./plugins` | `compose.full.yml` 中 CPA 持久化文件路径 |
| `OMCPA_IMAGE` / `CPA_IMAGE` | `wiziscool/oh-my-cpa:latest` / `eceasy/cli-proxy-api:latest` | 固定镜像版本标签或摘要 |
| `DOCKER_SOCKET_PATH` | `/var/run/docker.sock` | 挂载至 `oh-my-cpa-updater` 的宿主机 Docker Socket 路径 |

## 服务与访问

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `OMCPA_VERSION` | 内嵌发布标签（未打标源码构建为 `v0.1.0-dev`） | 仅覆盖显示与 User-Agent 版本号，不改变程序功能 |
| `OMCPA_LISTEN_ADDR` | `:8080` | 进程监听地址（原生模板默认 `127.0.0.1:8080`；Docker 桥接模式改宿主机端口请使用 `OMCPA_BIND`） |
| `OMCPA_BASE_PATH` | `/` | 子路径前缀，默认挂在根路径 `/`；子路径会自动规范化并去掉末尾斜杠 |
| `OMCPA_DEFAULT_LANGUAGE` | 未设置（跟随浏览器） | 为控制台设定全局默认语言：支持任意已注册的控制台语言 ID（如 `zh`、`en`、`fa` 等，完整清单见 [`LANGUAGES`](../../../apps/web/src/shared/i18n/language.ts)）或 `auto`（跟随浏览器）；用户在浏览器内手动切换过语言后以用户选择为准，填写无效值会在启动时报错并列出受支持的语言 ID |
| `OMCPA_DATA_DIR` | `/data`（镜像）/ `./data`（二进制） | 保存 `oh-my-cpa.db` 的本地磁盘目录 |
| `OMCPA_SQLITE_CACHE_SIZE_MB` | `32` | 单连接 SQLite 页缓存上限（MiB，`2`–`1024`），按工作集按需分配 |
| `OMCPA_SQLITE_MMAP_SIZE_MB` | `0` | 可选的 SQLite 内存映射 I/O 上限（MiB，`0`–`2047`）；默认关闭以避免底层磁盘错误触发 `SIGBUS` |
| `OMCPA_PUBLIC_URL` | 未设置 | 浏览器访问的完整来源地址；为 `https://` 时会话 Cookie 会带上 `Secure` 标记 |
| `OMCPA_TRUSTED_PROXY_CIDRS` | 未设置 | 逗号分隔的受信任反向代理 CIDR，用于依据转发头识别客户端真实 IP 进行登录限流 |
| `TZ` | 系统时区 | 服务器日历时区，详见[时区设置](../operate/time-zone.md) |

## CPA 用量排行榜

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `OMCPA_RANKING_SERVICE_URL` | `https://ranking.router-for.ai` | 启动时读取的排行榜服务地址。未设置或留空均使用默认地址。公网地址须使用 HTTPS；回环地址和私有网络可使用 HTTP，此时直接连接，需在出站代理的排除列表中放行该地址。 |

可在进程环境变量、原生部署的 `.env`，或 OMC 的 Compose `environment:`
配置中设置。项目提供的 Compose 文件也会从 Compose 项目的 `.env` 传入该变量。
修改后重启 OMC；容器部署需重新创建 OMC 容器。

重启后，榜单会使用新地址。已有席位仍绑定原地址，地址不匹配时会暂停上报。
如需加入新服务，在「参榜与同步管理」中重置本地绑定后重新参榜；
如需保留原席位，恢复原地址即可。

## 网关连接

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `OMCPA_CPA_USAGE_ADDR` | 取自 `OMCPA_CPA_BASE_URL` 的 `host:port` | CPA 用量数据流地址 |
| `OMCPA_REQUEST_TIMEOUT` | `15s` | 常规 CPA 管理接口调用超时 |
| `OMCPA_CPA_TLS_SKIP_VERIFY` | `false` | CPA 使用自签名/私有证书时跳过 TLS 校验 |

## 用量采集与数据保留

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `OMCPA_USAGE_INGEST_MODE` | `auto` | 采集模式：`auto`、`subscribe`、`resp_pull`、`http_pull` 或 `off` |
| `OMCPA_USAGE_IDLE_INTERVAL` | `1s` | 队列为空后的首次轮询等待间隔 |
| `OMCPA_USAGE_MAX_IDLE_INTERVAL` | `10s` | 空闲退避上限，需显著低于 CPA 的 `redis-usage-queue-retention-seconds` |
| `OMCPA_USAGE_BATCH_SIZE` | `1000` | 单次拉取记录上限（1–10000） |
| `OMCPA_USAGE_RETENTION_DAYS` | `90` | 单条请求记录及详情保留天数，`0` 为永久保留；仪表盘聚合统计永久保留。可在 **OMC 设置 → 数据 → 请求记录保留** 中热修改 |
| `OMCPA_USAGE_INBOX_RETENTION_DAYS` | `7` | 已解码原始用量载荷在收件箱表中的保留天数，`0` 表示与请求记录同步 |
| `OMCPA_ANALYTICS_CACHE` | `true` | 仪表盘、洞察与用量/遥测趋势接口的服务端内存缓存及条件 ETag（`304 Not Modified`）重验证开关；在 OMC 进程环境变量（容器部署需注入 `environment:`）中设为 `0` 或 `false`（亦接受 `off`、`no`、`disabled`）可立即关闭缓存并恢复 `Cache-Control: no-store` |

## 模型目录与定价刷新

OMC 会在启动时以及收到 CPA 配置或凭证变更信号（经防抖合并）时刷新模型来源与定价目录。以下变量用于调整后台兜底周期与共享冷却时间。

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `OMCPA_MODEL_PROVENANCE_INTERVAL` | `15m` | 后台模型来源兜底扫描间隔。设为 `0` 将关闭定时兜底（启动与变更信号仍会触发刷新；若扫描失败则等待下一次变更信号或手动刷新） |
| `OMCPA_PRICING_CATALOG_INTERVAL` | `30m` | 后台定价目录兜底对账间隔。设为 `0` 将关闭定时兜底（手动同步与变更驱动同步仍正常生效） |
| `OMCPA_CATALOG_REFRESH_COOLDOWN` | `30s` | 连续变更触发的模型来源或定价扫描之间的最小冷却间隔。手动同步不受此冷却限制；设为 `0` 关闭冷却节流 |

## 版本检查、更新器、字体与演示

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `OMCPA_UPDATE_CHECK_ENABLED` | `true` | 控制后台定时检查发布版本与插件更新 |
| `OMCPA_UPDATE_CHECK_ON_PAGE_LOAD` | `true` | 控制打开“系统信息”页时是否触发检查 |
| `OMCPA_OMC_REPO` / `OMCPA_CPA_REPO` | `WizisCool/oh-my-cpa` / `router-for-me/CLIProxyAPI` | 版本检查查询的 GitHub `owner/name` |
| `OMCPA_DEMO_MODE` | `false` | 启用内置演示数据集模式（见[演示模式](#演示模式)） |
| `OMCPA_UPDATER_ENABLED` | `true` | 设为 `false` 时关闭控制台容器与原生更新能力 |
| `OMCPA_UPDATER_URL` | `http://oh-my-cpa-updater:8090` | 容器更新器地址，或在原生部署中显式指向独立更新服务 |
| `OMCPA_UPDATER_TOKEN` | 由 `OMCPA_MASTER_KEY` 派生 | 可选独立控制令牌（用于 `OMCPA_UPDATER_URL` 或独立 `updater serve`） |
| `OMCPA_CPA_UPDATER_URL` | 空 | 可选专用 CPA 更新服务地址（用于 Docker + 宿主机/远程原生 CPA 或原生 + Docker/远程 CPA） |
| `OMCPA_CPA_UPDATER_TOKEN` | 由 `OMCPA_MASTER_KEY` 派生 | 可选专用 CPA 更新令牌，避免向远程主机分发 `OMCPA_MASTER_KEY` |
| `OMCPA_GOOGLE_FONTS_URL` | `https://fonts.googleapis.com` | 字体库在线安装使用的样式 API 地址（可替换为兼容镜像）；本地上传字体无需外网 |



## 更新器

由 `oh-my-cpa updater serve`（Docker 或原生模式）以及原生 OMC 进程按需读取，常规安装无需配置；见[更新](../operate/updates.md)。

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `OMCPA_UPDATER_MODE` | `auto` | `oh-my-cpa updater serve` 模式：`auto`、`docker` 或 `native` |
| `OMCPA_UPDATER_LISTEN_ADDR` | `:8090`（容器）/ `127.0.0.1:8090`（原生） | 监听地址 |
| `OMCPA_UPDATER_SOCKET` | `/var/run/docker.sock` | 挂载的 Docker Socket |
| `OMCPA_UPDATER_OMC_CONTAINER` | 按镜像自动探测 | 当同宿主机存在多个 OMC 实例时显式指定目标容器 |
| `OMCPA_UPDATER_CPA_CONTAINER` | 按 `OMCPA_CPA_BASE_URL` 解析 | 显式指定 CPA 容器名称 |
| `OMCPA_UPDATER_SELF_CONTAINER` | 自动识别 | 更新器自身容器名或 ID |
| `OMCPA_UPDATER_LINK_NETWORK` | 空 | `updater install` 建立的桥接网络 |
| `OMCPA_UPDATER_HEALTH_TIMEOUT` | `5m`（原生 CPA 默认 `90s`） | 更新器等待新容器或原生进程变为健康的超时时长；显式设置后会覆盖容器（含忽略镜像 `start-period` 过期继续等待慢迁移）、原生 OMC 与原生 CPA 的健康等待上限 |
| `OMCPA_UPDATER_OMC_BINARY` | 空 | 仅独立原生更新器（`updater serve --mode native`）：指定要托管的 `oh-my-cpa` 二进制路径（设置后才会启用独立模式下的 OMC 更新） |
| `OMCPA_UPDATER_OMC_HEALTH_URL` | 按 `OMCPA_LISTEN_ADDR` 与 `OMCPA_BASE_PATH` 推导 | 仅独立原生更新器：重启 OMC 后、删除旧备份前用于校验的健康检查地址 |
| `OMCPA_UPDATER_PUBLIC_KEY` | 内置公钥 | 分支构建覆盖签名的 Base64 Ed25519 公钥 |
| `OMCPA_UPDATER_RESTART_MODE` | `auto` | 原生 OMC 重启策略：`auto`、`direct` 或 `supervisor` |
| `OMCPA_UPDATER_SERVICE_NAME` | 自动识别 | 原生 OMC 托管服务名（`systemd`、`launchd`、Windows Service 或 FreeBSD `rc.d`） |
| `OMCPA_UPDATER_RESTART_COMMAND` | 空 | 可选原生 OMC 替换后的自定义重启命令 |
| `OMCPA_CPA_BINARY_PATH` | 按本机端口自动发现 | 显式指定原生 `cli-proxy-api` / `cli-proxy-api.exe` 路径 |
| `OMCPA_CPA_WORK_DIR` | 自动识别 | 直接重启原生 CPA 时的工作目录 |
| `OMCPA_CPA_ARGS` | 自动识别 | 直接重启原生 CPA 时的命令行参数 |
| `OMCPA_CPA_RELEASE_VARIANT` | `auto` | Linux CPA 产物变体：`auto`（自动探测 ELF `PT_INTERP`）、`default` 或 `no-plugin` |
| `OMCPA_CPA_RESTART_MODE` | `auto` | 原生 CPA 重启策略：`auto`、`direct` 或 `supervisor` |
| `OMCPA_CPA_SERVICE_NAME` | 自动识别 | 托管原生 CPA 的系统服务名 |
| `OMCPA_CPA_RESTART_COMMAND` | 空 | 可选原生 CPA 替换后的自定义重启命令 |

## MCP 桥接

`oh-my-cpa mcp` stdio 桥接命令仅读取 `OMCPA_SERVER_URL`、`OMCPA_CPA_MANAGEMENT_KEY` 与可选的 `OMCPA_VERSION`；远程 MCP 端点没有独立配置项。见 [Agent 与 MCP](../features/agent.md)。

## 演示模式

设置 `OMCPA_DEMO_MODE=true` 后，OMC 将基于内置演示数据集启动（每次启动自动重建独立的 `oh-my-cpa-demo.db`），无需真实 CPA 与管理密钥即可浏览所有只读功能，并自动拦截登录、凭据修改、插件执行和外部请求。静态 Cloudflare 演示站点构建方法见 [Cloudflare 演示运维](../../ops/cloudflare-demo.md)。
