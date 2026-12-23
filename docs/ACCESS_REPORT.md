# US Address Mock 访问报告

- 生成时间：2026-12-23 03:35（GMT+8）
- 数据库版本：`2026-12-22T19:25:32Z-2016988`（2,016,988 条地址 / 41,977 条邮编元数据 / 50 州 + DC）
- 服务版本：`bin/mockaddress.exe`（Windows）已重新编译；Linux 部署包为 `dist/mockaddress-linux-amd64`

## 0. 当前状态（最快访问）

服务现在已在本机启动，直接打开浏览器访问：

**http://127.0.0.1:8080/**

健康检查：打开 http://127.0.0.1:8080/healthz ，应返回：

```json
{"status":"ok","db_version":"2026-12-22T19:25:32Z-2016988","addresses":2016988,"zipcodes":41977,"states":51}
```

> 注意：这个进程是本会话里后台启动的，会话结束或电脑重启后会消失。消失后按下面第 1 节重新启动即可。

## 1. 本机启动 / 重启

在 PowerShell 或 CMD 里执行（二选一）：

```powershell
cd D:\projects\github\USAddress
.\bin\mockaddress.exe -db data\mockaddress.sqlite -addr 127.0.0.1:8080
```

或者用 Go 直接跑：

```powershell
cd D:\projects\github\USAddress
go run ./cmd/server -db data/mockaddress.sqlite -addr 127.0.0.1:8080
```

看到日志里出现 `msg=listening addr=127.0.0.1:8080 ...` 就是启动成功；窗口保持打开，按 `Ctrl + C` 停止。

- 页面入口：http://127.0.0.1:8080/
- API 基地址：`http://127.0.0.1:8080/api/v1/...`
- 只在本机用就绑定 `127.0.0.1`，不要绑 `0.0.0.0`，避免同事或公网直接访问。

## 2. 让局域网内同事访问

1. 改用 `0.0.0.0` 监听：

   ```powershell
   .\bin\mockaddress.exe -db data\mockaddress.sqlite -addr 0.0.0.0:8080
   ```

2. 在**管理员** PowerShell 里放行入站 8080（仅“专用网络”配置文件生效）：

   ```powershell
   New-NetFirewallRule -DisplayName "MockAddress 8080" -Direction Inbound -Protocol TCP -LocalPort 8080 -Action Allow -Profile Private
   ```

   如果 Windows 当前网络被识别为“公用/公用网络”，把 `-Profile Private` 改成 `-Profile Any`，或在“网络和 Internet”里把该网络设为专用网络。

3. 查本机局域网 IP：

   ```powershell
   ipconfig
   ```

   找到“IPv4 地址”（例如 `192.168.1.23`），同事访问 `http://192.168.1.23:8080/`。

4. 结束后想撤掉防火墙规则：

   ```powershell
   Remove-NetFirewallRule -DisplayName "MockAddress 8080"
   ```

安全提示：这个服务没有登录鉴权，只读查询接口 + 按 IP 限流。只在可信内网开放；如果要公网访问，走下一节的 VPS + Nginx。

## 3. 部署到 VPS 后怎么访问（Ubuntu 26 / 2GB 内存）

> 说明：以下步骤整理自 `docs/DEPLOY.md`，我没有连接过你的 VPS，实际执行时以 VPS 上的输出为准。

### 3.1 本机上传文件

在 Windows PowerShell 里执行（把 `VPS_IP` 换成你的服务器 IP）：

```powershell
cd D:\projects\github\USAddress
scp dist\mockaddress-linux-amd64 root@VPS_IP:/tmp/mockaddress
scp data\mockaddress.sqlite        root@VPS_IP:/tmp/mockaddress.sqlite
scp deploy\mockaddress.service     root@VPS_IP:/etc/systemd/system/mockaddress.service
scp deploy\nginx.conf              root@VPS_IP:/etc/nginx/sites-available/mockaddress
```

### 3.2 登录 VPS 安装服务

```bash
ssh root@VPS_IP

useradd --system --no-create-home --shell /usr/sbin/nologin mockaddress 2>/dev/null || true
mkdir -p /opt/mockaddress /var/lib/mockaddress
install -m 755 /tmp/mockaddress /opt/mockaddress/mockaddress
install -m 644 /tmp/mockaddress.sqlite /var/lib/mockaddress/mockaddress.sqlite
chown -R root:root /opt/mockaddress
chown -R mockaddress:mockaddress /var/lib/mockaddress

systemctl daemon-reload
systemctl enable --now mockaddress
systemctl status mockaddress --no-pager
curl http://127.0.0.1:8080/healthz
```

看到 `{"status":"ok",...}` 说明服务本身正常；此时它只监听 VPS 本机 `127.0.0.1:8080`，外网还访问不到。

### 3.3 配 Nginx 对外

```bash
nano /etc/nginx/sites-available/mockaddress
# 把 server_name mockaddress.example.com; 改成你的域名，或直接改成 VPS_IP

ln -sf /etc/nginx/sites-available/mockaddress /etc/nginx/sites-enabled/mockaddress
nginx -t && systemctl reload nginx
```

- 如果 VPS 开了 UFW：`ufw allow 'Nginx Full'`（先确认 SSH 已放行，别把自己关在外面）。
- 如果云厂商有安全组：放行 TCP 80（以及 443，如果用 HTTPS）。

配好后的访问地址：

| 场景 | 地址 |
|---|---|
| 通过域名 | `http://你的域名/` |
| 还没域名，直接用 IP | `http://VPS_IP/`（需把 `server_name` 改成 `VPS_IP`） |
| 页面里调 API | 同源 `http://你的域名/api/v1/random?state=CA&count=1` |

