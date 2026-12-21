# CLIProxyAPI v8 集成契约

Oh My CPA 要求底层网关为 **CLIProxyAPI（CPA）v8.1.29 及以上版本**，且除 CPA 豁免的插件托管路径外仅调用 `/v8/management` 管理接口。网关运行 CPA v8.1.29+ 与配置文件仍保持旧版 v7 YAML 格式是两件彼此独立的事（[英文原版](../cpa-v8-compat.md)）。

## 最低 CPA 版本与 `/v0/management` 退役替换

OMC 已彻底移除全部非插件 `/v0/management/*` 读取，对应 v8 替代契约如下（最低要求 CPA **v8.1.29**）：

| 原 `/v0/management` 读取 | v8 替代接口 | 说明 |
| --- | --- | --- |
| `GET /v0/management/config.yaml` | `GET /v8/management/config.yaml?raw=true` | CPA v8.1.29 新增；原样返回磁盘字节（不做 v8 投影或改写），附带与常规 v8 GET 一致的强 `ETag`、`Cache-Control: no-store`、`X-Content-Type-Options: nosniff` 与 `X-CPA-SERVER-ID`，用于旧版布局识别与写前加密备份。 |
| `GET /v0/management/config` | `GET /v8/management/config/config-version`（`If-None-Match`）/ `GET /v8/management/config.yaml` | CPA 保存配置后异步应用热重载且不在 `/v8/management` 暴露单独的运行态配置版本号；`StateCoordinator` 基于 v8 配置 ETag 与 YAML 修订号对账，并在冷启动或配置变更后设置 30 秒有界宽限截止时间（在截止时间之后至少完成一次同基线代次无漂移的 v8 凭据/API 密钥闭环复查前持续于 `304` 时追赶异步更新的 `auth_index`），宽限期关闭后保持低频 2 分钟周期性运行态身份复核以兜底超慢热重载。同时凭据模型缓存在强 ETag 写入或变化后启用 30 秒禁缓存宽限窗口（`configWriteReloadGrace`）以降低将重载前的 `/credentials/models` 结果缓存到新 ETag 下的风险（若某个重载前请求在 30 秒窗口结束后才返回完成，仍可能在新 ETag 下按常规 30–45 分钟 TTL 缓存）。 |
| `GET /v0/management/debug` | `GET /v8/management/config/config-version` | 直接探测 v8 配置版本接口且不回退探测 `/v0/management`：`404`/`405`/`501` 归类为 `cpa_management_disabled`，非 `8` 的 `2xx` 响应归类为 `cpa_v8_required`，临时网络错误、`401` 或 `5xx` 保持未决状态。 |
| `GET /v0/management/<family>-api-key`、`GET /v0/management/openai-compatibility` | `GET /v8/management/config/api-keys/<family>` | CPA v8.1.7+ 直接在 v8 配置树 JSON 读取结果中为各密钥（及无密钥的 `openai-compatibility` 分组）注入 `auth_index`；写回 CPA 前由 OMC 自动剥离。 |
| 插件自定义管理路由 `/v0/management/<plugin>/*` 与资源 `/v0/resource/plugins/<id>/*` | CPA 明确豁免 | 仅保留在受信任的插件托管边界内（`internal/cpa/management/client_plugin_host.go`、`internal/api/management_plugin_host.go`）。 |

## 能力探测与插件协议边界

