#!/usr/bin/env sh
# Installs the bizagent Go CLI binary and configures the local Python PydanticAI daemon launcher on Linux/macOS.
set -eu

PREFIX="${HOME}/.bizagent"
SKIP_PYTHON_SYNC=0

while [ $# -gt 0 ]; do
  case "$1" in
    --prefix)
      PREFIX="$2"
      shift 2
      ;;
    --skip-python-sync)
      SKIP_PYTHON_SYNC=1
      shift 1
      ;;
    *)
      echo "Unknown option: $1" >&2
      exit 1
      ;;
  esac
done

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
REPO_ROOT="$(CDPATH= cd -- "${SCRIPT_DIR}/.." && pwd)"
CLI_DIR="${REPO_ROOT}/cli"
AGENT_DIR="${REPO_ROOT}/agent"
BIN_DIR="${PREFIX}/bin"

mkdir -p "${BIN_DIR}"

echo "Building bizagent CLI -> ${BIN_DIR}/bizagent-bin"
(
  cd "${CLI_DIR}"
  CGO_ENABLED=0 go build -ldflags "-s -w" -o "${BIN_DIR}/bizagent-bin" ./cmd/bizagent
)

if [ "${SKIP_PYTHON_SYNC}" -eq 0 ]; then
  if ! command -v uv >/dev/null 2>&1; then
    echo "uv is required to install the local Python daemon: https://docs.astral.sh/uv/" >&2
    exit 1
  fi
  echo "Syncing local Python daemon environment in ${AGENT_DIR}..."
  (
    cd "${AGENT_DIR}"
    uv sync --frozen --no-dev
  )
fi

cat > "${BIN_DIR}/bizagent" <<EOF
#!/usr/bin/env sh
export BIZAGENT_AGENT_DIR="${AGENT_DIR}"
exec "${BIN_DIR}/bizagent-bin" "\$@"
EOF
chmod +x "${BIN_DIR}/bizagent"

cat > "${BIN_DIR}/bizagent-daemon" <<EOF
#!/usr/bin/env sh
export BIZAGENT_AGENT_DIR="${AGENT_DIR}"
if [ -x "${AGENT_DIR}/.venv/bin/bizagent-daemon" ]; then
  exec "${AGENT_DIR}/.venv/bin/bizagent-daemon" "\$@"
fi
exec uv run --directory "${AGENT_DIR}" bizagent-daemon "\$@"
EOF
chmod +x "${BIN_DIR}/bizagent-daemon"

echo ""
echo "Installation complete!"
echo "  CLI launcher:    ${BIN_DIR}/bizagent"
echo "  Daemon launcher: ${BIN_DIR}/bizagent-daemon"
echo ""
echo "Add '${BIN_DIR}' to your PATH, then run:"
echo "  bizagent init"
echo "  bizagent tui"
