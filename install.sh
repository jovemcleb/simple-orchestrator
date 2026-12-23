#!/usr/bin/env bash
set -euo pipefail

# Instala (ou remove) o simple-orchestrator e a skill simple-orchestrator no macOS e Linux.

REPO="jovemcleb/simple-orchestrator"
BIN_NAME="simple-orchestrator"
SKILL_NAME="simple-orchestrator"
LEGACY_SKILL_NAMES=("local-agent-flow")
INSTALL_DIR="${HOME}/.local/bin"
BACKUP_DIR="${XDG_DATA_HOME:-${HOME}/.local/share}/simple-orchestrator/backups"

UNINSTALL=0
PURGE=0
VERSION="${SIMPLE_ORCHESTRATOR_VERSION:-}"

usage() {
  cat <<'EOF'
Uso: install.sh [--uninstall] [--purge] [--version <tag>]

Opções:
  --uninstall       Remove o binário e a skill instalada.
  --purge           Junto com --uninstall, remove também o estado salvo.
  --version <tag>   Tag da release a baixar (ex.: v0.2.0). Padrão: mais recente.
  -h, --help        Mostra esta ajuda.
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --uninstall)
      UNINSTALL=1
      shift
      ;;
    --purge)
      PURGE=1
      shift
      ;;
    --version)
      if [ $# -lt 2 ]; then
        echo "Erro: --version exige um argumento." >&2
        exit 2
      fi
      VERSION="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Erro: opção desconhecida: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

step() { printf '==> %s\n' "$1"; }
ok()   { printf '  [ok] %s\n' "$1"; }
warn() { printf '  [!]  %s\n' "$1"; }

detect_os() {
  case "$(uname -s)" in
    Darwin) echo "darwin" ;;
    Linux)  echo "linux" ;;
    *)
      echo "Erro: sistema operacional não suportado por install.sh: $(uname -s)" >&2
      exit 1
      ;;
  esac
}

detect_arch() {
  case "$(uname -m)" in
    arm64|aarch64) echo "arm64" ;;
    x86_64|amd64)  echo "amd64" ;;
    *)
      echo "Erro: arquitetura não suportada: $(uname -m)" >&2
      exit 1
      ;;
  esac
}

state_dir_for_os() {
  local os_name="$1"
  if [ "$os_name" = "darwin" ]; then
    echo "${HOME}/Library/Application Support/SimpleOrchestrator"
  else
    echo "${XDG_CONFIG_HOME:-${HOME}/.config}/SimpleOrchestrator"
  fi
}

skill_targets() {
  local h="$HOME"
  printf '%s\n' \
    "Codex|${h}/.codex|${h}/.codex/skills" \
    "Agents|${h}/.agents|${h}/.agents/skills" \
    "Antigravity|${h}/.gemini/antigravity|${h}/.gemini/antigravity/skills" \
    "GeminiConfig|${h}/.gemini/config|${h}/.gemini/config/skills" \
    "Gemini|${h}/.gemini|${h}/.gemini/skills" \
    "Claude|${h}/.claude|${h}/.claude/skills"
}

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    echo ""
  fi
}

OS_NAME="$(detect_os)"
ARCH_NAME="$(detect_arch)"
STATE_DIR="$(state_dir_for_os "$OS_NAME")"

if [ "$UNINSTALL" -eq 1 ]; then
  step "Removendo ${BIN_NAME}"
  while IFS='|' read -r host parent dir; do
    [ -d "$parent" ] || continue
    for name in "$SKILL_NAME" "${LEGACY_SKILL_NAMES[@]}"; do
      skill="${dir}/${name}"
      file="${skill}/SKILL.md"
      if [ -f "$file" ] && grep -q "simple-orchestrator" "$file"; then
        rm -rf "$skill"
        ok "skill ${name} removida de ${dir}"
      fi
    done
  done < <(skill_targets)

  if [ -e "${INSTALL_DIR}/${BIN_NAME}" ]; then
    rm -f "${INSTALL_DIR}/${BIN_NAME}"
    ok "binário removido de ${INSTALL_DIR}/${BIN_NAME}"
  else
    ok "binário já não estava em ${INSTALL_DIR}/${BIN_NAME}"
  fi

  if [ "$PURGE" -eq 1 ] && [ -d "$STATE_DIR" ]; then
    rm -rf "$STATE_DIR"
    ok "estado removido de ${STATE_DIR}"
  elif [ -d "$STATE_DIR" ]; then
    printf '  Estado das execuções mantido em %s (use --purge para remover).\n' "$STATE_DIR"
  fi
  exit 0
