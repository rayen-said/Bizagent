#!/usr/bin/env sh
# Downloads the latest bizagent Linux/macOS binary from GitHub Releases and configures the uvx daemon launcher.
set -eu

REPO="rayen-said/Bizagent"
PREFIX="${HOME}/.bizagent"
BIN_DIR="${PREFIX}/bin"

while [ $# -gt 0 ]; do
  case "$1" in
    --prefix)
      PREFIX="$2"
      BIN_DIR="${PREFIX}/bin"
      shift 2
      ;;
    *)
      echo "Unknown option: $1" >&2
      exit 1
      ;;
  esac
done

mkdir -p "${BIN_DIR}"

# 1) Detect OS and architecture
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "${OS}" in
  linux|darwin) ;;
  *) echo "Unsupported OS: ${OS}" >&2; exit 1 ;;
esac

ARCH="$(uname -m)"
case "${ARCH}" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "Unsupported architecture: ${ARCH}" >&2; exit 1 ;;
esac

# 2) Fetch latest release metadata from GitHub
echo "Fetching latest release for ${REPO}..."
RELEASE_JSON="$(curl -fsSL -H "User-Agent: bizagent-installer" "https://api.github.com/repos/${REPO}/releases/latest")"
TAG="$(printf '%s\n' "${RELEASE_JSON}" | grep '"tag_name":' | head -n 1 | sed -E 's/.*"([^"]+)".*/\1/')"
VERSION="${TAG#v}"

# Match the OS + arch archive URL (.zip or .tar.gz)
ASSET_URL="$(printf '%s\n' "${RELEASE_JSON}" \
  | grep '"browser_download_url":' \
  | sed -E 's/.*"([^"]+)".*/\1/' \
  | grep -i "${OS}" \
  | grep -iE "(${ARCH}|x86_64)" \
  | grep -iE '\.(zip|tar\.gz|tgz)$' \
  | head -n 1 || true)"

if [ -z "${ASSET_URL}" ]; then
  echo "No ${OS}/${ARCH} release archive found in ${TAG}." >&2
  exit 1
fi

ARCHIVE_NAME="$(basename "${ASSET_URL}")"

# 3) Download and extract bizagent binary
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT

echo "Downloading ${ARCHIVE_NAME} (${TAG})..."
curl -fsSL "${ASSET_URL}" -o "${TMP_DIR}/${ARCHIVE_NAME}"

case "${ARCHIVE_NAME}" in
  *.zip)
    if ! command -v unzip >/dev/null 2>&1; then
      echo "unzip is required to extract ${ARCHIVE_NAME}." >&2
      exit 1
    fi
    unzip -q "${TMP_DIR}/${ARCHIVE_NAME}" -d "${TMP_DIR}/extracted"
    ;;
  *.tar.gz|*.tgz)
    mkdir -p "${TMP_DIR}/extracted"
    tar -xzf "${TMP_DIR}/${ARCHIVE_NAME}" -C "${TMP_DIR}/extracted"
    ;;
esac

BIN_FOUND="$(find "${TMP_DIR}/extracted" -type f -name "bizagent" | head -n 1 || true)"
if [ -z "${BIN_FOUND}" ]; then
  echo "bizagent binary not found inside ${ARCHIVE_NAME}." >&2
  exit 1
fi

mv "${BIN_FOUND}" "${BIN_DIR}/bizagent"
chmod +x "${BIN_DIR}/bizagent"

# 4) Verify uvx is available for the PydanticAI daemon
if ! command -v uvx >/dev/null 2>&1; then
  echo "Warning: uv is not installed yet. Install it to run the Python daemon:" >&2
  echo "  curl -LsSf https://astral.sh/uv/install.sh | sh" >&2
fi

# 5) Write uvx-backed daemon wrapper
cat > "${BIN_DIR}/bizagent-daemon" <<EOF
#!/usr/bin/env sh
exec uvx --from "bizagent-daemon==${VERSION}" bizagent-daemon "\$@"
EOF
chmod +x "${BIN_DIR}/bizagent-daemon"

echo ""
echo "Installation complete (${TAG})!"
echo "  CLI binary:      ${BIN_DIR}/bizagent"
echo "  Daemon launcher: ${BIN_DIR}/bizagent-daemon"
echo ""
case ":${PATH}:" in
  *":${BIN_DIR}:"*) ;;
  *)
    echo "Add '${BIN_DIR}' to your PATH (e.g. in ~/.bashrc or ~/.zshrc):"
    echo "  export PATH=\"${BIN_DIR}:\$PATH\""
    echo ""
    ;;
esac
echo "Run:"
echo "  bizagent --version"
echo "  bizagent init"
echo "  bizagent tui"