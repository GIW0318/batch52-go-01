# PCIe 错误分级与复位恢复

机房更换 PCIe 交换机之后，值班连续处理了三类事故：一批网卡的链路错误让同一桥下的四个功能各触发一次复位，整条链路被反复打断；另一些只是可纠正的错误刚一上报就把设备拉去复位，业务无谓中断；还有一台已被隔离的坏设备在系统重新枚举时自动回到可用列表，故障设备反复上线。事后复盘发现分级、限流与升级层级的判定都没有真正落地，值班只能靠手工屏蔽设备顶住。请在模块 `gsb/batch52-go-sys-virt2-04` 的 `pcie_aer_recovery.go` 中补全 `PcieAerRecovery`，包名 `task`，测试通过 `gsb/batch52-go-sys-virt2-04` 导入。

关键签名：

```go
NewPcieAerRecovery() *PcieAerRecovery
SetPolicy(p Policy) error
RegisterDevice(d Device) error
ReportError(rec ErrorRecord) (Verdict, error)
State(device string) (State, error)
Recover(device string) (Result, error)
Quarantine(device, reason string) error
Release(device string) error
History(device string) ([]Event, error)
ExportState() ([]byte, error)
ImportState(data []byte) error
```

行为要求：

1. 设备登记要求标识非空，重复登记返回 `ErrDeviceExists`，设备数量受上限约束，超出返回 `ErrDeviceQuota`。
2. 上报前设备必须已登记，未登记返回 `ErrDeviceNotFound`；严重级别只认可纠正、非致命与致命，其它取值返回 `ErrInvalidRecord`。
3. 可纠正错误只累计，达到连续或窗口阈值才把设备标为可疑，不直接触发复位。
4. 非致命错误进入恢复流程，复位层级按功能、槽位、链路逐级升级，最高停在链路。
5. 同一桥下多个功能同时报错只升级一次层级，不按设备数重复升级。
6. 致命错误直接隔离并停止自动恢复；隔离后不自动重新枚举，需人工释放。
7. 恢复成功后清空该设备的错误窗口与可纠正计数，并把升级层级复位；恢复失败则延长冷却并保留隔离，重试次数受上限约束。
8. 错误上报按设备与时间窗限流，每个窗口超过条数上限只累计计数并返回限流结果，不逐条触发复位。
9. 历史按设备保留最近若干条，超出淘汰最旧，按时间升序返回。
10. 状态快照保存设备状态、错误窗口与升级层级，恢复后已隔离设备保持隔离；载荷损坏返回 `ErrBadState`。
11. 设备数、单设备历史条数、复位重试次数与冷却时长都是硬上限；策略非法返回 `ErrInvalidPolicy`，未知设备查询返回 `ErrDeviceNotFound`。

硬约束：同一设备的上报与恢复必须串行，上报计数与层级升级在同一临界区内完成，并发上报不得把层级升过头；时间窗计数只增不减地留在快照里，重启后已隔离设备不得自动恢复；设备数、历史条数与重试次数都是硬上限，超出只能拒绝或淘汰最旧，不能无限追加。

验收：在包目录执行 `go test ./...`，现有 15 条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发上报与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径：`gsb/batch52-go-sys-virt2-04`
包名：`task`
实现文件：`pcie_aer_recovery.go`
测试目录：`tests/`
