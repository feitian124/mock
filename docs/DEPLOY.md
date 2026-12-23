# 部署与使用说明

## 1. 组成

| 路径 | 说明 |
|---|---|
| `scripts/build_db.py` | 从 14GB 全量源库 + `USCities.json` 生成精简只读库 `data/mockaddress.sqlite` 与 `data/quality_report.json` |
| `scripts/build.sh` | 本机编译 + Linux amd64 交叉编译（纯 Go，无 CGO） |
| `cmd/server/`, `internal/`, `web/` | Go 服务：只读 SQLite + REST API + 内嵌单页前端 |
| `deploy/mockaddress.service` | systemd unit（非 root、`MemoryMax=256M`） |
| `deploy/nginx.conf` | Nginx 反代 + HTTPS 示例（可选） |

## 2. 准备原始数据（只需一次）

1. 从 https://netsyms.com/gis/autocomplete 获取 `addressdb_autocomplete.sqlite.zip`（约 3.6GB，解压约 14GB）。该站 pay-what-you-want，金额可填 0。
2. **先校验再解压**（文件损坏时解压到一半会报 `invalid compressed data` / `bad CRC`）：

   ```bash
   sha256sum addressdb_autocomplete.sqlite.zip
   # 必须是 89152798543ebdd5fadf8a6a4cc47d835985e96531260fb3872581f9e4796580
   ```

3. 解压：

   ```bash
   mkdir -p /data/addressdb
   unzip -o addressdb_autocomplete.sqlite.zip -d /data/addressdb
   ```

## 3. 生成精简地址库

```bash
python scripts/build_db.py \
  --source /data/addressdb/addressdb_autocomplete.sqlite \
  --zips USCities.json \
  --out data/mockaddress.sqlite \
  --sample 2000000
```

- 只保留 50 州 + DC（源库里的 PR 等领地被丢弃）。
- 对 `id` 做确定性哈希抽样（约 1/65），不执行 `ORDER BY random()`。
- 抽样后按 `zipcode` 索引回查，保证**源库里出现过的每个邮编至少有 1 条地址**。
- 最终 `addresses` 按 `state` 重新连续编号，服务按州随机取址是 O(1)。
- `zipcodes` 表来自 `USCities.json`：邮编补零到 5 位、同样过滤到 50 州 + DC，提供 `county / latitude / longitude`；JSON 中经纬度为空或邮编缺失时对应字段为空，不影响生成。
- 输出约 177MB（以 `data/quality_report.json` 的 `output.size_mb` 为准）；开发机整库构建约 5 分钟，主要花在全表扫描和 VACUUM/ANALYZE。

常用参数：`--sample 5000000` 加大样本；`--min-per-state 200`（默认）给样本过少的州补量（源库里 NH 只有 148 条）；`--no-balance` 跳过邮编保底补全（不建议）。

## 4. 本机运行与验证

```bash
go test ./...
go run ./cmd/server -db data/mockaddress.sqlite -addr 127.0.0.1:8080
curl http://127.0.0.1:8080/healthz
```

浏览器打开 http://127.0.0.1:8080/ 即可使用。常用检查：

```bash
curl "http://127.0.0.1:8080/api/v1/random?state=CA&count=2&seed=42"
curl "http://127.0.0.1:8080/api/v1/zips/90210?limit=5"
curl "http://127.0.0.1:8080/api/v1/states/CA/cities"
```

## 5. 构建并部署到 VPS（Ubuntu 26 / 2GB 内存）

在开发机交叉编译（Windows Git Bash 也可）：

```bash
bash scripts/build.sh
# 产物：dist/mockaddress-linux-amd64（纯 Go 静态二进制，约 11MB）
```

上传后在 VPS 上安装（二进制放 `/opt/mockaddress`，数据放 `/var/lib/mockaddress`）：

```bash
sudo useradd --system --no-create-home --shell /usr/sbin/nologin mockaddress
sudo mkdir -p /opt/mockaddress /var/lib/mockaddress

# 在本机执行，把产物传到 VPS：
# scp dist/mockaddress-linux-amd64 root@VPS:/tmp/mockaddress
# scp data/mockaddress.sqlite root@VPS:/tmp/mockaddress.sqlite

sudo install -m 755 /tmp/mockaddress /opt/mockaddress/mockaddress
sudo install -m 644 /tmp/mockaddress.sqlite /var/lib/mockaddress/mockaddress.sqlite
sudo chown -R root:root /opt/mockaddress
sudo chown -R mockaddress:mockaddress /var/lib/mockaddress

sudo cp deploy/mockaddress.service /etc/systemd/system/mockaddress.service
sudo systemctl daemon-reload
sudo systemctl enable --now mockaddress
systemctl status mockaddress --no-pager
curl http://127.0.0.1:8080/healthz
```

服务只监听 `127.0.0.1:8080`，通过 Nginx 对外：

```bash
sudo cp deploy/nginx.conf /etc/nginx/sites-available/mockaddress
sudo nano /etc/nginx/sites-available/mockaddress   # 修改 server_name
sudo ln -s /etc/nginx/sites-available/mockaddress /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx
# 可选 HTTPS：sudo apt install certbot python3-certbot-nginx && sudo certbot --nginx -d 你的域名
```

要点：

