# 操练场与模型

## 操练场

在 **运行 → 操练场** 选择已存在的客户端密钥与 live `/v1/models` 中的调用点发起实时对话测试（请求将按真实流量计入该密钥配额）。单会话记录与用户自定义参数预设保存在服务端偏好中（`playground_session` 与 `playground_presets`，仅保存密钥指纹，不保存明文密钥）。

每轮对话自动记录实时遥测（TTFT、按控制台口径计算的生成 TPS、总耗时、输入/输出/推理 Token、基于价格表服务端核算的预估费用与结束原因），支持 Rendered/Raw/JSON 视图切换、一键换模型重跑与并排对比，以及提供 JSON/cURL/Python/TypeScript 代码片段、合并 SSE 事件时间线、阶段耗时瀑布与请求日志直链的 Inspect 调试面板。反向代理请禁用响应缓冲并将读超时设为高于 15 秒心跳间隔，刷新页面可无损重连最近 15 分钟内的服务端执行日志。

## 模型目录

`/model-square` 页面使用首个已配置的客户端密钥读取 CPA 实时的 `/v1/models`，并从本地同步的 OpenRouter 目录缓存（`pricing_upstream_catalog`）叠加模型规格与推理元数据。
