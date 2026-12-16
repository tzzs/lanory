# Lanory 0.2.0 验收记录

2026-12-17，基线 [1e74a22](https://github.com/tzzs/lanory/commit/1e74a2260722e2d8d05b0fc070b9870e30e6b5a6)。范围覆盖 README 路线图、PRODUCT.md、部署与安全契约。以下记录区分候选包实测、自动化样本和有待验证的环境。正式制品以 [GitHub Releases](https://github.com/tzzs/lanory/releases) 为准。

**升级前请备份数据库并检查保留天数。** 自 0.2 起，启动和定时清理会按 `database.retention_days`（默认 30 天）删除旧事件、原始证据和探测结果。端口流量独立保留 24 小时。先停服务，保存数据库及 WAL、配置和原版安装包。降级时恢复相应备份。

## 功能与证据

| 能力 | 已验证 | 验收边界 |
| --- | --- | --- |
| 核心发现、设备身份、手动拓扑 | Go 集成和 SQLite 测试覆盖 DHCP、ARP、NDP、FDB、UCI、ubus、重复采集、锁定和隐藏。有效空表与采集失败分开处理 | 不凭一个端口后的多个 MAC 虚构交换机或 AP。未在现网人为切断链路 |
| [可选发现](discovery.md) | LLDP 本地端口与远端机箱 MAC、hostapd 无线关联、SSDP 被动公告、mDNS 的解析或重放测试。默认关闭 | 真实 LLDP 邻居、无线驱动和组播兼容性待对应设备验证。SSDP 不抓取公告里的 URL |
| [路由器适配器](adapters.md) | 设置页手动读取，显式鉴权。Generic 和小米使用模拟响应。TP-Link、华硕、华为客户端表及 SNMP 桥表支持文件或授权 HTTPS 导出，唯一 MAC 对照本地设备 | 没有直连这些品牌的私有协议或直接轮询 SNMP。厂商固件实机兼容性未签收 |
| [多站点与拓扑交换](sites.md) | 独立 HTTPS 发送测试，接收端站点隔离、管理员权限、拒绝演示数据、导入校验与浏览器导出再导入。按站点展示上报时间、节点、端口与链路证据 | 仅预览，不能替代数据库备份。未验证长时间跨物理子网运行 |
| [端口流量](traffic.md)、设备监控与事件 | 计数器重置和缺口、每分钟平均值、状态阈值、SSE、历史清理、事件翻页及中英文回归。实机读取 eth2 的约 60 秒采样 | 搜索匹配已存消息和新旧值。硬件卸载可能使计数偏低。未进行长期休眠或断网测试 |
| Web 与演示 | Chromium 在 1360×900、390×844 验证六页、拓扑快照、键盘关闭、设置保存重载。打包二进制连续启动三次，演示库保持 13 台设备、12 条边、9 个事件，取消参数仍隔离 | 浏览器测试使用演示数据。真实读屏器、LuCI 会话和最小权限账号尚需专项验证 |
| ARM64 APK | iStoreOS 25.12.6，apk-tools 3.0.5。复制包管理元数据至独立临时根目录，禁用脚本，安装服务与 LuCI 0.1.7 并升级至 0.2.0，演示 ID 保持不变。新进程只监听回环，未认证 API 返回 401，关闭自动探测时读到 br-lan 与四个物理口。隔离卸载后现网服务健康 | 未替换现网程序或触发 procd、安装钩子和 LuCI 登录。测试库已清理 |
| x86_64 IPK 与其他目标 | 在 OpenWrt 24.10.4 x86_64 根文件系统中用 opkg 实际安装、运行版本命令并卸载，修正 ip-full 和 ip-bridge 依赖。CI 检查六个 Linux 构建、四组 IPK/APK、LuCI APK 和 systemd 生命周期 | 其余架构依赖交叉编译与包校验。未走完整 SDK。无 MIPS 包，默认不签名 |

## 自动开发

- Dependabot 定期更新 Go、npm 和 Actions。关联升级需一起解锁对等依赖并在同一份锁文件上复测。服务端使用 Go 格式、架构约束、vet、构建、普通与竞态测试。前端使用 npm ci、ESLint、类型检查、Vitest 和生产构建。
- 在 main 运行 **Develop an approved issue**，输入 0 可查询当前工作流令牌可见的候选代理。输入正整数默认只检查开放 Issue。显式勾选 assign 才发起付费委派。预检不证明付费权限可用。
- 可选自动入口要求仓库变量 `LANORY_AUTO_DEVELOP=true`，由仓库所有者给已审核的 Issue 添加 `lanory:develop` 标签。环境审批后再次核对更新时间、状态、标签和指派，防止审批期间内容变化。无需运行 Issue 中的命令。不会自动批准或合入代码。
- 实测候选列表仅有仓库所有者，未发现 `COPILOT_ASSIGN_TOKEN`。尚未发起付费任务。需开通 Copilot coding agent 并按 [GitHub 指引](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-via-the-api) 在有审批、限 main 的 development-agent 环境设置限此仓库的用户令牌。发布和普通 CI 无需此密钥。

## 自动发版

1. 在 PR 中提高根目录 VERSION。普通 PR、手动 CI 和未提高版本的 main 推送不发布。也接受指向 main 历史的 `vX.Y.Z` 或 `-alpha.N`、`-beta.N`、`-rc.N` 标签。
2. 所有检查成功后创建指向受测提交的标签。若已有同名标签指向其他提交，立即失败。草稿只允许补传带同一提交标记的缺失文件，核对所有远端 SHA-256 摘要再公开。
3. 独立只读作业重新下载公开附件，核验 4 个 IPK、5 个 APK 和 SHA256SUMS。用户可在下载目录执行 `sha256sum -c SHA256SUMS`。校验和不能替代签名。发布不会部署到路由器。
4. 上传中断优先重跑失败作业以复用原制品。发现已有附件内容不同或非本次自动草稿时，停止并检查差异。严禁移动现有标签或覆盖已发布版本。
