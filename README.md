# batch52-go-safety-vuln-02

模块路径 `gsb/batch52-go-safety-vuln-02`，包名 `task`，实现文件 `token_entropy_auditor.go`，测试位于 `tests/test_token_entropy_auditor_test.go` 并以 `gsb/batch52-go-safety-vuln-02` 导入。

风控团队把一批线上令牌样本送来做可预测性定级，结论前后矛盾：同一族的样本换个批次就从严判到宽，问下去才发现分析时把前缀和分隔符一起算进了随机段，前缀越长结论越乐观；另一批样本只有三条，恰好两条尾部相同，就被直接打成弱令牌并触发了应急工单，复核时运维拿不出证据说明样本量是否够；还有一类令牌的数字段既像时间戳又像自增序号，两份报告一份写时间戳一份写序号，谁都不服谁。请在模块 `gsb/batch52-go-safety-vuln-02` 的 `token_entropy_auditor.go` 里把 `TokenEntropyAuditor` 的切段、结构识别与分档做对，包名 `task`，测试通过 `gsb/batch52-go-safety-vuln-02` 导入。

关键签名：

```go
NewTokenEntropyAuditor(cfg Config) *TokenEntropyAuditor
Feed(sample Sample) error
Segment(sample Sample) ([]Part, error)
Detect(sample Sample) (Structure, error)
Score(structure Structure) (Grade, error)
Explain(structure Structure) (Trace, error)
Compare(a, b Sample) (Delta, error)
SetThreshold(g Grade) error
Report() (Summary, error)
Reset(scope string) error
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 令牌族与令牌正文都必须非空，空正文返回 `ErrEmptyToken`，空白族名返回 `ErrInvalidFamily`。
2. 切段按固定分隔符与字符集进行：首段是前缀，纯数字段单独成段，其余非前缀段一律按随机段处理；`Part` 的 `Start` 是段在原始令牌里的字节起点，`Length` 是段的字节长度，分隔符不单独成段；段数不足或出现空段返回 `ErrMalformedToken`。
3. 同一令牌族内累计样本，前缀相同的样本合并统计，前缀本身不计入随机段熵；检出结构里带该族样本数与命中计数。
4. 能对上自增计数器的数字段标为计数器段，能对上秒级时间戳的数字段标为时间戳段；两个样本可比较，同族给出是否共享前缀、数字段步长与长度差，跨族返回 `ErrFamilyMismatch`。
5. 时间戳段与计数器段同时命中时按计数器优先定性，熵只按剩余段计算。
6. 样本量低于配置下限时一律给出证据不足，不因为偶然重复就判为弱令牌。
7. 随机段熵按观测字符分布估计并给出下界，不取点估计：随机段取该样本内所有随机类段按原顺序拼接，下界为随机段长度乘以其中不同字符数的以二为底对数，只有一个不同字符时记零。
8. 分档按下界判定：低于 12 位直接判危急档；低于当前阈值判弱档；达到阈值判强档。默认阈值是弱档对应的 16 位，切到危急档后阈值升为 28 位；证据不足时只给证据不足。
9. 阈值调整只影响分档，不改变已经算出的切段、命中计数与熵值；阈值只接受弱档与危急档，其它取值返回 `ErrInvalidThreshold`。
10. 报告按令牌族名称升序稳定排序，每个族带样本数与当前分档；`Reset` 只清指定作用域的样本。
11. 快照覆盖样本、阈值与各作用域计数，恢复后 `Detect` 与 `Report` 的结果与恢复前一致，载荷损坏返回 `ErrBadSnapshot`。

硬约束：`Feed` 会被多路采集协程并发调用，同一族同一前缀的样本必须合并成一份统计，不能丢样本也不能重复计数；单族保留的样本数受配置上限硬顶，超出淘汰最旧的样本而不是无限追加；快照读取与并发 `Feed` 互斥，恢复只做整份替换。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结论；并发采样与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径与包名：`gsb/batch52-go-safety-vuln-02`，全部导出类型与方法都在 `package task` 的 `token_entropy_auditor.go` 中声明。
