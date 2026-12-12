#!/usr/bin/env bash
# 本地联调用的控制面启动脚本（只用于开发机，不要用于生产）
#
# 依赖：Go（会按 go.mod 自动切换工具链）、本机可连的 MySQL 8、Redis 和开启 JetStream 的 NATS（nats-server -js）。
# 运行时生成的配置、密钥和管理员密码都放在 .dev/（已加入 .gitignore）。
#
# 用法：
#   scripts/dev/local.sh setup   生成代码、编译、生成本地配置、迁移数据库、生成 agent 签名密钥、创建管理员
#   scripts/dev/local.sh start   启动控制面（前台运行，Ctrl+C 退出）
#   scripts/dev/local.sh all     setup 之后直接 start
#
# 可用环境变量：
#   ARCENTRA_DEV_DSN             MySQL DSN，默认 arcentra:arcentra_dev@tcp(127.0.0.1:3306)/arcentra?...
#   ARCENTRA_DEV_ADMIN           管理员用户名，默认 admin
#   ARCENTRA_DEV_ADMIN_PASSWORD  管理员密码，不设置时随机生成并写入 .dev/admin-password
#   ARCENTRA_DEV_ADDR            控制面地址，默认 http://127.0.0.1:8080
#   ARCENTRA_DEV_NATS_URL        NATS 地址，默认 nats://127.0.0.1:4222；设为 off 时不连 NATS（流水线只在控制面本地执行）
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
DEV_DIR="$ROOT/.dev"
BIN_DIR="$DEV_DIR/bin"
CONF="$DEV_DIR/config.toml"
PLUGIN_CONF="$ROOT/conf.d/plugins.toml"
DSN="${ARCENTRA_DEV_DSN:-arcentra:arcentra_dev@tcp(127.0.0.1:3306)/arcentra?charset=utf8mb4&parseTime=True&loc=Local}"
ADMIN="${ARCENTRA_DEV_ADMIN:-admin}"
ADDR="${ARCENTRA_DEV_ADDR:-http://127.0.0.1:8080}"
NATS_URL="${ARCENTRA_DEV_NATS_URL:-nats://127.0.0.1:4222}"

cd "$ROOT"
mkdir -p "$BIN_DIR"
chmod 700 "$DEV_DIR"

# 按 go.mod 的 toolchain 编译，避免系统 Go 版本较旧时 wire 等工具报错
GOTOOLCHAIN="$(go env GOTOOLCHAIN)"
if [[ "$GOTOOLCHAIN" == "local" ]]; then
	GOTOOLCHAIN="$(go mod edit -json | sed -n 's/.*"Toolchain": *"\(go[^"]*\)".*/\1/p')"
	GOTOOLCHAIN="${GOTOOLCHAIN:-auto}"
fi
export GOTOOLCHAIN

random_secret() {
	head -c "$1" /dev/urandom | base64 | tr -d '\n'
}

# 在 .dev/ 中生成并复用本机专用的随机值
dev_value() {
	local file="$DEV_DIR/$1" bytes="$2"
	if [[ ! -s "$file" ]]; then
		(umask 077 && random_secret "$bytes" >"$file")
	fi
	cat "$file"
}

render_config() {
	local jwt
	jwt="$(dev_value jwt-secret 48)"
	# 只替换本地联调需要的几项：DSN、JWT 密钥、NATS 地址、关闭 SQL 日志、运行数据放到 .dev/
	awk -v dsn="$DSN" -v jwt="$jwt" -v devdir="$DEV_DIR" -v nats="$NATS_URL" '
		/^\[/ { section = $0 }
		section == "[messageQueue.nats]" && /^url *=/ {
			if (nats == "off") { print "# url disabled for local dev" } else { print "url = \"" nats "\"" }
			next
		}
		/^secretKey *= *"CHANGE_ME_RANDOM_JWT_SECRET"/ { print "secretKey = \"" jwt "\""; next }
		/^dsn *=/ { print "dsn = \"" dsn "\""; next }
		section == "[database]" && /^output *= *true/ { print "output = false"; next }
		/^directory *= *"\.\/data\// { sub(/"\.\/data\//, "\"" devdir "/data/"); print; next }
		{ print }
	' conf.d/config.toml >"$CONF.tmp"
	mv "$CONF.tmp" "$CONF"
	chmod 600 "$CONF"
}

export_runtime_env() {
	ARCENTRA_SECRET_ENCRYPTION_KEY="$(dev_value secret-encryption-key 32)"
	export ARCENTRA_SECRET_ENCRYPTION_KEY
}

wait_ready() {
	for _ in $(seq 1 60); do
		if curl -fsS -o /dev/null "$ADDR/health" 2>/dev/null; then
			return 0
		fi
		sleep 1
	done
	echo "control plane did not become ready at $ADDR" >&2
	return 1
}

ensure_admin() {
	local password
	if [[ -n "${ARCENTRA_DEV_ADMIN_PASSWORD:-}" ]]; then
		password="$ARCENTRA_DEV_ADMIN_PASSWORD"
	else
		password="$(dev_value admin-password 18 | tr '/+' '_-')"
	fi
	local encoded
	encoded="$(printf '%s' "$password" | base64 | tr -d '\n')"

	export_runtime_env
	"$BIN_DIR/arcentra" -conf "$CONF" -plugin-conf "$PLUGIN_CONF" >"$DEV_DIR/setup-control.log" 2>&1 &
	local pid=$!
	wait_ready
	# 已存在同名用户时注册会失败，忽略即可
	curl -sS -X POST "$ADDR/api/v1/users/register" -H 'Content-Type: application/json' \
		-d "{\"username\":\"$ADMIN\",\"password\":\"$encoded\",\"fullName\":\"Dev Admin\",\"email\":\"$ADMIN@example.test\"}" >/dev/null || true
	kill "$pid" 2>/dev/null || true
	wait "$pid" 2>/dev/null || true
	local out
	if ! out="$("$BIN_DIR/cli" bootstrap-admin --conf "$CONF" --username "$ADMIN" 2>&1)"; then
		if grep -q 'already configured' <<<"$out"; then
			echo "administrator already configured, skipped bootstrap-admin"
		else
			echo "$out" >&2
			return 1
		fi
	fi
	echo "admin user: $ADMIN"
	if [[ -z "${ARCENTRA_DEV_ADMIN_PASSWORD:-}" ]]; then
		echo "admin password is stored in $DEV_DIR/admin-password"
	fi
}

setup() {
	make codegen
	go build -o "$BIN_DIR/arcentra" ./cmd/arcentra
	go build -o "$BIN_DIR/cli" ./cmd/cli
	render_config
	"$BIN_DIR/cli" migrate --conf "$CONF"
	# 本地开发直接生成 agent 签名密钥（已有则不变），省去手工配置
	"$BIN_DIR/cli" agent-signing-key --conf "$CONF"
	ensure_admin
}

start() {
	[[ -x "$BIN_DIR/arcentra" && -f "$CONF" ]] || {
		echo "run '$0 setup' first" >&2
		exit 1
	}
	export_runtime_env
	exec "$BIN_DIR/arcentra" -conf "$CONF" -plugin-conf "$PLUGIN_CONF"
}

case "${1:-}" in
setup) setup ;;
start) start ;;
all)
	setup
	start
	;;
*)
	sed -n '2,17p' "$0"
	exit 1
	;;
esac
