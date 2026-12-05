<div align="center">

<img src="./public/images/icon_512.png" alt="Cosmo Mail" width="128" height="128">

# Cosmo Mail

快速、私有的多邮箱统一管理平台。

</div>

Cosmo Mail 使用 Go、SQLite 和 Vue 3 构建，支持 IMAP IDLE、UID 增量同步、POP3 UIDL、SMTP 发信、SSE/Web Push 与 Webhook。邮件和凭据由用户自行托管。

## Docker 部署教程（推荐）

官方多架构镜像已发布至 Docker Hub：`darkver8/cosmomail`（同时支持 `linux/amd64`、`linux/arm64`、`linux/arm/v7`，可直接运行于 x86 服务器、飞牛 fnOS / 群晖 / 威联通 NAS、树莓派及 ARM 盒子）。

### 方式一：Docker Compose（推荐）

新建目录并创建 `docker-compose.yml`：

```bash
mkdir -p cosmomail && cd cosmomail
```

写入以下内容到 `docker-compose.yml`：

```yaml
services:
  cosmomail:
    image: darkver8/cosmomail:latest
    container_name: cosmomail
    restart: unless-stopped
    ports:
      - "8080:8080"
    environment:
      TZ: Asia/Shanghai
      COSMOMAIL_ENV: production
      COSMOMAIL_DSN: /data/cosmomail.db
      COSMOMAIL_POLL_INTERVAL: 180
      COSMOMAIL_IDLE_REFRESH: 600
      # 如需自定义固定密钥可取消注释（留空则首次启动自动生成并持久化到数据库）
      # COSMOMAIL_JWT_SECRET: "your-random-jwt-secret"
      # COSMOMAIL_ENCRYPT_KEY: "your-random-encrypt-key"
      # 如通过独立域名访问且前后端分离可配置允许的来源
      # COSMOMAIL_CORS_ORIGINS: "https://mail.example.com"
    volumes:
      - ./data:/data
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
```

启动服务：

```bash
docker compose up -d
```

启动后访问 `http://<你的服务器IP>:8080`，首次打开按页面提示创建管理员账号即可开始使用。

### 方式二：Docker CLI 一键启动

```bash
docker run -d \
  --name cosmomail \
  --restart unless-stopped \
  -p 8080:8080 \
  -v "$(pwd)/data:/data" \
  -e TZ=Asia/Shanghai \
  -e COSMOMAIL_POLL_INTERVAL=180 \
  -e COSMOMAIL_IDLE_REFRESH=600 \
  --log-opt max-size=10m \
  --log-opt max-file=3 \
  darkver8/cosmomail:latest
```

### 方式三：自行从源码构建镜像

```bash
git clone https://github.com/qwernot/Cosmomail.git
cd Cosmomail
docker build -t darkver8/cosmomail:local .
docker run -d --name cosmomail -p 8080:8080 -v "$(pwd)/data:/data" darkver8/cosmomail:local
```

### 常用环境变量

| 变量名 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `TZ` | `Asia/Shanghai` | 容器时区 |
| `COSMOMAIL_PORT` | `8080` | 容器内监听端口 |
| `COSMOMAIL_DSN` | `/data/cosmomail.db` | SQLite 数据库路径（附件自动存放在同级 `attachments/`） |
| `COSMOMAIL_POLL_INTERVAL` | `180` | 轮询邮箱（QQ / 163 等）的长连接增量同步间隔（秒，最低 `30`） |
| `COSMOMAIL_IDLE_REFRESH` | `600` | IDLE 邮箱（Gmail / Outlook 等）的安全刷新间隔（秒，范围 `60`–`1500`） |
| `COSMOMAIL_IDLE_ENABLED` | `true` | 是否启用 IMAP IDLE 实时推送 |
| `COSMOMAIL_MAX_CONCURRENT` | `10` | 最大并发同步连接数 |
| `COSMOMAIL_SYNC_BATCH_SIZE` | `50` | 单轮增量拉取邮件数量上限 |
| `COSMOMAIL_JWT_SECRET` | 自动生成 | 可选，JWT 签名密钥 |
| `COSMOMAIL_ENCRYPT_KEY` | 自动生成 | 可选，邮箱密码 AES-256-GCM 加密密钥 |
| `COSMOMAIL_CORS_ORIGINS` | 留空 | 可选，额外允许的跨域来源 |

### 数据持久化、更新与健康检查

- **数据目录**：挂载到 `/data` 的宿主机 `./data` 目录保存了 `cosmomail.db`（邮件、账号、密钥）及 `attachments/`（附件缓存），备份只需备份 `./data`。
- **更新版本**：
  ```bash
  docker compose pull
  docker compose up -d
  ```
- **查看日志与健康状态**：
  ```bash
  docker logs -f cosmomail
  curl http://127.0.0.1:8080/health
  ```
- **反向代理提示（Nginx / Caddy）**：若前置 Nginx 反代，请为实时推送端点 `/api/v1/mails/stream` 关闭缓冲并调大读取超时：
  ```nginx
  location /api/v1/mails/stream {
      proxy_pass http://127.0.0.1:8080;
      proxy_http_version 1.1;
      proxy_set_header Connection "";
      proxy_buffering off;
      proxy_cache off;
      proxy_read_timeout 3600s;
  }
  ```

## 原生部署

### 飞牛 fnOS 安装包（FPK）

前往 [Releases](https://github.com/qwernot/Cosmomail/releases) 下载 `CosmoMail-fnOS-x86_64-v*.fpk`，在飞牛应用中心选择「手动安装」上传即可。

### 一键脚本（Linux / macOS）

```bash
curl -fsSL https://raw.githubusercontent.com/qwernot/Cosmomail/main/deploy.sh | sudo bash
```

安装后使用统一的 `cosmomail` 命令：

```bash
cosmomail status
cosmomail start
cosmomail stop
cosmomail restart
cosmomail update
cosmomail logs
cosmomail doctor
cosmomail uninstall
```

## 本地开发

需要 Go 1.25+、Node.js 20+ 和 pnpm/npm。

```bash
./dev.sh start
```

生产构建：

```bash
./build.sh
```

构建产物位于 `bin/`，可通过 `COSMOMAIL_*` 环境变量配置运行参数，示例见 `.env.example`。

## License

Cosmo Mail 基于 AGPL-3.0-or-later 发布。该项目由原 AGPL 代码继续开发；原作者版权声明保留在源码与许可证中。通过网络向用户提供服务时，需要向用户提供对应版本的完整源代码。

[完整许可证](./LICENSE)
