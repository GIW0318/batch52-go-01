# batch52-go-safety-sys-03

- 模块路径：`gsb/batch52-go-safety-sys-03`
- 包名：`task`
- 源文件：`onaccess_decision_broker.go`

## 题面

上班第一天，终端安全软件把整个研发组的编译都卡住了：同一个二进制被反复扫描，扫描器挂掉后票据一直悬着，谁也不敢重试；夜班交接时扫描集群被停掉，第二天发现几百张票据既没有结论也没有过期记录，只能整台机器重启。范围在 gsb/batch52-go-safety-sys-03 的 onaccess_decision_broker.go，请修好 OnAccessDecisionBroker，签名保持：NewOnAccessDecisionBroker() *OnAccessDecisionBroker、SetNow(time.Time)、Open(Policy) error、Submit(AccessEvent) (Ticket, error)、Claim(string, string, time.Duration) (Ticket, error)、Reply(string, Verdict) (Outcome, error)、Pending() []Ticket、Lookup(string) (Ticket, error)、Expire(time.Time) int、SetDefault(string, Verdict) error、Stats() (Counters, error)、Drain(time.Duration) error、Snapshot() ([]byte, error)、Restore([]byte) error。

现象与必须落到的行为：

1. 同一对象在结论出具前的重复访问只产生一张票据，后续访问挂起在同一张票据上，票据收口后统一按同一结论放行，不能各开一张各等各的。
2. 票据有答复期限，超过期限按该对象类型的默认结论收口；未被任何扫描器认领的票据也必须到期收口，不能无限挂起；收口结果要留在票据上供事后追查。
3. 默认结论不能是普通放行，只允许拒绝或允许但标记未检查；配置成普通放行要报错。
4. 答复必须来自已认领该票据的扫描器，未认领就答复或换一个扫描器答复都要拒绝。
5. 同一票据的第二次答复必须被忽略，不覆盖第一次结论，也不重复计数。
6. 认领带租期，租期内其他扫描器不能再认领；租期过后可以重新认领，原认领人随租期一起失效。
7. 每租户在途票据数量有上限，超出拒绝新事件；票据队列总量也有上限，满了当场拒收。
8. 同一对象的在途票据最多一张，同一租户的在途票据数受配额约束，配额只统计未收口的票据。
9. 统计要给出提交、合并、认领、裁决、默认收口与拒绝的累计计数。
10. 排空时先停止接收新事件，再按默认结论收口全部在途票据，排空后提交返回排空错误。
11. 快照保存在途票据、认领关系、默认结论与计数；恢复后未完结票据还能继续认领和答复，同一对象不得出现第二张在途票据。

硬约束：同一对象的并发提交只能产生一张票据，其余请求挂在同一张票据上；答复与过期并发时结论只能落一次；快照与收口并发时不能拍到半张票据；排空与认领并发时不能一张票据既被答复又被默认收口。关闭流程必须先停收再排空。

验收：go test ./... 15 个用例全过，测试不改、不跳过、不按固定输入写死；并发提交与重启恢复自行验证；只交本地实现。

## 运行方式

在题目包根目录执行：

```bash
go test ./...
```

只使用 Go 标准库，无外部依赖。
