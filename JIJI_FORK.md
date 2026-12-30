# JIJI 二开维护规范

本仓库 fork 自 [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api)，在上游**正式生产发布 Tag**（当前为 `v0.2.33`）之上做前后端逻辑二开，不新增数据库迁移。

## 当前二开特性

1. **Manifold 网关客户端 IP 与终端用户透传**（仅白名单主机生效）
   - 环境变量：`MANIFOLD_CLIENT_IP_HOSTS=<主机名1>,<主机名2>`（不含端口，大小写不敏感；为空时不发送）。
   - 命中白名单主机时：自动写入 `X-Manifold-Client-IP`（解析后的真实客户端 IP）和 `X-Manifold-End-User`（已鉴权 API Key 所属的数字用户 ID `apiKey.User.ID`），支持全部平台（含 Claude / OpenAI / Gemini / Grok 等）。
   - 未命中白名单主机（以及重定向跳出白名单、或未取到合法值）时：无条件删除 `X-Manifold-Client-IP` 与 `X-Manifold-End-User`（含任意大小写变体），防止客户端伪造或泄漏给其他上游。
   - 改动位置：
     - `backend/internal/pkg/manifoldip/jiji_manifoldip.go`
     - `backend/internal/server/middleware/jiji_manifold_client_ip.go`
     - `backend/internal/repository/jiji_manifold_upstream.go`
     - 官方文件接入点（均标 `// JIJI:`）：`router.go`、`api_key_auth.go`、`api_key_auth_google.go`、`http_upstream.go`
2. **流式首字节（TTFB / `: keepalive` 心跳）停表**
   - 对所有 HTTP `2xx` `text/event-stream` 流式响应，在 `resp.Body` 读到首个非空字节时（包括 Manifold 网关在首个 2xx 上游首字节时立刻 Flush 的 `: keepalive\n\n` 注释心跳，以及各上游的首条 SSE 事件）立即停表，并将耗时写入现有 `first_token_ms` 字段（零数据库改动，同步对齐使用记录、Ops 统计与 OpenAI 智能调度评分）。
   - 不改动各平台 SSE 解析循环的提交点：`: keepalive` 仍仅作为 SSE 注释被透传/忽略，不视为“已输出有效内容”，不影响流内错误（`event: error`、`response.failed` 等）的失败判定、0 计费与首字前切号重试；切号重试时新尝试会自动覆盖前一次失败尝试的停表记录。
   - 改动位置：
     - `backend/internal/pkg/streamttfb/jiji_streamttfb.go`
     - `backend/internal/server/middleware/jiji_stream_ttfb.go`
     - 官方文件接入点（均标 `// JIJI:`）：`router.go`、`http_upstream.go`、`gateway_usage_billing.go`、`openai_gateway_usage.go`、`openai_gateway_handler.go`、`openai_chat_completions.go`、`openai_images.go`
3. **禁用后台在线更新与回滚（保留上游新版本提醒）**
   - 上游更新源固定为 `Wei-Shaw/sub2api`，在线更新会把二开版本替换成上游原版。
   - 由 `admin.JijiUpdateDisabled` 包装更新服务（接入点：`backend/internal/handler/wire.go` 的 `ProvideSystemHandler`、`backend/internal/handler/admin/system_handler.go` 的 `GetRollbackVersions`）：`CheckUpdate` 透传原版 `UpdateService` 检查上游最新正式版并保留新版本提醒，但固定覆写 `build_type=source`（前端仅展示新版本提醒、GitHub Release 链接与镜像升级提示，不展示一键更新与回滚入口）；服务端执行更新/回滚及回滚版本列表接口一律返回 403 `ONLINE_UPDATE_DISABLED`；前端 `VersionBadge.vue` 隐藏回滚入口，`zh/en/misc.ts` 调整提示文案。
