# batch52-go-safety-vuln2-04

模块路径 `gsb/batch52-go-safety-vuln2-04`，包名 `task`，实现文件 `cache_deception_prober.go`，测试位于 `tests/test_cache_deception_prober_test.go` 并以 `gsb/batch52-go-safety-vuln2-04` 导入。

客服转来一张截图：同一份报价单页面，退出登录后在地址末尾加一个 `.css` 直接访问，仍能看到客户名称和折扣；换无痕窗口再试，响应头写着命中缓存。安全同事照同样路径复现，先用自己的账号访问一次，再匿名访问，确实拿到了带身份信息的页面。可另一组路径在旧浏览器里只是显示成纯文本，缓存标记为未命中，报告却把它们和真正的欺骗写成同一档；网关前面其实有两级缓存，只清掉一级就宣布修复，第二天同一个地址又能读到同样的内容。请在模块 `gsb/batch52-go-safety-vuln2-04` 的 `cache_deception_prober.go` 中把 `CacheDeceptionProber` 的候选生成、认证预热、匿名探测、判定、清除与快照能力补齐，包名 `task`，测试通过 `gsb/batch52-go-safety-vuln2-04` 导入。

关键签名：

```go
NewCacheDeceptionProber(opts Options) (*CacheDeceptionProber, error)
SetFetcher(f Fetcher) error
AddResource(r Resource) error
Generate(resourceID string) ([]Candidate, error)
Prime(cand Candidate) (Observation, error)
Probe(cand Candidate) (Observation, error)
Classify(prime, probe Observation) (Verdict, error)
Clean(cand Candidate) ([]CleanResult, error)
Suppress(field string) error
Verdicts() []Verdict
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `Options` 的 `StaticSuffixes` 为空、`MaxCandidates` 非正返回 `ErrInvalidOptions`；`AddResource` 的标识为空或路径不以斜杠开头返回 `ErrInvalidResource`；`Generate` 对未登记资源返回 `ErrUnknownResource`。

2. `Generate` 先按声明顺序生成静态后缀候选，再各生成一个路径参数候选、按分隔符声明的分隔符候选、一个大小写变体；变体名分别是 `suffix`、`path_param`、`delimiter`、`case`；超过 `MaxCandidates` 时按该顺序截断。

3. 候选只针对只读资源，生成与探测都不得构造写方法，登记的资源一律按 GET 读取。

4. `Prime` 必须用认证身份发起，记录状态码、长度、结构摘要、响应头、实际缓存键与所在缓存层，响应被写入缓存时标记 `Stored`；未安装 `Fetcher` 返回 `ErrMissingFetcher`。

5. `Probe` 必须用匿名身份发起，路径与 `Prime` 相同，缓存键取 `Prime` 观测到的实际键；只改地址、不按实际缓存键构造的探测不算通过。

6. 判定必须同时满足认证响应已被缓存与匿名请求命中缓存两个条件才记 `deception`；只有其中一个记 `suspicious`；匿名请求未命中且认证响应未缓存记 `miss`；非只读的公开资源记 `public`。

7. 比较前归一化动态字段：`Suppress` 接受非空字段名，空名返回 `ErrInvalidField`；被登记字段按 `key=value` 形式从响应体剔除，`Prime`、`Probe` 与 `Classify` 三处都要归一化，避免把时间戳差异当成泄露。

8. `Clean` 对候选发起失效并确认清除，返回每一层的清除结果与剩余条数；存在多级缓存时必须逐级探测，只清掉一级不能判为已修复。

9. 响应带有内容协商头而缓存实现忽略该头时，记为缓存键缺陷 `cache_key_defect`，不能与缓存欺骗混档。

10. 同一候选多次判定只保留最新结论，`Verdicts` 按候选标识升序返回；判定依据要写明命中的缓存层与归一化后的差异字段。

11. `Clean` 只对只读路径生效，请求不得触发写操作；探测只使用受控测试账号，不得访问真实外部地址。

12. `Snapshot` 与 `Restore` 保存资源、候选、归一化规则与全部判定，恢复后 `Verdicts` 与缓存键状态与保存前一致；并发生成与判定同一候选只能留下一条结论。

验收口径：`go test ./...` 的 15 条用例必须全部通过，测试文件不得修改、跳过或按固定输入写死；多级缓存与重复清除自行构造场景验证；只做本地实现。

## 运行方式

```bash
go build ./...
go vet ./...
go test ./... -count=1
```
