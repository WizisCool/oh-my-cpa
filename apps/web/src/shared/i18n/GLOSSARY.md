# Glossary

One word per concept, per language. The console's copy is read by operators who compare two
windows side by side, so a concept that changes its name between two screens reads as two
different things: "供应商" here and "提供商" there is a support question, not a style preference.

This file is also executable. A row under **Enforced** names the variant the catalogs must not use,
and `pnpm check-i18n` fails on any occurrence of it — including one inside a longer sentence.
Because the gate checks plain substrings, do not add a rejected form that is a valid substring of
an unrelated word (for example, `zh-Hant` avoids enforcing `型別` because `模型別名` contains it;
`zh` avoids enforcing `重置额度` because the verb button `quota.btn_reset_quota` legitimately says
`重置额度` = "Reset quota").

Rows under **Under review** record splits still waiting on a native reader to settle; the gate does
not enforce them, and a translator who settles one moves it up.

## Persian terminology

Terms for `fa`, reviewed by the native Persian-speaking contributor. A credential is not
necessarily an API key; quota, rate limit, balance and credit are distinct. Preserve technical
identifiers and brands. New entries added while synchronizing upstream still need native review.

| Concept | Persian |
| --- | --- |
| dashboard | داشبورد |
| provider / upstream | ارائه‌دهنده / بالادست |
| credential / API key | اطلاعات احراز هویت / کلید API |
| authentication / authorization | احراز هویت / مجوزدهی |
| model alias / model ID | نام سفارشی مدل / شناسهٔ مدل |
| request header | Header درخواست |
| inherit | طبق تنظیمات اصلی |
| tokens / requests per minute (TPM / RPM) | توکن در دقیقه / درخواست در دقیقه |
| request / response | درخواست / پاسخ |
| quota / rate limit | سهمیه / محدودیت نرخ |
| reset credit / balance | اعتبار بازنشانی / موجودی |
| routing / fallback | مسیریابی / جایگزین پشتیبان |
| cached / reasoning tokens | توکن‌های کش‌شده / توکن‌های استدلال |
| pricing / cost | قیمت‌گذاری / هزینه |
| configuration / settings | پیکربندی / تنظیمات |
| agent / plugin | ایجنت / افزونه |
| audit trail / request records | تاریخچه فعالیت‌ها / سوابق درخواست‌ها |
| data retention | نگهداری داده‌ها |
| credential warmup / cooldown / timeout | آماده‌سازی / دورهٔ انتظار / مهلت پاسخ |
| session affinity / failover / BYOK | وابستگی نشست / جابه‌جایی هنگام خرابی / استفاده از کلید شخصی |
| cache hit rate / uncached tokens | نرخ استفاده از کش / توکن‌های کش‌نشده |
| locked price / estimated cost / actual usage | قیمت تثبیت‌شده / هزینهٔ برآوردی / مصرف واقعی |
| Insights / Trends / Ranking | تحلیل مصرف / پایش عملکرد / رتبه‌بندی |
| workspace / playground | فضای کاری / محیط آزمایش |
| streaming / latency / throughput | استریم / تأخیر / توان عملیاتی |
| context / context window | کانتکست / ظرفیت کانتکست |
| auth index | شناسه احراز هویت (Auth Index) |
| idle connection / disabled connection | اتصال بی‌کار / اتصال غیرفعال |
| price book / tooltip / raster image | فهرست قیمت / راهنمای شناور / تصویر پیکسلی |

Credential warmup, cooldown, session affinity, failover and BYOK depend on their actual workflows;
do not conflate them with timeout, fallback or ordinary sign-in.

- Insights analyzes consumption, cost and attribution; Trends monitors performance, quota and
  reliability over time. Use their approved names for the pages, not for ordinary trends in charts.
- A credential is authentication material; an auth index identifies its CPA association and is not
  an authentication method, credential ID or resource ID. Use the English parenthetical when helpful.
- Context is the material given to a model; context window is its capacity. Use «کانتکست» and
  «ظرفیت کانتکست» respectively, not one term for both. Keep unrelated contexts natural.
