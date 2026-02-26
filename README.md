# 需求描述
  企业内部多个业务系统在关键事件发生时，需要调用外部系统供应商提供的HTTP（S） API 进行通知。例如：
  • 用户通过第三方广告系统引流并成功注册后，通知对应的广告系统
  •用户订阅付款成功后，通知 CRM 系统更改 Contact 状态
  •用户购买商品后，通知库存系统进行库存变更不同供应商的 API：
  • 请求地址不同
  • Header / Body 格式不同业务系统本身：
  • 不需要关心外部 API 的返回值
  • 只需确保通知请求能够被稳定、可靠地送达
  目标
  请设计并实现一个内部服务，接收业务系统提交的外部 HTTP 通知请求，并尽可能可靠地投递到目标地址。

  设计说明要求
  在你的设计或说明中，请明确回答以下问题：
  1. 系统边界
  。 哪些问题你选择在这个系统中解决？
  。 哪些问题你明确选择不解决？为什么？
  2. 可靠性与失败处理
  。 你选择的通知投递语义是什么？（例如：至少一次、其他）
  。 在外部系统失败或长期不可用的情况下，你的处理策略是什么？
  3. 取含与演进
  。 在AI的方案建议中，你认为哪些设计是“过度的”，并选择不采纳？
  。 如果这是一个第一版系统，未来流量或复杂度显著增长时，你会如何演进？

==========================================================
# 目标
通知系统，可靠性高，可用性高，可扩展性好

# 第一眼风险
|风险点||应对方案|
|-|-|-|
|各个内部系统的通知体量未知||前期不考虑，单机不满足需要，就多机器|
|外部系统的 API 环境未知|API 内部运行耗时|暂不考虑，仅通过内部通知消耗指标衡量系统效率|
||可承担并发量|暂不考虑，业务系统同步调用都没问题|
||API 错误但不幂等|外部问题不考虑，4xx 不重试但告警，5xx 重试且通知业务侧|
||header 里有身份验证，失败多次导致延迟失效怎么办|不考虑，4xx 已告警|

# 经验收集
    内部系统是如何对接的？针对以上风险点，业务部门应该有了明确处理以保证业务正常运转

# 第一版系统设计 MVP
### 原则
1. 现实中一定是在调研的基础之上来实现，对于内部系统当前的发送策略、重试机制都需要了解。MVP 阶段以核心流程为主，将系统能力做优先级排序，先实现核心能力。
2. 通知服务的核心在于：
    对业务系统暴露的统一接口
    消息接收与存储
    消息投递与重试
    消息标记与清理
    外部服务对接封装
    监控与告警
3. 基于核心能力的完整度，即便业务体量很大，前期也可以通过水平扩展，nginx 负载均衡，多机器接收分发业务系统的消息

## 问题1：系统边界

### 解决的问题

| 问题 | 方案 |
|-|-|
| 外部API格式不同 | 配置化，业务系统传 config.name + body |
| 外部故障导致通知丢失 | 持久化 + 重试 |
| 外部调用耗时影响业务 | 异步处理，立即返回 task_id |
| 无法追踪通知结果 | 状态查询接口 |

### 不解决的问题及原因

| 不做 | 原因 |
|-|-|
| 精确一次投递 | 需外部配合，复杂度高 |
| 格式转换，消息模板 | 业务系统更了解目标格式 |
| token自动刷新 | 人工更新即可 |
| 批量请求 | 单条发送为主，需求不明确 |

---

## 问题2：可靠性与失败处理

### 投递语义：至少一次

- 业务可容忍重复（订单状态、用户注册等是幂等的）
- 丢失代价大于重复
- 通过幂等键实现去重

### 失败处理策略

| 错误类型 | 处理 |
|-|-|
| 2xx | 标记成功 |
| 4xx | 不重试，标记失败 |
| 429/5xx/超时 | 指数退避重试：1m → 5m → 15m → 30m → 60m |
| 10次仍失败 | 标记 abandoned，人工介入 |

---

## 问题3：取舍与演进

### 不采纳的"AI设计"

| AI设计 | 不采纳原因 |
|-|-|
| 业务部门鉴权 | 耗时长，而且属于公司内部，可信度较高 |
| config_id + body 作为入参 | config_id 不具备辨识度，已改为 name |
| header 作为 config 配置 | header 往往存在有价值的业务信息，可以配置，但允许覆盖 |

> 总体上 AI 的设计已经足够覆盖 MVP 的需求了


---

## 数据模型

