#!/bin/sh
# lclean 安装脚本：装到 ~/.local/bin，不需要 root
#   curl -fsSL https://raw.githubusercontent.com/LelelelingStudio/lclean-linux/main/install.sh | sh
set -eu

BASE="https://github.com/LelelelingStudio/lclean-linux/releases/latest/download"
BIN_DIR="${BIN_DIR:-$HOME/.local/bin}"

case "$(uname -s)" in
  Linux) ;;
  *) echo "只支持 Linux（这是了了了清理的 Linux 命令行版）" >&2; exit 1 ;;
esac

case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) echo "不支持的架构：$(uname -m)" >&2; exit 1 ;;
esac

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

echo "下载 lclean-linux-$ARCH …"
if command -v curl >/dev/null 2>&1; then
  curl -fsSL "$BASE/lclean-linux-$ARCH" -o "$TMP/lclean"
elif command -v wget >/dev/null 2>&1; then
  wget -qO "$TMP/lclean" "$BASE/lclean-linux-$ARCH"
else
  echo "需要 curl 或 wget" >&2; exit 1
fi

chmod +x "$TMP/lclean"
mkdir -p "$BIN_DIR"
mv "$TMP/lclean" "$BIN_DIR/lclean"

echo "已安装到 $BIN_DIR/lclean"
"$BIN_DIR/lclean" version

case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *) echo
     echo "提示：$BIN_DIR 不在 PATH 里，把下面这行加进 ~/.bashrc 或 ~/.zshrc："
     echo "  export PATH=\"\$HOME/.local/bin:\$PATH\"" ;;
esac