- **v8 门禁**：`internal/cpa/management/v8_gate.go` 直接探测 `/v8/management/config/config-version` 且不再访问 `/v0/management`：`404`/`405`/`501` 报告“管理接口不可用（`cpa_management_disabled`）”，`2xx` 但返回值不为整数 `8` 时报告“版本不兼容（`cpa_v8_required`）”，临时网络错误、`401` 与 `5xx` 不缓存为失败。
- **插件多入口身份识别与运行态契约**：在 CPA v8.1.29 及以上版本中，`/v8/management/plugins` 对已注册插件额外返回运行态 `priority`、`fused`（熔断状态）、64 位十六进制 `artifact_sha256`、单调正 64 位无符号整数 `runtime_generation`（OMC DTO 以十进制字符串输出，避免 JavaScript 超过 `2^53-1` 时丢精度）与活跃 `management_routes`（已禁用或熔断插件为空数组，未注册或旧版网关省略）；OMC 按白名单、路径编码安全与按方法区分的保留路径规则做有界投影，并优先通过作用域路由 `/v8/management/plugin-routes/<id>/<subpath>`（携带 `X-CPA-Plugin-Generation` 与可选 `X-CPA-Plugin-SHA256`）原子调用插件自有管理路由。凡请求携带显式 `X-CPA-Plugin-Generation`/`X-CPA-Plugin-SHA256` 断言头却无法校验（含核心保留路径、非 wire-safe 路径或缺少 v8 身份的网关）、在 v8 网关下已将 wire-safe 调用归属到具体插件（经 `X-OMC-Plugin-ID`、同源 `Referer`、已声明 `management_routes`、`/plugins/<id>` 路径提示或匹配已列插件 ID 的首段）但目标缺失/熔断/停用/缺少有效 `runtime_generation`，或 `/v8/management/plugins` 返回临时 `5xx` 错误时，均 fail-closed 拒绝而绝不静默降级；自动升级默认将托管插件页面绑定至自身插件 ID，跨插件调用需直接访问目标插件的作用域路由 `/v8/management/plugin-routes/<id>/<subpath>` 或显式指定 `X-OMC-Plugin-ID`。仅在未携带任何显式断言头，且属于核心保留路径、网关不支持 v8 运行态身份（`404`/`405`/`501` 或缺少身份字段）、旧版路径非 wire-safe，或 v8 网关下请求完全未归属任何插件时，才允许按遗留 `/v0/management/<subpath>` 无作用域透传。插件声明的 `oauth_provider_entries` 会映射为各自的登录卡片、品牌图标与发行凭据分组，同时以插件主图标作为回退，确保凭据列表、配额与请求日志中的显示一致。OAuth 登录报错信息经统一脱敏截断（去除回调参数、会话 ID、表单密钥与邮箱，最长 300 字符）后再展示。
- **插件商店多语言元数据**：目录中的标题与描述按控制台语言精准匹配并保留简繁体差异，未译字段自动回退至基础元数据，而插件 ID、来源信任等级与安装目标不受翻译字段影响。
- **旧版配置文件无损兼容**：仅读取或浏览页面不会改写 CPA 的旧格式 `config.yaml`；首次在控制台执行配置写入时，OMC 会先通过 `GET /v8/management/config.yaml?raw=true` 完整读取并加密保存原 YAML 备份（支持随时下载恢复），再委托 CPA 完成配置合并与结构升级。针对 CPA v8.0.31–v8.1.28 会通过 `/config/config-version` 返回 `8` 但忽略 `?raw=true`（响应体为 v8 投影 YAML 而 `ETag` 仍为原始磁盘字节 SHA-256），或中间代理省略/弱化 `ETag` 的情况，`StoredConfigYAML` 强制要求响应携带与响应体字节完全一致的强 64 位十六进制 SHA-256 `ETag`，缺失、弱化或不匹配时立即返回 `ErrManagementV8Required`（`cpa_v8_required`），绝不保存或写入未经验证的配置。整族供应商写回同样要求 `GET /v8/management/config/api-keys/*` 携带强 `ETag`，使读取快照与写时 `If-Match` 版本严格绑定；任何位于 OMC 与 CPA 之间的反向代理或中间层必须在 `/v8/management/config.yaml?raw=true`（及 `/v8/management/config.yaml`）与 `/v8/management/config/*`（包含 `/v8/management/config/config-version` 及各 `/v8/management/config/api-keys/*` 供应商家族端点）上同时完整保留强 `ETag`。若中间层剥离或弱化了家族读取的 `ETag`，OMC 会 fail-closed 拒绝写入并返回 `ErrConfigRevisionProofMissing`（`provider_revision_proof_missing`），不再误报为 `cpa_v8_required`。

## 读写语义与一致性保障

