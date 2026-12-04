# 新加坡节点部署与上游运维

本手册供负责新加坡网关的值班人使用。发出首批社群邀请前，完成供货核验、提并发、余额告警和冷备演练。值班记录按实际采购账户、分组、模型和协议归档。技术验收与支付进件分别签收。[邀请试点运行手册](invitation-runbook.md)

## 从小额测试到开放流量

1. 取得适用于实际采购主体、服务地区、转售场景、两种客户端及测试方式的书面供货依据。向供应商取得分组专用的小额限额 Key、可执行的费用上限和可关联请求的账单。分组须能按原生 token 核算，未经核实的 Kiro Credit 保持关闭。
2. 在新加坡实际出站节点，从仓库根逐路运行下例。示例只测供应商直连的 Messages。四种组合为 `--leg supplier|gateway` × `--protocol messages|responses`，每次使用匹配的私有预算文件和凭据，网关路径使用 OneBridge 设备 Key。`$OB_PROBE_BUDGET` 指向当前组合的预算文件。按路径给探测器设置对应的 `OB_SUPPLIER_MESSAGES_*`、`OB_SUPPLIER_RESPONSES_*`、`OB_GATEWAY_MESSAGES_*` 或 `OB_GATEWAY_RESPONSES_*` 的 `ORIGIN`、`MODEL`、`KEY`，预算与花费日志置于同一私有持久目录。单轮触顶样例允许一次请求，另测 `stream` 和两次请求的 `tool-roundtrip`。

   ```sh
   python3 -B tools/onebridge/probe_routes.py --live --from sg \
     --leg supplier --protocol messages --case output-cap --max-requests 1 \
     --budget-file "$OB_PROBE_BUDGET"
   ```

3. 按物理请求关联探测记录、最终出站字段、供应商终态和实扣账单。Messages 核对 `max_tokens`，Responses 核对 `max_output_tokens` 及含推理的输出总量。触顶样本应观察到原生长度终态，实际总输出不得越限。分别复算输入、输出、缓存读写数量和采购金额。即使 `protocol_result=PASS`，脚本仍以退出码 3 提示人工核账。保留原始报告，以独立签收记录给出逐路结论。[探测器](../../tools/onebridge/probe_routes.py) · [原生协议与场景](../../tools/onebridge/native_protocol.py)
4. 在获准的真实 CLI 场景补缓存样本。按模型的缓存条件准备合成前缀，首次请求后，在有效期内用同一分组、模型和前缀续轮。将 Messages 的 `usage.cache_read_input_tokens` 或 Responses 的 `usage.input_tokens_details.cached_tokens` 对到同一请求的供应商明细和桌面的 `cache_read_tokens`。每个首发分组留一组冷、热样本，至少一笔读取大于零。缺字段记未知，供应商实报零才记零。对不齐的分组继续关闭，修正后复验。[用量映射](../../backend/internal/clientbridge/meter.go)
5. 四路实测签收后向供应商**申请提并发**。取得书面获批值、作用范围和生效时间，再配置 OneBridge 上游账户的并发。多个 Key、模型或两个 CLI 共用配额时，各入口合计的在途请求须低于获批值，并为其他调用留余量。例如共享上限 20、本方独占时可先合计配 18。用桩在多实例上验证占槽、超限请求的物理出站次数及 SSE 结束／取消后的释放，随后用获准的小流量核对供应商侧峰值和 429。无有效余量时延后开放。钱包的低余额并发 1 继续独立生效。[账户并发配置](../../backend/ent/schema/account.go) · [设备请求转发](../../backend/internal/handler/clientbridge_gateway.go)

## 上游余额低水位告警脚本

**部署待办，负责岗位为新加坡节点值班人。** 计划交付只读脚本 `tools/onebridge/check_upstream_balance.py` 和 `onebridge-upstream-balance.timer`，在首次对外开放前安装并验收。现有仓库的部分厂商余额探测有独立适配，目标预充值上游的余额来源、凭据权限和单位须向供应商确认。[现有余额探测范围](../../backend/internal/service/cn_provider_balance_check_service.go)

| 部署项 | 操作与验收 |
| --- | --- |
| 采集 | 使用供应商认可的只读余额接口或同等时效的授权数据源。按采购账户读取可用余额、原币种或采购单位及采样时间。共用预付池的线路只采一次。凭据与告警目的地放在主机密钥配置中，日志只留账户别名、结果和时间。 |
| 调度与水位 | 在新加坡以独立系统用户运行，配置 systemd timer 每 5 分钟一次，按供应商限制可调整到 10 分钟。建议水位取固定下限与近 7 个完整新加坡日平均采购实扣 × 2 中的较大值。历史不足时使用已配置的固定下限。余额与水位使用同一采购单位。 |
| 通知与失联 | 余额到达或低于水位时发 Webhook 或邮件，包含池别名、当前余额、单位、水位、采样时间和值班处置入口。持久化最近成功采样和告警状态，连续低位合并通知，恢复时单发一次。读取超时、鉴权失败、单位错误或过期样本标记为“余额未知”。连续两个周期无新鲜样本时另报采集失联。由节点外监测最后心跳，以发现定时器停跑。通知失败须重试或改用备用通知渠道。 |
| 值班处置 | 收到告警后核对采购后台，按企业采购流程人工补款。在下一次成功采样确认余额与恢复通知。余额逼近耗尽且无法及时补款时，先限制受影响线路的新请求，再启用已验收的冷备。监控账户无充值及改动用户钱包的权限。 |

**交付验收。** 用合成数据依次验证正常、低位、连续低位去重、充值后恢复。再模拟余额接口不可用、停止定时器以及通知投递失败。值班人从实际告警目的地确认送达，归档调度状态、最后成功时间、告警与恢复回执。安装后用 `systemctl list-timers onebridge-upstream-balance.timer` 看下一次调度，用 `journalctl -u onebridge-upstream-balance.service` 核对最近一次执行。生产首个只读样本须与采购后台同单位核对。余额源、脚本部署或告警投递仍待确认时，在就绪清单保留未勾选。

## 备用上游与人工切流

- 上线前至少预留一条能独立供货的冷备，按已售协议列出覆盖关系、独立预付余额、获批并发和适用主体。核对主备的号池或故障域，来自同一号池的第二把 Key 仍有共同中断风险。备用分组与主分组执行同样的 token、硬上限、缓存和实扣验收。
- 冷备在正常流量下的权重为 0。当前 `ob_routes` 只有启用开关，网关还核对价目锁定的供应商账户与 origin。为备用账户使用独立组和不可变 `tariff_version`，核对受邀用户的分组权限及模型白名单，演练后设 `ob_routes.enabled=false`。检查正常请求在备用侧的出站数为零。[线路开关](../../backend/migrations/254_onebridge_devices.sql) · [选路与价目](../../backend/internal/clientbridge/native.go)
- 主线路停供、连续异常或维护时，值班人核实影响范围，确认冷备余额、限额和价目，在同一次配置事务中停用受影响主路、启用对应备路。用新的小额请求验证受影响的已售协议、封顶和账单，再放量。已发出的请求按原预留和原价目待核，禁止跨线路重放。主路恢复后以同样步骤小流量验证、人工切回并关闭备路。留存切换耗时、各一次主备账单与回切后备用零流量的记录。
