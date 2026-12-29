# 原生可执行文件

[GitHub Releases](https://github.com/WizisCool/oh-my-cpa/releases) 为 Darwin（macOS）、Windows、Linux 与 FreeBSD 提供 **amd64** 与 **arm64** 预编译包（Unix 为 `.tar.gz`，Windows 为 `.zip`）。可执行文件已内嵌前端控制台与 IANA 时区库，无需安装 Node、Go 或 Docker，HTTPS 使用系统证书库；CPA 仍需独立安装（v8.1.29+）。Darwin 与 Windows 二进制未签名，请务必先核对 SHA-256 校验和。

以 Linux amd64 为例：

```bash
VERSION=MAJOR.MINOR.PATCH
OS=linux
ARCH=amd64
ASSET="oh-my-cpa_${VERSION}_${OS}_${ARCH}.tar.gz"
mkdir -p oh-my-cpa && cd oh-my-cpa &&
curl -fLO "https://github.com/WizisCool/oh-my-cpa/releases/download/v${VERSION}/${ASSET}" &&
curl -fLO "https://github.com/WizisCool/oh-my-cpa/releases/download/v${VERSION}/checksums.txt" &&
grep -F "  $ASSET" checksums.txt | sha256sum -c - &&
tar -xzf "$ASSET" &&
cp -n .env.example .env &&
chmod 600 .env
```

Windows 可从同一发布页下载 `.zip` 与 `checksums.txt`，用 PowerShell `Get-FileHash -Algorithm SHA256` 比对后执行 `Expand-Archive`，复制 `.env.example` 为 `.env` 并用文件系统 ACL 限制目录与 `.env` 访问权限。

编辑 `.env` 设置 `OMCPA_MASTER_KEY`（64 位十六进制随机串）、`OMCPA_CPA_BASE_URL`、`OMCPA_CPA_MANAGEMENT_KEY` 与一致的 `TZ`；保持 `OMCPA_VERSION` 留空以保留构建内嵌版本号。模板默认监听 `127.0.0.1:8080` 并把 SQLite 存在工作目录下的 `./data`。然后运行 `./oh-my-cpa`（Windows 为 `.\oh-my-cpa.exe`），验证[安装与连通性](troubleshooting.md) 后打开 `http://127.0.0.1:8080/`。

原生部署升级步骤：先停止 `oh-my-cpa` 进程，备份 `.env` 与数据目录，校验并解压新版本包后替换可执行文件，保持原工作目录、`.env` 与数据目录不变再次启动。

## 作为服务运行

请使用专用运行账号托管进程、保持其工作目录不变，并用 Unix 权限或 Windows ACL 收紧 `.env` 与数据目录的访问。原生安装不要求容器使用的 `10001:10001` 用户。保持 `OMCPA_VERSION` 为空，以显示可执行文件内嵌的发布版本号。

## 升级原生安装

Windows、Linux、macOS 与 FreeBSD 原生部署均支持在控制台**系统信息**页中**一键升级 Oh My CPA 与本机运行的 CLIProxyAPI**：

- **Oh My CPA 自我升级**：下载新版本的 Ed25519 签名清单（`release-manifest.json` + `.sig`），核验平台压缩包 SHA-256 后**仅提取可执行文件**（完整保留 `.env` 与 `data/`），停服前执行 `updater probe` 预检，随后原子替换并在原工作目录重启。直接启动与自定义重启命令模式会通过独立辅助进程校验 `/api/healthz`（状态与目标版本）并在失败时自动回滚；在 `systemd` / `launchd` / NSSM / WinSW 托管模式下，新进程在监听端口就绪时标记完成（配置加载后的受控启动错误会触发 Layer 1 自回滚），在允许保留分离辅助进程的托管器下还会由独立监控进程在 `OMCPA_UPDATER_HEALTH_TIMEOUT` 内校验 `/api/healthz` 并回滚（注意 `systemd` 默认 `KillMode=control-group` 会在停止服务时清理同 cgroup 子进程；如需在 `systemd` 下获得配置加载前的独立挂起/崩溃回滚，请将单元设为 `KillMode=process` 或委托给独立 `oh-my-cpa updater serve --mode native`）。
- **CLIProxyAPI 一键升级**：自动定位 `OMCPA_CPA_BASE_URL` 对应的本机 `cli-proxy-api` / `cli-proxy-api.exe` 进程（或使用 `OMCPA_CPA_BINARY_PATH`），通过上游 `checksums.txt` 校验压缩包（Linux 自动识别 glibc / `no-plugin` 变体），停服前在定位到配置文件时执行 `-check-config` 预检（未找到配置文件时回退到 `-h` 基本可执行检查），仅替换可执行文件（保留 `config.yaml`、`auths/`、`logs/` 与 `plugins/`）并重启校验 `/healthz`、v8 管理接口与目标版本号，失败自动回滚。若 CPA 由系统级服务（如系统 `systemd` 单元）托管，重启需要具备对应服务管理权限，或配置 `OMCPA_CPA_RESTART_COMMAND` / 通过具备服务权限的独立 `oh-my-cpa updater serve --mode native` 与 `OMCPA_CPA_UPDATER_URL` 委托执行。
- **定时自动更新**：可在 **OMC 设置 → 自动刷新与更新** 中按需开启**自动更新 Oh My CPA**与**自动更新 CLIProxyAPI**。

对于 `systemd`、`launchd`、NSSM、WinSW 或 Windows Service 托管进程，OMC 会自动识别服务托管方式并在退出前完成替换；若 `systemd` 配置为 `Restart=no`（或 `on-abnormal` / `on-abort` / `on-watchdog`），可设置 `OMCPA_UPDATER_RESTART_COMMAND`。若二进制目录归属 root（仅配置重启命令无法解决目录写权限问题），请以具备目录写权限的账号运行独立 `oh-my-cpa updater serve --mode native` 并通过 `OMCPA_UPDATER_URL` 委托更新：需显式设置 `OMCPA_UPDATER_OMC_BINARY`（独立更新器据此接管 OMC）、`OMCPA_UPDATER_SERVICE_NAME` 或 `OMCPA_UPDATER_RESTART_COMMAND`，以及可选的 `OMCPA_UPDATER_OMC_HEALTH_URL`（默认按 `OMCPA_LISTEN_ADDR` 与 `OMCPA_BASE_PATH` 推导回环健康地址）。

如需手动升级：单独停止 OMC，备份 `.env` 与数据目录，另行校验并解压新版压缩包，只替换可执行文件后在原工作目录启动。迁移只能向前：回到旧版可执行文件需要恢复对应的数据备份。
