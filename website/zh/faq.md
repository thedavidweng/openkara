---
title: 常见问题
description: OpenKara 常见问题解答。
---

# 常见问题

开始唱歌前你可能想知道的事。

## 从 0.23.1 或更早版本升级

<!-- nav: upgrade 升级 -->

从 Tauri 切换到 MyGo，只有应用需要手动升级一次，旧版应用内更新无法完成这一步。**新版打开旧曲库时会自动原地升级曲库**，无需手动转换或重新导入歌曲。可以直接安装[最新稳定版](https://github.com/thedavidweng/OpenKara/releases/latest)，不用逐版升级。如果页面仍是 0.23.1，或还没有适合你系统的安装包，请先等一等。

### 1. 先备份

在所有设备上退出 OpenKara。如果曲库放在同步文件夹里，请在每台设备的同步客户端里暂停同步，完成第 3 步的检查后再恢复。

把每个曲库完整复制一份，保留隐藏标记 `.openkara-library`、数据库 `openkara.db`、媒体文件和分轨。云端曲库要在云端另做备份，不能只复制本地缓存。也请备份当前用户的应用数据目录：

- macOS：`~/Library/Application Support/com.openkara.desktop`
- Windows：`%APPDATA%\com.openkara.desktop`
- Linux：`~/.local/share/com.openkara.desktop`，以及 `~/.config/com.openkara.desktop`（如有）。如果设置了 `XDG_DATA_HOME` 或 `XDG_CONFIG_HOME`，请在对应目录下查找。

### 2. 安装新版，不要先卸载旧版

如果原来用 Homebrew、WinGet 等包管理器安装，请等原渠道提供新版后再通过它升级，不要混用安装方式。自行下载安装的用户请用原来的系统账号操作：

- macOS 14 及以上：Apple 芯片选 `arm64`，Intel 选 `amd64`。打开 DMG，把 OpenKara 拖到“应用程序”。
- Windows：按架构选择 `amd64`（x64）或 `arm64` 的 `openkara-setup` 安装程序。使用默认安装位置，不要装进曲库。
- Linux：选适合系统和架构的 `.deb`、`.rpm` 或 Linux `.tar.gz`。原来用 AppImage 的用户也请改用其中一种。

### 3. 打开已有曲库

先在“设置 → 关于”确认打开的是新版，旧快捷方式可能仍指向旧版。如需选择曲库，请打开已有曲库，不要新建空库。部分服务可能需要重新登录。

请等待曲库升级完成。OpenKara 会把可读取的内嵌封面另存为图片文件，清掉数据库中的旧封面副本和波形缓存，再压实数据库。恢复同步前，检查歌曲、歌单、封面、歌词、分轨和设置。如果发现缺失，请先停下并保留备份。如需退回旧版，请从升级前的备份另行恢复，不要用旧版打开已经升级的数据库。

以后可使用新版提供的应用内更新，或继续通过原来的包管理器更新。

## 入门

<!-- nav: start 入门 -->

### OpenKara 是什么？

OpenKara 是一款免费的开源桌面应用，把你已经拥有的音乐变成卡拉 OK。它在本地分离人声、跟着音乐同步显示歌词，所有处理都在你的电脑上完成。

### 用它需要懂技术吗？

不需要。大多数人导入音乐、准备一首歌、直接开唱，全程不用碰高级设置。

### 支持哪些平台？

macOS、Windows 和 Linux。

## 隐私和你的音乐

<!-- nav: privacy 隐私 -->

### 它会把我的音乐上传到服务器吗？

不会。OpenKara 在本地处理音频。它可能会联网查找歌词，但你的音乐文件始终留在你的电脑上。

### 为什么 OpenKara 要保留原始音频文件的副本？

因为分离模型会不断改进。保留原始文件，你就能升级到更好的模型，或者在双轨和四轨分离之间切换，而不用重新导入音乐。

### 我能把曲库搬到另一台电脑上吗？

能。你的卡拉 OK 曲库就是一个文件夹，可以拷到 U 盘、NAS 或者另一台电脑上直接打开用。

## 功能

<!-- nav: features 功能 -->

### 歌词从哪里来？

OpenKara 会先在线查找时间同步歌词。也可以用音频文件里内嵌的歌词，或者放在歌曲同目录下的 `.lrc` 文件。

### OpenKara 支持 CD+G 吗？

支持。OpenKara 支持同名音频 + `.cdg` 配对，也支持 MP3+G ZIP 文件。导入时如果一个 `.cdg` 同时匹配多个选中的音频文件，OpenKara 会问你要配给哪一首。

### 我能选择分离到什么程度吗？

能。默认模式把一首歌分成人声和伴奏两轨。想要更多控制，可以切到四轨模式，把鼓、贝斯和其他乐器也分开。之后随时可以升级，不用重新导入。

### OpenKara 什么时候下载 AI 模型？

首次启动并创建曲库后，OpenKara 会在后台下载默认模型。更高质量的可选模型可以之后从设置里下载。

## 故障排除

<!-- nav: trouble 故障排除 -->

### macOS 提示应用已损坏或者打不开，怎么办？

从 v0.16.2 起，macOS 正式发行版使用 Developer ID 签名并通过 Apple 公证。请从 [GitHub Releases](https://github.com/thedavidweng/OpenKara/releases) 下载符合本机架构的最新 macOS 版本。如果仍被阻止，请反馈 macOS 的具体提示和应用版本。

### Windows 提示"Windows 已保护你的电脑"，怎么办？

OpenKara 目前还没有代码签名，Windows SmartScreen 会在运行前弹出提示。点击**更多信息**，再点击**仍要运行**即可启动 OpenKara。每次运行新版本时只需操作一次。

### 怎么报告问题、日志在哪里？

打开**设置 → 关于**，点击**复制调试信息**，把结果粘贴到反馈里。其中包含应用版本、构建、操作系统，以及维护者需要的模型/运行时状态。macOS 上也可以从**帮助 → 复制调试信息** 导出同样的信息。

OpenKara 还会保留一个滚动日志文件，可以一并附上：

- **macOS：** `~/Library/Logs/com.openkara.desktop/openkara.<date>.log`
- **Windows：** `%LOCALAPPDATA%\com.openkara.desktop\logs\openkara.<date>.log`
- **Linux：** `~/.local/share/com.openkara.desktop/logs/openkara.<date>.log`

`<date>` 是滚动日期（例如 `2026-07-25`）；上面的调试信息里也会打印确切路径。

## 想了解更多？

<!-- nav: more 更多 -->

- [项目 README](https://github.com/thedavidweng/OpenKara/blob/main/README_CN.md)
- [架构契约](https://github.com/thedavidweng/OpenKara/blob/main/docs/references/contracts/)
- [更新日志](https://github.com/thedavidweng/OpenKara/blob/main/CHANGELOG.md)
