# Xfer 后续开发入口

本地文件基础完成后，按下表分别创建 OpenSpec 变更。名称是建议，不代表这些变更已创建或获准实施。

## 串行任务清单

按编号推进。经明确暂缓的验收不阻塞后续开发，但不计为通过，也不得作为归档或发布依据。

- [x] 1. 核对本地版基线：OpenSpec 已勾选 10/10，本轮 `go test -count=1 ./...` 通过。确认 Git 暂存区为空，`README.md`、`install.sh`、`bin/qiniu-download` 及原始设计稿与基础实现分开处理。
- [ ] 2. Windows 原生验收（用户明确暂缓）：在隔离 `XFER_HOME` 下运行 `xfer.exe version`、`help`、`doctor --non-interactive`；运行 `app.test.exe -test.v` 和 `lock.test.exe -test.v`，覆盖文件和目录往返、并发防覆盖、覆盖回滚、任务恢复和强制退出释放锁。只有交叉编译证据，未运行 Windows 测试。
- [ ] 3. 收尾本地版：旧脚本和原始设计稿保持现状；按 macOS/Linux 已验证范围单独提交 Xfer 基础代码、评审记录和 OpenSpec，核对提交文件。完整归档暂缓，待 Windows 原生验收补齐。
- [ ] 4. 七牛文件中转：创建 `xfer-qiniu-kodo`，先验证目标 bucket、凭证权限和 Provider 能力，再实现文件及目录中转，按下表在两个执行端验收。
- [ ] 5. 首个 S3 兼容服务：创建 `xfer-s3-compatible`，复用 Provider 契约测试，仅承诺实测的服务和能力。
- [ ] 6. OCI 镜像：创建 `xfer-oci-image`，先验证单平台归档格式，再通过已验收的 Provider 完成中转、导入和推送。
- [ ] 7. 远端恢复：创建 `xfer-transfer-resume`，按已验证的 Provider 能力分别实现和验收，不把本地重试当成断点续传。
- [ ] 8. 旧数据迁移：创建 `xfer-legacy-migration`，从脱敏样本和只读盘点开始，演练隔离写入和回滚；未通过不得宣称替换旧工具。
- [ ] 9. 发行：创建 `xfer-release`，完成原生平台、安装升级、签名校验和回滚门禁后，再单独确认实际发布。

## 各阶段验收门禁

| 建议变更名 | 开工前证据 | 验收门禁 |
| --- | --- | --- |
| `xfer-qiniu-kodo` | 独立测试 bucket 或隔离 prefix、最小权限测试凭证、私有下载域名和 SDK POC。核实条件写、分页、Range 和分片会话。 | 真实 bucket 完成文件及目录往返、摘要核对、权限失败和分页测试。无可靠条件写时明确限制单写者，只清理本次创建的测试对象。 |
| `xfer-s3-compatible` | 指定首个兼容服务和版本，确认 endpoint、region、寻址方式、签名和条件写。 | 在指定服务重跑同一组 Provider 契约；不把一个服务的结果推广到所有 S3 兼容服务。 |
| `xfer-oci-image` | 用单平台镜像验证 OCI Layout 和 Docker archive 转换；确认目标 Registry/Harbor 支持的媒体类型，并准备专用测试项目。 | 验证源 manifest、归档及目标摘要分别可追踪；在两个执行端完成中转，并实际验证 Docker 导入和 Registry 推送。 |
| `xfer-transfer-resume` | 确认所选 Provider 的 Range、源版本校验与会话有效期；区分本地从头重试和远端分片续传。 | 注入断网、进程退出、源变化和会话过期；保证不发布未校验内容，不重用失效会话。 |
| `xfer-release` | 确认产品名称、许可、依赖许可、首批平台和支持范围；准备构建、签名/校验和、升级与回滚流程。 | 在各支持平台原生运行安装、升级和 CLI 冒烟测试；交叉编译不算运行时验收。只发布已经验收的能力。 |
| `xfer-legacy-migration` | 依据 [旧脚本审计](xfer-legacy-audit-v1.0.md)，取得脱敏旧对象、校验文件及 Docker tar.zst 样本；保留旧数据和备份。 | 先只读盘点，再写入隔离的新 prefix，逐项校验并确认可回滚；未知格式明确拒绝。不改写旧 `.env`，不自动删除旧对象。 |

先做七牛，再用同一契约验证首个 S3 兼容服务。OCI 的本地格式 POC 可独立进行，但对象存储中转验收依赖至少一个真实 Provider。远端恢复按具体 Provider 的实测能力决定；发行不以未经验证的 legacy 兼容为卖点。