```sql
CREATE TABLE notification_config (
    id              SERIAL PRIMARY KEY,
    name            VARCHAR(255) NOT NULL UNIQUE,  -- 业务唯一标识
    url             VARCHAR(2048) NOT NULL,
    method          VARCHAR(10) DEFAULT 'POST',
    common_headers  JSONB,
    timeout         INTEGER DEFAULT 30,
    max_retries     INTEGER DEFAULT 10
);

CREATE TABLE notification_task (
    id              BIGSERIAL PRIMARY KEY,
    config_id       INTEGER REFERENCES notification_config(id),
    status          VARCHAR(20) NOT NULL,
    idempotent_key  VARCHAR(255),
    request_url     VARCHAR(2048),
    request_headers JSONB,
    request_body    JSONB,
    response_code   INTEGER,
    response_body   TEXT,
    retry_count     INTEGER DEFAULT 0,
    next_retry_at   TIMESTAMP,
    created_at      TIMESTAMP DEFAULT NOW()
);

-- 查询与调度索引
CREATE INDEX idx_task_retry_at ON notification_task(next_retry_at);
CREATE INDEX idx_task_created_at ON notification_task(created_at);

-- 幂等唯一约束：同一配置内唯一
CREATE UNIQUE INDEX uniq_task_config_id_idempotent_key
ON notification_task (config_id, idempotent_key);
```

---

## 关键设计说明

### 1. 用 name 引用配置

```
业务系统通过 config.name 引用配置，不直接使用 config_id

POST /notifications
{
    "config_name": "ads-callback",  // 业务唯一标识
    "headers": {"Authorization": "Bearer new-token"},  // 可选，覆盖 common_headers
    "body": {...}
}
```

### 2. 多实例安全

```sql
SELECT * FROM notification_task
WHERE status = 'pending' AND next_retry_at <= NOW()
LIMIT 100
FOR UPDATE SKIP LOCKED;  -- 跳过被锁定的记录
```

### 3. 去重机制

- 幂等范围：以 (config_id, idempotent_key) 为唯一约束，“同一配置内唯一”，不同业务互不影响
- 客户端提供 `idempotent_key`（如 "order-123-paid"），服务端以组合唯一索引与 UPSERT 返回同一 task_id

---

### 演进路径

```
V1: 数据库队列
单机多协程
风险: 数据库连接数瓶颈
应对：增加连接池、增加机器
  
V2: Redis队列 + 消息分类（新消息、待重试消息、错误消息（待落库））
边消费边入库，更新状态，错误消息及时落库，不挤占内存，长期死信导出压缩归档（核查校验）
风险：单队列消费能力有限，无法满足高并发场景
应对：增加队列数量，水平扩展

V3: 消息队列 + 分库分表
Kafka/RabbitMQ/RocketMQ 等，按业务/租户建 Topic/队列，不同业务独立消息中枢，业务消息独立管理、独立监控
notification_task 按业务/时间分库分表（如按月或 hash(config_id)）
管理后台，配置 config，提供不同业务的健康面板、错误手动重试等

V4: 多租户管理，多消费端配置
对内提供多租户入口，自行配置消费场景
支持配置 QPS timeline，支持活动突发等爆发流量，系统自动伸缩配置
```

### 中间件选择与替代方案
- 不使用时：数据库即队列，快速闭环、运维简单；瓶颈在连接/锁/轮询
- 使用 Redis（V2）：吞吐提升，ZSET 做定时重试；仍以数据库为事实库
- 使用 Kafka/RabbitMQ（V3）：峰值吞吐/隔离/回放能力强，运维复杂度更高
- 取舍标准：以指标触发，结合团队运维成本、吞吐表现

### 观测与告警
- 指标：入队/出队速率、成功率、重试分布、abandoned、处理延迟、外部 4xx/5xx
- 告警：成功率下降、重试堆积、abandoned 激增、5xx/429 持续
- 日志：响应截断，信息脱敏

### 数据生命周期
- 成功/放弃任务归档或定期清理，避免长表与索引膨胀
- 必要索引：next_retry_at、created_at、(config_id,idempotent_key)
- 可选分区：按时间/业务分区，配合归档

### 演进触发条件
- DB 压力或轮询争用显著 → 升级 Redis 队列
- 峰值吞吐/隔离/回放需求提升 → 升级 MQ + 分库分表

### MVP 最小闭环清单
- 统一入参与入库返回 task_id
- 后台投递与指数退避重试
- 幂等控制（同配置内唯一）
- 状态查询与基础健康检查
- 多进程、多实例安全（SKIP LOCKED）


