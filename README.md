# batch52-go-infra-sre2-04 / retry_budget_ledger

模块路径：`gsb/batch52-go-infra-sre2-04`
包名：`task`
实现文件：`retry_budget_ledger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-sre2-04` 导入实现）

## 题面

重试风暴过后，下游订单库被打到连接池耗尽，可监控里的失败率并没有明显上升，值班同学一直以为是正常流量增长。复盘时发现两个问题：调用方把首次请求也算进了重试预算，热点路由的令牌很快见底，之后所有请求都被打上降级标记，其实大部分根本没有重试；另一条路由上，路由级和调用方级两份预算被加在一起算，先耗尽一份还能继续重试，等到两份都耗光才拒绝，等于多放出去一倍的流量。更隐蔽的是降级请求被计入了失败率，触发了一轮根本没有必要的扩容。修复落在模块 gsb/batch52-go-infra-sre2-04 的 retry_budget_ledger.go，包名为 task，类型为 RetryBudgetLedger，测试经 gsb/batch52-go-infra-sre2-04 导入。

关键方法签名保持如下：

NewRetryBudgetLedger() *RetryBudgetLedger
Register(route RouteSpec) error
Allow(route, caller string, at int64) (Decision, error)
Record(route, caller string, outcome Outcome) error
Refill(route string, tokens int) error
ResetCaller(route, caller string) error
Budget(route, caller string) (Budget, error)
SetPolicy(route string, policy Policy) error
Routes() []string
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 路由名去掉首尾空白后为空、容量非正、初始令牌越界返回 ErrInvalidRoute；同名重复注册返回 ErrDuplicateRoute，被拒的注册不占用额度。
2. 首次请求永远放行且不消耗重试预算，只有重试才扣令牌；Allow 对未注册路由返回 ErrUnknownRoute，调用方为空白返回 ErrInvalidCaller。
3. 重试按次扣固定成本，路由桶与调用方桶同时扣减；任一桶不足直接返回 ErrBudgetExhausted，不排队也不做部分扣减。
4. 路由级与调用方级预算同时生效时取更严格者，不是相加；任何一侧见底都按降级处理。
5. 预算耗尽后的降级请求单独计数，不计入失败率；降级请求本身仍然放行，由调用方决定是否真的重试。
6. 成功请求按策略比例补充令牌，补充量可以累计小数，对外展示与判定用向下取整；补充不得超过桶容量。
7. 桶按上报时刻连续补充，补充速率来自策略；恢复后按单调时钟继续补充，不能把停机时长算成负补充或一次补满。
8. 手动补充是抬升到指定水位并封顶容量，重复调用不叠加，负值返回 ErrInvalidRefill。
9. 重置调用方预算把令牌恢复到初始值并清零该调用方的计数，重复调用结果一致。
10. 失败上报只累计失败计数，不改动令牌；未知结果类型返回 ErrInvalidOutcome。
11. 策略校验：重试成本至少一、补充比例不为负、调用方容量与初始值合法，否则返回 ErrInvalidPolicy；单路由策略可以单独调整。
12. 快照保存两侧桶状态、策略、降级与重试计数，恢复后预算与计数连续；Routes 返回全部路由并按升序排列，载荷损坏返回 ErrBadSnapshot。

硬性约束：同一调用方同一路由的并发重试按原子占位，预算不足直接拒绝而不是排队，扣减不能出现负数；快照恢复后的桶水位、策略与计数必须与中断前连续，继续补充不依赖墙钟；补充有容量上限，降级与重试计数只增不减。

验收口径：`go test ./...` 的 15 条用例必须全过，不得修改测试、跳过或用固定输入写死；并发重试与重启恢复自行验证；只在本地实现，不提交上游。

## 运行方式

```bash
cd batch52-go-infra-sre2-04
go test ./... -count=1
```
