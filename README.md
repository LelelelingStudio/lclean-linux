# lclean — 了了了清理 · Linux 命令行版

macOS 版「了了了清理」的 Linux 兄弟。这一版只有命令行，没有图形界面。

## 用法

```bash
lclean                      # 扫描并列出可清理的空间
lclean scan --json          # 机器可读的输出（给脚本用）
lclean clean                # 清理预览：列出会动哪些、共多少
lclean clean --yes          # 真的执行
lclean clean --yes --only 开发缓存    # 只清某一类
lclean trash                # 看废纸篓里有什么
lclean restore 2            # 还原第 2 项到原位置
```

## 口径

1. **只碰白名单里的缓存**，不扫系统目录，不动你自己写的文件。
2. **删除一律进废纸篓**（`~/.local/share/Trash`，符合 XDG 规范），文件管理器里能直接「恢复」，也可以用 `lclean restore`。
3. **需要 root 的（apt / dnf / pacman / journal / docker / snap）只报告不动手**，只告诉你要跑哪条命令。
4. 废纸篓本身单列成「需确认」，因为清空它就是永久删除，`clean` 默认不碰。

## 扫描范围

| 类别 | 内容 |
| --- | --- |
| 开发缓存 | npm / pnpm / Yarn / pip / Cargo / Gradle / Maven / Go 模块 / Bun |
| 应用缓存 | `$XDG_CACHE_HOME` 下各个应用的缓存目录 |
| 废纸篓 | `~/.local/share/Trash/files` |
| 系统缓存 | apt、dnf、pacman、journald、Docker、Snap（仅展示） |
| 大文件 | 家目录里超过阈值（默认 1 GB）的文件，Top 20（仅展示） |

## 退出码

- `0` 正常
- `1` 参数/用法错误
- `2` 清理过程中有项目失败（会逐条打印原因）

## 构建

```bash
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o lclean .
```

单文件、静态链接，不依赖任何运行库，放到 `~/.local/bin` 就能用。


## 更新 / 语言

```bash
lclean update --check     # 只看有没有新版本
lclean update             # 下载并替换自己（没权限时提示用 sudo）
lclean usewhat            # 打印帮助
lclean usewhat --lang zh  # 中文帮助；默认跟 LANG 走，非中文环境一律英文
```
