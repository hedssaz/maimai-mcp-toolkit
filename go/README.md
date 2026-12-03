# Go 版公开 MCP

Go 实现和现有 Rust 版并列，不启动 Rust 或 Python 子进程。Go 版是迁移预览；默认不替换现有 Rust 二进制、配置或状态库。

构建：`go -C go build -trimpath -o bin/maimai-public ./cmd/maimai-public`。

MCP 客户端将 command 指向 `go/bin/maimai-public` 的绝对路径，cwd 指向仓库根目录。曲库默认从 `./data` 读，可用 `MAIMAI_DATA_DIR` 切换。Go 版独立使用 `data/go-state`，可用 `MAIMAI_GO_STATE_DIR` 切换。暂不导入或写入 Rust 版 SQLite，也不迁移旧 OAuth 绑定、QQ 快照与群榜。需要保留原状态时继续使用 Rust 版。

水鱼受保护查询使用 `DIVING_FISH_CLIENT_ID` 和 `DIVING_FISH_CLIENT_SECRET`；账号须已授权应用。公开 B50 不需要这些变量。不要把服务密钥写入仓库或 MCP 参数。绘图可设置 `MAIMAIDX_STATIC_DIR`、`MAIMAIDX_COVER_CACHE_DIR`、`MAIMAIDX_RENDER_OUTPUT_DIR`。

## 验证

- `go -C go test -race ./...`
- `go -C go vet ./...`
- `python3 go/scripts/check-stdio.py go/bin/maimai-public`

stdio smoke 测试逐字段比较 60 项工具合同并测试主要入口。冻结合同来自 `contracts/public/`；更新后运行 `go -C go generate ./cmd/maimai-public` 重新嵌入。工具清单一致不等于业务完全等价。绘图使用 Go 布局，不承诺与原图像素一致。第三方服务、资源和真实账号交互需要另外验证。

### 已知差异

- 群排行用独立缓存和后台刷新；结果格式、拟合指数、别名/模糊匹配及任务调度仍需逐项与 Rust 核对。
- 公开工具名称与参数 schema 不变；保留的旧 Developer-Token 工具不再绑定密钥，水鱼网页登录不从 MCP 传账号密码。
- 绘图支持本地封面以及替代字体，尚未复刻 Rust 的每种模板、资源下载和像素输出。
- 运行迁移先用空状态目录验证，不要把这个预览当作已有部署的无损原地升级。
