# batch52-go-game-av-02

- 模块路径：`gsb/batch52-go-game-av-02`
- 包名：`task`
- 实现文件：`ducking_automation.go`
- 类型：`DuckingAutomation`

## 题面

语音开黑时，队友一说话背景音乐就被压得过头，说完两秒才慢慢爬回来；团战里十几个音效同时触发，下潜深度叠成一团，主音量直接掉到听不见；导播台手工拉了背景音乐曲线，闪避一触发就把手工值整个盖掉。定位到 gsb/batch52-go-game-av-02 的 ducking_automation.go，请修好 DuckingAutomation，公开签名保持不变：NewDuckingAutomation(DuckingConfig) (*DuckingAutomation, error)、AddRule(DuckRule) error、RemoveRule(string) error、PushLevel(string, float64) error、Tick(int) error、SetAutomation(string, []AutomationPoint) error、GainAt(string) float64、ActiveDucks(string) int、RuleState(string) (RuleState, bool)、Stats(string) DuckingStats、NowMs() int64、Snapshot() ([]byte, error)、Restore([]byte) error。

现象与必须落到的行为：

1. 阈值必须在零到一之间且不能为零，每个目标总线的规则数上限至少为一，非法配置整份拒绝。
2. 规则编号、目标总线、触发总线不能为空或纯空白，深度必须大于零且不超过一，启动与释放时间至少一毫秒，优先级不得为负；非法规则一律拒绝。
3. 同一编号重复登记要拒绝；同一目标总线的规则数达到上限后再加要报容量错误，其它总线不受影响。
4. 侧链电平只接受零到一，越界拒绝；电平按触发总线保存，未登记的触发总线也可以先收电平。
5. Tick 的步长必须为正，非正一律拒绝且不推进时钟、不改变任何包络。
6. 每个 tick 每条规则只推进一步：命中阈值时包络按步长除以启动时间递增到一，未命中时按步长除以释放时间递减到零；包络从零变正的瞬间计一次触发，持续命中不重复计数；规则状态里的触发标记表示本 tick 侧链电平是否达到阈值。
7. 同一目标总线上多条规则同时命中时取增益最小的一条，不做累加；优先级相同的规则一起参与取最小。
8. 优先级更高的规则生效时，低优先规则的下潜不参与合成，但它的包络照常推进，统计里要记一次被压制。
9. 手工自动化曲线按当前时刻在相邻断点之间线性插值，超出首尾按端点取值，单点曲线视为常量；清空曲线后该总线的自动化增益回到一。
10. 曲线断点必须按时间严格递增且不为负，增益限定在零到一，否则整条拒绝；传空表示清除。
11. 删除规则后规则表里不再有它，未知编号删除或重复删除都要报不存在；删除不影响其它规则。
12. 规则被删除后其包络仍按释放时间自然衰减，期间新登记的规则不得继承这段残留状态；同一 tick 内多次 PushLevel 只取最大值，清零要显式推零而不是等超时自动回落；闪避进行中改写自动化曲线只改变曲线本身，当前增益仍取两者最小值。

硬约束：Tick、PushLevel 与查询会被音频线程并发调用，包络推进与增益读取不能看到半更新；每条目标总线的规则数上限是硬顶，超限只能拒绝；快照要带每条规则的包络、时钟、电平与自动化曲线，恢复后从当前位置继续推进而不是重新起算。

验收口径：go test ./... 的 15 个用例全部通过，测试不得修改、跳过或按固定输入写死；并发与重启恢复自己构造场景验证；只做本地实现。

## 运行方式

```
cd batch52-go-game-av-02
go test ./...
```

测试位于 `tests/test_ducking_automation_test.go`，以 `impl "gsb/batch52-go-game-av-02"` 的方式导入本模块。