- Usage is consumption; remaining quota is the allowance left. Do not call used amounts remaining
  quota, and preserve credit, balance and rate-limit distinctions.
- An idle connection remains open but unused; a disabled connection is turned off. Never use
  «اتصال غیرفعال» for idle. Fallback is a backup alternative; failover is switching after failure.
- Prefer «نرخ استفاده از کش» for cache hit rate, not «نرخ اصابت کش»; describe the actual
  numerator and denominator where precision matters. Use «تصویر پیکسلی» for raster, not
  «تصویر شطرنجی». A tooltip is «راهنمای شناور» when its UI location matters.
- In technical UI prefer «استریم» for streaming; explanatory prose may describe the flow naturally.
  Preserve technical identifiers, model names, K/M/B/T, TPM and RPM, currency units, Gregorian
  dates and the configured time zone; language selection does not convert them.

## Enforced

| Language | Concept | Use | Not | Why |
| --- | --- | --- | --- | --- |
| `zh` | provider | 提供商 | 供应商 | The catalog's own count before this table existed: 101 against 7. |
| `zh` | provider | 提供商 | 提供方 | One word across API Connections, OAuth, plugins, and agent capabilities. |
| `zh` | credential | 凭据 | 凭证 | Unified across OAuth, quota, audit, dashboard, settings, and usage views. |
| `zh` | playground | 操练场 | 调试台 | Canonical console term for Playground; synced across UI, docs, and landing page. |
| `zh` | subscription quota | 订阅配额 | 定额配额 | Matches the rest of the quota and trends copy. |
| `zh` | reset credit | 重置卡 | 重置积分 | A single-use Codex entitlement, distinct from a credit balance. |
| `zh` | time window | 统计窗口 | 桶宽 | `dash.window_minutes` renders the full span (`to − from`); avoids leaking internal bucket jargon. |
| `zh` | request header | 请求头 | 协议头 | Standard HTTP terminology across Claude, Codex, and provider settings. |
| `zh` | protocol type | 协议类型 | 协议驱动 | Wire protocol selection in API Connections; avoids internal "driver" jargon. |
| `zh` | session affinity | 会话亲和性 | 粘性会话 | Matches the section heading and capability names. |
| `zh` | session affinity | 会话亲和性 | 粘性路由 | Unified across Routing, Config, and Agent capabilities. |
| `zh` | SIWC binding | SIWC 绑定 | SIWC 分区 | Matches all sibling SIWC UI copy; avoids internal auth-file partition storage jargon. |
| `zh` | auth files | 认证文件 | Auth Files | Avoids unnecessary English leakage in Chinese error messages. |
| `zh` | cost leaderboard | 费用榜 | 总价榜 | Matches `费用` across usage, pricing, and ranking views. |
| `zh` | redaction | 脱敏 | 打码 | Professional operator terminology matching `脱敏诊断包` and `脱敏来源标识`. |
| `zh` | masked secret | 掩码 | 遮罩 | A masked key value is `掩码`; `遮罩` means a UI backdrop overlay. |
| `zh` | token (unit noun) | Token | Tokens | Chinese has no plural; lowercase `tokens` stays only in rate units (`$ / 1M tokens`). |
| `zh` | request ID | 请求 ID | Request ID | Unified across Request Records, Audit Trail, and Playground. |
| `zh` | management key | 管理密钥 | Management Key | Unified across the login page, CPA config, and shell notices. |
| `zh-Hant` | provider | 供應商 | 提供商 | Hong Kong usage, and the catalog's majority: 62 against 42. |
| `zh-Hant` | provider | 供應商 | 提供方 | One word across API Connections, OAuth, plugins, and agent capabilities. |
| `zh-Hant` | provider | 供應商 | 提供者 | Eliminates residual literal translations in Insights. |
| `zh-Hant` | credential | 憑證 | 憑據 | The majority: 147 against 35. 憑據 reads as a paper voucher, not an access credential. |
| `zh-Hant` | key | 金鑰 | 密鑰 | The catalog's majority: 136 against 1. |
| `zh-Hant` | network | 網絡 | 網路 | Hong Kong Traditional Chinese standard. |
| `zh-Hant` | software | 軟件 | 軟體 | Hong Kong Traditional Chinese standard. |
| `zh-Hant` | account | 帳戶 | 帳號 | Hong Kong Traditional Chinese standard. |
| `zh-Hant` | account | 帳戶 | 賬號 | Unified with `帳戶` across OAuth, Auth Files, and Usage Events. |
| `zh-Hant` | token | 權杖 | 令牌 | Unified across OAuth, Auth Files, and Config. |
| `zh-Hant` | console | 控制台 | 主控台 | Hong Kong Traditional Chinese standard; eliminates a 12-vs-13 split. |
| `zh-Hant` | client | 客戶端 | 用戶端 | Hong Kong Traditional Chinese standard (`用戶端` is the Taiwan form). |
| `zh-Hant` | session | 會話 | 工作階段 | Hong Kong Traditional Chinese standard (`工作階段` is the Taiwan form; matches `會話親和性`). |
| `zh-Hant` | parameter | 參數 | 引數 | Hong Kong Traditional Chinese standard (`引數` is a Taiwan conversion artifact). |
| `zh-Hant` | protocol | 協議 | 通訊協定 | Hong Kong IT usage; unified across API Connections and Config. |
| `zh-Hant` | protocol | 協議 | 協定 | Eliminates three-way split (`協議`/`通訊協定`/`協定`). |
| `zh-Hant` | streaming | 串流 | 流式 | Traditional Chinese standard; eliminates `流式` leakage in Config. |
| `zh-Hant` | audit | 稽核 | 審計 | Matches `nav.audit` (`操作稽核`) across Logs, Agent, and System backups. |
| `zh-Hant` | agent | 智能體 | 智慧體 | Hong Kong usage (`人工智能` / `智能體`); eliminates split in Agent, Logs, and Config. |
| `zh-Hant` | click | 點擊 | 點選 | Hong Kong Traditional Chinese standard (`點選` is the Taiwan form). |
| `zh-Hant` | server side | 伺服器端 | 伺服端 | Unified across Agent and Config. |
| `zh-Hant` | debug | 調試 | 除錯 | Hong Kong Traditional Chinese standard. |
| `zh-Hant` | plugin | 外掛 | 插件 | Unified on `外掛` (121 occurrences across Plugins, OAuth, Logs, and Config). |
| `zh-Hant` | data | 資料 | 數據 | Hong Kong Traditional Chinese standard; unified across Trends, Ranking, and Agent. |
| `zh-Hant` | custom | 自訂 | 自定義 | Traditional Chinese standard. |
| `zh-Hant` | prefix | 前綴 | 字首 | Unified across API Connections, Auth Files, and Config. |
| `zh-Hant` | binding | 綁定 | 繫結 | Unified across OAuth and Config. |
| `zh-Hant` | callback | 回呼 | 回撥 | Eliminates Taiwan/Mainland conversion splits in OAuth and System backups. |
| `zh-Hant` | callback | 回呼 | 回調 | Unified with `回呼`. |
| `zh-Hant` | section | 分區 | 分割槽 | Fixes automated conversion artifact (`分割槽` means a disk partition). |
| `zh-Hant` | advanced | 進階 | 高階 | Unified across Config, Usage Events, and System backups. |
| `zh-Hant` | playground | 操練場 | 調試台 | Synced with `zh` `操练场`. |
| `zh-Hant` | subscription quota | 訂閱配額 | 定額配額 | Synced with `zh` `订阅配额`. |
| `zh-Hant` | time window | 統計窗口 | 桶寬 | Synced with `zh` `统计窗口`. |
| `zh-Hant` | request header | 請求標頭 | 協議頭 | Unified with `回應標頭` across API Connections and Config. |
| `zh-Hant` | request header | 請求標頭 | 請求頭 | Unified with `請求標頭` across API Connections and Config. |
| `zh-Hant` | protocol type | 協議類型 | 協議驅動 | Synced with `zh` `协议类型`. |
| `zh-Hant` | reset credit | 重置卡 | 重置積分 | Synced with `zh` `重置卡`. |
| `zh-Hant` | reset credit | 重置卡 | 重設額度 | Unified reset-credit terminology across Quota, Settings, Logs, and Agent. |
| `zh-Hant` | reset credit | 重置卡 | 重設積分 | Unified with `重置卡`. |
| `zh-Hant` | masked secret | 掩碼 | 遮罩 | Synced with `zh` `掩码`; `遮罩` means a UI overlay. |
| `zh-Hant` | token (unit noun) | Token | Tokens | Synced with `zh` `Token`. |
| `zh-Hant` | request ID | 請求 ID | Request ID | Synced with `zh` `请求 ID`. |
| `zh-Hant` | management key | 管理金鑰 | Management Key | Synced with `zh` `管理密钥`. |
| `zh-Hant` | auth files | 認證檔案 | Auth Files | Synced with `zh` `认证文件`. |
| `en` | color | color | colour | Standardizes UI catalogs on US English (`authorize`, `behavior`, `customize`). |
| `en` | itemized | itemized | itemised | Standardizes UI catalogs on US English. |
| `en` | summarized | summarized | summarised | Standardizes UI catalogs on US English. |
| `en` | containerized | containerized | containerised | Standardizes UI catalogs on US English. |
| `en` | SIWC binding | SIWC binding | SIWC partition | Matches all sibling SIWC UI copy. |
| `en` | request headers | request headers | protocol headers | Natural HTTP terminology in provider settings. |
| `ms` | provider | penyedia | pembekal | The majority: 73 against 30. `pembekal` reads as a shop supplier, not an API upstream. |
| `ms` | credential | kelayakan | kredensial | Settled from the catalog majority (176 against 32) and unified across every module. |
| `ms` | gateway | gerbang | get laluan | Matches `nav.group.gateway` (`Gerbang`); eliminates `get laluan` / `gateway` splits. |
| `ms` | gateway (capitalized) | Gerbang | Get laluan | Capitalized form of `get laluan`. |
| `ms` | cooldown | penyejukan | cooldown | Unified on Malaysian `penyejukan` / `sejukkan` across Config and Quota. |
| `ms` | cooldown (capitalized) | Penyejukan | Cooldown | Capitalized form of `cooldown`. |
| `ms` | client | klien | pelanggan | `pelanggan` means a retail customer; `klien` is the technical term used across the console. |
| `ms` | browser | pelayar | penyemak imbas | Shorter, standard Malaysian technical usage (25 against 4 before unification). |
| `ms` | protocol | protokol | pemandu | Fixes literal translation of "driver" (`pemandu` means a car chauffeur). |
| `ms` | interval | selang | baldi | Fixes literal translation of "bucket" (`baldi` means a water bucket). |
| `ms` | priced | ditetapkan harga | berharga | `berharga` means "valuable/precious", not "assigned a price". |
| `ms` | duplicate | pendua | diduakan | `diduakan` means "two-timed / polygamous", not a duplicate key or alias. |
| `ms` | live log | log langsung | ekor hidup | Fixes literal translation of "live tail" (`ekor hidup` means a living animal tail). |
| `ms` | polling | semakan berkala | pengundian | `pengundian` means election voting, not HTTP polling. |
| `ms` | configuration | konfigurasi | tatarajah | Unified on `konfigurasi` across Config and System. |
| `vi` | client | client | máy khách | Caller words (`API key`, `token`, `Agent`) stay in English; `máy khách` reads as a desktop app. |
| `vi` | key | khóa | khoá | One modern accent placement across the catalog. |
| `vi` | authorization | ủy quyền | uỷ quyền | Modern Vietnamese tone placement (`ủy`, not `uỷ`). |
| `vi` | model | model | mô hình | Keeps `model` in English per `STYLE.md`. |
| `vi` | API key | API key | khóa API | Keeps `API key` in English per `STYLE.md`. |
| `vi` | API key (capitalized) | API key | Khóa API | Capitalized form of `khóa API`. |
| `vi` | runtime | Runtime | Thời gian chạy | `Thời gian chạy` means execution duration, not a runtime environment. |
| `vi` | cache | cache | bộ nhớ đệm | Keeps `cache` in English across Dashboard, Pricing, API Connections, and Usage Events. |
| `vi` | net tokens | token ròng | token thuần | Distinguishes `Token ròng` (net tokens) from `Đầu vào thuần` (uncached input). |
| `ru` | provider | провайдер | поставщик | `Поставщик` reads as a goods supplier; an API upstream is a `провайдер`. |
| `ru` | scope | область / охват | обхват | `Обхват` means physical circumference/girth, not an OAuth or metric scope. |
| `ru` | retention | хранение | удержание | `Удержание` means withholding/detention; data and log retention is `хранение`. |
| `ru` | retention (genitive) | хранения | удержания | Genitive form of `удержание`; matches `настройки хранения`. |
| `ru` | price book | справочник цен | price-book | Eliminates untranslated hyphenated English in Usage Events. |
| `ru` | auth file | файл авторизации | auth файл | Eliminates unhyphenated mixed-script calques. |
| `ru` | auth index | индекс авторизации | auth индекс | Unified across Usage Events and Console Settings. |
| `ru` | auth index | индекс авторизации | auth index | Unified across Console Settings diagnostics and quota skip reasons. |
| `ru` | healthy | исправно | здорово | `Здорово` reads colloquially as "Cool!". |
| `ru` | off-peak | внепиковая | вне пиковая | Correct Russian compound adjective spelling. |
| `fa` | Insights | تحلیل مصرف | بینش‌ها | Approved Persian name for the usage-analysis page; avoids literal translation. |
| `fa` | raster image | تصویر پیکسلی | تصویر شطرنجی | Natural technical Persian; `شطرنجی` reads as checkered/pixelated. |
| `fa` | cache hit rate | نرخ استفاده از کش | نرخ اصابت کش | Standard Persian operator wording; avoids literal "impact/hit" phrasing. |
| `fa` | cache hit rate | نرخ استفاده از کش | نرخ هیت کش | Avoids mixing colloquial loanword with the approved interface term. |
| `fa` | context window | ظرفیت کانتکست | پنجره زمینه | Approved technical Persian distinguishing context capacity from literal "window". |
| `fa` | price book | فهرست قیمت | دفتر قیمت | Natural Persian list naming rather than literal "book". |
| `fa` | submit | ارسال | ارسال بازگشت | Avoids malformed calque for form submission actions. |
| `fa` | proxy | پروکسی | پراکسی | Standardizes Persian spelling across Config, Logs, API Connections, OAuth, and Settings. |

