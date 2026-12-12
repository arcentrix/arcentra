# 本地联调

`local.sh` 用于在开发机上快速起一个可登录的控制面，配合 arcentra-web 的 `pnpm dev`（Vite 把 `/api` 代理到 `127.0.0.1:8080`）联调。

前置条件：

- Go（脚本会按 `go.mod` 的 toolchain 编译，系统 Go 较旧也可以）
- 本机 MySQL 8：先建库和账号，例如
  `CREATE DATABASE arcentra CHARACTER SET utf8mb4; CREATE USER 'arcentra'@'127.0.0.1' IDENTIFIED BY 'arcentra_dev'; GRANT ALL ON arcentra.* TO 'arcentra'@'127.0.0.1';`
- 本机 Redis（默认 `127.0.0.1:6379`）
- 本机 NATS 服务器并开启 JetStream（默认 `nats://127.0.0.1:4222`），例如 `nats-server -js -sd .dev/nats`；可用 `ARCENTRA_DEV_NATS_URL` 指定其他地址，设为 `off` 时生成的配置会关闭 NATS，控制面只在本地执行流水线

```bash
scripts/dev/local.sh setup   # 生成代码、编译、生成 .dev/config.toml、迁移、生成 agent 签名密钥、创建管理员
scripts/dev/local.sh start   # 前台启动控制面
```

`.dev/` 已被 git 忽略，里面放本机随机生成的 JWT 密钥、密钥加密 key（`ARCENTRA_SECRET_ENCRYPTION_KEY`）和管理员密码（`.dev/admin-password`）。
数据库连接、管理员用户名和密码可用 `ARCENTRA_DEV_DSN`、`ARCENTRA_DEV_ADMIN`、`ARCENTRA_DEV_ADMIN_PASSWORD` 覆盖。
