凌晨的离线包分发任务在切换镜像后出了事故：任务台账里已经记过的分片被新源重新下发，重复写入让最终文件尾部多了两段字节；同一路径被两个任务同时占用，先结束的任务把后一个的进度覆盖掉；进程重启后区间表与镜像列表全部丢失，几十个大文件只能从零开始。请在模块 `gsb/batch52-go-data-crawl2-04` 的 `download_resume_ledger.go` 中补全 `DownloadResumeLedger`，包名 `task`，测试经 `gsb/batch52-go-data-crawl2-04` 导入。

关键签名：

```go
NewDownloadResumeLedger(cfg Config) *DownloadResumeLedger
Open(taskID, url string, size int64, sum string) (Task, error)
Plan(taskID string, parts int) ([]Range, error)
Commit(taskID string, r Range, digest string) error
Missing(taskID string) ([]Range, error)
SwitchMirror(taskID, url string) error
Verify(taskID string) (Result, error)
Pause(taskID string) error
Resume(taskID string) ([]Range, error)
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `Open` 要求任务编号非空白、地址非空白且带可用路径，否则返回 `ErrInvalidTask`；文件长度必须为正且不超过 `MaxSize`，否则返回 `ErrInvalidSize`；其余操作遇到不存在的任务编号返回 `ErrTaskNotFound`。
2. 输出路径取地址中的路径部分（含前导斜杠）；校验和必须是十六进制，长度六十四、三十二、八分别对应 `sha256`、`md5`、`crc32`，其它长度或非法字符返回 `ErrInvalidSum`；先按任务编号判重，重复返回 `ErrTaskExists`，再判输出路径占用，同一路径被其它任务占用返回 `ErrPathBusy`，超过 `MaxTasks` 返回 `ErrTaskLimit`。
3. `Plan` 的分片数小于零返回 `ErrInvalidParts`，等于零表示服务端不支持范围请求：清空已记区间并只返回一条覆盖全文件的区间；分片数超过 `MaxRanges` 或超过文件字节数都要拒绝。
4. 分片计划按字节偏移均分，余数从前往后各多分一字节；同一输入必须得到逐段一致的区间表，不能依赖遍历顺序。
5. `Commit` 的区间为闭区间，越界、倒序或起点为负返回 `ErrBadRange`，与已提交区间部分重叠返回 `ErrRangeOverlap`；完全相同的区间用相同摘要重复提交按首次成功记账并计入 `Stats().Duplicates`，摘要不同则保留首次并返回 `ErrDigestConflict`，第二次记为冲突。
6. 提交摘要按当前镜像声明的算法校验长度与十六进制格式，不合法返回 `ErrBadDigest`；区间表超过 `MaxRanges` 返回 `ErrRangeLimit`，已记字节数按首次成功累加一次。
7. `Missing` 返回尚未提交的缺口并合并相邻段，全部覆盖时返回空；`Verify` 只有在没有缺口且已记字节数等于文件长度时才报告完成，此后任务计入 `Stats().Complete`，`Stats` 的 `Bytes`、`Ranges`、`Commits` 分别给出已记字节数、区间数与成功提交数。
8. `SwitchMirror` 把新地址追加进镜像列表并累加 `Stats().Mirrors`，空地址返回 `ErrInvalidTask`；地址里的算法声明必须是三种受支持算法之一，否则返回 `ErrBadAlgo`。旧区间在换源后继续有效，但之后的提交按新算法校验。
9. `Pause` 保留已提交区间并进入暂停态，`Resume` 返回合并后的缺失区间并恢复运行；非暂停态调用 `Resume` 返回 `ErrTaskState`。暂停期间完成的在途区间仍可提交，恢复时不得重复下发这些区间。
10. 换镜像后服务端返回的总长度与首次声明不一致时整个任务按失败处理，不得按较短长度截断，也不得默默保留越界区间。
11. 同一路径只允许一个未结束任务占用，任务结束后才释放；任务数、区间数与单文件大小都是硬上限。
12. `Snapshot` 覆盖任务登记、路径占用、区间表与摘要、镜像列表与算法、暂停状态及计数；`Restore` 整份替换，载荷损坏返回 `ErrBadSnapshot` 且不得破坏当前台账。

硬约束：打开、提交、换源、暂停、恢复与快照共用同一临界区，同一区间的并发提交只能记账一次；重复提交必须幂等，快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 `go test ./...`，15 条用例全部通过；不得修改用例、跳过或按固定输入写死结果；重启恢复与并发提交请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