- **DTO 严格投影**：普通控制台接口返回手写白名单结构体，严格区分缺失、`null`、显式 `0` 与显式 `false`；明文密钥与认证文件仅通过带审计门禁的专用端点释放。
- **修订号校验与 250ms 写合并**：控制台外观层与 Agent 的配置编辑在服务端串行写锁下校验当前修订号与修改路径（冲突返回 `config_conflict`，校验失败返回 `config_rejected`），并在每次改写前自动保存一份加密快照；高频开关、标量与路由状态经 `StateCoordinator` 在 250ms 窗口内防抖合并写入（传递请求头 `X-OMC-Sync: 1` 可强制同步直写），而结构化整段配置保存与 Agent 写入前会自动排空挂起批次，保证修订号严格对齐。经由 OMC 代理的原生插件页面配置写入（`plugin_page_proxy`）同样受串行写锁与写前加密备份门禁约束，但保留 CPA 原生的后写覆盖（last-write）语义，不提供控制台外观层的修订号冲突校验契约（详见 [系统架构](../dev/architecture.md)）。
- **外部配置同步**：OMC 在串行写门之外通过轻量的 `/v8/management/config/config-version` 强 `ETag` 条件探测（`If-None-Match`）定期对账外部文件修改或其他管理客户端写入；由于 CPA 保存后异步应用热重载且不在 `/v8/management` 暴露单独的运行态修订号，`StateCoordinator` 基于 v8 配置 ETag 与 YAML 修订号对账，并在冷启动或配置 ETag / 修订号变更后设置 30 秒有界宽限截止时间，在此期间及截止时间之后至少一次同基线代次的成功闭环复查确认无漂移之前，即使遇到 `304` 仍复查 v8 凭据与 API 密钥切片以捕获异步热重载落位后的新 `auth_index`（闭环复查通过后恢复零额外请求的 `304` 短路，并保留每 2 分钟一次的低频周期性运行态身份复核以兜底超过 30 秒才完成的热重载）。凭据模型缓存同样在强 ETag 写入或变更后的 30 秒宽限窗口（`configWriteReloadGrace`）内暂不缓存 `/credentials/models` 响应，以降低将重载前模型列表缓存到新 ETag 下的风险；若某个重载前请求在 30 秒宽限窗口结束后才完成返回，仍可能在新 ETag 下按常规 30–45 分钟 TTL 缓存。仅当基线缺少强 `ETag`、`200` 探测响应省略或弱化强 `ETag`（或 `304` 响应携带弱/不匹配 `ETag`——当 OMC 已有强基线 `ETag` 时，条件请求返回无 `ETag` 头的 `304` 会被视为可靠响应，不会触发 YAML 回退）、网关对条件探测返回 `404`/`405`/`501`，或返回非 `200`/`304` 的 `2xx` 或非 `8` 响应体时，才自动回退为每周期单次 `GET /v8/management/config.yaml` 修订号比对；其他错误状态码（包括代理对 `If-None-Match` 返回 `412`）会直接作为刷新错误上报而不会回退读取 YAML，遇到此类代理时可通过设置 `OMCPA_STATE_CONDITIONAL_REFRESH=false` 手动关闭条件探测。发现基线变化后会先替换完整内存快照，再通知已连接的控制台；读取失败时保留上次成功的基线并继续重试。待写入批次在首次写入前校验基线，发现过期则报告冲突并重新加载上游状态。
- **敏感词映射与 Claude 规则**：诸如 `sensitive-words-replace` 等用户自定义映射表按完整映射对象在对应配置路径更新，避免把任意短语直接拼接进 URL。
- **API 密钥连接复用**：API 接入编辑器分别呈现连接组的连接复用池（connection pool）默认值和各密钥的覆盖值；各字段独立解析继承关系，保留显式 `false`/`0` 与空覆盖块语义。
- **挂起元数据重映射的显式恢复**：分组创建、编辑、删除或跨协议迁移前，OMC 会在 SQLite 中持久化不含明文凭据的预写重映射意图（`omc_pending_provider_remaps`），在 CPA 回读校验通过后于同一 SQLite 事务内原子迁移本地元数据覆盖层并清除意图。未提交意图在原请求仍可能在途时保持挂起，仅当在途窗口（或自当前进程启动起算的重启宽限期）结束且源分组仍未变化（其中未提交删除还要求源分组仍在原索引位置且家族长度未缩减）时才自动清理；若进程中断或外部并发改动导致未提交删除的源分组消失，且该源分组为同密钥/无密钥/共享 `auth_index`/同名称同端点兼容兄弟分组、家族长度未缩减或目标位置之前的条目发生移位，OMC 会保留挂起状态并阻止受影响家族的位置写入（`503 provider_metadata_unverified`），而不是靠布局猜测或误移位。运维人员可通过 `GET /api/v1/management/providers/pending-remaps` 查看脱敏诊断信息、`manual_resolution_ready`、当前强 `config_version`、`source_present`/`prefix_matches`/`next_matches` 与按分组身份绑定的有序成员令牌（`live_membership_tokens`），核实 CPA 实际配置后通过带审计门禁的 `POST /api/v1/management/providers/pending-remaps/{id}/resolve` 提交 `action: "reconcile"`、`"apply_shift"` 或 `"discard"`。`"apply_shift"` 与 `"discard"` 均会在未提交意图仍处于等待窗口内、或 CPA 当前强 `config_version` 仍等于原 `If-Match` 前置修订号时拒绝执行（`409 provider_metadata_unverified`），并要求携带 `expected_membership_tokens`（家族为空或含不可区分兄弟时携带 `expected_config_version`）防止基于过期或乱序视图误操作（`409 provider_stale_identity`）；其中 `"apply_shift"` 仅适用于删除意图，除要求源分组已不在 CPA 中外，还强制校验目标索引之前的前置位置保持不变（`prefix_matches: true`）且预期后继位于目标索引或尾部删除长度已缩减（`next_matches: true`）——仅确认源分组消失并不足以保证偏移对齐，若前置位置或预期后继不匹配，请人工核对覆盖层后改用 `"discard"` 清除意图。校验通过后的覆盖层移位与意图清除在同一 SQLite 事务内原子提交；由于 `providerWrites` 仅串行化 OMC 自身写入而无法锁定外部直连 CPA 的客户端，运维人员在核对并执行挂起恢复期间应避免对同一家族并发执行外部 CPA 编辑。如需降级至不支持无密钥回读的旧版 OMC，请先通过 `GET /api/v1/management/providers/pending-remaps` 确认并排空全部挂起任务后再执行降级。
- **多路径非原子变更坦诚回报**：涉及跨多个 CPA 接口的复合配置操作在写入前必须落盘加密备份；如中间某一步失败，直接如实回报状态而不虚构“事务回滚”。

