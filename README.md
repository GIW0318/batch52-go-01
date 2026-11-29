# batch52-go-game-av-04

- 模块路径：`gsb/batch52-go-game-av-04`
- 包名：`task`
- 实现文件：`key_rotation_ledger.go`
- 类型：`KeyRotationLedger`

## 题面

会员反馈刚买的点播片看到一半提示密钥失效，同一部片子在新旧两个节点上表现还不一样；直播运维发现轮换时间点落在分片中间时，后台记录里这个分片只挂了一个世代，重加密计划也因此漏掉半片；撤销泄露密钥之后，许可仍然签发到撤销点之后。定位到 gsb/batch52-go-game-av-04 的 key_rotation_ledger.go，请修好 KeyRotationLedger，公开签名保持不变：NewKeyRotationLedger(LedgerConfig) (*KeyRotationLedger, error)、AddEpoch(string, int64, string, int64) error、Rotate(string, string, int64) (int64, error)、EpochAt(string, int64) (Epoch, bool)、Epochs(string) []Epoch、AddSegment(string, int, int64, int64) error、OpenSegment(string, int, int64) error、CloseSegment(string, int, int64) error、SegmentCoverage(string) ([]Coverage, error)、LicenseWindow(string, int64, int64) (License, error)、Revoke(string, int64) error、ReencryptPlan(string, int64) (Plan, error)、Stats(string) LedgerStats、Snapshot() ([]byte, error)、Restore([]byte) error。

现象与必须落到的行为：

1. 活跃世代上限必须为正，非法配置整份拒绝。
2. 内容标识与密钥标识不能为空或纯空白，生效时间不得为负，世代号必须为正，非法登记一律拒绝。
3. 世代号重复要拒绝，编号在内容内唯一，不能因为重复登记而改写既有记录。
4. 查询某一时刻的生效世代取生效时间不晚于该时刻的最后一个；早于第一个世代返回不存在。
5. 轮换只能发生在既有最后边界之后，时间戳早于或等于最后边界都要拒绝；轮换成功返回新的世代号，编号在内容内单调递增。
6. 活跃世代超过上限时把最老的世代转为退役，退役记录继续保留并可用于历史分片查询。
7. 分片编号不得为负，起点不得为负，终点必须大于起点；编号重复或与既有分片区间相交都要拒绝，相邻但不重叠允许。
8. 分片跨越世代边界时拆成多段，每段标注所需世代；段落按分片编号与时间升序输出。
9. 起点早于第一个世代的分片段落没有可用世代，标记为不可解并计入未覆盖统计。
10. 撤销某个世代后其覆盖段落全部标记不可解，但世代记录不删除；重复撤销与撤销不存在的世代分别报对应错误。
11. 许可窗口从请求起点开始，终点不得超过下一个世代的生效时刻；起点之前没有任何世代覆盖时报错，终点不大于起点也报错；许可里按顺序列出窗口内需要的世代号。
12. 重加密计划列出目标世代之外的全部已覆盖段落，按时间升序，带上来源世代与目标世代；目标世代不存在或已撤销要报错；轮换发生在正在写入的分片中间时，已写部分按旧世代封存、剩余部分按新世代续写；同一内容用相同时间戳重复登记要被拒绝而不是覆盖；撤销后的世代在许可窗口计算中仍占用有效期上限。

硬约束：登记、轮换、分片写入与查询会被多个下发线程并发调用，统计与覆盖计算不能读到只更新了一半的表；活跃世代上限是硬顶，超过只能退役最老记录；快照要带世代表、分片表与配置，恢复后覆盖、许可与重加密计划与中断前一致。

验收口径：go test ./... 的 15 个用例全部通过，测试不得修改、跳过或按固定输入写死；并发与重启恢复自己构造场景验证；只做本地实现。

## 运行方式

```
cd batch52-go-game-av-04
go test ./...
```

测试位于 `tests/test_key_rotation_ledger_test.go`，以 `impl "gsb/batch52-go-game-av-04"` 的方式导入本模块。
