# batch52-go-game-other-04

模块路径：`gsb/batch52-go-game-other-04`
包名：`task`
实现文件：`telemetry_sampler.go`
类型：`TelemetrySampler`

## 题面

埋点上报量在版本更新后突然翻倍，同一条登录事件在一个会话里被反复放行，另一批会话的配额却提前耗尽；排查时还发现同样的输入换一台机器得到的采样结果完全不同。客户端日志里同一会话的种子每次启动都变，采样结果自然对不上，服务端也无法用同一份输入复算。落点是 gsb/batch52-go-game-other-04 的 telemetry_sampler.go，类型 TelemetrySampler，当前采样、配额、去重与缓冲都没有生效。

公开入口：NewTelemetrySampler(SamplerConfig) *TelemetrySampler；Register(string, float64) error；OpenSession(string, uint64, int) error；OpenDevice(string, int) error；Offer(Event) (Decision, error)；Decide(Event) (Decision, error)；Flush(string) []Event；Quota(string) int；SessionReset(string) error；Override(string, float64) error；Stats() Stats；Snapshot() ([]byte, error)；Restore([]byte) error。Decision 的 Admitted、Deduped、QuotaBlocked、OverQuota 要按实际情况填写，Stats 要分别累计放行、去重、配额阻塞、丢弃与超额条数。

要落实：1) 类别名为空报 ErrInvalidCategory，采样率不在 0 到 1 之间报 ErrInvalidRate；未注册类别的 Offer 报 ErrUnknownCategory；2) 放行与否必须由事件键与会话种子共同决定，同一种子对同一事件键的决策可复现，禁止用全局随机数；3) 采样率为 1 时非关键事件全部放行，为 0 时全部拦截；4) 关键事件绕过采样率，但仍消耗会话配额，配额耗尽后继续放行并在结果里标注超额；5) 普通事件在会话配额或设备窗口配额耗尽时拦截并标记配额阻塞，Quota 返回该会话剩余可用条数，设备配额只对已登记设备生效，采样率按类别登记；6) 同一事件键在 DedupWindow 内只放行一次，窗口内重复标 Duplicate，超出窗口可再次放行；7) 会话缓冲按入队顺序冲刷，冲刷后清空，重复冲刷返回空；8) SessionReset 恢复该会话配额余量并清空缓冲；9) 快照保存会话种子、配额余量与去重时间，恢复后不得重置种子，否则同一会话会重复放行；10) 同一事件键在不同会话里属于不同事件，去重窗口不跨会话；11) 缓冲满时优先保留关键事件，被淘汰的普通事件只计入丢弃统计，不重试；12) Override 生效期间新事件按覆盖值决策，已经缓存的事件不重算决策。

硬约束：Offer、Flush、Quota 会被多个上报协程并发调用，同一会话的配额扣减与去重登记必须原子完成，不同会话互不阻塞；缓冲条数与设备窗口分别按会话和设备计数，互不借用；单会话缓冲条数是硬上限，超过上限只能淘汰，不能静默改写已入队事件；冲刷与淘汰都不能改动已放行事件的原始字段，事件键与类别在入队后保持不变。快照恢复后会话种子、配额余量与去重窗口必须延续。

验收以 go test ./... 的 15 条用例全过为准；测试不得改动、不得跳过、不得按固定输入写死返回值；并发上报与恢复后续采请自行验证。恢复后同一会话对同一事件键的放行结果要与快照前一致。只做本地实现。

## 运行方式

在本题包目录下执行：

```bash
go build ./...
go vet ./...
go test ./... -count=1
```

测试文件位于 `tests/test_telemetry_sampler_test.go`，共 15 个用例。

也可以单独运行某个用例：

```bash
go test ./tests -run TestXxx -count=1 -v
```