## 凭据恢复与请求结构化证据

- **精确凭据定向重登**：针对单条凭据重新发起 OAuth 登录时，仅当网关确认支持对应生命周期字段且授权会话返回值核对一致后才放行登录链接，绝不会悄悄退化成新建随机账号登录。推理验证确认 `verified=true` 且验证后回读明确显示同一唯一凭据已无凭据级冷却时，OMC 会释放验证开始前在本地观测到的凭据级冷却证据（保留独立的按模型冷却与强制冷却），并尽力在有界超时内刷新配额读数（刷新失败、延迟或跳过时保留原读数，不会导致已完成的验证失败），且当 CPA 实时凭据投影已不再处于冷却状态时以 CPA 状态为准；CPA 返回 `409 verification_not_applied` 时，控制台保留该独立结果而不清除本地冷却证据。
- **结构化用量细节**：用量解码器按允许列表保留请求级扩展观测（模态统计、缓存 TTL 分档、工具调用详情、请求与实际观测图像参数、媒体计数及上游费用等）；超限或未知字段会将记录标为 `is_partial` 而不丢弃主记录，也不会与标准互斥 Token 口径混淆相加。

## 共存原则

安装 OMC 不会私自升级或改动已有 CPA 部署，连通性探活只做管理鉴权验证，**绝不弹出或消费 CPA 用量队列**。与其他管理面板混用时的注意事项见[独立部署](install/standalone.md#与其他管理面板共存)。