The machine-readable half of the table is the `glossary-enforced` block at the end of this file. A
row here without a line there is a row the gate does not check.

## Settled domain distinctions (context-dependent)

These pairs are intentionally distinct and must not be merged by blind search-and-replace:

- **Reseller channel vs transport path (`zh` / `zh-Hant`)**: Use `渠道` for pricing/reseller
  channels (`渠道倍率`, `计费渠道`) and `通道` for physical/protocol lanes (WebRTC `数据通道` /
  `資料通道`, Meta connection pool `通道`).
- **Reporting management panel vs API caller client (`ranking.ts`)**: Community Ranking's
  `ranking.table.clients_label`, `ranking.terms.sent_client`, and `ranking.table.client_reported`
  identify the reporting management panel (Oh-My-CPA, Keeper, EasyCLIProxyAPI), so they use
  `管理端` / `Panel` / `Bảng quản lý` / `Панель` — never `客户端` / `client`, which refers to API
  callers such as Claude Code or Codex.
- **OpenRouter floating alias (`pricing.match.alias`)**: Retains `浮动别名` / `浮動別名` /
  `Floating alias` / `Alias terapung` / `Bí danh động` / `Плавающий псевдоним` because it refers
  specifically to OpenRouter's unpinned `~vendor/...-latest` pointer tier, distinct from
  user-configured CPA model aliases (`模型别名`).