4. **后台支付订单接口按更新时间增量拉取**
   - 兼容扩展 `GET /api/v1/admin/payment/orders`，新增 3 个可选 Query 参数：`sort_by`（白名单 `created_at` 默认 / `updated_at`）、`sort_order`（`desc` 默认 / `asc`）、`updated_after`（严格 RFC3339 / RFC3339Nano 时间戳，两位小时、点号小数且最多 9 位、时区偏移 `-23:59`~`+23:59`，按闭区间 `updated_at >= updated_after` 过滤；空值、重复参数、非法编码或非法格式均返回 `400`）。
   - 排序附带 `id` 二级 tie-breaker（如 `updated_at DESC, id DESC`；增量拉取推荐使用 `DESC` 并配合下一轮重叠窗口与按 ID 幂等去重——翻页期间若有订单被更新，可能造成当轮出现重复行或该新更新订单移至第 1 页并在下一轮被补齐，但可避免 `ASC + OFFSET` 永久漏掉未变更订单）；分页响应对齐后端最大页大小（`100`），并在 `data` 回显生效的 `sort_by`、`sort_order` 及（传入时的）UTC `updated_after`，对原版前端完全兼容并支持外部扩展自动探测。
   - 改动位置：
     - `backend/internal/service/jiji_payment_orders.go`
     - `backend/internal/handler/admin/jiji_payment_orders.go`
     - 官方文件接入点（均标 `// JIJI:`）：`payment_service.go`、`payment_order.go`、`admin/payment_handler.go`
5. **Cap（`trycap.dev`）自托管 PoW 人机验证**
   - 沿用现有多服务商互斥模型，将 `cap_captcha_enabled`、`cap_captcha_api_endpoint`、`cap_captcha_site_key`、`cap_captcha_secret_key` 存入既有 `settings` KV 表（零数据库迁移），与 Cloudflare Turnstile、腾讯天御、阿里云验证码 2.0 四方互斥。
   - 后端校验强制公网 `https://` 地址（严格 RFC 1123 主机名或公网 IP、校验端口范围，启用与停用状态下均拦截含凭据/非 HTTPS/私网/带 query/非法主机名的脏 URL，公开接口仅在启用且校验合法时下发）、拒绝非法 `site_key`（含 `.` / `..`）、更换实例地址时（含停用态修改或清空后再启用）强制要求重新提供 `secret_key`（防止旧密钥发往新实例）、开启 `ValidateResolvedIP: true` 防 SSRF（客户端构造失败 fail-closed 且禁止 3xx 重定向），向 `<endpoint>/<site_key>/siteverify` 发 `POST` JSON 校验 token（限制响应体大小、日志不回显上游错误文本、异常/空 token 严格 fail-closed），保存设置时探测验证拒绝假令牌的真实 Cap 端点（兼容 `200`/`400`/`404 Token not found`）；保护范围对齐 Cloudflare Turnstile（登录、注册、发邮箱验证码、找回密码、OAuth 建号，复用 `turnstile_token` 字段）。
   - 前端从自建 Cap 实例动态加载 `<endpoint>/assets/widget.js` 并挂载 `<cap-widget>`（自动透传页面 CSP nonce 至 `window.CAP_SCRIPT_NONCE` 与脚本标签、模块级去重在途加载），零新增 npm 依赖，加载失败或自定义元素注册超时后自动清理失败脚本并支持原地重试；路由层沿用 `SetOnUpdateCallback` 热刷新机制，独立超时读取 Cap 配置，仅在启用 Cap 时向 CSP 动态注入配置的 Cap origin 及 `'wasm-unsafe-eval'`（刷新失败时 fail-closed 清空 Cap origin），无需重启生效。
   - 切回上游原版注意：因四家服务商互斥且上游原版不识别 Cap，若当前仅启用 Cap，替换回上游原版镜像前请先在后台切回上游支持的服务商（尤其是开启 `turnstile.required: true` 的部署），避免切回原版后失去验证码保护或拒绝登录。
   - 改动位置：
     - 后端新增：`backend/internal/repository/jiji_cap_captcha_verifier.go`、`backend/internal/service/jiji_cap_captcha_service.go`（及对应单测）
     - 前端新增：`frontend/src/jiji/CapCaptchaWidget.vue`（及对应单测 `frontend/src/jiji/__tests__/CapCaptchaWidget.spec.ts`）
     - 官方文件接入点（关键入口标 `// JIJI:`）：设置/认证/Wire/CSP（`domain_constants.go`、`setting_*.go`、`settings_view.go`、`auth_service.go`、`handler/setting_handler.go`、`handler/admin/setting_handler*.go`、`dto/settings.go`、`security_headers.go`、`router.go`、`wire*.go`）及前端（`CaptchaChallenge.vue`、`SettingsView.vue`、5 个认证视图、类型/Store/i18n）