fi

# Descobre a pasta do script (vazio quando executado via curl | bash).
ROOT=""
if [ -n "${BASH_SOURCE[0]:-}" ] && [ -f "${BASH_SOURCE[0]}" ]; then
  ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
fi

WORK=""
cleanup() {
  if [ -n "$WORK" ] && [ -d "$WORK" ]; then
    rm -rf "$WORK"
  fi
}
trap cleanup EXIT

BIN_SOURCE=""
SKILL_SOURCE=""

if [ -n "$ROOT" ] && [ -f "${ROOT}/${BIN_NAME}" ]; then
  step "Usando os arquivos da pasta ${ROOT}"
  BIN_SOURCE="${ROOT}/${BIN_NAME}"
  SKILL_SOURCE="${ROOT}/skills/${SKILL_NAME}"
elif [ -n "$ROOT" ] && [ -f "${ROOT}/go.mod" ] && [ -d "${ROOT}/cmd/${BIN_NAME}" ]; then
  step "Compilando a partir do repositório"
  if ! command -v go >/dev/null 2>&1; then
    echo "Erro: Go não encontrado. Instale o Go (https://go.dev/dl/) ou baixe uma release." >&2
    exit 1
  fi
  WORK="$(mktemp -d)"
  BIN_SOURCE="${WORK}/${BIN_NAME}"
  (cd "$ROOT" && go build -trimpath -o "$BIN_SOURCE" "./cmd/${BIN_NAME}")
  SKILL_SOURCE="${ROOT}/skills/${SKILL_NAME}"
else
  TAG_PATH="latest"
  if [ -n "$VERSION" ]; then
    TAG_PATH="tags/${VERSION}"
  fi
  ASSET_NAME="${BIN_NAME}-${OS_NAME}-${ARCH_NAME}.tar.gz"
  if [ -n "$VERSION" ]; then
    BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
  else
    BASE_URL="https://github.com/${REPO}/releases/latest/download"
  fi
  URL="${BASE_URL}/${ASSET_NAME}"
  SUMS_URL="${BASE_URL}/SHA256SUMS.txt"
  step "Baixando a release (${TAG_PATH}) de github.com/${REPO}: ${ASSET_NAME}"
  if ! command -v curl >/dev/null 2>&1; then
    echo "Erro: curl não encontrado." >&2
    exit 1
  fi
  WORK="$(mktemp -d)"
  ARCHIVE="${WORK}/${ASSET_NAME}"
  SUMS_FILE="${WORK}/SHA256SUMS.txt"
  if ! curl -fsSL -H "User-Agent: simple-orchestrator-installer" "$URL" -o "$ARCHIVE"; then
    echo "Erro: não foi possível baixar ${URL}." >&2
    exit 1
  fi
  if ! curl -fsSL -H "User-Agent: simple-orchestrator-installer" "$SUMS_URL" -o "$SUMS_FILE"; then
    echo "Erro: não foi possível baixar ${SUMS_URL} para verificar integridade." >&2
    exit 1
  fi
  EXPECTED_HASH="$(awk -v name="$ASSET_NAME" '$2 == name || $2 == "*"name { print $1; exit }' "$SUMS_FILE")"
  ACTUAL_HASH="$(sha256_file "$ARCHIVE")"
  if [ -z "$EXPECTED_HASH" ]; then
    echo "Erro: ${ASSET_NAME} não consta em SHA256SUMS.txt." >&2
    exit 1
  fi
  if [ -n "$ACTUAL_HASH" ] && [ "$ACTUAL_HASH" != "$EXPECTED_HASH" ]; then
    echo "Erro: checksum SHA-256 inválido para ${ASSET_NAME} (esperado ${EXPECTED_HASH}, obtido ${ACTUAL_HASH})." >&2
    exit 1
  fi
  tar -xzf "$ARCHIVE" -C "$WORK"
  BIN_SOURCE="${WORK}/${BIN_NAME}"
  SKILL_SOURCE="${WORK}/skills/${SKILL_NAME}"
  ok "pacote baixado"
fi

if [ ! -f "$BIN_SOURCE" ]; then
  echo "Erro: binário não encontrado em ${BIN_SOURCE}." >&2
  exit 1
