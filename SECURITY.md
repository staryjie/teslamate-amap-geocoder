# 安全策略

## 报告漏洞

请不要在公开 issue 中披露安全问题、数据库连接串或高德 Key。可以通过 GitHub 的私密漏洞报告功能联系维护者，或在 issue 中只描述影响范围，等待维护者提供私密渠道。

## 支持范围

当前维护 `0.2.x`。更早的 `0.1.x` 仅作为历史版本保留，不再单独修复安全问题。

## 部署注意事项

- `AMAP_KEY`、`DATABASE_DSN`、`MQTT_PASSWORD` 只通过环境变量或容器 secret 注入，不要写进 compose、镜像或 Git；
- 数据库账号只需要 `addresses`、`drives`、`charging_processes` 的读写权限，以及创建 `geocode` schema 的权限；
- 日志会对高德 URL 中的 `key=` 做脱敏，但错误信息仍可能包含地址文本；共享日志前先检查；
- `geocode.failures.last_error` 可能包含高德返回的错误信息，排查完后可清理；
- 升级或回滚前先备份 `addresses`、`drives`、`charging_processes`，并保留 `geocode` schema 的导出；
- 不要把本工具直接暴露到公网；它没有 HTTP 管理接口，但仍应按内网服务处理。
