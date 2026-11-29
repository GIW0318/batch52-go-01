# batch52-go-safety-net2-05

## 题面

视频会议上线后，安全团队在信令日志里发现一段会话描述被改写：应答里的传输指纹不是提议中的任何一个，媒体却照常建立，事后无法证明对端到底是谁。同一套连通性凭据还被两条会话共用，重协商把指纹集合越改越大，候选地址里甚至出现了回环地址。请在模块 `gsb/batch52-go-safety-net2-05` 的 `webrtc_fingerprint_guard.go` 中把 `WebrtcFingerprintGuard` 补完整，包名 `task`，测试通过 `gsb/batch52-go-safety-net2-05` 导入。

关键签名：

NewWebrtcFingerprintGuard(cfg GuardConfig) *WebrtcFingerprintGuard
Offer(o Offer) error
Answer(a Answer) (BindResult, error)
Bind(sessionID string, generation int, fingerprint string) (BindResult, error)
AddCandidate(c Candidate) error
Renegotiate(o Offer) error
RestartConnectivity(sessionID string, generation int, cred Credential) error
Session(sessionID string) (SessionView, error)
Fingerprints(sessionID string, generation int) ([]string, error)
CredentialUsed(username, password string) bool
Snapshot() ([]byte, error)
Restore(data []byte) error

行为要求：

1. `Offer` 会话号空白返回 `ErrInvalidSession`，指纹集合为空或含空白项返回 `ErrNoFingerprint`，媒体行索引重复或类型不是音频视频返回 `ErrInvalidMediaLine`，被拒提议不得留下半份记录。
2. 同一连通性凭据只能绑定一条会话，跨会话重复使用返回 `ErrCredentialReuse`，`CredentialUsed` 要能查到占用，同一会话内重复提交凭据按更新处理。
3. 应答指纹必须是提议指纹的子集，超出返回 `ErrFingerprintNotInOffer`，冻结集合保持不变，被拒的应答不得改动会话状态。
4. 应答代际必须与提议一致，不一致返回 `ErrStaleGeneration`。
5. 应答后指纹集合冻结，`Fingerprints` 只返回冻结集合且按字典升序；同一代际重复应答返回 `ErrAlreadyAnswered`。
6. `Bind` 只接受冻结集合内的指纹，其他返回不匹配、原因记为 `fingerprint-mismatch` 并给出 `ErrFingerprintMismatch`。
7. 候选地址必须落在允许网段内，回环、链路本地、未登记网段一律拒绝并计数，被拒候选不进入会话，拒绝结果要能按会话与来源复盘。
8. 候选的会话必须存在，未知会话返回 `ErrUnknownSession`；端口越界或协议非法返回 `ErrInvalidCandidate`，媒体行索引必须属于当前协商。
9. 重协商代际必须递增，指纹集合只能沿用或收窄，扩大返回 `ErrFingerprintExpanded`，被拒重协商不得推进代际。
10. 重协商删除媒体行后，该行此前的指纹与候选一并失效，不得被后续新增行复用。
11. 连通性重启更换凭据时必须保留原传输指纹绑定，仅更新连通性参数，不得整体重建会话。
12. 快照覆盖协商代际与指纹绑定，恢复后 `Bind` 仍按冻结集合判定，已应答的代际不得再次接受应答；载荷损坏返回 `ErrBadSnapshot` 且不破坏当前状态。

硬约束：`Offer`、`Answer`、`Bind` 与 `Renegotiate` 共用同一临界区，同一代际只能冻结一次，旧代际结果到达后只能作废；快照必须原子读取；凭据与会话一对一，代际数量受配置上限约束。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发协商与快照恢复请自行构造场景核验，只做本地实现。

视频会议上线后，安全团队在信令日志里发现一段会话描述被改写：应答里的传输指纹不是提议中的任何一个，媒体却照常建立，事后无法证明对端到底是谁。同一套连通性凭据还被两条会话共用，重协商把指纹集合越改越大，候选地址里甚至出现了回环地址。请在模块 `gsb/batch52-go-safety-net2-05` 的 `webrtc_fingerprint_guard.go` 中把 `WebrtcFingerprintGuard` 补完整，包名 `task`，测试通过 `gsb/batch52-go-safety-net2-05` 导入。

关键签名：

```go
NewWebrtcFingerprintGuard(cfg GuardConfig) *WebrtcFingerprintGuard
Offer(o Offer) error
Answer(a Answer) (BindResult, error)
Bind(sessionID string, generation int, fingerprint string) (BindResult, error)
AddCandidate(c Candidate) error
Renegotiate(o Offer) error
RestartConnectivity(sessionID string, generation int, cred Credential) error
Session(sessionID string) (SessionView, error)
Fingerprints(sessionID string, generation int) ([]string, error)
CredentialUsed(username, password string) bool
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `Offer` 会话号空白返回 `ErrInvalidSession`，指纹集合为空或含空白项返回 `ErrNoFingerprint`，媒体行索引重复或类型不是音频视频返回 `ErrInvalidMediaLine`，被拒提议不得留下半份记录。
2. 同一连通性凭据只能绑定一条会话，跨会话重复使用返回 `ErrCredentialReuse`，`CredentialUsed` 要能查到占用，同一会话内重复提交凭据按更新处理。
3. 应答指纹必须是提议指纹的子集，超出返回 `ErrFingerprintNotInOffer`，冻结集合保持不变，被拒的应答不得改动会话状态。
4. 应答代际必须与提议一致，不一致返回 `ErrStaleGeneration`。
5. 应答后指纹集合冻结，`Fingerprints` 只返回冻结集合且按字典升序；同一代际重复应答返回 `ErrAlreadyAnswered`。
6. `Bind` 只接受冻结集合内的指纹，其他返回不匹配、原因记为 `fingerprint-mismatch` 并给出 `ErrFingerprintMismatch`。
7. 候选地址必须落在允许网段内，回环、链路本地、未登记网段一律拒绝并计数，被拒候选不进入会话，拒绝结果要能按会话与来源复盘。
8. 候选的会话必须存在，未知会话返回 `ErrUnknownSession`；端口越界或协议非法返回 `ErrInvalidCandidate`，媒体行索引必须属于当前协商。
9. 重协商代际必须递增，指纹集合只能沿用或收窄，扩大返回 `ErrFingerprintExpanded`，被拒重协商不得推进代际。
10. 重协商删除媒体行后，该行此前的指纹与候选一并失效，不得被后续新增行复用。
11. 连通性重启更换凭据时必须保留原传输指纹绑定，仅更新连通性参数，不得整体重建会话。
12. 快照覆盖协商代际与指纹绑定，恢复后 `Bind` 仍按冻结集合判定，已应答的代际不得再次接受应答；载荷损坏返回 `ErrBadSnapshot` 且不破坏当前状态。

硬约束：`Offer`、`Answer`、`Bind` 与 `Renegotiate` 共用同一临界区，同一代际只能冻结一次，旧代际结果到达后只能作废；快照必须原子读取；凭据与会话一对一，代际数量受配置上限约束。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发协商与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
