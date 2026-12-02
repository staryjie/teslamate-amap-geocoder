# Changelog

本项目遵循 [语义化版本](https://semver.org/lang/zh-CN/)，提交信息遵循 Conventional Commits。

## [0.2.1] - 2026-12-02

### Fixed

- 修正 PostgreSQL 集成测试的水位断言：`AfterID` 查全部记录时本来就会返回已解析的 d3，测试改为分别断言“只查未解析”和“查全部”的结果。
- 修正 README 中 0.2.0 的版本引用，统一为 0.2.1。

## [0.2.0] - 2026-12-02

### Added

- 启动时执行一次全量未解析扫描，不再依赖增量水位和 48 小时窗口，解决旧记录一直为 NULL 的问题。
- PostgreSQL 集成测试：覆盖 `EnsureState`、扫描水位、未解析行程/充电查询、CAS 更新、地址去重与哈希碰撞、`Counts`、失败记录清理。
- GitHub Actions CI：gofmt、go vet、`go test -race`、PostgreSQL 18 集成测试。
- GitHub Actions Release：推送 `v*` 标签时构建并推送 `linux/amd64` + `linux/arm64` 镜像到 GHCR，生成 SBOM 和 provenance。
- MIT License、CHANGELOG。
- README 增加 CI 徽章、集成测试、许可证、发布流程和 0.2.0 说明。

### Changed

- 增量扫描在水位模式下遇到“结束时间太新、TeslaMate 可能还没写地址”的记录时停止推进水位，避免漏处理。
- `README.md`、`docs/设计方案.md`、`docs/高德逆地理编码实现.md` 与当前实现全面对齐。
- Dockerfile 支持通过 `VERSION` build arg 注入版本号；发布工作流自动使用 Git 标签。

### Fixed

- 修复 `AMAP_RADIUS=0` 被强制改成 1000、无法表示“不限制”的问题。
- 修复失败记录成功后不清理的问题；CAS 成功后删除 `geocode.failures` 对应行。
- 修复 `sleepUntilNextDay` 在 00:05 之后触发时白等 24 小时的问题。
- 修复 `InsertAddress` 的 `raw` 参数可能被 pgx 当作 bytea 编码的问题。
- 修复 `Counts.UnknownDriveRefs` 同一行程两个 unknown 端点只计 1 的问题，改为按端点计数。
- 修复主程序最终错误直接打印、可能泄露高德 `key=` 的问题；统一使用 `logging.SafeError`。
- 修复 `SafeError` 按字节截断可能切坏 UTF-8 的问题，改为按 rune 截断。
- `OutOfChina` 增加台湾本岛/澎湖包围盒，避免把台湾坐标当作境外跳过。

### Removed

- 删除未使用的 `AMAP_CONCURRENCY`、`FULL_SCAN_INTERVAL`、`SHUTDOWN_TIMEOUT` 配置。
- 删除未使用的 `FailureReady` 和 `MaskCoord`。

## [0.1.2] - 2026-12-02

### Added

- 启动全量扫描，修复旧 NULL 记录不处理的问题。
- 失败记录、启动扫描统计日志。

### Fixed

- 高德空字段返回 `[]` 时的 JSON 解析错误（`businessarea`、`tel` 等）。
- 增量水位在“记录太新”时不再错误推进。

## [0.1.1] - 2026-12-02

### Fixed

- 高德 POI 文本字段兼容空数组，修复 `cannot unmarshal array into Go struct field`。

## [0.1.0] - 2026-12-02

### Added

- 初始版本：高德逆地理编码、WGS84→GCJ02、`fill`/`takeover`、MQTT 触发、CAS 写入、启动全量扫描、Docker 镜像。
