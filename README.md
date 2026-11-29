# batch52-go-safety-vuln2-05

模块路径 `gsb/batch52-go-safety-vuln2-05`，包名 `task`，实现文件 `mail_header_injection_auditor.go`，测试位于 `tests/test_mail_header_injection_auditor_test.go` 并以 `gsb/batch52-go-safety-vuln2-05` 导入。

客服组反馈，活动报名表单的「主题」输入框里填进一段带换行的文本后，退信里多出了第二个收件人；另一个入口把同样的内容编码后提交，页面显示发送成功，实际投递的信封里没有新增收件人，报告却把它算成注入成功。更麻烦的是网关投递失败时会回显原始头部片段，审计脚本把回显里的 Bcc 也当成一次成功注入，值班同事按报告封了三个正常客户。请在模块 `gsb/batch52-go-safety-vuln2-05` 的 `mail_header_injection_auditor.go` 中把 `MailHeaderInjectionAuditor` 的入口登记、载荷生成、受控提交、头部还原、判定与快照能力补齐，包名 `task`，测试通过 `gsb/batch52-go-safety-vuln2-05` 导入。

关键签名：

```go
NewMailHeaderInjectionAuditor(opts Options) (*MailHeaderInjectionAuditor, error)
SetSink(s Sink) error
RegisterEntry(ep EntryPoint) error
AllowRecipient(addr string) error
Vector(entryID string) ([]Payload, error)
Craft(kind, injected string) (Payload, error)
Submit(p Payload) (Delivery, error)
Parse(d Delivery) (Parsed, error)
Classify(d Delivery, p Parsed) (Finding, error)
Findings() []Finding
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. `Options` 的 `MaxLineLength` 与 `MaxPayloads` 必须为正，否则返回 `ErrInvalidOptions`；`RegisterEntry` 的标识、字段或目标头为空，或编码不是 `raw`、`quoted_printable`、`base64`、`encoded_word` 之一，返回 `ErrInvalidEntry`。

2. `AllowRecipient` 只接受受控收件箱域名 `@probe.internal`，外部地址返回 `ErrExternalRecipient`；未登记的收件人不得出现在任何投递里。

3. `Vector` 按入口生成四类载荷：裸换行 `crlf`、折行 `folded`、编码字 `encoded_word`、超长行 `long_line`，顺序固定；载荷标识由入口与类型拼接，超过 `MaxPayloads` 时按该顺序截断。

4. `Craft` 接受四种类型并返回带值的载荷，未知类型返回 `ErrInvalidPayload`；超长行载荷长度必须超过 `MaxLineLength`，折行载荷以空白续行开头。

5. `Submit` 必须走已登记入口与实际投递通道，未安装 `Sink` 返回 `ErrMissingSink`，入口未登记返回 `ErrUnknownEntry`；判定以 `Sink` 返回的实际信封与头部为准，不能只看接口返回。

6. `Parse` 要还原折行续行与编码字，输出收件人、主题、内容类型、显示名与头部条数；续行去掉换行与首空白后拼接，编码字按声明字符集解码。

7. `Classify` 按实际投递判定：信封里出现基线之外收件人记 `injected` 并列出地址；主题、内容类型或头部条数相对基线改变记 `injected`；被接受但没有任何改变记 `filtered`；被拒绝记 `rejected`。

8. 载荷经编码后不产生换行但改变了显示名称时，记为显示名欺骗 `display_spoof`，与头注入分开统计。

9. 网关投递失败时回显原始头部片段，回显内容与真实投递分开判定，带 `Error` 且只有回显的记 `undetermined`，不能当成注入成功。

10. 同一载荷多次判定只保留最新结论，`Findings` 按载荷标识升序返回；同一载荷在不同入口表现不同时必须分别记录，不能以一个入口的结论代表全部。

11. `Snapshot` 与 `Restore` 保存入口、载荷、收件人白名单与全部判定，恢复后 `Findings` 与入口状态一致；并发生成与判定同一载荷只留一条结论。

12. 探测只发送到受控收件箱，不得向真实外部地址投递；单次审计的载荷总数受 `MaxPayloads` 硬顶，超限拒绝而不是截断后继续发送。

验收口径：`go test ./...` 的 15 条用例必须全部通过，测试文件不得修改、跳过或按固定输入写死；多入口与重启恢复自行构造场景验证；只做本地实现。

## 运行方式

```bash
go build ./...
go vet ./...
go test ./... -count=1
```
