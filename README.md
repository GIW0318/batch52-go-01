# batch52-go-infra-sre-03 / metric_cardinality_guard

模块路径：`gsb/batch52-go-infra-sre-03`
包名：`task`
实现文件：`metric_cardinality_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-infra-sre-03` 导入实现）

## 题面

周一上午做指标平台扩容评审，发现单台采集器内存两天涨了六倍：某个业务把用户标识直接塞进标签，一个接口就长出几十万条序列，看板上一条曲线被拆成密密麻麻的碎片；运维手工把这些序列删掉，第二天又原样长回来，而且新长出来的标识和之前完全不同，历史告警规则全部失效。另一个团队更头疼，他们给指标设了上限，但把上限从五千调到五百之后，系统当场把四千多条还在上报的序列清掉，正在排障的同事眼前一黑；还有一次把超限策略切成按标签聚合，聚合出来的序列把主机名也抹掉了，告警再也定位不到机器。修复落在模块 gsb/batch52-go-infra-sre-03 的 metric_cardinality_guard.go，包名为 task，类型 MetricCardinalityGuard，测试经 gsb/batch52-go-infra-sre-03 导入。

关键方法签名保持如下：

NewMetricCardinalityGuard() *MetricCardinalityGuard
Register(metric string, labels map[string]string) (SeriesID, error)
Touch(id string, at time.Time) error
Drop(id string) error
Series(metric string) []SeriesInfo
SetLimit(metric string, n int) error
SetOverflow(policy string) error
SetDropLabels(metric string, labels []string) error
Explain(metric string) (Limit, error)
Compact(at time.Time) int
SetColdAfter(d time.Duration) error
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 凡是指标名参数去空白后为空都返回 ErrInvalidMetric；标签键或标签值为空白返回 ErrInvalidLabels；被拒的注册不占任何额度。
2. 标签集合按键名排序后逐对比较，重复注册同一组合返回既有标识，不新增序列。
3. 未单独配置限额的指标按默认值一百计，溢出策略未设置时按拒绝处理；SetLimit 上限小于一返回 ErrInvalidLimit。
4. 标识单调分配且永不复用，已删除或已淘汰的序列再次出现时按全新序列处理，从零开始累计。
5. 注册先看当前基数，未达上限才分配新标识；达到上限按当前溢出策略处置，拒绝策略返回 ErrSeriesLimit 且既有序列一条不动。
6. 聚合策略只丢弃 SetDropLabels 指定的高基标签，其余标签原样保留，剩余标签相同的序列并入同一条聚合序列，聚合序列本身也占一个额度。
7. 淘汰策略只挑最久未触碰的普通序列腾位，聚合序列不参与淘汰；没有可淘汰对象时仍返回 ErrSeriesLimit。
8. 限额下调到低于当前基数时只阻止新增，已有序列保持原样，直到 Compact 运行才按策略清理到限额以内。
9. Touch 对未知标识返回 ErrUnknownSeries，时间早于已记录的触碰时刻时保留原值；Drop 删除指定序列并累计删除数，重复删除返回 ErrUnknownSeries。
10. Compact 删除超过冷存活期仍未触碰的序列并返回条数；冷存活期由 SetColdAfter 设置，非正值返回 ErrInvalidCold；Explain 返回上限、当前基数与策略，未知指标返回 ErrUnknownMetric。
11. Series 按创建顺序返回指标下的序列信息；Stats 汇总指标数、序列数、拒绝数、淘汰数、聚合数与删除数；Snapshot 覆盖标识序列、标签、触碰时间、限额、策略与计数器，Restore 整份替换，载荷损坏返回 ErrBadSnapshot 且不得破坏当前状态。

硬性约束：并发注册同一标签组合只能落一条序列，标识分配与限额判定在同一临界区完成，同一序列的触碰不得把时间写回过去；快照必须原子读取，恢复要么全成要么全不成，重启后标识计数、限额与策略都要还在；每指标限额与冷存活期都是硬边界，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发注册与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