- **Reset credit (noun) vs reset quota (verb) vs prepaid account credit**: Use `重置卡` (`zh` and `zh-Hant`) /
  `reset credit` for redeemable Codex reset credits; keep `重置额度` / `重置額度` /
  `Reset quota` for the verb button (`quota.btn_reset_quota`); keep `Credit 余额` / `Credit 餘額` /
  `Credit balance` (`quota.col_credit_balance`) for prepaid upstream account credit balances.
- **Dashboard time window vs chart interval**: `dash.window_minutes` renders the entire selected
  range (`to − from`), so it reads `统计窗口：{n} 分钟` / `統計窗口：{n} 分鐘` / `{n}-minute window` /
  `Tetingkap {n} minit` / `Cửa sổ {n} phút` / `Окно {n} минут`; per-bar aggregation intervals in
  Insights read `interval` / `时间段`.
- **Gateway deployment ID (`server_id`)**: Both Gateway Configuration (`cfg.f_server_id`) and Ranking
  settings (`ranking.drawer.cpa_server_id`) render the same CPA `server_id` UUID, so both use
  `网关部署 ID` / `閘道部署 ID` / `Gateway deployment ID` across all locales.
- **Request Records page parity**: Sidebar `nav.usage_events` and page heading `events.title` agree
  across all locales (`Request Records` / `请求记录` / `請求記錄` / `Rekod Permintaan` /
  `Bản ghi request` / `Записи запросов`) and are gated by `NAV_PAGE_TITLE_PARITY`.
