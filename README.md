# batch52-go-safety-vuln-03

模块路径 `gsb/batch52-go-safety-vuln-03`，包名 `task`，实现文件 `session_fixation_auditor.go`，测试位于 `tests/test_session_fixation_auditor_test.go` 并以 `gsb/batch52-go-safety-vuln-03` 导入。

安全评审在一条登录链路上抓到会话固定：用户点开登录页时服务端下发了一个会话标识，输完密码进了首页，同一个标识还在用，攻击者预先埋下的值从头到尾没变；同一条流程换到另一条并行通道复测，两条通道的标识本来就不该相同，评审工具却把它们放在一起判了等，结论反复横跳。注销环节也有两派意见：有的说响应里不再下发标识就算清掉了，有的说服务端还认这个值就是没清，工单来回改了三版。请在模块 `gsb/batch52-go-safety-vuln-03` 的 `session_fixation_auditor.go` 里把 `SessionFixationAuditor` 的登记、观察与判定做对，包名 `task`，测试通过 `gsb/batch52-go-safety-vuln-03` 导入。

关键签名：

```go
NewSessionFixationAuditor() *SessionFixationAuditor
Begin(flow FlowSpec) (Run, error)
Observe(runID, step string, req Request, resp Response) (Note, error)
Mark(runID, label string) error
Verdict(runID string) ([]Finding, error)
Explain(runID, finding string) (Trace, error)
SetPolicy(p Policy) error
Cookies(runID string) ([]CookieState, error)
Close(runID string) (Report, error)
Compare(runA, runB string) (Delta, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 流程号为空白、步骤清单为空或步骤重复时拒绝开始并返回 `ErrInvalidFlow`；通道留空按 `main` 处理，运行标识非空、初始状态为 `open`。
2. 未开始的运行、已关闭的运行、流程外的步骤分别返回 `ErrRunNotFound`、`ErrRunClosed`、`ErrUnknownStep`，被拒绝的观察不得改动任何 Cookie 记录。
3. Cookie 按名称、域、路径三元组识别，同名但域或路径不同的两份是两条独立记录。
4. 每次观察把响应里下发的 Cookie 值追加到对应记录，最新值与命中次数单独给出，域缺省为空、路径缺省为斜杠。
5. 登录成功标记之前与之后各取一次会话标识集合做差集，集合有交集判为未轮换，结论码 `no_rotation`，严重度为高。
6. 标识在登录后确实换成新值则不产生未轮换结论；判定只看标记两侧的观察，不看请求里自报的值。
7. 注销标记之后旧标识仍被服务端接受（观察请求携带旧值且响应状态小于 400）归为 `logout_still_valid`。
8. 注销后标识仅在响应里消失但服务端仍接受，与标识被显式过期（过期时间归零）是两类结论。
9. 同一流程的多条通道并行观察时按通道分别记账，结论只在通道内比较，不跨通道判等。
10. 标记只接受 `login_ok`、`logout`、`password_change` 三个标签，其它标签返回 `ErrUnknownLabel`；策略的租户为空或通道上限为负返回 `ErrInvalidPolicy`。
11. 报告在关闭时冻结，带观察条数与冻结后的结论，关闭后不再接受观察；`Compare` 只在通道相同时比较两条运行的轮换结果，通道不同时把 `SameChannel` 置假，通道相同时分别给出两条运行是否轮换。
12. 快照覆盖运行、通道、Cookie 记录与标记，恢复后结论与恢复前一致，载荷损坏返回 `ErrBadSnapshot`。

硬约束：观察、标记与判定共用同一临界区，并发观察同一条运行不得丢记录，也不得把同一份 Cookie 拆成两条记录；每条运行的在途观察数受策略上限约束；快照读取与并发观察互斥，恢复只做整份替换。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结论；并发观察与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径与包名：`gsb/batch52-go-safety-vuln-03`，全部导出类型与方法都在 `package task` 的 `session_fixation_auditor.go` 中声明。