6. **发信前收件人邮箱有效性前置校验**（纯本地校验，零数据库改动）
   - 发信、入队及写入验证码/重置 Token/通知去重缓存前统一执行收件人地址严格校验：校验 RFC 5322 解析、无换行符（防 Header 注入）、RFC 5321 长度上限（总长 ≤ 254、本地部分 ≤ 64、域名 ≤ 253、单级标签 ≤ 63）、合法点号与域名标签、至少两级域名与合法 TLD（字母或 Punycode），并拦截平台 OAuth 合成域名（`@linuxdo/oidc/wechat/dingtalk-connect.invalid`）与不可投递保留后缀（`.invalid`、`.localhost`、`.local`、`.localdomain`、`.internal`、`.test`、`home.arpa`）。
   - 分层处理：用户主动触发（注册/绑定/OAuth/TOTP/通知邮箱验证码、管理员测试发信）返回 400 `INVALID_EMAIL`（找回密码保持防枚举静默跳过）；后台自动通知（支付成功、订阅到期提醒、余额/配额告警、风控通知、运维告警/定时报表）静默跳过并记日志，不连 SMTP、不误标 `email_sent=true`、不消耗告警限流配额。
   - 改动位置：
     - 后端新增：`backend/internal/service/jiji_email_validation.go`、`backend/internal/service/jiji_email_validation_test.go`
     - 官方文件接入点（均标 `// JIJI:`）：`email_message.go`、`email_service.go`、`email_queue_service.go`、`notification_email_service.go`、`auth_service.go`、`auth_oauth_email_flow.go`、`auth_email_binding.go`、`totp_service.go`、`user_service.go`、`payment_fulfillment.go`、`subscription_expiry_service.go`、`balance_notify_service.go`、`content_moderation.go`、`ops_alert_evaluator_service.go`、`ops_scheduled_report_service.go`

## 分支与 tag

| 名称 | 含义 |
| --- | --- |
| `main` | 上游 `main` 的镜像，只做快进同步，**不提交任何二开代码** |
| `jiji/main` | 二开主线，基于上游最新生产 Tag（当前 `v0.2.33`），所有二开改动最终合到这里 |
| `jiji/feat-xxx` / `jiji/fix-xxx` | 功能/修复分支，从 `jiji/main` 拉出，完成后合回 |
| `upstream/vX.Y.Z` | 上游 tag（本地命名空间，只读，不推送到 origin） |
| `vX.Y.Z-jiji.N` | 我们的发布 tag（如 `v0.2.32-jiji.1`），`X.Y.Z` 为所基于的上游生产版本，`N` 为该版本上的第 N 次二开发布 |

> ⚠️ 不要向 origin 推送不带 `-jiji.` 的纯 `v*` tag（包括 `git push --tags`）——上游 `release.yml` 仅排除了 `!v*-jiji.*`。

## 新克隆后的一次性配置

```bash
git remote add upstream https://github.com/Wei-Shaw/sub2api.git
git config remote.upstream.pushurl DISABLED                                 # 禁止误推上游
git config remote.upstream.tagOpt --no-tags                                 # 上游 tag 不直接落到 v* ...
git config --add remote.upstream.fetch '+refs/tags/*:refs/tags/upstream/*'  # ... 而是放到 upstream/ 下
git fetch upstream
```

## 日常开发

```bash
git switch jiji/main && git pull
git switch -c jiji/feat-xxx
# ... 开发、提交 ...
git switch jiji/main && git merge --no-ff jiji/feat-xxx && git push
```

提交信息沿用上游风格（`feat: ...` / `fix: ...`），二开提交可加 `jiji` scope，如 `feat(jiji): 新增 xxx`，方便同步上游时识别。

### 降低同步冲突的约定

- **新增优于修改**：新逻辑尽量放在新文件 / 新函数 / 新组件中，原文件里只留最小的接入点（一行调用、一个路由注册、一个组件引用）。
- 后端新文件可用 `jiji_` 前缀（如 `internal/service/jiji_xxx.go`），前端放在 `frontend/src/jiji/` 下，一眼可区分二开代码。
- 不改格式、不顺手重构上游代码；不升级依赖（跟随上游）。
- 不新增数据库迁移；如确需存储，优先复用现有 settings 等键值能力。
- 修改上游文件时，在改动处加 `// JIJI:` 注释说明原因。
- `wire_gen.go`、`ent/` 等生成文件冲突时，解决源文件后重新生成，不手工合并。

### 代码审查规范

提交或合回 `jiji/main` 前，对本分支的二开改动执行多轮只读代码审查：