- **Time/quota window vs GUI popup window (`zh-Hant`)**: Time, quota, and context windows use `窗口`
  (`配額窗口`, `統計窗口`, `窗口預熱`), while browser or modal popups keep `視窗` (`授權視窗`).
- **Audit source network vs host IP (`audit.field_ip`)**: Audit events store a masked network prefix
  (`/24` for IPv4, `/64` for IPv6) rather than an individual host address, so the label stays
  `Source network` / `来源网络` / `來源網絡` / `Rangkaian sumber` / `Mạng nguồn` / `Исходная сеть`.

## Under review

| Language | Concept | In use | Question |
| --- | --- | --- | --- |
| `ru` | insights | Аналитика, Инсайты | `Аналитика` reads as native operator copy; `Инсайты` is jargon. A native reader decides whether the analytics metaphor holds for the multi-dimensional comparison page. |

## Terms this console keeps in English

Product names (Devin, Claude Code, Codex, OpenRouter), protocol names (OAuth, SSE, MCP, Base URL),
units the operator reads as units (`ms`, `TPS`, `RPM`), and the `stdio` transport are written the
same way in every catalog. They are proper nouns, not untranslated copy, and `pnpm check-i18n`
does not report them.

## Numbers, dates and placeholders

Placeholders (`{n}`, `{count}`) keep their name and their count across languages; ICU plural
branches are per language, and a language without plural inflection keeps a single `other`. A
catalog sentence holds words, not digits: dates and times are formatted through `Intl` with the
reading language's locale.

