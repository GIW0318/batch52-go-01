# batch52-go-safety-vuln-01

模块路径 `gsb/batch52-go-safety-vuln-01`，包名 `task`，实现文件 `redirect_uri_auditor.go`，测试位于 `tests/test_redirect_uri_auditor_test.go` 并以 `gsb/batch52-go-safety-vuln-01` 导入。

客服转来一组授权失败的工单：同一个客户端明明登记过回调地址，用户在浏览器回退时把地址改成了带显式端口的写法，审计结论直接判成未登记，用户被挡在门外；运营在后台给同一地址补了一次末尾斜杠再保存，报表里同一个回调地址出现两行，一行低风险一行高风险。上周的跳转演练更严重，短链在第三跳落到一个从未登记过的域，值班同事看到的结论仍是放行，事后没人说得清每一跳是怎么判的。请在模块 `gsb/batch52-go-safety-vuln-01` 的 `redirect_uri_auditor.go` 里把 `RedirectUriAuditor` 的登记、比对与跳转链判定理顺，包名 `task`，测试通过 `gsb/batch52-go-safety-vuln-01` 导入。

关键签名：

```go
NewRedirectUriAuditor() *RedirectUriAuditor
Register(client string, uris []string) error
Parse(raw string) (URI, error)
Assess(client string, uri string) (Finding, error)
Compare(registered, requested string) (Match, error)
Chain(start string, hops []Hop) (Verdict, error)
Policy(tenant string) (Rule, error)
SetPolicy(tenant string, r Rule) error
Report(client string) ([]Finding, error)
Explain(client, uri string) (Trace, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
```

行为要求：

1. 客户端号为空或地址清单为空分别返回 `ErrInvalidClient` 与 `ErrEmptyRegistry`，未登记客户端参与评估同样返回 `ErrInvalidClient`，被拒绝的登记不得留下任何地址。
2. 解析只接受带主机名的 http 与 https 绝对地址，相对地址、缺主机或其它协议返回 `ErrInvalidURI`，查询串原样放进 `Query`。
3. scheme 与主机名统一转小写，路径保留原始大小写；https 缺省端口补齐 443，http 补齐 80，显式写出默认端口与省略等价，完全一致的结论码为 `exact`，只有默认端口写法不同给 `default_port`。
4. 比对按 scheme、主机、端口、路径逐段进行，路径按斜杠切段后逐段相等才算相同，`/cb` 与 `/cbx`、`/cb` 与 `/cb/extra` 都判不一致并给 `path_mismatch`，不允许前缀包含。
5. 路径里出现 `*` 或其它通配写法，登记与比对都返回 `ErrWildcardURI`，不得把通配后缀当成合法登记。
6. 回环地址允许端口变化，主机写法与路径仍必须逐字一致。
7. 百分号编码只解码一层，二次编码的路径按字面比较并判为不一致。
8. 带跳转参数的地址逐跳判定落点归属：每一跳的起点必须等于上一跳的落点，断链返回 `ErrChainBroken`；落点主机不在任何已登记范围内即判高风险，结论给 `unknown_landing`；整条链的落点都在已登记范围内判低风险并给 `chain_ok`。
9. 跳转链中间出现协议降级即整条判高风险，不再看后续跳。
10. 同一客户端重复登记同一地址按一条计，主机大小写不同、默认端口写法不同也算同一条；已登记地址判低风险并给 `registered`，未登记地址判高风险并给 `unregistered`，只登记 http 的地址按中风险计。
11. 结论按风险档从高到低、同档按地址字典序稳定排序；策略的跳数必须在一到八之间且与租户一致，否则返回 `ErrInvalidRule`，查询未登记租户返回 `ErrUnknownPolicy`；快照覆盖登记表与各租户策略，恢复后结论与恢复前一致，载荷损坏返回 `ErrBadSnapshot`。

硬约束：登记、比对与评估共用同一临界区，并发登记与评估不得读到半张登记表；单条跳转链最多按策略里的跳数上限处理，超出返回 `ErrHopLimit`；快照要么整份可恢复，要么整份失败，不允许恢复出一半。

验收：在包目录执行 `go test ./...`，现有 15 条用例全部通过；不得修改用例、跳过或按固定输入写死结论；并发登记与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径与包名：`gsb/batch52-go-safety-vuln-01`，全部导出类型与方法都在 `package task` 的 `redirect_uri_auditor.go` 中声明。
