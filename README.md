开放平台上线后，对接方抓到一个可重放的签名包，把同一笔积分兑换连续提交了七十多次；密钥轮换当晚，新密钥已经生效，旧密钥却连历史请求都验不过；还有调用方反馈查询串里带空值的请求永远签名不符。请在模块 `gsb/batch52-go-app-server-04` 的 `request_signature_verifier.go` 中修复 `RequestSignatureVerifier`，包名 `task`，测试通过 `gsb/batch52-go-app-server-04` 导入。

关键签名：

```go
NewRequestSignatureVerifier() *RequestSignatureVerifier
SetNow(now time.Time)
AddKey(kid string, secret []byte, notBefore, notAfter time.Time) error
RetireKey(kid string) error
Sign(req Request) (string, error)
Verify(req Request) (Verdict, error)
Canonicalize(req Request) (string, string, error)
SetSkew(d time.Duration) error
SetNonceWindow(d time.Duration) error
SetMaxBody(n int) error
SetNonceCapacity(n int) error
SetSignedHeaders(names []string) error
ConsumeNonce(kid, nonce string, at time.Time) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `AddKey` 拒绝空白标识、少于 16 字节的密钥与起止时刻不递增的窗口，分别返回 `ErrInvalidKeyID`、`ErrInvalidSecret`、`ErrInvalidKeyWindow`；同一标识重复登记返回 `ErrKeyExists`。
2. 已退役密钥在有效窗口内仍可验签，但不能用于新签名；对退役密钥调用 `Sign` 返回 `ErrKeyRetired`，窗口结束后的验签返回 `ErrKeyExpired`。
3. `Canonicalize` 的方法统一大写、路径必须以斜杠开头，否则返回 `ErrInvalidRequest`；请求体超过上限返回 `ErrBodyTooLarge`，且不得先计算摘要再拒绝。
4. 查询串按编码后的键升序排列，同一个键的多个值保持原有顺序，重复键与空值都要保留，空值不能因为看起来没有内容而被丢掉。
5. 规范化串由方法、路径、排序后的查询串、选定请求头与请求体摘要按固定分隔符拼接；请求头名称统一小写并按名称排序，未出现在请求里的选定头跳过。
6. `Sign` 要求密钥已登记且未退役、随机数非空白，返回十六进制消息认证码；签名只依赖规范化串与密钥，不依赖 map 的遍历顺序。
7. `Verify` 先校验必需字段，再查密钥、密钥窗口、时间偏差、签名与随机数；缺少方法、路径、密钥标识、随机数或时间戳返回 `ErrInvalidRequest`，未知密钥返回 `ErrUnknownKey`。
8. 请求时间早于密钥生效时刻返回 `ErrKeyNotYetValid`，晚于失效时刻返回 `ErrKeyExpired`；与当前时刻的偏差超过允许值返回 `ErrClockSkew`，比较顺序不能颠倒。
9. 随机数在窗口内只能消费一次，重复使用返回 `ErrNonceReused` 并计入重放；窗口外的记录可以清理，但窗口内的记录不能被挤掉。
10. 随机数缓存达到容量上限时拒绝新请求并返回 `ErrNonceCacheFull`，不得淘汰窗口内的旧记录来腾位置。
11. `SetSkew`、`SetNonceWindow`、`SetMaxBody`、`SetNonceCapacity` 与 `SetSignedHeaders` 对非正取值或空头列表返回 `ErrInvalidConfig`；默认偏差、窗口与上限在未配置时仍要可用。
12. `Stats` 汇总密钥数、退役数、签名数、验签数、拒绝数与重放数；`Snapshot` 覆盖密钥材料、有效窗口、退役标记、随机数表与配置，`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot`，恢复后已消费的随机数仍然有效。

硬约束：签名、验签、密钥轮换与随机数登记共用同一临界区，同一随机数的并发验签只能有一个成功；随机数容量与请求体上限都是硬顶；快照必须原子读取，恢复要么全成要么全不成；服务重启后凭快照继续拒绝窗口内的重放。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；并发验签与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-app-server-04`；包名：`task`；实现文件：`request_signature_verifier.go`；测试文件：`tests/test_request_signature_verifier_test.go`。
