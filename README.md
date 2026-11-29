# batch52-go-safety-vuln2-02

模块路径 `gsb/batch52-go-safety-vuln2-02`，包名 `task`，实现文件 `object_authz_differ.go`，测试位于 `tests/test_object_authz_differ_test.go` 并以 `gsb/batch52-go-safety-vuln2-02` 导入。

权限评审前夜，风控团队拿同一份合同对象做了次对照：用合同所有者账号请求返回正常字段，换成一个只有目录浏览权限的同事账号，状态码竟然也是成功，返回体里还带着薪资与审批备注。换一个对象再试，未授权账号拿到的是不存在，所有者账号却能正常读到，值班同事直接把它写进越权报告，事后发现那个对象本来就不存在。两次判断之所以反复，是因为工具只比较了状态码，没有归一化请求号和时间戳，也没有把每个身份放到独立会话里跑，一个身份凭据过期就把整批结论带偏。请在模块 `gsb/batch52-go-safety-vuln2-02` 的 `object_authz_differ.go` 中把 `ObjectAuthzDiffer` 的矩阵规划、受控重放、差异比较、三态判定与快照能力补齐，包名 `task`，测试通过 `gsb/batch52-go-safety-vuln2-02` 导入。

关键签名：

```go
NewObjectAuthzDiffer(opts Options) (*ObjectAuthzDiffer, error)
SetTransport(t Transport) error
AddIdentity(id string, s Session) error
AddObject(o Object) error
Plan(identities, actions []string) ([]Probe, error)
Execute(probes []Probe) ([]Record, error)
Compare(baseline, probe Record) (Comparison, error)
Classify(c Comparison) (Conclusion, error)
Suppress(rule NoiseRule) error
Conclusions() []Conclusion
Coverage() Coverage
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `NewObjectAuthzDiffer` 的 `MaxProbes` 必须为正，否则返回 `ErrInvalidOptions`；`AddIdentity` 的身份标识或会话标识为空返回 `ErrInvalidIdentity`；`AddObject` 的对象标识或路径为空返回 `ErrInvalidObject`，非法登记不得留下半份状态。

2. `Plan` 按对象优先级降序、同优先级按对象标识升序展开；每个对象内按身份给定顺序、动作给定顺序、区域声明顺序生成探测项；登记了 `Owner` 的对象里 Owner 身份标 `ExpectAllowed`，其余身份标 `ExpectUnknown`；身份未登记返回 `ErrUnknownIdentity`，身份或动作清单为空返回 `ErrEmptyPlan`。

3. 探测矩阵有条目上限，超过 `MaxProbes` 时按上述顺序截断，`Coverage` 里 `Planned` 记完整计划数、`Truncated` 记被截条数、`Uncovered` 按对象标识升序列出没有覆盖完整的对象。

4. `Execute` 必须按传入顺序发送请求；未安装 `Transport` 返回 `ErrMissingTransport`；每个身份使用自己的会话与凭据，某个身份的请求失败只把该条记录标成 `Failed` 并写 `Detail`，其余身份继续执行且结论不受影响。

5. 执行结果要归一化动态字段：`Suppress` 只接受 `Kind` 为 `dynamic` 且 `Field` 非空的规则，否则返回 `ErrInvalidRule`；被登记的字段在 `Record` 中剔除，`RequestID` 与 `ServerAt` 不参与后续比较。

6. `Compare` 先比状态码，不同即 `CompareStatusDiff`；状态码相同再比结构摘要，不同即 `CompareShapeDiff`；都相同再逐字段比对，探测方多出或值不同的字段按名称升序放进 `FieldOnly` 并给 `CompareFieldLeak`；完全一致给 `CompareIdentical`。

7. 任一记录带 `Failed` 时 `Compare` 返回 `ErrFailedRecord`，不得把失败当成一致或差异。

8. `Classify` 把完全一致判为 `VerdictNormal`；字段级泄露判为 `VerdictExposed`，`Evidence` 里写明多出的字段；状态差异只有在对象确实存在的证据成立时才判 `VerdictExposed`，证据不足判 `VerdictUnknown`。目标对未授权身份返回不存在、授权身份返回成功时属于可区分，但不能直接认定越权。

9. 同一对象、身份与区域的结论只保留最新一条，后续判定覆盖旧结论并记录变更原因；`Conclusions` 按对象、身份、区域升序返回。

10. 不同区域的副本分别判定，同一对象在多个区域结论不一致时按最严结论汇总，不得取多数结果。

11. `Snapshot` 与 `Restore` 要保存身份、对象、抑制规则、矩阵进度与全部结论，恢复后 `Conclusions`、`Coverage` 与继续执行的矩阵位置与保存前一致。

12. 并发约束：`Execute` 与 `Conclusions` 可被不同协程同时调用，读取方只能看到完整旧结论或完整新结论；同一对象重复执行不得产生重复结论。

验收口径：`go test ./...` 的 15 条用例必须全部通过，测试文件不得修改、跳过或按固定输入写死；并发与重启续跑自行构造场景验证；只做本地实现。

## 运行方式

```bash
go build ./...
go vet ./...
go test ./... -count=1
```