- unit 里带 `-trust-proxy`，配合 Nginx 的 `X-Real-IP` 按真实客户端 IP 限流。
- `MemoryMax=256M`；SQLite 页缓存 32MB，`immutable=1` 只读打开，运行用户对库文件只需读权限。
- 更新数据库：上传新库后 `sudo systemctl restart mockaddress`（旧进程持有旧文件，必须重启才生效）。
- 数据库约 177MB，VPS 剩余 30GB 很宽裕；更新前可 `cp mockaddress.sqlite mockaddress.sqlite.bak` 留底。

## 6. 参数与环境变量

| 参数 | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `-db` | `DB_PATH` | `data/mockaddress.sqlite` | SQLite 路径 |
| `-addr` | `LISTEN_ADDR` | `:8080` | 监听地址；systemd unit 中为 `127.0.0.1:8080` |
| `-cache-mb` | `CACHE_MB` | `32` | 每个 SQLite 连接的页缓存（MB） |
| `-rate` | `RATE_LIMIT_PER_MIN` | `600` | 每个 IP 每分钟 `/api/*` 请求数；`0` 关闭限流 |
| `-burst` | `RATE_LIMIT_BURST` | `120` | 每个 IP 的令牌桶容量 |
| `-trust-proxy` | `TRUST_PROXY` | `false` | 从 `X-Real-IP` / `X-Forwarded-For` 取客户端 IP（在 Nginx 后面时打开） |
| — | `LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |

## 7. API 摘要

所有接口只读、返回 JSON；基地址即站点地址。

| 接口 | 说明 |
|---|---|
| `GET /api/v1/random` | 随机地址；参数 `state` / `city` / `zip` / `count`（1-10，默认 1）/ `seed`；返回 `seed`、`total_matching`、`db_version`、`addresses` |
| `GET /api/v1/addresses/{id}` | 按 id 取单条地址 |
| `GET /api/v1/zips/{zip}` | 邮编元数据 + 该邮编下地址；`limit` 1-100，默认 10 |
| `GET /api/v1/states` | 有地址的州列表（code / name / count） |
| `GET /api/v1/states/{code}/cities` | 州下城市列表（展示名为 Title Case） |

单条地址字段（`addresses[]`）：

- `address_line1`、`address_line2`、`city`、`state`（两位代码）、`state_name`、`postal_code`、`county`、`latitude`、`longitude`
- `single_line`、`multiline`：拼好的完整地址
- `raw`：源库原样大写字段 `number / street / street2 / city / state / zip`
- `id`、`source_id`

说明与约束：

- `state` 必须是 50 州或 DC 的两位代码（大小写均可）；城市参数大小写不敏感，需与 `state` 一起使用。
- 同时传 `city` 和 `zip` 时取交集；`zip` 不是 5 位数字返回 400。
- 带 `seed` 时，同一 `db_version` 下结果完全可复现；不传 `seed` 时服务会生成一个并在响应里返回。
- `count` 大于候选总数时返回全部候选（不重复），不报错。
- 不提供 CSV/JSON 批量导出；测试脚本用 `count` 参数循环调用即可，受同样的限流约束。

## 8. 安全与合规

- 服务没有写接口；SQLite 以 `mode=ro&immutable=1` 打开，数据库文件无需给运行用户写权限。
- `/api/*` 按 IP 令牌桶限流（默认 600 次/分钟、突发 120）；公网开放时建议调小并配 HTTPS；`count` 与 `limit` 都有上限。
- 数据来自公开政府地址库（NAD v14 / OpenAddresses）与 US ZIP 元数据，是**真实存在的门牌地址且包含住宅地址**，无法像 mockaddress.com 那样只保留商业地址。仅用于软件测试和演示，不要用于真实邮寄、注册或身份用途。
- 前端的“保存”只写入浏览器 `localStorage`，不会上传到服务端。
## 9. 实测与数据说明（2023 版源库）

- 最终库：`data/mockaddress.sqlite`，176.9MB，2,016,988 条地址，41,977 条邮编元数据，50 州 + DC 全部有数据，`integrity_check: ok`。
- 源库 130,987,895 行：50 州 + DC 130,924,042 行，PR 63,853 行被丢弃。抽样 1/65（2,014,227 条），另加邮编保底 2,617 条、NH 州补量 144 条。
- 各州条数：FL 224,025 最多，NH 148 最少（源库 NH 本身就只有 148 条），其余州均在 3,500 条以上。
- 地址覆盖 28,753 个邮编；`USCities.json` 的 41,977 个邮编中 28,459 个能生成地址，其余多为 PO Box / 单一机构邮编（如 30301、85001）：`/api/v1/zips/{zip}` 能查到元数据但 `address_count = 0`，用这些邮编随机生成返回 404 `no_match`。
- 34 个源库邮编未补到地址，全部是 PR 邮编（被州过滤跳过），不影响 50 州 + DC。
- 约 1.2% 的地址 city 拼写与 `USCities.json` 不同（同地异名，如 SAINT LOUIS / St. Louis）；另有约 1.9% 的地址其 ZIP 在 JSON 中查不到元数据，对应 `county / latitude / longitude` 为空。
- 本机（Windows）实测：1000 次混合请求（并发 20，含全美 / 州 / 城市 / 邮编 / 按 id）1.89s 完成，约 529 rps，p50 16ms、p95 126ms；服务进程工作集 73MB、私有内存 89MB（含 SQLite mmap）。
- 原始数据：https://netsyms.com/gis/autocomplete 。下载后务必核对第 2 节的 SHA256；损坏的 zip 会解压到一半才报 `bad CRC`。