- **仅审二开改动**：只审查本分支相对 `jiji/main` 新增或修改的文件、接入点及相关契约/文档，原版 Sub2API 的其他代码不管、不顺手改动。
- **Codex 循环审查（最多 5 轮）**：按实际改动范围拆分只读审查任务（如后端、前端、二开规范与文档），交由 Codex（模型 `gpt-6.3-astra`）并行审查；第 2 轮起只重审上一轮有修改的部分，某部分无成立问题即结束。审查结论由当前工具逐条核实，只修成立的真正问题（行为错误、安全漏洞、CI/lint 问题、违反本文规范或文档不一致），不在个人风格/措辞偏好上吹毛求疵。
- **Carbon 最终把关（每分支仅 1 轮）**：Codex 全部收敛后，由 Carbon（Antigravity 的 Gemini Carbon 模型）按同样分工整体只读审 1 轮把关；Carbon 报出的问题核实修复后，只交 Codex 复审修改部分，不再让 Carbon 重审。
- **回退与收尾检查**：Codex 不可用时改用当前工具子代理循环审查；Carbon 不可用时跳过最终把关并在交付总结中说明。全部审查通过后重新跑完相关检查（`gofmt`、`go vet`、单测与构建）。

## 同步上游新版本

```bash
git fetch upstream
git tag -l 'upstream/v*' --sort=-v:refname | head -3      # 查看最新正式版

git switch main && git merge --ff-only upstream/main && git push   # 镜像分支同步（可选）

git switch jiji/main
git switch -c jiji/sync-v0.2.33
git merge upstream/v0.2.33          # 解决冲突
# 验证：后端 go test ./...，前端 pnpm build / pnpm test
git switch jiji/main && git merge --no-ff jiji/sync-v0.2.33 && git push
```

## 发布

```bash
git switch jiji/main
git tag -a v0.2.32-jiji.1 -m "release v0.2.32-jiji.1"
git push origin v0.2.32-jiji.1      # 只推这一个 tag
```

推送后 `.github/workflows/jiji-release.yml` 会构建镜像并推送到：

- `ghcr.io/jiji-cc/sub2api:0.2.32-jiji.1`
- `ghcr.io/jiji-cc/sub2api:latest`

也可在 Actions 页面手动触发（可选 `linux/arm64`、或仅构建不推送）。

## 部署注意事项

- **Manifold 网关对接配置**：
  - Sub2API 侧：
    - 设置环境变量 `MANIFOLD_CLIENT_IP_HOSTS=<Manifold 网关主机名>`（不含端口，多个用英文逗号分隔）。
    - 关闭「信任原始转发头」（`security.trust_forwarded_ip_for_api_key_acl`，后台设置里也有），并将 `server.trusted_proxies` 配为 Sub2API 前面反向代理的地址，防止客户端伪造 IP。
    - 之前若在 Sub2API 账号「请求头覆写」里手动配过 `X-Manifold-End-User`，请移除（HTTP/SSE 上游已由本二开逻辑按白名单自动注入与清洗；移除后也可避免启用了 OpenAI WebSocket 上游的非 Manifold 账号把覆写头带出去）。
  - Manifold 侧：
    - 设置环境变量 `TRUSTED_RELAY_CIDRS=<Sub2API 服务器地址或 CIDR>`（网关与管理实例均需配置）。
    - 网关设置中将 `end_user_header` 填为 `X-Manifold-End-User`。
- **升级方式**：在线更新与回滚已禁用，升级一律通过拉取新镜像完成。
- **支付订单增量拉取索引（可选，零迁移）**：
  - 为保持零数据库迁移、可无缝切回原版，仓库不新增 `migrations/*.sql`。订单量较大时，建议在生产 PostgreSQL **事务外单独执行**并发建索引（不阻塞业务读写，但会与同表 DDL / `VACUUM` 冲突）：
    ```sql
    CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_payment_orders_jiji_updated_at_id
      ON payment_orders (updated_at DESC, id DESC);
    ```
  - 建完后可检查有效性（`SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = 'idx_payment_orders_jiji_updated_at_id';`）；若因中途中断遗留 `INVALID` 索引，需先执行下方删索引语句清理后再重建（否则 `IF NOT EXISTS` 会跳过）。
  - 如未来切回原版并希望彻底清理该索引，同样在事务外执行：`DROP INDEX CONCURRENTLY IF EXISTS idx_payment_orders_jiji_updated_at_id;`
- `deploy/install.sh`、`deploy/docker-deploy.sh` 默认指向上游仓库与镜像，部署时请改用 `ghcr.io/jiji-cc/sub2api` 镜像。
- GHCR 包默认私有，服务器拉取需 `docker login ghcr.io`，或在 GitHub Packages 设置中将其改为公开。