fi
if [ ! -f "${SKILL_SOURCE}/SKILL.md" ]; then
  echo "Erro: skill não encontrada em ${SKILL_SOURCE}." >&2
  exit 1
fi

STAMP="$(date +%Y%m%d-%H%M%S)"

step "Instalando o binário em ${INSTALL_DIR}"
mkdir -p "$INSTALL_DIR"
DEST_BIN="${INSTALL_DIR}/${BIN_NAME}"
cp -f "$BIN_SOURCE" "${DEST_BIN}.tmp-${STAMP}"
chmod 755 "${DEST_BIN}.tmp-${STAMP}"
mv -f "${DEST_BIN}.tmp-${STAMP}" "$DEST_BIN"
ok "$DEST_BIN"

case ":${PATH}:" in
  *":${INSTALL_DIR}:"*) ok "pasta já estava no PATH" ;;
  *) warn "${INSTALL_DIR} não está no PATH; adicione: export PATH=\"${INSTALL_DIR}:\$PATH\"" ;;
esac

step "Instalando a skill ${SKILL_NAME}"
FOUND_TARGETS=0
while IFS='|' read -r host parent dir; do
  [ -d "$parent" ] || continue
  FOUND_TARGETS=$((FOUND_TARGETS + 1))
  for legacy in "${LEGACY_SKILL_NAMES[@]}"; do
    legacy_dest="${dir}/${legacy}"
    legacy_file="${legacy_dest}/SKILL.md"
    if [ -f "$legacy_file" ] && grep -q "simple-orchestrator" "$legacy_file"; then
      mkdir -p "$BACKUP_DIR"
      bk="${BACKUP_DIR}/${host}-${legacy}-${STAMP}"
      mv "$legacy_dest" "$bk"
      printf '  skill antiga %s movida para %s\n' "$legacy" "$bk"
    fi
  done

  dest="${dir}/${SKILL_NAME}"
  if [ -d "$dest" ]; then
    src_hash="$(sha256_file "${SKILL_SOURCE}/SKILL.md")"
    dst_hash=""
    if [ -f "${dest}/SKILL.md" ]; then
      dst_hash="$(sha256_file "${dest}/SKILL.md")"
    fi
    if [ -n "$src_hash" ] && [ "$src_hash" = "$dst_hash" ]; then
      ok "${host}: já atualizada (${dest})"
      continue
    fi
    mkdir -p "$BACKUP_DIR"
    bk="${BACKUP_DIR}/${host}-${SKILL_NAME}-${STAMP}"
    mv "$dest" "$bk"
    printf '  cópia anterior guardada em %s\n' "$bk"
  fi
  mkdir -p "$dir"
  cp -R "$SKILL_SOURCE" "$dest"
  ok "${host}: ${dest}"
done < <(skill_targets)

if [ "$FOUND_TARGETS" -eq 0 ]; then
  warn "Nenhuma pasta do Codex (~/.codex), Antigravity (~/.gemini) ou Claude (~/.claude) encontrada."
fi

step "Conferindo pré-requisitos"
missing=0
check_cmd() {
  local label="$1" bin="$2" required="$3" hint="$4"
  if command -v "$bin" >/dev/null 2>&1; then
    ok "$label"
  else
    warn "${label} não encontrado: ${hint}"
    if [ "$required" -eq 1 ]; then
      missing=$((missing + 1))
    fi
  fi
}

check_cmd "Codex CLI (codex)" "codex" 1 "npm install -g @openai/codex && codex login"
check_cmd "Antigravity CLI (agy)" "agy" 1 "instale o Google Antigravity e deixe agy no PATH"
check_cmd "Node.js (node)" "node" 1 "necessário para o Codex CLI instalado via npm"
check_cmd "Claude Code CLI (claude)" "claude" 0 "opcional; necessário apenas ao delegar para/de Claude Code"

echo ""
if [ "$missing" -gt 0 ]; then
  printf 'Arquivos instalados, mas faltam %d pré-requisito(s) acima.\n' "$missing"
else
  echo "Pronto. Próximos passos:"
fi
echo "  1. Abra um terminal novo e confira: simple-orchestrator version"
echo "  2. Reinicie o Codex, o Antigravity e o Claude Code para carregarem a skill."
printf 'Ajuda: %s delegate -h   |   Remover: install.sh --uninstall\n' "$DEST_BIN"