需要 HTTPS（推荐）：

```bash
apt install -y certbot python3-certbot-nginx
certbot --nginx -d 你的域名
# 之后访问 https://你的域名/
```

### 3.4 只允许内网访问 API（可选）

`deploy/nginx.conf` 里有一段注释掉的 `location /api/` 示例，取消注释并按你的办公网段调整 `allow` 规则，可以做到“页面公网能看，API 只给内网测试机调用”。

### 3.5 以后更新数据库

上传新库 → 登录 VPS 覆盖 → 重启服务（进程用 `immutable` 方式打开旧文件，必须重启）：

```bash
scp data\mockaddress.sqlite root@VPS_IP:/tmp/mockaddress.sqlite
ssh root@VPS_IP "install -m 644 /tmp/mockaddress.sqlite /var/lib/mockaddress/mockaddress.sqlite && chown mockaddress:mockaddress /var/lib/mockaddress/mockaddress.sqlite && systemctl restart mockaddress"
```

（命令里的文件路径以 VPS 上实际路径为准；`/var/lib/mockaddress/mockaddress.sqlite`。）

## 4. API 访问（curl / 测试脚本 / Guidewire 测试）

本地基地址：`http://127.0.0.1:8080`；部署后换成 `http://你的域名` 或 `http://VPS_IP`。Windows PowerShell 里 `curl` 是别名，请用 `curl.exe`。

| 用途 | 请求 |
|---|---|
| 健康检查与版本 | `GET /healthz` |
| 全美随机 | `GET /api/v1/random?count=1` |
| 指定州随机 | `GET /api/v1/random?state=CA&count=1&seed=42` |
| 州 + 城市随机 | `GET /api/v1/random?state=CA&city=Los%20Angeles&count=3` |
| 按邮编随机 | `GET /api/v1/random?zip=90210&count=5` |
| 按 id 取单条 | `GET /api/v1/addresses/173786` |
| 邮编元数据 + 该邮编下地址 | `GET /api/v1/zips/90210?limit=10` |
| 州列表 | `GET /api/v1/states` |
| 某州城市列表 | `GET /api/v1/states/CA/cities` |

常用示例：

```powershell
curl.exe "http://127.0.0.1:8080/api/v1/random?state=CA&count=1&seed=42"
curl.exe "http://127.0.0.1:8080/api/v1/zips/90210?limit=5"
curl.exe "http://127.0.0.1:8080/api/v1/states/CA/cities"
```

参数规则：

- `state`：两位州代码（50 州 + DC），不区分大小写；不传 = 全美随机。
- `city`：需与 `state` 一起用；大小写不敏感。页面里城市下拉的显示名可以直接作为参数。
- `zip`：5 位数字；与 `city` 同时传时取交集。
- `count`：1 ~ 10，默认 1；大于候选总数时返回全部候选，不重复。
- `seed`：整数，可选；同一 `db_version` 下同条件同 seed 结果一致。不传时响应会返回本次生成的 `seed`，复制下来即可复现。
- 返回的每条地址含 `address_line1 / address_line2 / city / state / state_name / postal_code / county / latitude / longitude / single_line / multiline / raw / id / source_id`。
- 限流：`/api/*` 默认每 IP 600 次/分钟、突发 120，超出返回 HTTP 429；`count` 和 `limit` 都有上限。

## 5. 页面怎么用

1. 打开 `http://127.0.0.1:8080/`。
2. 选州（或保持 “Random (all 50 states + DC)”），再选城市；也可以在 ZIP 里填 5 位邮编，填满后自动按邮编筛选（忽略州/城市）。
3. 选条数、可选填 seed，点 “Generate address”。
4. 每条结果可以：复制完整地址 / 复制多行 / 打开 Google 地图或 OpenStreetMap 验证 / 逐字段复制 / 保存到本机浏览器。
5. 生成结果上方有 “Reproduce with this seed” 和 “Copy seed” 按钮（每条结果底部也会显示 seed），可复现同一批地址。
6. “Saved addresses” 只存在本机浏览器 `localStorage`，不上传服务端；“Clear” 仅清当前浏览器里的记录。
7. 页面底部 “API usage” 折叠块有 curl 示例和返回字段说明。

## 6. 常见问题

- **页面打不开**：确认服务窗口还在运行、地址是 `http://127.0.0.1:8080/`（不是 https）；端口冲突时换端口，如 `-addr 127.0.0.1:8081`。
- **同事访问不了**：确认用 `-addr 0.0.0.0:8080` 启动，并已放行 Windows 防火墙 8080（仅专用网络配置文件生效）。
- **某些 ZIP 返回 404 `no_match`**：该邮编只有元数据、没有门牌地址（多为 PO Box / 机构邮编，如 30301、85001）。`GET /api/v1/zips/30301` 可看到 `address_count: 0`，换一个邮编即可。
- **返回 429**：触发限流，等几秒或调大启动参数 `-rate` / `-burst`（或设为 `-rate 0` 关闭限流，仅限内网）。
- **VPS 上更新数据库不生效**：替换 `mockaddress.sqlite` 后必须 `systemctl restart mockaddress`（服务用 immutable 方式打开旧文件）。
- **VPS 上访问 502**：先 `curl http://127.0.0.1:8080/healthz` 确认服务本身是好的，再查 `nginx -t`、`systemctl status nginx`。

---

更多细节见 `docs/DEPLOY.md`；页面截图见 `docs/screenshot.png`。
