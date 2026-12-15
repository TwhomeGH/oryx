# ORYX

> 注意：本仓库是 [ossrs/oryx](https://github.com/ossrs/oryx) 的**独立维护分支，不是同一产品的另一个版本**。
> 两者自 2026-08-11 的共同祖先分开演化：本仓库已累积 537 个提交，上游同期 6 个；版本线也不同
> （本仓库 `v5.22.16`，上游 `v7.15.26`）。安装、升级与 API 请以本仓库 `docs/` 为准。

> Note: This is an **independently maintained** fork of [ossrs/oryx](https://github.com/ossrs/oryx),
> not another version of the same product. Since the common ancestor (2026-08-11) this repository has
> 537 commits while upstream has 6, and the version lines differ (`v5.22.16` here, `v7.15.26` upstream).
> Use this repository's `docs/` for install, upgrade and API.

> 上游在 2024-11 至 2026-09 之间没有提交，2026-09 起重启维护（版本线改为 7.x，内容以建构链、
> SRS 7 与弃用为主，未新增功能）。本仓库在同一期间累积了 537 个提交，因此两者已是不同的产品线。
> 详见 [Fork 定位与赞助管道](docs/fork-sponsorship.md)。

[![](https://img.shields.io/twitter/follow/srs_server?style=social)](https://twitter.com/srs_server)
[![](https://badgen.net/discord/members/bQUPDRqy79)](https://discord.gg/bQUPDRqy79)
[![](https://ossrs.net/wiki/images/wechat-badge4.svg)](https://ossrs.net/lts/zh-cn/contact#discussion)
[![](https://ossrs.net/wiki/images/do-btn-srs-125x20.svg)](https://marketplace.digitalocean.com/apps/srs)
[![](https://opencollective.com/srs-server/tiers/badge.svg)](https://opencollective.com/srs-server)

Oryx（原 SRS Stack）是一体化、开箱即用、开源的视频解决方案，用于在云端或自托管环境下搭建
在线视频服务，包括直播与 WebRTC。

Oryx 使用 Go、React.js、SRS、FFmpeg 构建，支持 RTMP、WebRTC、HLS、HTTP-FLV、SRT 等协议，
提供鉴权、多平台转播、录制、转码、虚拟直播、自动 HTTPS、易用的 HTTP Open API 等功能，
并集成了 Redis 与 OpenAI 服务（AI 字幕、AI 助手、视频翻译、OCR 等）。

[![](https://ossrs.io/lts/en-us/img/Oryx-5-sd.png?v=1)](https://ossrs.io/lts/en-us/img/Oryx-5-hd.png)

## 快速开始

```bash
docker run --restart always -d --name oryx \
  -v oryx-data:/data \
  -p 2022:2022 -p 2443:2443 -p 1935:1935 \
  -p 8000:8000/udp -p 10080:10080/udp \
  ghcr.io/twhomegh/oryx:latest
```

启动后打开 <http://localhost:2022> 进入管理界面。

> `:latest` 指向最近一次正式 release（例如 `v5.22.16`）。正式环境建议固定版本号，例如
> `ghcr.io/twhomegh/oryx:v5.22.16`，避免自动升级；可用版本见
> [Docker 使用说明](docs/docker-usage.md)。
>
> 上游在阿里云镜像站的 `ossrs/oryx` 是**上游映像**（v7 线），与本仓库不相容，不能用来部署本 fork。

## 文档

| 文档 | 内容 |
| --- | --- |
| [部署指南](docs/deploy-guide.md) | 快速开始、端口对照、`/data` 目录、环境变量，及部署相关文档入口 |
| [Docker 使用说明](docs/docker-usage.md) | 本 fork 自有 GHCR 镜像、compose 部署、版本更新与发布 |
| [自订 SRS 核心替换](docs/custom-srs-core.md) | 手动换成自己的 SRS 核心镜像（构建参数、VS Code Task、能力验证、回退） |
| [功能列表](docs/features.md) | 已实现与规划中的功能 |
| [API 参考](docs/api-reference.md) | 全部 `/terraform/v1` 端点索引（自动产生，CI 验证） |
| [TODO](TODO.md) | 待办与已完成事项的单一入口 |
| [FAQ 与教学](docs/faq-tutorials.md) | 常见问题与各类使用场景教学 |
| [开发者指南](DEVELOPER.md) | API、架构、环境变量（开发用） |
| [全部文档索引](docs/README.md) | 本项目所有技术文档 |

## 赞助

**本 fork 与上游 [ossrs/oryx](https://github.com/ossrs/oryx) 是独立项目，赞助渠道完全分开。**

- **支持本 fork 的维护与开发**：Twitch 频道 <https://www.twitch.tv/coffeelatte0709/about>（订阅／打赏／bits 皆可）
- **支持原项目 SRS**：原项目 [OpenCollective](https://opencollective.com/srs-server)

> 赞助原项目不会直接资助本 fork 的维护。若希望本 fork 持续改进，请使用上方 Twitch 管道。
> 详细说明见 [Fork 定位与赞助管道](docs/fork-sponsorship.md)。

## 许可证

Oryx 是开源项目，使用 [MIT](https://spdx.org/licenses/MIT.html) 许可证。

我们使用的开源项目：

- [FFmpeg](https://ffmpeg.org/)：跨平台音视频录制、转换与推流解决方案。
- [Redis](https://redis.io/)：内存数据存储，广泛用于缓存、向量数据库等。
- [youtube-dl](https://github.com/ytdl-org/youtube-dl)：从 YouTube 等网站下载视频的命令行工具。
- [React.js](https://react.dev/)：Web 与原生用户界面库。
- [Go](https://golang.org/)：构建简单、安全、可扩展系统的编程语言。

2022.11
