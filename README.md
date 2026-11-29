# gsb/batch52-go-safety-net-02

## 题面

上游递归解析器换用新的转发通道后，内网开始出现把外部域名记录放进本地缓存的投诉：有的应答把越权的权威段整段收下，有的附加段把不属于本区的地址记录也带了进来，还有的 CNAME 链一旦跨出信任区仍然被一路拼完。问题落在模块 gsb/batch52-go-safety-net-02 的 bailiwick_gate.go，包名 task，类型 BailiwickGate，测试经 gsb/batch52-go-safety-net-02 导入。

关键方法签名保持如下：

NewBailiwickGate() *BailiwickGate
Begin(q Question) (Exchange, error)
Referral(upstream string, msg Response) (Decision, error)
Answer(msg Response) (Decision, error)
Follow(target string) error
Depth() int 与 Reject(reason string) error
Explain() (Trace, error)
Commit() (Records, error)
SetLimits(l Limits) error
Cached(name string, qtype string) (Conclusion, bool) 与 CachedCount() int
Snapshot() ([]byte, error) 与 Restore(data []byte) error

需要修好的行为：

1. Begin 校验查询名与类型：名称至少三段标签并据此派生当前信任区，空白或段数不足返回 ErrInvalidQuestion。
2. 没有进行中的交换时，Answer、Referral、Explain、Commit 一律返回 ErrNoExchange。
3. 应答自带的问题名或类型与交换不一致时返回 ErrQuestionMismatch，规范化只做小写与去末尾点。
4. 答案段里每条记录的属主都必须落在当前信任区内，越界整条应答判为不可信并返回 ErrOutOfBailiwick。
5. 权威段与附加段按归属过滤：越界的记录只丢弃并计入 Decision 的 Dropped，不影响本应答中合法记录成立；附加段里的地址记录即使与答案同名，只要越出信任区就丢弃。
6. CNAME 逐跳用 Follow 重判归属，越界目标返回 ErrOutOfBailiwick；链中间一跳落在信任区外时整条链放弃，不保留已经通过的前几跳。
7. 跳数超过上限返回 ErrChainTooLong，失败的那一跳不推进 Depth。
8. 单条应答的记录条数超过上限返回 ErrTooManyRecords，接受的记录 TTL 截到上限值。
9. 否定应答的权威段同样要落在信任区内才可作为结论缓存，越界返回 ErrOutOfBailiwick。
10. 同一查询的第二条应答与已缓存结论逐条一致时只做一致性比对并标记为重复，不一致返回 ErrInconsistentAnswer；同一应答里出现两条同名同类型的冲突记录时整条应答判为不可信。
11. Commit 汇总本轮接受的答案与权威记录并写入结论，没有任何接受记录时返回 ErrNotCommitted；SetLimits 三项都必须为正，否则返回 ErrInvalidLimits。
12. 快照要保留限额、结论缓存与当前交换的信任区、跳数和未提交记录，恢复后可以继续提交与比对；载荷损坏返回 ErrBadSnapshot。

硬性约束：答案、权威、附加三段必须在同一次求值里判定完，过滤与提交不能出现只落一半的状态；快照必须原子读取，恢复要么全成要么全不成，重启后已缓存的结论与链跳数不得丢失；链长、记录条数与 TTL 都是硬上限，超限整条放弃而不是截断。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；越界过滤与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
cd batch52-go-safety-net-02
go test ./... -count=1
```

- 模块路径：`gsb/batch52-go-safety-net-02`
- 包名：`task`（实现文件 `bailiwick_gate.go`）
- 测试包：`tests/test_bailiwick_gate_test.go`，经 `gsb/batch52-go-safety-net-02` 导入
