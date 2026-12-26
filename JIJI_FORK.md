# JIJI 二开维护规范

本仓库 fork 自 [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api)，在上游**正式生产发布 Tag**（当前为 `v0.2.32`）之上做前后端逻辑二开，不新增数据库迁移。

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
3. **禁用后台在线更新与回滚**
   - 上游更新源固定为 `Wei-Shaw/sub2api`，在线更新会把二开版本替换成上游原版。
   - 由 `admin.JijiUpdateDisabled` 替换更新服务（接入点：`backend/internal/handler/wire.go` 的 `ProvideSystemHandler`），检查更新恒报最新、不访问 GitHub，执行更新/回滚接口返回 403 `ONLINE_UPDATE_DISABLED`；前端 `VersionBadge.vue` 隐藏回滚入口。

## 分支与 tag

| 名称 | 含义 |
| --- | --- |
| `main` | 上游 `main` 的镜像，只做快进同步，**不提交任何二开代码** |
| `jiji/main` | 二开主线，基于上游最新生产 Tag（当前 `v0.2.32`），所有二开改动最终合到这里 |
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
- `deploy/install.sh`、`deploy/docker-deploy.sh` 默认指向上游仓库与镜像，部署时请改用 `ghcr.io/jiji-cc/sub2api` 镜像。
- GHCR 包默认私有，服务器拉取需 `docker login ghcr.io`，或在 GitHub Packages 设置中将其改为公开。
