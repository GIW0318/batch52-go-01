# batch52-go-safety-auth2-01 / logout_token_dispatcher

模块路径：`gsb/batch52-go-safety-auth2-01`
包名：`task`
实现文件：`logout_token_dispatcher.go`
用例目录：`tests/`（`package task`，经 `gsb/batch52-go-safety-auth2-01` 导入实现）

## 题面

周三下午，身份平台值班同学连收三家下游投诉：上午一次强制下线后，有的依赖方收到两条登出通知，有的一条都没收到，还有一家在重试风暴里把待投递队列堆到八万条。执行记录显示，同一会话被前端重复提交终止请求时，后端每次都当成新一代事件重新扇出；重投间隔被写成固定一秒，对端短暂不可用就被无间隔请求淹没；队列超限时直接丢弃最新事件，最该补偿的那批反而永久丢失。现在把逻辑收拢到模块 gsb/batch52-go-safety-auth2-01 的 logout_token_dispatcher.go，包名 task，类型 LogoutTokenDispatcher，用例经 gsb/batch52-go-safety-auth2-01 导入。

关键方法签名保持如下：

NewLogoutTokenDispatcher(cfg DispatcherConfig) *LogoutTokenDispatcher
SetNow(now time.Time)
RegisterClient(clientID, endpoint, keyGeneration string, requireSessionIndex bool) error
BeginSession(sessionID, subject string, clients []string) (SessionIndex, error)
SessionIndexFor(sessionID string) (SessionIndex, bool)
Terminate(sessionID, reason string) ([]Delivery, error)
Ack(clientID, eventID string) error
Retry(clientID, eventID string) (Delivery, error)
Reject(clientID, eventID, code string) error
Pending(clientID string) ([]Delivery, error)
ClientStat(clientID string) (ClientStat, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 客户端标识、接收端点或签名密钥代际空白时分别返回 ErrInvalidClient、ErrInvalidEndpoint、ErrInvalidKeyGeneration；重复登记同一客户端返回 ErrClientExists，原登记不得被改写。
2. BeginSession 把会话绑定到一组客户端并生成索引；会话标识空白返回 ErrInvalidSession，主体空白返回 ErrInvalidSubject，客户端列表为空返回 ErrNoClients，含未登记客户端返回 ErrUnknownClient 且不留索引；重复调用返回同一个索引，客户端按首次登记去重保留。
3. Terminate 按索引为每个客户端各生成一条事件，事件的会话索引、密钥代际与终止原因须与登记一致；原因空白返回 ErrReasonRequired，会话不存在返回 ErrSessionUnknown。
4. 同一会话重复终止只产生一代事件，事件号与首次完全一致，待投递队列不得增加；重复终止携带不同原因时仍沿用首次原因。
5. 单客户端未确认队列达到上限时，最旧一条转为补偿态并计入背压，新事件照常入队，队列长度不得超过上限。
6. Retry 记录一次重投并推进退避档位，档位从一递增到上限，下次重试时间按底数倍增并以封顶收敛；已确认或已补偿的事件返回 ErrEventSettled，事件不存在返回 ErrEventNotFound，客户端不符返回 ErrClientMismatch。
7. Ack 记录接收方确认，确认后的事件不再出现在 Pending，确认计数只加一次；重复确认返回 ErrAlreadyAcknowledged 且不改变计数。
8. Pending 只返回该客户端未确认且未补偿的事件，按下次重试时间升序，时间相同按事件号升序。
9. 并发终止同一会话只能产生一代事件，同一客户端在任意时刻最多看到一条属于该会话的事件；确认与终止可同时到达，已确认的事件不得重新入队。
10. 快照保留客户端登记、待投递队列、重投档位、确认水位与背压计数，恢复后按原档位与原重试时间继续；载荷损坏返回 ErrBadSnapshot 且不得破坏当前台账。
11. 接收方回传永久失效后，该客户端未确认的事件应整批作废并停止重试，不得继续占用队列名额。
12. 会话索引超过保留期被回收后，迟到的终止请求只能生成不带索引的登出事件，不得复用旧索引。

硬性约束：终止、确认与重投必须在同一临界区完成，并发终止不得产生第二代事件，也不得让队列突破上限；快照必须原子读取，恢复要么全成要么全不成，重启后档位、确认水位与背压计数不得漂移；每客户端待投递上限、重投档位上限与退避封顶都是硬预算，不能靠无限追加或无限退避绕过。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发与重启请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
