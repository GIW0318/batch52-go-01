# batch52-go-infra-sre2-05 / config_drift_reconciler

模块路径：`gsb/batch52-go-infra-sre2-05`
包名：`task`
实现文件：`config_drift_reconciler.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-sre2-05` 导入实现）

## 题面

配置中心做了一次批量下发之后，线上开始出现只有部分实例生效的怪现象：同一个 Deployment，五个副本里两个的镜像摘要已经是新的，三个还停在旧版本，值班同学把期望配置和实际配置并排贴出来，肉眼看着完全一样，可系统仍然每天报几十条漂移。进一步排查发现，比对前没有统一两侧的默认值、字段大小写与时间单位，写 2s 的一侧和写 2000ms 的一侧被当成不同；忽略清单里的字段仍然会产生漂移；自动回写把实际侧一些平台注入的未知字段整段清掉，导致滚动发布卡住。更严重的是期望配置更新后，旧的回写计划还在执行，把刚下发的新值又改回了上一代。修复落在模块 gsb/batch52-go-infra-sre2-05 的 config_drift_reconciler.go，包名为 task，类型为 ConfigDriftReconciler，测试经 gsb/batch52-go-infra-sre2-05 导入。

关键方法签名保持如下：

NewConfigDriftReconciler() *ConfigDriftReconciler
SetDesired(kind, name string, spec Spec) error
Report(kind, name string, observed Spec, at int64) error
Diff(kind, name string) ([]Change, error)
Plan(kind, name string) (Plan, error)
Apply(planID string) (Result, error)
Ignore(kind, name, path string) error
SetMode(mode Mode) error
History(kind, name string) ([]Drift, error)
Ack(kind, name string, gen int64) error
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 资源类别或名称为空白返回 ErrInvalidResource；字段键去空白后为空、或两个键规范化后重名返回 ErrInvalidSpec；字段数与资源数超上限返回 ErrLimitExceeded。
2. 每次 SetDesired 把该资源的期望代际加一，初始为一；代际要进计划与历史，不能被同值重复下发悄悄复位。
3. 向未登记资源上报返回 ErrUnknownResource；实际侧字段键非法或超限与期望侧同样拒绝，被拒的上报不改变任何状态。
4. 比对前统一两侧：键去空白并转小写，值去空白，布尔值转小写，数字加 ms、s、m 单位统一折算成毫秒，默认值补齐两侧缺失的键。
5. 差异按字段路径升序返回，只比较期望侧声明过的字段，实际侧多出来的字段不算漂移；每项给出期望值、实际值与分类；路径含 password、secret 或 token 的归为 sensitive，命中不可变清单的归为 immutable，其余归为 mutable。
6. 忽略路径下的差异不产生漂移，但仍保留在原始快照里供审计；忽略路径为空返回 ErrInvalidIgnore，重复忽略同一路径不重复占额度。
7. 无漂移时 Plan 返回空计划与空标识；有漂移时计划绑定期望代际并带唯一标识，报告模式下只生成计划不落库。
8. 自动回写只覆盖漂移字段，不清除实际侧未知字段，也不改动未声明资源；应用成功后该资源的差异归零。
9. 非自动模式执行回写返回 ErrReportMode；未知计划标识返回 ErrUnknownPlan；期望配置更新后旧计划失效，必须按新代际重新生成。
10. 每次上报产生非空差异时追加一条历史，记录资源、代际、时刻与差异条目，历史条数按上限硬顶并只淘汰最旧记录。
11. 成员回执按代际确认，落后回执不推进水位，超前代际返回 ErrInvalidGeneration，代际非正同样拒绝。
12. 快照保存期望、实际摘要、忽略清单、模式与历史，恢复后未确认漂移保持待处理；载荷损坏返回 ErrBadSnapshot。

硬性约束：同一资源的比对与应用串行，回写过程中查询只能看到应用前或应用后的完整状态；计划与代际强绑定，旧代际的计划不得作用于新配置；忽略清单、历史与待执行计划都要随快照持久化，恢复后不能把已忽略字段重新算成漂移。

验收口径：`go test ./...` 的 15 条用例必须全过，不得修改测试、跳过或用固定输入写死；并发比对与重启恢复自行验证；只在本地实现，不提交上游。

## 运行方式

```bash
cd batch52-go-infra-sre2-05
go test ./... -count=1
```
