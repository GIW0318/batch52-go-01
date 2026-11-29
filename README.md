# batch52-go-safety-sys-04

- 模块路径：`gsb/batch52-go-safety-sys-04`
- 包名：`task`
- 源文件：`input_device_arbiter.go`

## 题面

会议室换了 USB 切换器以后，键盘在主机之间乱跳，锁屏的会话还能收到输入；白天开会时一个人按下切换键，另一个会话的输入就断了，晚上值班同事重新插拔，设备又回到了默认会话，重启宿主以后归属全丢，值班同事只能手工重绑。落点是 gsb/batch52-go-safety-sys-04 的 input_device_arbiter.go，请修好 InputDeviceArbiter，签名保持：NewInputDeviceArbiter() *InputDeviceArbiter、SetNow(time.Time)、AddDevice(Device) (Device, error)、RemoveDevice(string) (State, error)、Enumerate() ([]Device, error)、CreateSession(string, string) error、EndSession(string) (int, error)、Bind(string, string, string) (Grant, error)、Unbind(string, string) (State, error)、Rebind(string) ([]Grant, error)、Grant(string) (Grant, error)、Release(string) (int, error)、Preempt(string, string, string) (State, error)、Policy(string) (DevicePolicy, error)、SetPolicy(string, DevicePolicy) error、Snapshot() ([]byte, error)、Restore([]byte) error。

现象与必须落到的行为：

1. 设备身份按厂商与序列号归一，设备节点号绝不参与身份；拿不到序列号时退化为物理端口路径，换到另一个端口即视为新设备。
2. 同一时刻一台设备只能被一个会话独占，被占用时其他会话申请返回冲突，不能静默共享，共享绑定要走策略开关。
3. 热插拔后同一设备要重新绑回原会话；原会话已结束则设备保持未分配，不能顺手给下一个会话；重绑要恢复所属租户的配额占用。
4. 被抢占的会话只收到撤销通知，不能靠重试立即夺回；重新申请排到队尾，等现任释放后再议。
5. 每租户的绑定总数与每会话的设备数都有上限，超出按对应错误拒绝，不能在超限时挤掉别人的绑定。
6. 会话结束必须释放它的全部绑定，结束后该会话不能再申请设备，释放记录要能按会话追查。
7. 解绑释放设备并保留撤销记录，重复解绑幂等，不能把设备重新分配给别的会话。
8. 抢占把设备从原会话转给新会话，原授权标记已撤销、已通知、被抢占，并记录原因。
9. 共享模式只有在租户策略允许时才能绑定，策略不允许就拒绝，不能降级成独占。
10. 设备枚举给出归一后的身份、在线状态与当前归属，顺序稳定，同一设备只出现一次。
11. 快照保存在线设备、会话、授权与租户策略；恢复后设备归属、授权状态与策略预算一致。

硬约束：同一设备的并发绑定只能有一个成功者，其余返回冲突；抢占与解绑并发时归属只能落到一个会话；快照与绑定并发时不得拍到半条授权。每租户配额是硬上限，先绑后清不算，释放后才能重新计入。重启恢复后不得出现两个会话同时持有一台设备。

验收：go test ./... 15 个用例全绿，测试不许改、不许跳过、不许按固定设备号写死；并发绑定与重启恢复自己验证；只做本地实现。

## 运行方式

在题目包根目录执行：

```bash
go test ./...
```

只使用 Go 标准库，无外部依赖。