Numbers are the deliberate exception. Grouping and compact suffixes (`1,234`, `12.3K`) come from
`Intl.NumberFormat('en')` in every language, including the ones that write Chinese numerals, because
a separator that changes between two catalogs makes two tables disagree about the same column, and
the reading an operator compares is built from digits. `apps/web/src/shared/types/tokenDisplay.ts` is where that
formatting lives; the Chinese `亿`/`万` steps it uses above ten thousand are part of the same
formatter, not of a catalog.

## Enforced spellings, for the gate

```glossary-enforced
zh	供应商	提供商
zh	提供方	提供商
zh	凭证	凭据
zh	调试台	操练场
zh	定额配额	订阅配额
zh	重置积分	重置卡
zh	桶宽	统计窗口
zh	协议头	请求头
zh	协议驱动	协议类型
zh	粘性会话	会话亲和性
zh	粘性路由	会话亲和性
zh	SIWC 分区	SIWC 绑定
zh	Auth Files	认证文件
zh	总价榜	费用榜
zh	打码	脱敏
zh	遮罩	掩码
zh	Tokens	Token
zh	Request ID	请求 ID
zh	Management Key	管理密钥
zh-Hant	提供商	供應商
zh-Hant	提供方	供應商
zh-Hant	提供者	供應商
zh-Hant	憑據	憑證
zh-Hant	密鑰	金鑰
zh-Hant	網路	網絡
zh-Hant	軟體	軟件
zh-Hant	帳號	帳戶
zh-Hant	賬號	帳戶
zh-Hant	令牌	權杖
zh-Hant	主控台	控制台
zh-Hant	用戶端	客戶端
zh-Hant	工作階段	會話
zh-Hant	引數	參數
zh-Hant	通訊協定	協議
zh-Hant	協定	協議
zh-Hant	流式	串流
zh-Hant	審計	稽核
zh-Hant	智慧體	智能體
zh-Hant	點選	點擊
zh-Hant	伺服端	伺服器端
zh-Hant	除錯	調試
zh-Hant	插件	外掛
zh-Hant	數據	資料
zh-Hant	自定義	自訂
zh-Hant	字首	前綴
zh-Hant	繫結	綁定
zh-Hant	回撥	回呼
zh-Hant	回調	回呼
zh-Hant	分割槽	分區
zh-Hant	高階	進階
zh-Hant	調試台	操練場
zh-Hant	定額配額	訂閱配額
zh-Hant	桶寬	統計窗口
zh-Hant	協議頭	請求標頭
zh-Hant	請求頭	請求標頭
zh-Hant	協議驅動	協議類型
zh-Hant	重置積分	重置卡
zh-Hant	重設額度	重置卡
zh-Hant	重設積分	重置卡
zh-Hant	遮罩	掩碼
zh-Hant	Tokens	Token
zh-Hant	Request ID	請求 ID
zh-Hant	Management Key	管理金鑰
zh-Hant	Auth Files	認證檔案
en	colour	color
en	itemised	itemized
en	summarised	summarized
en	containerised	containerized
en	SIWC partition	SIWC binding
en	protocol headers	request headers
ms	pembekal	penyedia
ms	kredensial	kelayakan
ms	get laluan	gerbang
ms	Get laluan	Gerbang
ms	cooldown	penyejukan
ms	Cooldown	Penyejukan
ms	pelanggan	klien
ms	penyemak imbas	pelayar
ms	pemandu	protokol
ms	baldi	selang
ms	berharga	ditetapkan harga
ms	diduakan	pendua
ms	ekor hidup	log langsung
ms	pengundian	semakan berkala
ms	tatarajah	konfigurasi
vi	máy khách	client
vi	khoá	khóa
vi	uỷ quyền	ủy quyền
vi	mô hình	model
vi	khóa API	API key
vi	Khóa API	API key
vi	Thời gian chạy	Runtime
vi	bộ nhớ đệm	cache
vi	token thuần	token ròng
ru	поставщик	провайдер
ru	обхват	область
ru	удержание	хранение
ru	удержания	хранения
ru	price-book	справочник цен
ru	auth файл	файл авторизации
ru	auth индекс	индекс авторизации
ru	auth index	индекс авторизации
ru	здорово	исправно
ru	вне пиковая	внепиковая
fa	بینش‌ها	تحلیل مصرف
fa	تصویر شطرنجی	تصویر پیکسلی
fa	نرخ اصابت کش	نرخ استفاده از کش
fa	نرخ هیت کش	نرخ استفاده از کش
fa	پنجره زمینه	ظرفیت کانتکست
fa	دفتر قیمت	فهرست قیمت
fa	ارسال بازگشت	ارسال
fa	پراکسی	پروکسی
```
