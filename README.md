# teslamate-amap-geocoder

> 用高德地图 Web 服务为 TeslaMate 补全逆地理编码地址：不改 TeslaMate 源码，只读写它的 PostgreSQL。

[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go)](https://go.dev/)
[![CI](https://github.com/staryjie/teslamate-amap-geocoder/actions/workflows/ci.yml/badge.svg)](https://github.com/staryjie/teslamate-amap-geocoder/actions/workflows/ci.yml)
[![TeslaMate](https://img.shields.io/badge/TeslaMate-v4.5.x-3B82F6)](https://github.com/teslamate-org/teslamate)
[![Platform](https://img.shields.io/badge/platform-linux%2Famd64%20%7C%20linux%2Farm64-6E7681)](#构建与发布)
[![Status](https://img.shields.io/badge/status-beta-orange)](#限制)

当前版本：`0.2.3`（2026-12-08）。

> `0.2.0` 起启动时会先做一次全量未解析扫描，不再依赖增量水位和 48 小时窗口；`0.2.1` 修正了集成测试中的水位断言，并补齐 PostgreSQL 集成测试、CI 和 MIT License；`0.2.3` 新增 `watch` 健康检查接口（`/livez`、`/readyz`）与 `healthcheck-http` 命令，Docker Compose 可以直接用它判断服务是否真正可用。

TeslaMate 默认使用 Nominatim。国内网络下 Nominatim 可能很慢或不可达，失败后 `drives.start_address_id`、`drives.end_address_id`、`charging_processes.address_id` 会留下 `NULL`，UI 上就是“地址空白”。

本工具从 TeslaMate 数据库读取真实坐标，转成高德要求的 GCJ-02 后调用高德逆地理编码，把结果写回 `addresses`，再把这几个外键指向新地址。它不修改 TeslaMate 源码，也不覆盖 TeslaMate 已经写好的真实 OSM 地址。

---

## 目录

- [为什么需要它](#为什么需要它)
- [特性](#特性)
- [工作方式](#工作方式)
- [要求](#要求)
- [快速开始](#快速开始)
- [两种模式](#两种模式)
- [配置](#配置)
- [命令](#命令)
- [设计要点](#设计要点)
- [安全与回滚](#安全与回滚)
- [验证](#验证)
- [排障](#排障)
- [本地开发](#本地开发)
- [构建与发布](#构建与发布)
- [兼容性](#兼容性)
- [限制](#限制)
- [FAQ](#faq)
- [路线图](#路线图)
- [贡献](#贡献)
- [许可证](#许可证)

## 为什么需要它

TeslaMate 的地址解析链路是：

```text
车辆坐标 → TeslaMate → Nominatim → addresses 行 → drives / charging_processes 外键
```

在国内，这条链路常见的问题是：

- Nominatim 请求慢，TeslaMate 每次要等最长 30 秒；
- 网络失败后地址外键为 `NULL`，UI 显示空白；
- Nominatim 对国内小区、停车场、门牌的识别不够细；
- 直接改 TeslaMate 源码，升级和维护都麻烦。

高德在国内的地址覆盖和中文地址质量更好。本项目把“地址解析”从 TeslaMate 进程里拆出来，做成一个独立的、可观测、可回滚的 sidecar。

## 特性

- **零源码修改**：只通过 PostgreSQL 读写，TeslaMate 可以正常升级。
- **只写必要字段**：只 `INSERT addresses`，只 `UPDATE` 三个地址外键；不碰行程时间、position、里程等业务字段。
- **两种模式**：`fill` 只补空；`takeover` 额外替换 `osm_type='unknown'` 的占位地址。
- **不覆盖真实 OSM 地址**：已有 `node`/`way`/`relation` 地址永远跳过。
- **多种触发**：启动全量、增量水位、最近 48 小时、每日全量、MQTT 事件。
- **幂等写入**：`(osm_id, osm_type)` 唯一键 + `ON CONFLICT` + 外键 CAS，重复运行不会写乱。
- **并发保护**：PostgreSQL advisory lock，同一数据库只允许一个实例写。
- **坐标正确**：查询时 WGS-84 → GCJ-02，写回仍是 WGS-84；支持高德坐标转换接口校准。
- **可观测**：`plan`、`run --dry-run`、`verify`、结构化日志，失败不写半条地址。
- **多架构镜像**：Dockerfile 支持 `linux/amd64` 和 `linux/arm64`。

## 工作方式

```text
TeslaMate 写入 drives / charging_processes
        │
        ▼
地址外键为 NULL 或 unknown
        │
        ▼
watch：启动全量 / 增量 / 48h / 每日 04:30 / MQTT
        │
        ▼
读取端点坐标（WGS-84）
        │
        ▼
WGS84 → GCJ-02（只用于查询）
        │
        ▼
GET https://restapi.amap.com/v3/geocode/regeo
        │
        ▼
解析 formatted_address / addressComponent
        │
        ▼
INSERT addresses（osm_type=unknown，负 osm_id）
        │
        ▼
CAS UPDATE 三个地址外键
```

核心原则：**数据库是事实源，高德只是解析器；任何一步失败都保留原状，不影响 TeslaMate 正常读写。**

更细的字段映射、请求参数、错误码和 SQL 见 [高德逆地理编码实现说明](docs/高德逆地理编码实现.md)；整体设计取舍见 [设计方案](docs/设计方案.md)。

## 要求

### TeslaMate

- TeslaMate 4.x，已在 `v4.5.0` 上验证；
- 使用 PostgreSQL 作为数据库；
- 数据库里存在 `addresses`、`drives`、`charging_processes`、`positions` 表；
- `addresses` 上有唯一索引 `(osm_id, osm_type)`（TeslaMate 官方迁移会创建）。

### 高德

- 高德开放平台账号；
- 一个**Web 服务**类型的 Key，不能使用 JS API、Android、iOS Key；
- Key 需要开启“逆地理编码”权限；
- 主要覆盖中国大陆；台湾和海外坐标会被跳过；港澳按高德实际返回处理。

### 数据库权限

工具会自己创建 `geocode` schema 和两张状态表，并对 TeslaMate 表做以下操作：

| 表 | 权限 |
| --- | --- |
| `addresses` | `SELECT`、`INSERT` |
| `drives` | `SELECT`、`UPDATE (start_address_id, end_address_id)` |
| `charging_processes` | `SELECT`、`UPDATE (address_id)` |
| `positions` | `SELECT` |
| `geocode` schema | `CREATE`、`USAGE`，以及状态表的读写 |

如果数据库用户就是 TeslaMate 的库 owner，通常不需要额外授权。否则先执行：

```sql
create schema if not exists geocode;
grant usage, create on schema geocode to teslamate;

grant select, insert on table addresses to teslamate;
grant usage, select on sequence addresses_id_seq to teslamate;
grant select, update (start_address_id, end_address_id) on table drives to teslamate;
grant select, update (address_id) on table charging_processes to teslamate;
grant select on table positions to teslamate;
```

> 工具不会 `DELETE` 任何 TeslaMate 行，也不会 `UPDATE addresses` 的已有内容。

## 快速开始

### 1. 先备份

```bash
pg_dump -Fc -d teslamate -f teslamate-before-geocode.dump
```

### 2. 准备 compose

把 [compose.example.yml](compose.example.yml) 里的 `geocode` 服务合并到 TeslaMate 的 compose，按实际情况修改：

- `database` / `mosquitto` 的服务名；
- `teslamate-network` 网络名；
- `TM_DB_PASS`、`AMAP_KEY` 环境变量。

最小示例：

```yaml
services:
  geocode:
  image: ghcr.io/staryjie/teslamate-amap-geocoder:0.2.3   # 或改成你自己的镜像地址
    restart: unless-stopped
    depends_on:
      database:
        condition: service_healthy
    environment:
      DATABASE_HOST: database
      DATABASE_PORT: "5432"
      DATABASE_USER: teslamate
      DATABASE_PASS: ${TM_DB_PASS:?请设置 TM_DB_PASS}
      DATABASE_NAME: teslamate
      DATABASE_SSLMODE: disable

      AMAP_KEY: ${AMAP_KEY:?请设置高德 Web 服务 Key}
      AMAP_QPS: "3"
      AMAP_RADIUS: "1000"

      GEOCODE_MODE: fill
      MQTT_URL: tcp://mosquitto:1883
      TZ: Asia/Shanghai
    networks:
      - teslamate-network

networks:
  teslamate-network:
    external: true
```

### 3. 先只读检查

```bash
docker compose run --rm geocode plan
```

`plan` 只统计，不调用高德，也不写数据库。确认 `start_null`、`end_null`、`charge_null` 的数量符合预期。

### 4. 试跑

```bash
# 不写库，只看会处理多少条
docker compose run --rm geocode run --dry-run

# 只处理 5 条，验证高德 Key、网络和写库
docker compose run --rm geocode run --limit 5
```

### 5. 常驻

```bash
docker compose up -d geocode
docker compose logs -f geocode
```

正常启动会看到：

```text
已加载高德地址缓存 count=0
开始启动扫描 mode=fill
已订阅 MQTT topic=teslamate/cars/+/state
启动全量扫描完成 drives=28 charging=6 resolved=24 cached=38 skipped=0 failed=0
```

- `resolved`：本轮有新插入地址的端点数；
- `cached`：复用了已有地址/缓存的端点数；
- `skipped`：已解析、缺坐标、境外、CAS 冲突、记录太新等；
- `failed`：高德调用或数据库写入失败。

## 两种模式

| 模式 | 行为 | 适用场景 |
| --- | --- | --- |
| `fill` | 只补外键为 `NULL` 的记录；不碰真实 OSM 地址，也不碰 `unknown` 占位行 | 保留 TeslaMate 原有 Nominatim，只补失败的点 |
| `takeover` | 补空，并把 `osm_type='unknown'` 的占位地址替换成高德地址 | 想让高德接管地址解析 |

`takeover` 建议在 TeslaMate 容器上加：

```yaml
extra_hosts:
  - "nominatim.openstreetmap.org:127.0.0.1"
```

让 Nominatim 连接立即失败（而不是等 30 秒超时），TeslaMate 就会写 `NULL`，本工具随后补上。

不阻断也能跑，但 TeslaMate 可能在本工具写入外键之后，又用 OSM 结果覆盖。两种模式都不覆盖真实的 `node`/`way`/`relation` 地址。

> 说明：官方 TeslaMate `v4.5.0` 的 `geocoder.ex` 硬编码了 Nominatim 地址，并没有读取 `NOMINATIM_PROXY`。这个变量在官方镜像里是无效配置。

## 配置

所有配置都来自环境变量。

### 数据库

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `DATABASE_DSN` | 空 | 完整 DSN；设置后忽略下面的分项 |
| `DATABASE_URL` | 空 | 同 `DATABASE_DSN`，二选一 |
| `DATABASE_HOST` | `database` | PostgreSQL 主机 |
| `DATABASE_PORT` | `5432` | 端口 |
| `DATABASE_USER` | `teslamate` | 用户 |
| `DATABASE_PASS` | 空 | 密码；也接受 `DATABASE_PASSWORD` |
| `DATABASE_NAME` | `teslamate` | 库名 |
| `DATABASE_SSLMODE` | `disable` | SSL 模式 |
| `DATABASE_MAX_CONNS` | `5` | 连接池大小 |

### 高德

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `AMAP_KEY` | 空 | 高德 **Web 服务** Key，必填 |
| `AMAP_BASE_URL` | `https://restapi.amap.com` | 一般不用改 |
| `AMAP_QPS` | `3` | 每秒请求数；按控制台配额调 |
| `AMAP_TIMEOUT` | `8s` | 单次 HTTP 超时 |
| `AMAP_RADIUS` | `1000` | 逆地理搜索半径（米，0~3000；0 表示不限制） |

### 解析模式

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `GEOCODE_MODE` | `fill` | `fill` 或 `takeover` |
| `GEOCODE_WAIT_FILL` | `2m` | `fill` 模式等 TeslaMate 写完地址的时间 |
| `GEOCODE_WAIT_TAKEOVER` | `5s` | `takeover` 模式等待时间 |

### MQTT

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MQTT_URL` | `tcp://mosquitto:1883` | Mosquitto 地址 |
| `MQTT_TOPIC` | `teslamate/cars/+/state` | 车辆状态主题 |
| `MQTT_USERNAME` | 空 | 可选 |
| `MQTT_PASSWORD` | 空 | 可选 |
| `MQTT_CLIENT_ID` | 自动生成 | 客户端 ID |

MQTT 只是低延迟触发器；MQTT 不可用时，程序仍靠定期对账工作。

### 扫描与日志

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `RECONCILE_INTERVAL` | `5m` | 定期对账间隔 |
| `FULL_SCAN_AT` | `04:30` | 每日全量扫描时间（本地时区，受 `TZ` 影响） |
| `BATCH_SIZE` | `50` | 每批查询条数 |
| `GEOCODE_SCHEMA` | `geocode` | 本工具状态表所在 schema |
| `AMAP_CALIBRATE` | `true` | 启动时是否做坐标校准 |
| `AMAP_CALIBRATE_SAMPLES` | `5` | 校准采样数 |
| `AMAP_CALIBRATE_STRICT` | `false` | 偏差超过 0.5m 是否直接失败 |
| `DRY_RUN` | `false` | 只统计不写库 |
| `LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `LOG_FORMAT` | `text` | `text` 或 `json` |
| `TZ` | 容器默认 | 例如 `Asia/Shanghai` |

### 健康检查

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `HEALTH_ADDR` | `127.0.0.1:8080` | `watch` 的健康检查监听地址；`off` 关闭 |
| `HEALTH_MQTT_GRACE` | `2m` | MQTT 断开超过该时长才判不健康 |

## 命令

| 命令 | 作用 |
| --- | --- |
| `geocode plan` | 只读统计，不调用高德 |
| `geocode run` | 补所有未解析记录，处理完退出 |
| `geocode run --dry-run` | 只统计会处理多少条，不写库 |
| `geocode run --limit 5` | 只处理 5 条，适合小批量验证 |
| `geocode watch` | 常驻：MQTT + 启动全量 + 增量 + 5 分钟对账 + 每日全量 |
| `geocode verify` | 检查是否还有未解析引用 |
| `geocode verify --strict` | 还有未解析引用时返回非 0 |
| `geocode calibrate --sample 20` | 抽样校验 WGS84 → GCJ02 转换 |
| `geocode watch --no-health` | 常驻，但不启动健康检查 HTTP 服务 |
| `geocode healthcheck` | 只测数据库连通性的轻量自检 |
| `geocode healthcheck-http` | 通过 `watch` 的 `/readyz` 做容器健康检查 |
| `geocode version` | 打印版本 |

## 设计要点

### 只改三列

`addresses` 的外键只有三处：

- `drives.start_address_id`
- `drives.end_address_id`
- `charging_processes.address_id`

工具只 `INSERT addresses`，只 `UPDATE` 这三列。`positions`、行程时间、里程、电量等字段完全不碰。

### 为什么新建行，而不是改原行

TeslaMate 在 Nominatim 明确失败时会写一条共享占位行：

```text
display_name = 'Unknown'
osm_type     = 'unknown'
osm_id       = 0
latitude     = 0
longitude    = 0
```

这条行会被多个行程共享。原地修改会让所有引用它的行程都变成同一个地址。正确做法是按引用方自己的真实坐标新建地址行，再改外键。

### 为什么用 `osm_type='unknown'` 和负 `osm_id`

TeslaMate 的“更新地址语言”会对 `osm_type='unknown'` 直接跳过，不会拿合成 ID 去 Nominatim `/lookup`。负 `osm_id` 则避开真实 OSM 的正数 ID 和 `0`：

```text
osm_id = FNV-1a(dedupe_key) 转成负数；0 映射为 -1
```

如果哈希碰撞，`InsertAddress` 会把 `osm_id` 减一重试，最多 5 次。

### 坐标

TeslaMate 存 WGS-84，高德要求 GCJ-02。程序只在查询时转换：

```text
WGS-84 → GCJ-02 → location=经度,纬度
```

写回 `addresses.latitude/longitude` 的仍是原始 WGS-84，避免 Grafana、TeslaMate UI、导出等消费方坐标系混用。

启动时可以运行 `geocode calibrate --sample 20`，用高德坐标转换接口和本地算法比对，默认阈值 0.5 米。

### 幂等与并发

- `INSERT ... ON CONFLICT (osm_id, osm_type) DO NOTHING`：地址行幂等；
- 外键更新用 `is not distinct from` CAS：只有读取时的旧值仍然成立才写；
- `pg_try_advisory_lock(hashtext('teslamate-amap-geocoder'))`：同一数据库只允许一个实例写；
- 不删除任何行：旧 OSM 地址会变成孤儿行，保留用于回滚。

### 健康检查

`watch` 会在 `HEALTH_ADDR`（默认 `127.0.0.1:8080`，不对外发布端口）上提供三个只读接口：

| 路径 | 判断依据 | 典型用途 |
| --- | --- | --- |
| `/livez`、`/healthz` | 只有进程级状态，不访问数据库 | 判断进程是否卡死 |
| `/readyz` | 额外执行一次 `select 1` | Docker `healthcheck` 用 |

两者都要求：启动全量扫描已经成功执行过、并且没有未恢复的违规项。违规项只有这几类：

| 来源 | 触发条件 | 是否自动恢复 |
| --- | --- | --- |
| `lock` | 另一个实例已持有运行锁 | 否，通常说明部署了重复实例 |
| `mqtt` | 配置了 MQTT 但断开超过 `HEALTH_MQTT_GRACE` | 是，重新连上后自动清除 |
| `fatal` | 高德返回 Key 无效、权限不足等不可恢复错误 | 是，下次处理成功或配额恢复后清除 |
| `config` | `AMAP_CALIBRATE_STRICT=true` 时校准失败 | 否，需要人工处理 |

刻意**不**作为不健康条件的情况：

- 数据库临时断连（连接池会自行重连，重启容器并不能解决问题）；
- 高德当日配额耗尽（`10003`，次日自动恢复）；
- 单个地址解析失败（会记录到 `geocode.failures`，按间隔重试）。

只有把不可恢复的问题报出来，`docker compose` 的自动重启才不会陷入无意义的重启循环。

## 安全与回滚

建议按这个顺序上线：

1. `pg_dump` 备份；
2. `geocode plan` 确认数量；
3. `geocode run --dry-run` 确认 Key、网络、坐标；
4. `geocode run --limit 5` 小批量写入；
5. `geocode verify` 确认没有新增未解析；
6. 再切 `watch` 常驻。

回滚方式：

- 工具不删除旧地址行，只改外键；需要回滚时，把三个外键指回原来的 `address_id`；
- 如果做过备份，直接恢复备份最稳；
- `geocode.failures` 记录失败的记录，成功后会被清除；它用于排查，不参与业务。

> 升级时注意：advisory lock key 使用项目名。旧版本 `0.1.2` 与新版本如果同时运行，锁不是同一把；升级时先停旧容器，再启动新容器。

## 验证

```sql
-- 还有多少空外键
select
  (select count(*) from drives where start_address_id is null) as start_null,
  (select count(*) from drives where end_address_id is null)   as end_null,
  (select count(*) from charging_processes where address_id is null) as charge_null;

-- 本工具写入的高德行
select count(*) from addresses where osm_type = 'unknown' and osm_id < 0;

-- 是否还有共享的 Nominatim Unknown 占位行
select count(*) from addresses where osm_type = 'unknown' and osm_id = 0;

-- 扫描水位
select * from geocode.scan_state;
```

`geocode verify --strict` 在还有未解析引用时返回非 0，适合放进运维检查。

## 排障

| 现象 | 先看什么 |
| --- | --- |
| 启动后没有扫描日志 | 确认 `geocode version`；0.1.2 起会打印 `启动全量扫描完成` |
| `resolved` 一直是 0 | 看 `failed` / `skipped`；`failed` 查 Key、配额、容器网络；`skipped` 查坐标是否为空或境外 |
| 还有 `NULL` | 多半是 `end_date IS NULL` 的未结束行程，或 `positions` 里没有坐标 |
| `verify --strict` 非 0 | 可能只是未结束行程；先跑下方 SQL 区分 |
| 高德返回 `10009` | Key 不是 Web 服务类型 |
| 高德返回 `10003` | 当日配额用完，次日 00:05 后恢复 |
| `NOMINATIM_PROXY` 不生效 | 官方 v4.5.0 不读取该变量；见上文说明 |

区分“可补”与“不可补”：

```sql
select d.id, d.start_date, d.end_date,
       d.start_position_id, d.end_position_id,
       sp.latitude, sp.longitude, ep.latitude, ep.longitude,
       (select count(*) from positions p where p.drive_id = d.id) as positions_count
from drives d
left join positions sp on sp.id = d.start_position_id
left join positions ep on ep.id = d.end_position_id
where d.start_address_id is null or d.end_address_id is null
order by d.id;
```

- `end_date is null`：未结束行程，按设计不处理；
- `positions_count = 0`：没有轨迹坐标，无法逆地理编码；
- `positions_count > 0` 但 `start_position_id` 为空：当前版本没有启用“按 `positions.drive_id` 取首尾点”的兜底。

## 本地开发

```bash
go test ./...
go vet ./...
gofmt -l cmd internal
go build -o geocode ./cmd/geocode

# PostgreSQL 集成测试（必须指向一次性测试库，库名以 _test 或 _ci 结尾）
TEST_DATABASE_URL='postgres://teslamate:teslamate@127.0.0.1:5432/teslamate_test?sslmode=disable' \
  go test -tags=integration -count=1 ./internal/store

# 只读统计
DATABASE_DSN='postgres://teslamate:pass@127.0.0.1:5432/teslamate?sslmode=disable' \
  ./geocode plan

# 试跑
AMAP_KEY=xxx DATABASE_DSN='...' ./geocode run --dry-run
```

`go.mod` 当前是 `go 1.26`（`golang.org/x/time` 最新版要求）。Docker 构建使用 `golang:1.26-alpine`。

## 构建与发布

```bash
# 单架构本地构建
docker build --build-arg VERSION=0.2.3 -t teslamate-amap-geocoder:0.2.3 .

# 多架构
docker buildx build \
  --platform linux/amd64,linux/arm64 \
  --build-arg VERSION=0.2.3 \
  -t your-registry/teslamate-amap-geocoder:0.2.3 \
  --push .
```

`VERSION` 会写入二进制，`geocode version` 可直接核对。Dockerfile 已内置 `GOPROXY=https://goproxy.cn`，国内构建不需要额外配置。

在另一台机器上拉代码、自建单/多架构镜像、离线传输和常见网络问题的完整步骤见 [docs/自建镜像.md](docs/自建镜像.md)。

推送 `v*` 标签会触发 `.github/workflows/release.yml`：自动构建 `linux/amd64` + `linux/arm64` 镜像并推送到 GHCR，同时生成 SBOM 和 provenance。已发布镜像可直接拉取：

```bash
docker pull ghcr.io/staryjie/teslamate-amap-geocoder:0.2.3
```

发布前先确认 CI 通过：

```bash
git tag v0.2.3
git push origin v0.2.3
```

镜像基于 distroless，健康检查直接执行二进制：

```yaml
healthcheck:
  test: ["CMD", "/usr/local/bin/geocode", "healthcheck-http"]
  interval: 30s
  timeout: 5s
  retries: 3
  start_period: 120s
```

## 兼容性

| 项目 | 说明 |
| --- | --- |
| TeslaMate | 4.x；`v4.5.0` 已验证 |
| PostgreSQL | CI 使用 PostgreSQL 18 跑集成测试；TeslaMate 4.x 使用的版本均可 |
| 高德 API | Web 服务 v3 逆地理编码 |
| Go | 1.26（构建时自动使用工具链） |
| 架构 | `linux/amd64`、`linux/arm64` |

## 限制

- 高德逆地理主要覆盖中国大陆；台湾和海外坐标直接跳过；港澳按高德实际返回处理；
- 高德官方说明暂不支持台湾省详细地址；
- 不做历史 OSM 地址的批量迁移；当前版本只补空/替换 `unknown`；
- 不处理 `drives.end_date IS NULL` 的未结束行程，避免行程进行中写入半截地址；
- 地址去重按 `formatted_address` 文本，极端情况下文本相同但实际地点不同，需要人工复核；
- 高德配额/限流以控制台为准；`10003` 当日配额耗尽会暂停到次日；
- `geocode.failures` 只用于失败排查，成功后清除，未用 `next_retry_at` 做严格退避。

## FAQ

**Q：`fill` 和 `takeover` 到底差在哪？**

`fill` 只补 `NULL`，TeslaMate 的 Nominatim 仍然工作，未来可能继续写 OSM 地址；`takeover` 额外替换 `unknown` 占位行，并建议阻断 Nominatim，让所有新行程都落到本工具。

**Q：会和 TeslaMate 并发写冲突吗？**

会存在并发，但外键更新用 CAS：只有读取时的旧值仍然成立才更新；CAS 失败就跳过，下一轮再处理。地址行插入用唯一键 `ON CONFLICT`，不会重复。

**Q：为什么 `drives` 有 30 条，启动扫描只处理 28 条？**

`ListDrives` 只查 `end_date is not null` 的已结束行程；未结束行程会被跳过。它们不是解析失败。

**Q：为什么不直接改那条 `Unknown` 共享行？**

它被多个行程共享，原地改会让所有引用它的行程都变成同一个地址。必须按每条行程自己的坐标新建地址行。

**Q：为什么 `NOMINATIM_PROXY` 没效果？**

官方 TeslaMate `v4.5.0` 的 `geocoder.ex` 硬编码 `https://nominatim.openstreetmap.org`，没有读取该变量。若 Nominatim 可用，只能是直连或网络层代理；本工具不依赖它。

**Q：会不会删除或改写我的历史地址？**

不会。工具只 `INSERT addresses` 和 `UPDATE` 三个外键列；真实 OSM 地址永远跳过，旧行保留。

## 路线图

`0.2.x` 只修真实环境暴露的缺陷；下一功能版本是 **v0.3.0**，主题是“可观测、可回滚、失败可恢复、地址质量”：

- 写入 journal 并提供 `geocode rollback`；
- 失败按 5m→1h→6h→24h 退避重试，境外/不在覆盖做负缓存；
- 可选 `METRICS_ADDR` 暴露解决数、失败数、未解析数、扫描延迟和高德错误码；
- `AMAP_POI_MODE` 控制是否使用附近 POI 名称；
- 支持 `AMAP_KEY_FILE`、`DATABASE_PASS_FILE`；
- 假高德 + PostgreSQL 的端到端测试。

完整范围、验收标准和发布门槛见 [docs/ROADMAP.md](docs/ROADMAP.md)。

## 贡献

欢迎 issue 和 PR。提交前请确认：

- `go test ./...`、`go vet ./...`、`gofmt -l cmd internal` 通过；
- 改动 store/SQL 时，用 `TEST_DATABASE_URL` 指向一次性测试库，跑 `go test -tags=integration -count=1 ./internal/store`；
- 提交信息遵循 Conventional Commits，例如 `feat: 支持 ...`、`fix: ...`；
- 不提交真实的高德 Key、数据库密码、`.env`；
- 新增外部依赖前先开 issue 讨论。

代码注释、文档和提交说明使用中文；日志字段保持英文 key，便于检索。

## 许可证

本项目使用 [MIT License](LICENSE)。安全问题请按 [SECURITY.md](SECURITY.md) 的流程私下报告。

Copyright (c) 2026 staryjie

## 致谢

- [TeslaMate](https://github.com/teslamate-org/teslamate)：数据模型和地址解析逻辑的参考；
- [高德开放平台](https://lbs.amap.com/)：逆地理编码和坐标转换服务；
- [pgx](https://github.com/jackc/pgx)、[paho.mqtt.golang](https://github.com/eclipse/paho.mqtt.golang)、[x/time](https://pkg.go.dev/golang.org/x/time)：Go 依赖；
- [distroless](https://github.com/GoogleContainerTools/distroless)：运行时基础镜像。
